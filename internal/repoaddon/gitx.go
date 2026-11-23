package repoaddon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"my-workspace/pkg/protocol"
)

// ErrUnknownRef is returned by typeFromLsRemote when the remote has neither a
// branch nor a tag of the given name.
var ErrUnknownRef = errors.New("ref is neither a branch nor a tag")

// Every git call here is argv only, never a shell, and `--` precedes the url so
// a url can never be read as an option (T-02-19).

// RemoteRef is one branch or tag a remote offers.
type RemoteRef struct {
	Name string // short name, "release/7.10"
	Type string // "branch" or "tag"
}

// RemoteRefs is what `git ls-remote --symref` reports about a remote.
type RemoteRefs struct {
	// Default is the branch HEAD points at on the remote, "" when it has none.
	Default string
	// Refs are the branches and tags in picker order (D-09): the default branch,
	// the other branches, then the tags, each group in natural descending order.
	Refs []RemoteRef
	// Raw is the ls-remote output, for typeFromLsRemote.
	Raw string
}

// symrefPrefix starts the line `ref: refs/heads/<branch>\tHEAD` that --symref adds.
const symrefPrefix = "ref: refs/heads/"

// parseLsRemoteSymref parses `git ls-remote --symref` output (D-09). Only
// refs/heads/* and refs/tags/* are kept: HEAD, refs/pull/*, refs/merge-requests/*
// and the rest are not something to clone. An annotated tag's `^{}` line is folded
// into the tag, and a name that is both a branch and a tag stays two entries.
func parseLsRemoteSymref(out string) RemoteRefs {
	rr := RemoteRefs{Raw: out}
	var def string
	branches, tags := map[string]bool{}, map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, symrefPrefix); ok {
			if name, tail, ok := strings.Cut(rest, "\t"); ok && tail == "HEAD" {
				def = name
			}
			continue
		}
		_, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		name = strings.TrimSuffix(name, "^{}")
		switch {
		case strings.HasPrefix(name, "refs/heads/"):
			branches[strings.TrimPrefix(name, "refs/heads/")] = true
		case strings.HasPrefix(name, "refs/tags/"):
			tags[strings.TrimPrefix(name, "refs/tags/")] = true
		}
	}
	if branches[def] {
		rr.Default = def
	}
	descending := func(m map[string]bool, skip string) []string {
		names := make([]string, 0, len(m))
		for n := range m {
			if n != skip {
				names = append(names, n)
			}
		}
		slices.SortFunc(names, func(a, b string) int {
			switch {
			case NaturalLess(b, a):
				return -1
			case NaturalLess(a, b):
				return 1
			}
			return 0
		})
		return names
	}
	if rr.Default != "" {
		rr.Refs = append(rr.Refs, RemoteRef{Name: rr.Default, Type: "branch"})
	}
	for _, n := range descending(branches, rr.Default) {
		rr.Refs = append(rr.Refs, RemoteRef{Name: n, Type: "branch"})
	}
	for _, n := range descending(tags, "") {
		rr.Refs = append(rr.Refs, RemoteRef{Name: n, Type: "tag"})
	}
	return rr
}

// ListRemoteRefs asks the remote for its branches, tags and default branch with
// one `git ls-remote --symref` call. stdin and stderr stay on the terminal so an
// ssh passphrase prompt works and git's own error shows verbatim.
func ListRemoteRefs(url string) (RemoteRefs, error) {
	cmd := exec.Command("git", "ls-remote", "--symref", "--", url)
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return RemoteRefs{}, fmt.Errorf("git ls-remote failed (%s)", ee.ProcessState)
		}
		return RemoteRefs{}, fmt.Errorf("run git: %w", err)
	}
	return parseLsRemoteSymref(out.String()), nil
}

// safeRef reports whether a ref name may be shown, used as a default and passed
// to git: non-empty, no leading '-', no control character. Names from a remote
// are untrusted (T-03.1-10).
func safeRef(ref string) bool {
	return ref != "" && !strings.HasPrefix(ref, "-") &&
		!strings.ContainsFunc(ref, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// refPickHeadroom is kept free below protocol.PickMaxBytes for the envelope.
const refPickHeadroom = 64 << 10

// refPickRequest builds the core picker request for a remote's refs (D-09): ids
// `refs/heads/<n>` and `refs/tags/<n>`, cells name and type, the filter empty so
// the cursor starts on the default branch. Refs that fail safeRef are never
// offered. The request stays under protocol.PickMaxItems and, with headroom,
// protocol.PickMaxBytes; the list is cut from the end, so tags go before
// branches, and dropped counts the offered-able refs that were left out.
func refPickRequest(rr RemoteRefs) (req protocol.PickRequest, dropped int) {
	req = protocol.PickRequest{Header: []string{"ref", "type"}, Prompt: "> "}
	size := 256
	full := false
	for _, r := range rr.Refs {
		if !safeRef(r.Name) {
			continue
		}
		prefix, typ := "refs/heads/", r.Type
		if r.Type == "tag" {
			prefix = "refs/tags/"
		} else if r.Name == rr.Default {
			typ = "branch (default)"
		}
		it := protocol.PickItem{ID: prefix + r.Name, Cells: []string{r.Name, typ}, Search: []string{r.Name}}
		b, err := json.Marshal(it)
		if full || err != nil || len(req.Items) >= protocol.PickMaxItems || size+len(b)+1 > protocol.PickMaxBytes-refPickHeadroom {
			full = true
			dropped++
			continue
		}
		size += len(b) + 1
		req.Items = append(req.Items, it)
	}
	return req, dropped
}

// AbsLocalRemote returns the absolute form of a remote that is a local path,
// and url unchanged for anything else. ls-remote runs in the caller's directory
// but the clone runs in the work folder, so a relative path such as "../mirror"
// would be valid for the first and not for the second (WR-01). A remote with
// "://" or an scp-like "host:path" form is never a local path; anything else
// counts only when it exists, so a typo still reaches git's own error.
func AbsLocalRemote(url string) string {
	if strings.Contains(url, "://") || scpLike(url) {
		return url
	}
	abs, err := filepath.Abs(url)
	if err != nil {
		return url
	}
	if _, err := os.Stat(abs); err != nil {
		return url
	}
	return abs
}

// scpLike reports git's scp-style "[user@]host:path" form: a colon before any
// slash. A leading "./" or "/" therefore always means a local path.
func scpLike(url string) bool {
	colon := strings.Index(url, ":")
	if colon < 0 {
		return false
	}
	slash := strings.Index(url, "/")
	return slash < 0 || colon < slash
}

// typeFromLsRemote parses `<sha>\t<fullref>` lines.
func typeFromLsRemote(out, ref string) (string, error) {
	head, tag := "refs/heads/"+ref, "refs/tags/"+ref
	var isBranch, isTag bool
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		_, name, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			continue
		}
		switch strings.TrimSuffix(name, "^{}") {
		case head:
			isBranch = true
		case tag:
			isTag = true
		}
	}
	switch {
	case isBranch:
		return "branch", nil
	case isTag:
		return "tag", nil
	}
	return "", ErrUnknownRef
}

// Clone starts a full-branch clone (every branch is fetched, D-07) of ref into dest and returns the running
// command; the caller Waits (it needs to react to signals meanwhile). git runs
// in dest's parent with the base name as its target, so its "Cloning into"
// line names `repo`, not the hidden temporary path. git's
// stdout goes to stderr too: stdout is not the add-on's to write progress on
// (D-20). The command is not placed in its own process group, so the terminal's
// Ctrl-C reaches it directly.
func Clone(url, ref, dest string) (*exec.Cmd, error) {
	return startClone(nil, os.Stderr, url, ref, dest, false)
}

// startClone is Clone with the writer git's output goes to and, when env is not
// nil, the environment git runs in. The clone is a full one: remote.origin.fetch
// is +refs/heads/*:refs/remotes/origin/*, a branch ref is checked out on a local
// branch and a tag detached (D-07). With single true the clone is made with
// --single-branch instead: only ref is fetched (D-07's opt-out).
func startClone(env []string, out io.Writer, url, ref, dest string, single bool) (*exec.Cmd, error) {
	args := []string{"-c", "advice.detachedHead=false", "clone"}
	if single {
		args = append(args, "--single-branch")
	}
	args = append(args, "--branch="+ref, "--", url, filepath.Base(dest))
	cmd := exec.Command("git", args...)
	cmd.Dir = filepath.Dir(dest)
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("run git: %w", err)
	}
	return cmd, nil
}

package repoaddon

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrUnknownRef is returned by LsRemoteType when the remote has neither a branch
// nor a tag of the given name.
var ErrUnknownRef = errors.New("ref is neither a branch nor a tag")

// Every git call here is argv only, never a shell, and `--` precedes the url so
// a url can never be read as an option (T-02-19).

// LsRemoteType reports whether ref names a branch or a tag on the remote (D-19).
// git's own pattern matching is only a pre-filter: the answer comes from an
// exact comparison of full ref names, so `release/7.2` is not confused with
// `feature/release/7.2`. An annotated tag's `^{}` line is folded into the tag,
// and a name that is both a branch and a tag is a branch. stdin and stderr stay
// on the terminal so an ssh passphrase prompt works and git's own error shows
// verbatim.
func LsRemoteType(url, ref string) (string, error) {
	head, tag := "refs/heads/"+ref, "refs/tags/"+ref
	cmd := exec.Command("git", "ls-remote", "--heads", "--tags", "--", url, head, tag)
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("git ls-remote failed (%s)", ee.ProcessState)
		}
		return "", fmt.Errorf("run git: %w", err)
	}
	return typeFromLsRemote(out.String(), ref)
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

// Clone starts a single-branch clone of ref into dest and returns the running
// command; the caller Waits (it needs to react to signals meanwhile). git runs
// in dest's parent with the base name as its target, so its "Cloning into"
// line names `repo`, not the hidden temporary path. git's
// stdout goes to stderr too: stdout is not the add-on's to write progress on
// (D-20). The command is not placed in its own process group, so the terminal's
// Ctrl-C reaches it directly.
func Clone(url, ref, dest string) (*exec.Cmd, error) {
	return startClone(nil, os.Stderr, url, ref, dest)
}

// startClone is Clone with the writer git's output goes to and, when env is not
// nil, the environment git runs in.
func startClone(env []string, out io.Writer, url, ref, dest string) (*exec.Cmd, error) {
	cmd := exec.Command("git", "-c", "advice.detachedHead=false", "clone",
		"--single-branch", "--branch="+ref, "--", url, filepath.Base(dest))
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

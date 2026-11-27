package rbtaddon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"my-workspace/internal/fsutil"
	"my-workspace/pkg/protocol"
)

// This file answers one question for the wrapper (D-27): does the installed rbt
// accept --api-token for the verb being run? RBTools added that option in 0.7, to
// every command that has the server options; 0.6, the release this add-on
// targets, refuses it and exits 2 (Plan 08's fixtures). A version number is never
// trusted for this: the wrapper asks rbt itself (`rbt <verb> --help`, A-WR-06) and
// fails closed, so any doubt means the token is not sent. A wrong yes would be
// worse than a lost token: argparse would refuse the option and print it, token
// included, in its error. The answer is cached per verb so a user with a token
// pays for each verb's probe about once a day, and a user without one never does.

// rbtCaps is what the probe learned about the installed rbt.
type rbtCaps struct{ APIToken bool }

// apiTokenWord finds the --api-token option in rbt's help: the word on its own,
// at a line start or after a space, a comma or "[", and followed by a space, "=",
// a comma, "]" or the line end. A longer option of the same stem
// (--api-token-file) does not count: a false yes would put an option on the line
// that rbt then refuses.
var apiTokenWord = regexp.MustCompile(`(?m)(^|[\s,\[])--api-token([\s=,\]]|$)`)

// capsProbeTimeout bounds the probe; a variable so a test can shorten it.
var capsProbeTimeout = 5 * time.Second

// capsProbe, capsVersion and capsNow are the probe, the version question and the
// clock the cache uses; tests replace them.
var (
	capsProbe   = probeRbtCaps
	capsVersion = rbtVersionLine
	capsNow     = time.Now
)

// capsFile is the cache file's name under the add-on cache dir (MW_CACHE_DIR);
// capsSchema is its format (2: entries per verb, keyed by rbt's version too; a
// schema 1 file is not trusted); capsTTL is how long an answer is trusted;
// capsMaxEntries bounds how many (rbt program, verb) answers the file remembers
// (an env add-on can switch between several programs); maxVersionLine bounds the
// version kept from `rbt --version`.
const (
	capsFile       = "rbt-caps.json"
	capsSchema     = 2
	capsTTL        = 24 * time.Hour
	capsMaxEntries = 32
	capsMaxBytes   = 64 << 10
	maxVersionLine = 128
)

// capsEntry is one cached answer: the rbt program it is about (resolved path,
// size and mtime, so an upgrade in place is noticed), the verb whose help was
// read, what `rbt --version` printed ("" when it printed nothing usable: a pip
// upgrade of rbtools does not always rewrite the entry script), when it was asked,
// and what it said.
type capsEntry struct {
	Path     string    `json:"path"`
	Verb     string    `json:"verb"`
	Version  string    `json:"version"`
	Size     int64     `json:"size"`
	MTime    time.Time `json:"mtime"`
	Checked  time.Time `json:"checked"`
	APIToken bool      `json:"api_token"`
}

// capsCache is the whole cache file.
type capsCache struct {
	Schema  int         `json:"schema"`
	Entries []capsEntry `json:"entries"`
}

// runCapsProbe runs rbtPath with args and returns both streams together. It runs
// with the wrapper marker set (a PATH shim that calls the shell wrapper cannot
// recurse), no input (stdin is the null device, so a login prompt cannot wait for
// an answer), and at most capsProbeTimeout. Any failure, a non-zero exit
// included, is an error that says only how the call ended; nothing rbt printed is
// ever part of it.
func runCapsProbe(ctx context.Context, rbtPath string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, capsProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, rbtPath, args...)
	cmd.Env = append(os.Environ(), envWrapActive+"=1")
	// Stdin stays nil: os/exec then connects the null device.
	out := &capBuf{max: rbtProbeMax}
	cmd.Stdout, cmd.Stderr = out, out
	// A grandchild that keeps the pipes open must not hold the call past the kill.
	cmd.WaitDelay = 500 * time.Millisecond
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		switch {
		case ctx.Err() != nil:
			return nil, fmt.Errorf("timed out after %s", capsProbeTimeout)
		case errors.As(err, &ee) && ee.ExitCode() >= 0:
			return nil, fmt.Errorf("exit status %d", ee.ExitCode())
		case errors.As(err, &ee):
			return nil, errors.New("ended by a signal")
		default:
			return nil, errors.New("cannot run rbt")
		}
	}
	return out.b, nil
}

// probeRbtCaps runs `<rbtPath> <verb> --help` (runCapsProbe) and reads both
// streams for --api-token. Any failure is "not accepted". The verb is the one
// being run (A-WR-06): an rbt whose post takes the option may still lack it for
// another verb, and a wrong yes makes argparse echo the token.
func probeRbtCaps(ctx context.Context, rbtPath, verb string) (rbtCaps, error) {
	out, err := runCapsProbe(ctx, rbtPath, verb, "--help")
	if err != nil {
		return rbtCaps{}, err
	}
	return rbtCaps{APIToken: apiTokenWord.Match(out)}, nil
}

// rbtVersionLine is the first non-empty line `<rbtPath> --version` prints on
// either stream (RBTools 0.6 prints it on stderr), trimmed and cut to
// maxVersionLine bytes; "" when the call fails or prints nothing. It only keys the
// cache, so an upgrade of the rbtools package under an unchanged entry script is
// noticed; it never decides acceptance (A-WR-06).
func rbtVersionLine(ctx context.Context, rbtPath string) string {
	out, err := runCapsProbe(ctx, rbtPath, "--version")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return cutBytes(line, maxVersionLine)
		}
	}
	return ""
}

// cachedRbtCaps is the probe's answer for verb on the rbt at rbtPath, from the
// cache in cacheDir when an entry for the same path, size, mtime, verb and
// version (rbtVersionLine, asked on every call) was checked in the last 24 hours,
// else from a new probe, which is then written back (atomically, 0600). A failed
// probe is not cached: it says nothing about the program, only about this call.
// An empty cacheDir, an unreadable, corrupt or older-schema cache and a failed
// write only mean probing again next time.
func cachedRbtCaps(rbtPath, verb, cacheDir string) (rbtCaps, error) {
	st, err := os.Stat(rbtPath)
	if err != nil {
		return rbtCaps{}, errors.New("cannot read rbt")
	}
	now := capsNow()
	version := capsVersion(context.Background(), rbtPath)
	var cache capsCache
	path := ""
	if cacheDir != "" {
		path = filepath.Join(cacheDir, capsFile)
		if raw, err := fsutil.ReadOwnedRegular(path, capsMaxBytes); err == nil {
			if json.Unmarshal(raw, &cache) != nil || cache.Schema != capsSchema {
				cache = capsCache{}
			}
		}
		for _, e := range cache.Entries {
			if e.Path == rbtPath && e.Verb == verb && e.Version == version &&
				e.Size == st.Size() && e.MTime.Equal(st.ModTime()) &&
				!e.Checked.After(now) && now.Sub(e.Checked) < capsTTL {
				return rbtCaps{APIToken: e.APIToken}, nil
			}
		}
	}
	caps, err := capsProbe(context.Background(), rbtPath, verb)
	if err != nil {
		return rbtCaps{}, err
	}
	if path != "" {
		entries := slices.DeleteFunc(cache.Entries, func(e capsEntry) bool { return e.Path == rbtPath && e.Verb == verb })
		entries = append([]capsEntry{{Path: rbtPath, Verb: verb, Version: version, Size: st.Size(), MTime: st.ModTime(), Checked: now, APIToken: caps.APIToken}}, entries...)
		if len(entries) > capsMaxEntries {
			entries = entries[:capsMaxEntries]
		}
		if raw, err := json.MarshalIndent(capsCache{Schema: capsSchema, Entries: entries}, "", "  "); err == nil {
			_ = fsutil.WriteFileAtomic(path, append(raw, '\n'), 0o600)
		}
	}
	return caps, nil
}

// installedRbtAcceptsAPIToken is the wrapper's question for verb: real rbt is
// resolved as for the call itself, and the cached or probed answer is used. An
// error means the question could not be answered (rbt not found, the probe timed
// out or failed); the answer is then false, and the wrapper treats it as no
// (fail closed), while doctor says the check failed (B-IN-03). The error says only
// how the call ended, never what rbt printed.
func installedRbtAcceptsAPIToken(verb string) (bool, error) {
	path, err := lookRbt()
	if err != nil {
		return false, errors.New("rbt not found")
	}
	caps, err := cachedRbtCaps(path, verb, os.Getenv(protocol.EnvCacheDir))
	if err != nil {
		return false, err
	}
	return caps.APIToken, nil
}

// rbtAcceptsAPIToken is asked by buildPlanWith, for the verb being run, only when
// the selected profile has an api_token, the wrapper injected the profile's
// --server and the user did not type --api-token; doctor asks it for post. A
// variable so tests answer it without running anything.
var rbtAcceptsAPIToken = installedRbtAcceptsAPIToken

// userPassedAPIToken reports whether the user's words hold --api-token in any
// spelling before a bare --: the option itself, with =value, or a prefix of it
// down to --ap. This is wider than argparse would read it (--ap may be ambiguous
// in a later rbt) on purpose: the only cost of a false yes is that the wrapper
// does not add its token, while a false no would put a second token on the line.
func userPassedAPIToken(words []string) bool {
	const opt = "--api-token"
	for _, w := range words {
		if w == "--" {
			return false
		}
		name, _, _ := strings.Cut(w, "=")
		if len(name) >= len("--ap") && strings.HasPrefix(opt, name) {
			return true
		}
	}
	return false
}

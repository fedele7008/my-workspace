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
// accept --api-token? RBTools added that option in 0.7, to every command that has
// the server options; 0.6, the release this add-on targets, refuses it and exits 2
// (Plan 08's fixtures). A version number is never trusted for this: the wrapper
// asks rbt itself (`rbt post --help`) and fails closed, so any doubt means the
// token is not sent. The answer is cached so a user with a token pays for the
// probe about once a day, and a user without one never does.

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

// capsProbe and capsNow are the probe and the clock the cache uses; tests replace
// them.
var (
	capsProbe = probeRbtCaps
	capsNow   = time.Now
)

// capsFile is the cache file's name under the add-on cache dir (MW_CACHE_DIR);
// capsTTL is how long an answer is trusted; capsMaxEntries bounds how many rbt
// programs the file remembers (an env add-on can switch between several).
const (
	capsFile       = "rbt-caps.json"
	capsTTL        = 24 * time.Hour
	capsMaxEntries = 8
	capsMaxBytes   = 64 << 10
)

// capsEntry is one cached answer: the rbt program it is about (resolved path,
// size and mtime, so an upgrade in place is noticed), when it was asked, and what
// it said.
type capsEntry struct {
	Path     string    `json:"path"`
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

// probeRbtCaps runs `<rbtPath> post --help` and reads both streams for
// --api-token. It runs with the wrapper marker set (a PATH shim that calls the
// shell wrapper cannot recurse), no input (stdin is the null device, so a login
// prompt cannot wait for an answer), and at most capsProbeTimeout. Any failure, a
// non-zero exit included, is "not accepted" with an error that says only how the
// call ended; nothing rbt printed is ever part of it.
func probeRbtCaps(ctx context.Context, rbtPath string) (rbtCaps, error) {
	ctx, cancel := context.WithTimeout(ctx, capsProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, rbtPath, "post", "--help")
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
			return rbtCaps{}, fmt.Errorf("timed out after %s", capsProbeTimeout)
		case errors.As(err, &ee) && ee.ExitCode() >= 0:
			return rbtCaps{}, fmt.Errorf("exit status %d", ee.ExitCode())
		case errors.As(err, &ee):
			return rbtCaps{}, errors.New("ended by a signal")
		default:
			return rbtCaps{}, errors.New("cannot run rbt")
		}
	}
	return rbtCaps{APIToken: apiTokenWord.Match(out.b)}, nil
}

// cachedRbtCaps is the probe's answer for the rbt at rbtPath, from the cache in
// cacheDir when an entry for the same path, size and mtime was checked in the last
// 24 hours, else from a new probe, which is then written back (atomically, 0600).
// A failed probe is not cached: it says nothing about the program, only about
// this call. An empty cacheDir, an unreadable or corrupt cache and a failed write
// only mean probing again next time.
func cachedRbtCaps(rbtPath, cacheDir string) (rbtCaps, error) {
	st, err := os.Stat(rbtPath)
	if err != nil {
		return rbtCaps{}, errors.New("cannot read rbt")
	}
	now := capsNow()
	var cache capsCache
	path := ""
	if cacheDir != "" {
		path = filepath.Join(cacheDir, capsFile)
		if raw, err := fsutil.ReadOwnedRegular(path, capsMaxBytes); err == nil {
			if json.Unmarshal(raw, &cache) != nil || cache.Schema != 1 {
				cache = capsCache{}
			}
		}
		for _, e := range cache.Entries {
			if e.Path == rbtPath && e.Size == st.Size() && e.MTime.Equal(st.ModTime()) &&
				!e.Checked.After(now) && now.Sub(e.Checked) < capsTTL {
				return rbtCaps{APIToken: e.APIToken}, nil
			}
		}
	}
	caps, err := capsProbe(context.Background(), rbtPath)
	if err != nil {
		return rbtCaps{}, err
	}
	if path != "" {
		entries := slices.DeleteFunc(cache.Entries, func(e capsEntry) bool { return e.Path == rbtPath })
		entries = append([]capsEntry{{Path: rbtPath, Size: st.Size(), MTime: st.ModTime(), Checked: now, APIToken: caps.APIToken}}, entries...)
		if len(entries) > capsMaxEntries {
			entries = entries[:capsMaxEntries]
		}
		if raw, err := json.MarshalIndent(capsCache{Schema: 1, Entries: entries}, "", "  "); err == nil {
			_ = fsutil.WriteFileAtomic(path, append(raw, '\n'), 0o600)
		}
	}
	return caps, nil
}

// installedRbtAcceptsAPIToken is the wrapper's question: real rbt is resolved as
// for the call itself, and the cached or probed answer is used. Any error means no.
func installedRbtAcceptsAPIToken() bool {
	path, err := lookRbt()
	if err != nil {
		return false
	}
	caps, err := cachedRbtCaps(path, os.Getenv(protocol.EnvCacheDir))
	return err == nil && caps.APIToken
}

// rbtAcceptsAPIToken is asked by buildPlanWith only when the selected profile has
// an api_token, the verb takes --server in rbt 0.6 and the user did not type
// --api-token. A variable so tests answer it without running anything.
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

// Package addon locates add-on executables (Resolve) and performs the manifest
// handshake (Handshake). Resolve never executes anything.
package addon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// ManifestLimit caps how many bytes of a manifest the core reads (T-01-04).
const ManifestLimit = 64 << 10

// Prefix is the file name prefix of every add-on executable.
const Prefix = "my-workspace-"

// Resolve returns the absolute path of the executable my-workspace-<name>. It
// looks in dirs.Addon first, then in each element of pathEnv that is non-empty
// and absolute: relative and empty elements are skipped by construction, which
// removes the exec.ErrDot hazard (a "." PATH entry resolving to the cwd). A
// candidate must be a regular file with an execute bit.
func Resolve(name string, dirs paths.Dirs, pathEnv string) (string, error) {
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return "", fmt.Errorf("invalid add-on name %q", name)
	}
	file := Prefix + name
	candidates := []string{}
	if dirs.Addon != "" && filepath.IsAbs(dirs.Addon) {
		candidates = append(candidates, dirs.Addon)
	}
	for _, d := range filepath.SplitList(pathEnv) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		candidates = append(candidates, d)
	}
	for _, d := range candidates {
		p := filepath.Join(d, file)
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		return p, nil
	}
	return "", fmt.Errorf("add-on executable %s not found", file)
}

// Handshake runs `<exe> __manifest` directly (no shell) with the given
// environment, no stdin, stdout capped at ManifestLimit and a deadline of
// timeout (T-01-04, D-12). It decodes the manifest and rejects a protocol
// version the core does not support. The add-on's stderr is discarded: init
// output belongs to the user's shell, and a human-facing add-on message there
// would be noise on every shell start.
func Handshake(exe string, env []string, timeout time.Duration) (protocol.Manifest, error) {
	var m protocol.Manifest
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, protocol.VerbManifest)
	cmd.Env = env
	cmd.Stdin = nil
	out, err := cmd.StdoutPipe()
	if err != nil {
		return m, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return m, err
	}

	type readResult struct {
		data []byte
		err  error
	}
	done := make(chan readResult, 1)
	go func() {
		// One byte past the cap tells "exactly at the cap" from "flooding".
		data, rerr := io.ReadAll(io.LimitReader(out, ManifestLimit+1))
		done <- readResult{data, rerr}
	}()
	var res readResult
	select {
	case res = <-done:
		if len(res.data) > ManifestLimit {
			cancel() // stop a flooding add-on instead of draining it
		}
	case <-ctx.Done():
		// A grandchild that inherited the pipe can hold it open after the add-on
		// itself was killed: closing our end unblocks the reader.
		_ = out.Close()
		res = <-done
	}
	waitErr := cmd.Wait()

	switch {
	case len(res.data) > ManifestLimit:
		return m, fmt.Errorf("manifest larger than %d KiB", ManifestLimit>>10)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return m, fmt.Errorf("timed out after %s", timeout)
	case res.err != nil:
		return m, fmt.Errorf("read manifest: %w", res.err)
	case waitErr != nil:
		return m, waitErr
	}
	if err := json.Unmarshal(res.data, &m); err != nil {
		return protocol.Manifest{}, fmt.Errorf("manifest is not valid JSON: %w", err)
	}
	if !slices.Contains(protocol.Supported, m.Protocol) {
		return protocol.Manifest{}, fmt.Errorf("unsupported protocol %d (supported: %v)", m.Protocol, protocol.Supported)
	}
	return m, nil
}

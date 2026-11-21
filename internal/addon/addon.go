// Package addon locates add-on executables (Resolve) and performs the manifest
// handshake (Handshake). Resolve never executes anything.
package addon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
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

// Handshake runs `<exe> __manifest` through the hardened runner (runHardened:
// own process group, group kill at the deadline, stdin /dev/null, stdout capped
// at ManifestLimit, stderr discarded) and decodes the manifest. A manifest that
// is too large, not JSON, or speaks a protocol the core does not support is an
// error, as is a call that outlives timeout (T-01-04, D-12, ADDON-04). The
// add-on's stderr is discarded: init output belongs to the user's shell, and a
// human-facing add-on message there would be noise on every shell start.
func Handshake(exe string, env []string, timeout time.Duration) (protocol.Manifest, error) {
	var m protocol.Manifest
	out, err := runHardened(exe, []string{protocol.VerbManifest}, env, timeout, ManifestLimit)
	if err != nil {
		var oe *overflowError
		if errors.As(err, &oe) {
			return m, fmt.Errorf("manifest larger than %d KiB", ManifestLimit>>10)
		}
		return m, err
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return protocol.Manifest{}, fmt.Errorf("manifest is not valid JSON: %w", err)
	}
	if !slices.Contains(protocol.Supported, m.Protocol) {
		return protocol.Manifest{}, fmt.Errorf("unsupported protocol %d (supported: %v)", m.Protocol, protocol.Supported)
	}
	return m, nil
}

// Found is an add-on executable seen on disk, whether or not config enables it.
type Found struct{ Name, Path string }

// Discover is a RED-phase stub.
func Discover(dirs paths.Dirs, pathEnv string) []Found { return nil }

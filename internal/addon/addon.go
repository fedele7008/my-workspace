// Package addon locates add-on executables (Resolve, Discover), runs the
// protocol calls under a hardened runner (Handshake, LoadManifest) and caches
// manifests by the executable's stat. Resolve and Discover never execute
// anything.
package addon

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// ManifestLimit caps how many bytes of a manifest the core reads (T-01-04).
const ManifestLimit = 64 << 10

// Prefix is the file name prefix of every add-on executable.
const Prefix = "my-workspace-"

// searchDirs is where an add-on executable may live, in lookup order: the
// add-on dir first, then each element of pathEnv that is non-empty and
// absolute. Relative and empty elements are skipped by construction, which
// removes the exec.ErrDot hazard (a "." PATH entry resolving to the cwd).
func searchDirs(dirs paths.Dirs, pathEnv string) []string {
	var out []string
	if dirs.Addon != "" && filepath.IsAbs(dirs.Addon) {
		out = append(out, dirs.Addon)
	}
	for _, d := range filepath.SplitList(pathEnv) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// isExecutable reports whether p is a regular file (after following symlinks)
// with an execute bit.
func isExecutable(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// Resolve returns the absolute path of the executable my-workspace-<name>. It
// looks in the places searchDirs names, for exactly that file name (no case
// folding, no globbing). A candidate must be a regular file with an execute bit.
func Resolve(name string, dirs paths.Dirs, pathEnv string) (string, error) {
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return "", fmt.Errorf("invalid add-on name %q", name)
	}
	file := Prefix + name
	for _, d := range searchDirs(dirs, pathEnv) {
		if p := filepath.Join(d, file); isExecutable(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("add-on executable %s not found", file)
}

// Found is an add-on executable seen on disk, whether or not config enables it.
type Found struct{ Name, Path string }

// Discover lists the my-workspace-<name> executables Resolve could find, sorted
// by name, the first match per name winning. It only reads directory entries
// and file modes: nothing it finds is ever executed (ADDON-01). A file whose
// name is not a valid add-on name is not an add-on and is left out.
func Discover(dirs paths.Dirs, pathEnv string) []Found {
	seen := map[string]bool{}
	var found []Found
	for _, d := range searchDirs(dirs, pathEnv) {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name, ok := strings.CutPrefix(e.Name(), Prefix)
			if !ok || seen[name] || !config.ValidAddonName(name) {
				continue
			}
			if p := filepath.Join(d, e.Name()); isExecutable(p) {
				seen[name] = true
				found = append(found, Found{Name: name, Path: p})
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Name < found[j].Name })
	return found
}

// Handshake runs `<exe> __manifest` through the hardened runner (own process
// group, group kill at the deadline, stdin /dev/null, stdout capped at
// ManifestLimit, stderr discarded) and validates the manifest with
// ParseManifest. The add-on's name is taken from the executable's file name
// (my-workspace-<name>); an executable without that prefix is not name-checked.
// A manifest that is too large, invalid or incompatible is an error, as is a
// call that outlives timeout (T-01-04, D-12, ADDON-04). The add-on's stderr is
// discarded: init output belongs to the user's shell, and a human-facing
// add-on message there would be noise on every shell start.
func Handshake(exe string, env []string, timeout time.Duration) (protocol.Manifest, error) {
	name, _ := strings.CutPrefix(filepath.Base(exe), Prefix)
	if !strings.HasPrefix(filepath.Base(exe), Prefix) {
		name = ""
	}
	out, runErr := runHardened(exe, manifestArgs, env, timeout, ManifestLimit)
	m, _, err := judgeHandshake(out, runErr, name)
	return m, err
}

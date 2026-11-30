// Package addon locates add-on executables (Resolve, Discover), runs the
// protocol calls under a hardened runner (Handshake, LoadManifest) and caches
// manifests by the executable's stat. Resolve and Discover never execute
// anything.
package addon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// ContractEnv is the MW_* part of the add-on protocol environment (D-01, D-20):
// the variables every call carries, whether it is a manifest handshake, an
// __init, or a run. It is the single source of that set, so the calls cannot
// drift apart. `run` adds MW_COMMAND_ID and MW_DIRECTIVES on top. settings is
// the add-on's addons.<name>.settings (D-22); it travels as compact JSON in
// MW_ADDON_SETTINGS, "{}" when nil or empty, and is never interpreted here.
func ContractEnv(name, shell, corePath, coreVersion string, dirs paths.Dirs, settings map[string]any) map[string]string {
	return map[string]string{
		protocol.EnvAddonSettings: settingsJSON(settings),
		protocol.EnvProtocol:      fmt.Sprint(protocol.Version),
		protocol.EnvCore:          corePath,
		protocol.EnvCoreVersion:   coreVersion,
		protocol.EnvAddon:         name,
		protocol.EnvShell:         shell,
		protocol.EnvConfigDir:     dirs.Config,
		protocol.EnvStateDir:      dirs.State,
		protocol.EnvCacheDir:      dirs.Cache,
		protocol.EnvAddonDir:      dirs.Addon,
		protocol.EnvAddonConfig:   filepath.Join(dirs.Config, name+".yaml"),
	}
}

// settingsJSON renders settings as compact JSON. A nil or empty map, or one JSON
// cannot represent, is "{}": an add-on then falls back to its defaults.
func settingsJSON(settings map[string]any) string {
	if len(settings) == 0 {
		return "{}"
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ManifestLimit caps how many bytes of a manifest the core reads (T-01-04).
const ManifestLimit = 64 << 10

// Prefix is the file name prefix of every add-on executable.
const Prefix = "my-workspace-"

// coreExecutable is the running core's path (a test seam).
var coreExecutable = os.Executable

// corePathOverride, when set, replaces the running executable as the core
// whose add-on dir is searched (UseCorePath).
var corePathOverride string

// UseCorePath makes discovery look next to the core at p instead of next to the
// running executable; "" restores the default. `install` uses it so discovery
// during an install run behaves like the installed core will.
func UseCorePath(p string) { corePathOverride = p }

// corePath is the core whose add-on dir is searched: the UseCorePath override,
// else the running executable with symlinks resolved. "" when it cannot be
// determined, which means no core-relative dir.
func corePath() string {
	if corePathOverride != "" {
		return corePathOverride
	}
	exe, err := coreExecutable()
	if err != nil {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return ""
	}
	return resolved
}

// searchDirs is where an add-on executable may live, in lookup order: the
// add-on dir (MW_ADDON_DIR or ~/.local/lib/my-workspace/addons) first, then
// the add-on dir next to the core (<P>/lib/my-workspace/addons for a core at
// <P>/bin/my-workspace, see paths.CoreAddonDir) when it is absolute, not the
// add-on dir itself and trusted (owned by the user or root, not writable by
// group or others, see trustedLibDir), then each element of pathEnv that is
// non-empty and absolute. Relative and empty elements are skipped by construction, which
// removes the exec.ErrDot hazard (a "." PATH entry resolving to the cwd). A
// missing directory is harmless: Resolve and Discover skip it silently.
func searchDirs(dirs paths.Dirs, pathEnv string) []string {
	var out []string
	if dirs.Addon != "" && filepath.IsAbs(dirs.Addon) {
		out = append(out, dirs.Addon)
	}
	if lib := paths.CoreAddonDir(corePath()); lib != "" && filepath.IsAbs(lib) &&
		filepath.Clean(lib) != filepath.Clean(dirs.Addon) &&
		trustedLibDir(lib, os.Geteuid()) {
		out = append(out, lib)
	}
	for _, d := range filepath.SplitList(pathEnv) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// trustedLibDir reports whether dir, a directory derived from the core's
// location, may be searched ahead of PATH: it exists, is a directory, is owned by
// euid or root and is not writable by group or others. Anyone who could write
// there could plant an add-on this user would run (A-WR-04). It follows a
// symlink to the directory, as the later lookup does.
func trustedLibDir(dir string, euid int) bool {
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return int64(st.Uid) == int64(euid) || st.Uid == 0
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

// InitLimit caps how many bytes of an __init answer the core reads (D-21,
// T-01-42). It is the same bound as a manifest.
const InitLimit = 64 << 10

// InitDirectives runs `<exe> __init --shell <sh>` through the hardened runner
// (own process group, group kill at timeout, stdin /dev/null, stdout capped at
// InitLimit, stderr discarded) and decodes the add-on's
// {"directives":[...]} answer. env is the handshake environment, so the add-on
// sees the same MW_* contract (ContractEnv) in both calls; `run` carries the
// same contract plus MW_COMMAND_ID and MW_DIRECTIVES.
//
// Unknown fields are rejected inside each directive object, so a typo such as
// "paht" cannot silently become an empty path; the response object itself stays
// lenient for forward compatibility. A non-zero exit, a timeout, an oversize or
// garbage answer is an error. The result is NOT validated against an init
// context here: that is the caller's all-or-nothing check (directive.Validate),
// kept in one place for manifest and __init directives alike.
func InitDirectives(exe string, env []string, sh dialect.Shell, timeout time.Duration) ([]protocol.Directive, error) {
	args := []string{protocol.VerbInit, "--shell", string(sh)}
	out, err := runHardened(exe, args, env, timeout, InitLimit)
	if err != nil {
		var oe *overflowError
		if errors.As(err, &oe) {
			return nil, fmt.Errorf("answer larger than %d KiB", InitLimit>>10)
		}
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var resp struct {
		Directives []json.RawMessage `json:"directives"`
	}
	if err := dec.Decode(&resp); err != nil {
		return nil, fmt.Errorf("answer is not a JSON object: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data after the JSON answer")
	}
	ds := make([]protocol.Directive, 0, len(resp.Directives))
	for i, raw := range resp.Directives {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		var one protocol.Directive
		if err := d.Decode(&one); err != nil {
			return nil, fmt.Errorf("directive %d: %w", i+1, err)
		}
		ds = append(ds, one)
	}
	return ds, nil
}

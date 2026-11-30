// Package paths resolves the directories the core reads and writes. All inputs
// come from an injected getenv. HOME is read from the environment only: never
// the stdlib user database (wrong for LDAP users in a static build) and never
// the per-OS config-dir helper (it diverges on macOS).
package paths

import (
	"errors"
	"fmt"
	"path/filepath"
)

const appDir = "my-workspace"

// Dirs are the resolved directories.
type Dirs struct{ Config, State, Cache, Addon string }

// Resolve computes the directories from the environment.
//
// Config is MW_CONFIG_DIR, else $XDG_CONFIG_HOME/my-workspace, else
// $HOME/.config/my-workspace; State and Cache follow the same shape with
// MW_STATE_DIR/XDG_STATE_HOME/.local/state and MW_CACHE_DIR/XDG_CACHE_HOME/
// .cache. Addon is MW_ADDON_DIR, else $HOME/.local/lib/my-workspace/addons.
// An empty value counts as unset. A relative XDG_* value is ignored; a
// non-empty relative MW_* value is ignored and reported as a warning of the
// form "<VAR>: <message>". An empty or relative HOME is an error.
func Resolve(getenv func(string) string) (Dirs, []string, error) {
	home := getenv("HOME")
	if home == "" {
		return Dirs{}, nil, errors.New("HOME is not set")
	}
	if !filepath.IsAbs(home) {
		return Dirs{}, nil, fmt.Errorf("HOME %q is not an absolute path", home)
	}
	var warns []string
	// mw reads an MW_* override: absolute values win, relative ones warn.
	mw := func(name string) string {
		v := getenv(name)
		if v == "" {
			return ""
		}
		if !filepath.IsAbs(v) {
			warns = append(warns, fmt.Sprintf("%s: relative value %q ignored; an absolute path is required", name, v))
			return ""
		}
		return filepath.Clean(v)
	}
	dir := func(override, xdg, homeRel string) string {
		if v := mw(override); v != "" {
			return v
		}
		if v := getenv(xdg); v != "" && filepath.IsAbs(v) {
			return filepath.Join(v, appDir)
		}
		return filepath.Join(home, homeRel, appDir)
	}
	d := Dirs{
		Config: dir("MW_CONFIG_DIR", "XDG_CONFIG_HOME", ".config"),
		State:  dir("MW_STATE_DIR", "XDG_STATE_HOME", ".local/state"),
		Cache:  dir("MW_CACHE_DIR", "XDG_CACHE_HOME", ".cache"),
	}
	if v := mw("MW_ADDON_DIR"); v != "" {
		d.Addon = v
	} else {
		d.Addon = filepath.Join(home, ".local", "lib", appDir, "addons")
	}
	return d, warns, nil
}

// CoreAddonDir is the directory a core installed under a prefix keeps its
// add-ons in: for <P>/bin/my-workspace it is <P>/lib/my-workspace/addons. Only
// that documented shape has one: a core that does not sit in a directory named
// bin (run from /tmp/dl, say) would otherwise derive a directory in a shared or
// unrelated place (/tmp/lib/..., /home/lib/...). A relative or empty corePath
// has none either; both yield "".
func CoreAddonDir(corePath string) string {
	if corePath == "" || !filepath.IsAbs(corePath) {
		return ""
	}
	bin := filepath.Dir(corePath)
	if filepath.Base(bin) != "bin" {
		return ""
	}
	return filepath.Join(filepath.Dir(bin), "lib", appDir, "addons")
}

package install

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"my-workspace/internal/dialect"
	"my-workspace/internal/paths"
)

// coreName is the core executable's file name in a layout's BinDir.
const coreName = "my-workspace"

// Layout is where an install puts things: the core at CorePath (inside BinDir
// under Prefix) and add-ons in AddonDir.
type Layout struct {
	Prefix, BinDir, CorePath, AddonDir string
}

// DefaultLayout is the user-local layout (D-06): ResolveLayout with no
// --prefix, so the core goes to $HOME/.local/bin/my-workspace and add-ons to
// MW_ADDON_DIR when set, else $HOME/.local/lib/my-workspace/addons.
func DefaultLayout(getenv func(string) string) (Layout, error) {
	return ResolveLayout("", getenv)
}

// ResolveLayout is the layout for a --prefix value (D-06). An empty prefix is
// $HOME/.local (HOME must be set and absolute). A given prefix must be an
// absolute path other than / and is cleaned; one with a NUL byte or a colon is
// refused (a colon cannot be in a PATH entry). The core goes to
// <prefix>/bin/my-workspace; add-ons go to <prefix>/lib/my-workspace/addons,
// the directory the installed core searches next to itself, unless an absolute
// MW_ADDON_DIR is set, which wins for the add-on directory only.
func ResolveLayout(prefix string, getenv func(string) string) (Layout, error) {
	if prefix == "" {
		if _, _, err := paths.Resolve(getenv); err != nil {
			return Layout{}, err
		}
		prefix = filepath.Join(getenv("HOME"), ".local")
	} else {
		if strings.IndexByte(prefix, 0) >= 0 {
			return Layout{}, errors.New("--prefix contains a NUL byte")
		}
		if strings.IndexByte(prefix, ':') >= 0 {
			return Layout{}, fmt.Errorf("--prefix %q contains a colon; a PATH entry cannot", prefix)
		}
		if !filepath.IsAbs(prefix) {
			return Layout{}, fmt.Errorf("--prefix %q is not an absolute path", prefix)
		}
		prefix = filepath.Clean(prefix)
		if prefix == string(filepath.Separator) {
			return Layout{}, errors.New("--prefix / is refused; pick a directory such as /usr/local")
		}
	}
	bin := filepath.Join(prefix, "bin")
	core := filepath.Join(bin, coreName)
	addonDir := paths.CoreAddonDir(core)
	if v := getenv("MW_ADDON_DIR"); v != "" && filepath.IsAbs(v) {
		addonDir = filepath.Clean(v)
	}
	return Layout{
		Prefix:   prefix,
		BinDir:   bin,
		CorePath: core,
		AddonDir: addonDir,
	}, nil
}

// AddonPath is where add-on name is installed under l.
func (l Layout) AddonPath(name string) string {
	return filepath.Join(l.AddonDir, addonPrefix+name)
}

// OnPath reports whether dir is an entry of pathEnv (a colon-separated PATH).
// Entries and dir are compared after filepath.Clean; empty and relative entries
// never count, and a relative dir is never on PATH.
func OnPath(dir, pathEnv string) bool {
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	want := filepath.Clean(dir)
	for _, e := range filepath.SplitList(pathEnv) {
		if e == "" || !filepath.IsAbs(e) {
			continue
		}
		if filepath.Clean(e) == want {
			return true
		}
	}
	return false
}

// homeRelSafe is the charset a HOME-relative part may use to be written after
// $HOME without quoting in every supported shell.
func homeRelSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			c == '/' || c == '.' || c == '_' || c == '-' || c == '+') {
			return false
		}
	}
	return true
}

// PathLine is the line a user adds to the rc file of sh to put binDir on PATH.
// A binDir under home is written through $HOME (bash and zsh
// `export PATH="$HOME/.local/bin:$PATH"`, fish `set -gx PATH $HOME/.local/bin
// $PATH`, the plain form the fish 3.1 floor allows); any other binDir, or one
// whose HOME-relative part holds a shell-special character, is quoted with the
// dialect's own quoting for sh. An unsupported shell or an unquotable binDir (a
// NUL byte) yields "".
func PathLine(sh dialect.Shell, binDir, home string) string {
	binDir = filepath.Clean(binDir)
	if home != "" && filepath.IsAbs(home) && filepath.Clean(home) != "/" {
		home = filepath.Clean(home)
		var rel string
		ok := false
		switch {
		case binDir == home:
			ok = true
		case strings.HasPrefix(binDir, home+"/"):
			rel, ok = binDir[len(home):], true
		}
		if ok && homeRelSafe(rel) {
			switch sh {
			case dialect.Bash, dialect.Zsh:
				return `export PATH="$HOME` + rel + `:$PATH"`
			case dialect.Fish:
				return "set -gx PATH $HOME" + rel + " $PATH"
			}
			return ""
		}
	}
	q, err := sh.Quote(binDir)
	if err != nil {
		return ""
	}
	switch sh {
	case dialect.Bash, dialect.Zsh:
		return "export PATH=" + q + `:"$PATH"`
	case dialect.Fish:
		return "set -gx PATH " + q + " $PATH"
	}
	return ""
}

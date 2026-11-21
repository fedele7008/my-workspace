// Package addon locates add-on executables. It never executes anything.
package addon

import (
	"fmt"
	"os"
	"path/filepath"

	"my-workspace/internal/paths"
)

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

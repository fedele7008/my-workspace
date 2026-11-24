// Package repoaddon is the repo add-on: repository profiles in repo.yaml and
// navigation to them. cmd/my-workspace-repo is a thin entrypoint over it.
package repoaddon

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Profile is one registered repository checkout (REPO-01). Line is the 1-based
// line of the entry in repo.yaml when it was read, 0 for a profile not read from
// the file.
type Profile struct {
	Alias, Parent, Dir, Project, Version, Remote, Ref, RefType string
	Line                                                       int
}

// Path returns the checkout's absolute path: Parent with a leading "~/"
// expanded against home, joined with Dir.
func (p Profile) Path(home string) string {
	return filepath.Join(ExpandHome(p.Parent, home), p.Dir)
}

// Name is how the profile is addressed: its alias, else its directory name.
func (p Profile) Name() string {
	if p.Alias != "" {
		return p.Alias
	}
	return p.Dir
}

// ReservedAliases are the words `repo` treats as subcommands, so an alias of the
// same name would never be reachable as a jump target.
var ReservedAliases = []string{"clone", "add", "register", "scan", "ls", "list", "edit", "rm", "remove", "mv", "move", "relocate", "path", "help"}

// RefTypes are the accepted ref_type values. commit is for a detached HEAD that
// is not at a tag (only scan writes it).
var RefTypes = []string{"branch", "tag", "commit"}

var aliasRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+-]{0,63}$`)

// ValidateAlias checks an alias: 1 to 64 characters from [A-Za-z0-9._+-], not
// starting with ".", "-" or "+", and not a reserved subcommand name. The
// charset keeps an alias a single shell word that can never look like a flag, a
// path or a hidden directory.
func ValidateAlias(a string) error {
	if err := validateAliasShape(a); err != nil {
		return err
	}
	if slices.Contains(ReservedAliases, a) {
		return fmt.Errorf("alias %q is reserved: it is a repo subcommand (%s)", a, strings.Join(ReservedAliases, ", "))
	}
	return nil
}

// validateAliasShape is ValidateAlias without the reserved-word rule: the
// charset and length only.
func validateAliasShape(a string) error {
	if !aliasRE.MatchString(a) {
		return fmt.Errorf("invalid alias %q: use 1-64 characters from letters, digits, '.', '_', '+' and '-', starting with a letter, digit or '_'", a)
	}
	return nil
}

// isReservedAlias reports whether a is well-formed and fails ValidateAlias only
// because it is a subcommand name. A repo.yaml written before a word was added to
// ReservedAliases can hold such an alias (WR-01).
func isReservedAlias(a string) bool {
	return a != "" && validateAliasShape(a) == nil && slices.Contains(ReservedAliases, a)
}

// ValidateDir checks a directory name: one path component.
func ValidateDir(d string) error {
	switch {
	case d == "":
		return fmt.Errorf("directory name is empty")
	case d == "." || d == "..":
		return fmt.Errorf("invalid directory name %q", d)
	case strings.ContainsRune(d, '/'):
		return fmt.Errorf("invalid directory name %q: it must be a single path component", d)
	case strings.ContainsRune(d, 0):
		return fmt.Errorf("invalid directory name: contains a NUL byte")
	}
	return nil
}

// ValidateRefType checks ref_type against RefTypes.
func ValidateRefType(t string) error {
	if !slices.Contains(RefTypes, t) {
		return fmt.Errorf("invalid ref_type %q: use one of %s", t, strings.Join(RefTypes, ", "))
	}
	return nil
}

// CollapseHome writes path with a leading home directory as "~". A path outside
// home, or home itself being empty or relative, is returned unchanged.
func CollapseHome(path, home string) string {
	if home == "" || !filepath.IsAbs(home) {
		return path
	}
	home = filepath.Clean(home)
	path = filepath.Clean(path)
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+"/"); ok {
		return "~/" + rest
	}
	return path
}

// ExpandHome expands a leading "~" or "~/" against home. HOME comes from the
// environment, never a passwd lookup. Other paths are returned unchanged.
func ExpandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}

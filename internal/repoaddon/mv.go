package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func init() {
	register(subcommand{
		names: []string{"mv", "move"},
		run:   runMv,
		spec:  mvSpec,
	})
}

// renameDir and storeUpdate are the two steps of `repo mv` that can fail after
// the other succeeded; variables so tests can make either one fail.
var (
	renameDir   = os.Rename
	storeUpdate = func(s *Store, match func(Profile) bool, mutate func(*Profile) error) (Profile, error) {
		return s.Update(match, mutate)
	}
)

// mvSpec is the one definition of `repo mv`: the text of its help and usage
// errors (D-01, D-02). It takes the profile and the new name or path, no flag.
func mvSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:      "mv",
		Summary:  "rename or move a profile's checkout folder and update the profile",
		Usage:    "mv <target> <name-or-path>",
		Examples: []string{"mv p72 prod-7.2-old", "mv p72 ~/archive/prod-7.2"},
		Flags:    pflag.NewFlagSet("mv", pflag.ContinueOnError),
		MinArgs:  2,
		MaxArgs:  2,
	}
}

// mvDestination resolves the second argument of `repo mv`. A bare name renames
// the folder in place (it stays in src's parent); anything with a "/" in it, or
// "~" itself, is a path, expanded and made absolute against the current
// directory like mv does. A name that is not a single valid path component is an
// error.
func mvDestination(arg, src, home string) (dst string, err error) {
	if strings.ContainsRune(arg, 0) {
		return "", errors.New("invalid name: contains a NUL byte")
	}
	if strings.ContainsRune(arg, '/') || arg == "~" {
		abs, err := filepath.Abs(ExpandHome(arg, home))
		if err != nil {
			return "", err
		}
		return filepath.Clean(abs), nil
	}
	if err := ValidateDir(arg); err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(src), arg), nil
}

// runMv is `repo mv <target> <name-or-path>`: it renames or moves the profile's
// checkout folder on disk and points the profile (parent and dir, never the
// alias) and its recent-use entry at the new place. Every unsafe case is refused
// before anything moves. If saving the profile fails after the rename, the folder
// is renamed back. A shell that was inside the folder is taken to the same place
// under the new path, since the old path no longer exists.
func runMv(a *App, args []string) int {
	rest, code, done := mvSpec().Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	target, code := resolveOne(a, "mv", rest[:1])
	if code != 0 {
		return code
	}
	src := filepath.Clean(target.Path(a.Home))
	dst, err := mvDestination(rest[1], src, a.Home)
	if err != nil {
		a.errSub("mv", "%v\n", err)
		return 2
	}
	srcShown, dstShown := CollapseHome(src, a.Home), CollapseHome(dst, a.Home)
	name := target.Name()
	if dst == src {
		a.errf("%s is already at %s; nothing to do\n", name, srcShown)
		return 0
	}
	if msg := a.mvRefusal(target, src, dst); msg != "" {
		a.errSub("mv", "%s\n", msg)
		return 1
	}

	// Where the shell is, before anything moves.
	rel, inside := "", false
	if wd, err := os.Getwd(); err == nil {
		rel, inside = within(canonical(src), canonical(wd))
	}

	// The profile change, as one function for the pre-flight and the real write.
	repoint := func(p *Profile) {
		p.Parent, p.Dir = CollapseHome(filepath.Dir(dst), a.Home), filepath.Base(dst)
	}
	isSrc := func(p Profile) bool { return p.Path(a.Home) == src }

	// Pre-flight (WR-02): every check Store.Update will run, against a dry run of
	// the same change, so a refusal is known before the folder moves. The rollback
	// below is then only for what a dry run cannot see.
	pre, err := a.Store.UpdateEach(func(p Profile) (Profile, error) {
		if isSrc(p) {
			repoint(&p)
		}
		return p, nil
	}, true)
	if err == nil && len(pre) != 1 {
		err = fmt.Errorf("%d profiles are registered at %s", len(pre), srcShown)
	} else if err == nil {
		err = pre[0].Err
	}
	if err != nil {
		a.errSub("mv", "cannot update the profile (%v); nothing was moved\n", matcher.Sanitize(err.Error()))
		return 1
	}

	if err := renameDir(src, dst); err != nil {
		if errors.Is(err, syscall.EXDEV) {
			a.errSub("mv", "%s and %s are on different file systems, so the folder cannot be renamed; copy it yourself, then run %s edit %s --path <new-folder>\n",
				srcShown, dstShown, a.name("repo"), ShellArg(name))
		} else {
			a.errSub("mv", "%v; nothing was moved\n", err)
		}
		return 1
	}
	updated, err := storeUpdate(a.Store, isSrc, func(p *Profile) error {
		repoint(p)
		return nil
	})
	if err != nil {
		if rerr := renameDir(dst, src); rerr != nil {
			// The folder stays at dst, and so must the shell: the old path is gone.
			if inside {
				_ = a.Ctx.Cd(filepath.Join(dst, filepath.FromSlash(rel)))
			}
			a.errSub("mv", "cannot update the profile (%v) and cannot move the folder back (%v); it is now at %s: run %s edit %s --path %s\n",
				err, rerr, dstShown, a.name("repo"), ShellArg(name), ShellArg(dstShown))
			return 1
		}
		a.errSub("mv", "cannot update the profile (%v); the folder was moved back to %s\n", err, srcShown)
		return 1
	}
	if err := Rename(a.Ctx.StateDir, src, dst); err != nil {
		a.errRepo("warning: cannot move the recent-use entry: %v\n", err)
	}
	if inside {
		if err := a.Ctx.Cd(filepath.Join(dst, filepath.FromSlash(rel))); err != nil {
			a.errRepo("warning: cannot change your shell's directory (%v); the folder is now at %s\n", err, dstShown)
		}
	}
	line := fmt.Sprintf("moved %s: %s %s %s", matcher.Sanitize(name), matcher.Sanitize(srcShown), a.Ctx.Symbols().Arrow, matcher.Sanitize(dstShown))
	if target.Alias == "" {
		line += "; it is now called " + matcher.Sanitize(filepath.Base(dst))
	}
	fmt.Fprintln(a.Stderr, line)
	// A profile without an alias is called by its folder, so moving it changes the
	// name other add-ons link by (D-17). Told only now, after the folder and the
	// profile are both settled; a failure is one warning and the move stands.
	a.notifyRenamed(name, updated.Name())
	return 0
}

// notifyRenamed tells the other add-ons that keep links by this repo's name
// (D-17) that its effective name changed from oldName to newName, through the
// core. Nothing is sent when the name is the same. It is a hint, delivered at
// most once: the caller has already stored its change, so a failure is only one
// warning line and never changes an exit status.
func (a *App) notifyRenamed(oldName, newName string) {
	if oldName == newName {
		return
	}
	if err := a.Ctx.Notify(protocol.EventRepoRenamed, protocol.RepoRenamed{Old: oldName, New: newName}); err != nil {
		a.errRepo("%s: warning: other add-ons were not told about the rename: %v\n", matcher.Sanitize(newName), err)
	}
}

// mvRefusal returns why src cannot be moved to dst, or "" when it can. The checks
// run in an order that names the most basic problem first, and none of them
// changes anything. Paths in the text are in ~ form.
func (a *App) mvRefusal(target Profile, src, dst string) string {
	srcShown, dstShown := CollapseHome(src, a.Home), CollapseHome(dst, a.Home)
	fi, err := os.Lstat(src)
	switch {
	case err != nil:
		return fmt.Sprintf("%s does not exist; if you renamed or moved it by hand: %s edit %s --path <new-folder>",
			srcShown, a.name("repo"), ShellArg(target.Name()))
	case fi.Mode()&os.ModeSymlink != 0:
		return srcShown + " is a symbolic link; move the folder it points to yourself, then run " +
			a.name("repo") + " edit " + ShellArg(target.Name()) + " --path <new-folder>"
	case !fi.IsDir():
		return srcShown + " is not a directory"
	}
	gfi, err := os.Lstat(filepath.Join(src, ".git"))
	switch {
	case err != nil:
		return srcShown + " is not a git clone (no .git)"
	case !gfi.IsDir():
		return srcShown + " is a linked worktree or a submodule (its .git is a file); a plain rename would break its link to the main repository: use git worktree move"
	}
	if es, err := os.ReadDir(filepath.Join(src, ".git", "worktrees")); err == nil && len(es) > 0 {
		return srcShown + " has linked worktrees; a plain rename would break their links: move it with git, then run git worktree repair from it"
	}
	if _, ok := within(src, dst); ok || sameOrInside(canonical(src), canonical(dst)) {
		return dstShown + " is inside " + srcShown + "; a folder cannot be moved into itself"
	}
	if _, err := os.Lstat(dst); err == nil {
		msg := dstShown + " already exists; nothing was moved"
		if di, err := os.Stat(dst); err == nil && di.IsDir() {
			msg += "; to move the folder into it, give the full new path, for example " + ShellArg(dstShown+"/"+filepath.Base(src))
		}
		return msg
	}
	if pi, err := os.Stat(filepath.Dir(dst)); err != nil || !pi.IsDir() {
		return CollapseHome(filepath.Dir(dst), a.Home) + " does not exist; create it first (nothing was moved)"
	}
	ps, _, err := a.Store.Load()
	if err != nil {
		return err.Error()
	}
	for _, p := range ps {
		if q := filepath.Clean(p.Path(a.Home)); q == dst && q != src {
			return dstShown + " is the folder of profile " + p.Name() + "; nothing was moved"
		}
	}
	return ""
}

// sameOrInside reports whether b is a or below a (both already canonical).
func sameOrInside(a, b string) bool {
	_, ok := within(a, b)
	return ok
}

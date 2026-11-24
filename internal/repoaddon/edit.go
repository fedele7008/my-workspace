package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names: []string{"edit"},
		usage: topUsage(editSpec(&editOptions{})),
		run:   runEdit,
		spec:  func() addonsdk.CommandSpec { return editSpec(&editOptions{}) },
	})
}

// editNoFlags is the refusal when `edit` got no flags and there is no terminal
// for the form, in the user's names.
func (a *App) editNoFlags() string {
	return a.prefix("edit") + ": no flags given and no terminal for the form; use --alias, --project, --version, --remote, --ref, --ref-type or --path"
}

// editOptions holds the values of `repo edit`'s flags: one per profile field.
// Only the flags FlagSet.Changed reports are applied, so an untouched field is
// never rewritten.
type editOptions struct {
	alias, project, version, remote, ref, refType, path string
	editor                                              bool
}

// editSpec is the one definition of `repo edit`: its flag set bound to o and the
// text of its help and usage errors (D-01, D-02).
func editSpec(o *editOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("edit", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.StringVar(&o.alias, "alias", "", "short name (empty removes it)")
	fs.StringVar(&o.project, "project", "", "project name")
	fs.StringVar(&o.version, "version", "", "project version (empty removes it)")
	fs.StringVar(&o.remote, "remote", "", "remote URL")
	fs.StringVar(&o.ref, "ref", "", "branch, tag or commit the clone tracks")
	fs.StringVar(&o.refType, "ref-type", "", "branch, tag or commit")
	fs.StringVar(&o.path, "path", "", "re-point the profile to another existing clone")
	fs.BoolVar(&o.editor, "editor", false, "edit the entry in $VISUAL or $EDITOR (split on whitespace, no quoting; a path with a space works only without arguments)")
	return addonsdk.CommandSpec{
		Sub:     "edit",
		Summary: "change fields of a profile (an empty --alias or --version removes it)",
		Usage:   "edit <target> [--alias A] [--project P] [--version V] [--remote URL] [--ref REF] [--ref-type T] [--path DIR] [--editor]",
		Examples: []string{
			"edit p72 --ref release/7.2.1",
			`edit p72 --alias ""`,
			"edit p72 --editor",
		},
		Flags:   fs,
		MinArgs: 1,
		MaxArgs: 1,
	}
}

// runEdit is `repo edit <target> [flags]` (REPO-07).
func runEdit(a *App, args []string) int {
	var o editOptions
	spec := editSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	fs := spec.Flags
	target, code := resolveOne(a, "edit", rest)
	if code != 0 {
		return code
	}
	if o.editor || fs.NFlag() == 0 {
		// D-03: no flags opens the form on a terminal, --editor the editor.
		if o.editor && fs.NFlag() > 1 {
			a.errSub("edit", "--editor cannot be combined with field flags\n")
			return 2
		}
		return a.editInteractive(target, o.editor)
	}

	// Values that can never be empty are checked before the lock is taken.
	for _, m := range []struct{ flag, value string }{
		{"project", o.project}, {"remote", o.remote}, {"ref", o.ref}, {"ref-type", o.refType}, {"path", o.path},
	} {
		if fs.Changed(m.flag) && m.value == "" {
			a.errSub("edit", "--%s must not be empty\n", m.flag)
			return 2
		}
	}
	var newParent, newDir string
	if fs.Changed("path") {
		dir := ExpandHome(o.path, a.Home)
		dir, err := filepath.Abs(dir)
		if err != nil {
			a.errRepo("%v\n", err)
			return 1
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			a.errRepo("%s is not a directory\n", dir)
			return 1
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
			a.errRepo("%s is not a git clone (no .git)\n", dir)
			return 1
		}
		newParent, newDir = CollapseHome(filepath.Dir(dir), a.Home), filepath.Base(dir)
	}

	return a.applyEdit(target, func(p *Profile) error {
		if fs.Changed("alias") {
			p.Alias = o.alias
		}
		if fs.Changed("project") {
			p.Project = o.project
		}
		if fs.Changed("version") {
			p.Version = o.version
		}
		if fs.Changed("remote") {
			p.Remote = o.remote
		}
		if fs.Changed("ref") {
			p.Ref = o.ref
		}
		if fs.Changed("ref-type") {
			p.RefType = o.refType
		}
		if fs.Changed("path") {
			p.Parent, p.Dir = newParent, newDir
		}
		return nil
	}, fs.Changed("remote"))
}

// applyEdit changes the stored profile that was target through the node-editing
// Update, moves its recent-use entry when its path changed, and reports it.
func (a *App) applyEdit(target Profile, mutate func(*Profile) error, remoteChanged bool) int {
	oldPath := target.Path(a.Home)
	updated, err := a.Store.Update(func(p Profile) bool { return p.Path(a.Home) == oldPath }, mutate)
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	if newPath := updated.Path(a.Home); newPath != oldPath {
		if err := Rename(a.Ctx.StateDir, oldPath, newPath); err != nil {
			a.errRepo("warning: cannot move the recent-use entry: %v\n", err)
		}
	}
	if remoteChanged && HasPassword(updated.Remote) {
		a.errRepo("warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", matcher.Sanitize(updated.Name()))
	}
	fmt.Fprintf(a.Stderr, "updated %s\n", matcher.Sanitize(updated.Name()))
	return 0
}

// editInteractive is `repo edit <target>` with no field flags: the form prefilled
// with the stored values on a terminal, or with useEditor the entry in the user's
// editor. Only the fields the user changed reach Store.Update; a cancelled form,
// a rejected entry or a failing editor writes nothing.
func (a *App) editInteractive(target Profile, useEditor bool) int {
	tty, terr := openTTY()
	if terr == nil {
		defer tty.Close()
	}
	var edited Profile
	if useEditor {
		var changed bool
		var err error
		edited, changed, err = editProfile(target, os.Getenv, tty)
		if err != nil {
			return a.editFailure("edit", err)
		}
		if !changed {
			a.errRepo("no changes\n")
			return 0
		}
	} else {
		if terr != nil {
			fmt.Fprintln(a.Stderr, a.editNoFlags())
			return 2
		}
		edited = target
		err := profileForm(tty, "Edit "+matcher.Sanitize(target.Name()), &edited, allFields)
		if errors.Is(err, ErrFormCancelled) {
			a.errSub("edit", "cancelled; nothing written\n")
			return exitCancelled
		}
		if err != nil {
			a.errSub("edit", "%v\n", err)
			return 1
		}
		if edited == target {
			a.errRepo("no changes\n")
			return 0
		}
	}
	return a.applyEdit(target, func(p *Profile) error {
		p.Alias, p.Project, p.Version = edited.Alias, edited.Project, edited.Version
		p.Remote, p.Ref, p.RefType = edited.Remote, edited.Ref, edited.RefType
		return nil
	}, edited.Remote != target.Remote)
}

// resolveOne resolves the target of a verb that changes one profile (edit, rm).
// It returns the profile, or a non-zero exit code after printing why not: no
// target is a usage error (2), several matches list the candidates (2), none is 1.
// A subpath and a fuzzy-only hit are refused, since these verbs change the
// registration and must not act on a guess.
func resolveOne(a *App, verb string, args []string) (Profile, int) {
	ps, err := a.load()
	if err != nil {
		a.errRepo("%v\n", err)
		return Profile{}, 1
	}
	res, err := Resolve(ps, args)
	if err != nil {
		a.errf("%s: %v\n", a.prefix(verb), err)
		return Profile{}, 2
	}
	query := matcher.Sanitize(res.Query)
	switch res.Kind {
	case KindAll:
		a.errf("%s: give the profile to change: an alias, a directory name, or project and version\n", a.prefix(verb))
		return Profile{}, 2
	case KindNone:
		if len(args) > 0 && query == "" {
			query = matcher.Sanitize(args[0])
		}
		a.errRepo("no profile matches %q\n", query)
		return Profile{}, 1
	case KindMany:
		rec, rerr := LoadRecent(a.Ctx.StateDir)
		if rerr != nil {
			a.errRepo("warning: recent.json unreadable, ignoring it\n")
		}
		ordered := Order(res.Candidates, rec, a.Home)
		rows := make([][]string, len(ordered))
		marks := make([]string, len(ordered))
		for i, p := range ordered {
			rows[i] = Cells(p, a.Home)
			if Missing(p, a.Home) {
				marks[i] = a.Ctx.Symbols().Error
			}
		}
		WriteTable(a.Stderr, Header, rows, marks)
		a.errRepo("%s: %q matches several profiles; use an alias or a more exact name\n", verb, query)
		return Profile{}, 2
	}
	if res.Subpath != "" {
		a.errf("%s: the target is a profile, not a directory inside it (%q)\n", a.prefix(verb), matcher.Sanitize(res.Subpath))
		return Profile{}, 2
	}
	if res.Fuzzy {
		a.errRepo("%s: %q only matches %s approximately; use its alias or exact name\n",
			verb, query, res.Profile.Name())
		return Profile{}, 2
	}
	return res.Profile, 0
}

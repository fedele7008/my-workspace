package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	fs.StringVar(&o.alias, "alias", "", "short name (empty clears it)")
	fs.StringVar(&o.project, "project", "", "project name")
	fs.StringVar(&o.version, "version", "", "project version (empty clears it)")
	fs.StringVar(&o.remote, "remote", "", "remote URL")
	fs.StringVar(&o.ref, "ref", "", "branch, tag or commit the clone tracks")
	fs.StringVar(&o.refType, "ref-type", "", "branch, tag or commit")
	fs.StringVar(&o.path, "path", "", "re-point the profile to another existing clone")
	fs.BoolVar(&o.editor, "editor", false, "edit the entry in $VISUAL or $EDITOR (split on whitespace, no quoting; a path with a space works only without arguments)")
	return addonsdk.CommandSpec{
		Sub:     "edit",
		Summary: "change fields of a profile (an empty --alias or --version clears it)",
		Usage:   "edit [<target>] [--alias A] [--project P] [--version V] [--remote URL] [--ref REF] [--ref-type T] [--path DIR] [--editor]",
		Examples: []string{
			"edit p72 --ref release/7.2.1",
			`edit p72 --alias ""`,
			"edit p72 --editor",
		},
		Flags:   fs,
		MinArgs: 0, // no target opens the picker (D-05)
		MaxArgs: 1,
	}
}

// runEdit is `repo edit [<target>] [flags]` (REPO-07); without a target, or with
// one that is not exact, the profile is picked (D-05).
func runEdit(a *App, args []string) int {
	var o editOptions
	spec := editSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	fs := spec.Flags
	// Every check that does not depend on the target runs before resolveOne,
	// which may open the picker (C-WR-04): a bad flag must not cost the user a
	// pick, and without a terminal the usage error must win over exit 75.
	if o.editor && fs.NFlag() > 1 {
		a.errSub("edit", "--editor cannot be combined with field flags\n")
		return 2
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
		var err error
		newParent, newDir, err = cloneLocation(o.path, a.Home)
		if err != nil {
			a.errRepo("%v\n", err)
			return 1
		}
	}

	target, code := resolveOne(a, "edit", rest)
	if code != 0 {
		return code
	}
	if o.editor || fs.NFlag() == 0 {
		// D-03: no flags opens the form on a terminal, --editor the editor.
		return a.editInteractive(target, o.editor)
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

// cloneLocation is where an existing clone lives as a profile stores it: the
// parent folder (in ~ form when it is under home) and the folder's own name. raw
// is expanded (~), made absolute against the current directory and must be an
// existing directory with a .git entry (a file there, as in a linked worktree,
// counts: only the entry's presence is checked). The errors are the texts `edit
// --path` and the form's Folder field print.
func cloneLocation(raw, home string) (parent, dir string, err error) {
	abs, err := filepath.Abs(ExpandHome(raw, home))
	if err != nil {
		return "", "", err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return "", "", fmt.Errorf("%s is not a directory", abs)
	}
	if _, err := os.Lstat(filepath.Join(abs, ".git")); err != nil {
		return "", "", fmt.Errorf("%s is not a git clone (no .git)", abs)
	}
	return CollapseHome(filepath.Dir(abs), home), filepath.Base(abs), nil
}

// folderRule is the rule of the edit form's Folder field. original is the value the
// field was prefilled with: leaving it as it is is always accepted, even when that
// folder is gone (the very case the field exists for), and never changes the
// profile's parent or dir. Any other value must be an existing git clone
// (cloneLocation).
func folderRule(original, home string) func(string) error {
	return func(in string) error {
		if err := required("folder")(in); err != nil {
			return err
		}
		in = strings.TrimSpace(in)
		if in == original {
			return nil
		}
		_, _, err := cloneLocation(in, home)
		return err
	}
}

// runProfileForm is the profile form of `repo edit`; a variable so host tests can
// answer it without a terminal.
var runProfileForm = profileForm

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
	a.notifyRenamed(target.Name(), updated.Name())
	return 0
}

// editInteractive is `repo edit <target>` with no field flags: the form prefilled
// with the stored values and, as its last field, the checkout's folder, on a
// terminal; or with useEditor the entry in the user's editor (which has no folder
// key). Only the fields the user changed reach Store.Update; a cancelled form, a
// rejected entry or a failing editor writes nothing.
func (a *App) editInteractive(target Profile, useEditor bool) int {
	tty, terr := openTTY()
	if terr == nil {
		defer tty.Close()
	}
	var edited Profile
	moved := false // the Folder field was changed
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
		original := CollapseHome(target.Path(a.Home), a.Home)
		folder := original
		err := runProfileForm(tty, "Edit "+matcher.Sanitize(target.Name()), &edited, allFields,
			fieldSpec{fieldFolder, "Folder", &folder, folderRule(original, a.Home)})
		if errors.Is(err, ErrFormCancelled) {
			a.errSub("edit", "cancelled; nothing written\n")
			return exitCancelled
		}
		if err != nil {
			a.errSub("edit", "%v\n", err)
			return 1
		}
		// An untouched Folder never changes parent or dir, even when the old folder
		// is missing; a changed one repoints the profile.
		if folder = strings.TrimSpace(folder); folder != original {
			if edited.Parent, edited.Dir, err = cloneLocation(folder, a.Home); err != nil {
				a.errSub("edit", "%v\n", err)
				return 1
			}
			moved = true
		}
		if edited == target {
			a.errRepo("no changes\n")
			return 0
		}
	}
	return a.applyEdit(target, func(p *Profile) error {
		p.Alias, p.Project, p.Version = edited.Alias, edited.Project, edited.Version
		p.Remote, p.Ref, p.RefType = edited.Remote, edited.Ref, edited.RefType
		if moved {
			p.Parent, p.Dir = edited.Parent, edited.Dir
		}
		return nil
	}, edited.Remote != target.Remote)
}

// resolveOne resolves the target of a verb that changes one profile (edit, rm,
// mv). An exact target (alias, directory name, or project and version) is used
// directly. Otherwise the user picks the profile in the core picker (D-05, D-04),
// one at a time (D-09): no target asks over every profile with an empty filter; a
// target that matches nothing says so and asks over every profile pre-filtered
// with what was typed; several matches ask over those only; a fuzzy-only hit asks
// over that one hit, since these verbs change the registration and must never act
// on a guess. Without a terminal the core lists the candidates on stderr and the
// exit code is protocol.PickExitNoTTY; nothing changes. With no profile at all
// there is nothing to pick: exit 1. A subpath is refused (2): a directory inside
// a profile is never a profile.
func resolveOne(a *App, verb string, args []string) (Profile, int) {
	p, _, code := resolveOnePicked(a, verb, args)
	return p, code
}

// resolveOnePicked is resolveOne that also reports whether the profile was
// chosen in the picker rather than typed exactly.
func resolveOnePicked(a *App, verb string, args []string) (Profile, bool, int) {
	ps, err := a.load()
	if err != nil {
		a.errRepo("%v\n", err)
		return Profile{}, false, 1
	}
	res, err := Resolve(ps, args)
	if err != nil {
		a.errf("%s: %v\n", a.prefix(verb), err)
		return Profile{}, false, 2
	}
	switch res.Kind {
	case KindAll:
		if len(ps) == 0 {
			fmt.Fprintln(a.Stderr, a.noProfilesMsg())
			return Profile{}, false, 1
		}
		return asPicked(a.pickProfile(verb, ps, ""))
	case KindNone:
		query := res.Query
		if len(args) > 0 && query == "" {
			query = args[0]
		}
		a.errRepo("no profile matches %q\n", matcher.Sanitize(query))
		if len(ps) == 0 {
			return Profile{}, false, 1
		}
		return asPicked(a.pickProfile(verb, ps, query))
	}
	if res.Subpath != "" {
		a.errf("%s: the target is a profile, not a directory inside it (%q)\n", a.prefix(verb), matcher.Sanitize(res.Subpath))
		return Profile{}, false, 2
	}
	switch {
	case res.Kind == KindMany:
		return asPicked(a.pickProfile(verb, res.Candidates, res.Query))
	case res.Fuzzy:
		return asPicked(a.pickProfile(verb, []Profile{res.Profile}, res.Query))
	}
	return res.Profile, false, 0
}

// asPicked marks the result of pickProfile as chosen in the picker.
func asPicked(p Profile, code int) (Profile, bool, int) { return p, code == 0, code }

// pickProfile asks the core picker which of cands verb should change, pre-filtered
// with query, in the jump picker's order (recent use) and columns. The answer is
// looked up by its ID in the request's own map, never used raw.
func (a *App) pickProfile(verb string, cands []Profile, query string) (Profile, int) {
	rec, rerr := LoadRecent(a.Ctx.StateDir)
	if rerr != nil {
		a.errRepo("warning: recent.json unreadable, ignoring it\n")
	}
	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errRepo("%s\n", w)
	}
	req, byID := a.repoPickRequest(a.invoked()+" "+verb+": which profile?", cands, query, rec, st.Columns)
	return a.askPick(req, byID)
}

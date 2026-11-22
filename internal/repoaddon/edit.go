package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
)

func init() {
	register(subcommand{
		names: []string{"edit"},
		usage: "repo edit <target> [--alias A] [--project P] [--version V] [--remote URL] [--ref REF] [--ref-type T] [--path DIR] [--editor]\n" +
			"                        change fields of a profile (an empty --alias or --version removes it)",
		run: runEdit,
	})
}

const editNoFlags = "repo edit: no flags given and no terminal for the form; use --alias, --project, --version, --remote, --ref, --ref-type or --path"

// editFlags is the flag set of `repo edit`: one value per profile field. Only the
// flags FlagSet.Changed reports are applied, so an untouched field is never
// rewritten.
type editFlags struct {
	fs                                                     *pflag.FlagSet
	alias, project, version, remote, ref, refType, pathArg *string
	editor                                                 *bool
}

func newEditFlags(a *App) *editFlags {
	fs := pflag.NewFlagSet("repo edit", pflag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.SetInterspersed(true)
	fs.Usage = func() {}
	return &editFlags{
		fs:      fs,
		alias:   fs.String("alias", "", "short name (empty removes it)"),
		project: fs.String("project", "", "project name"),
		version: fs.String("version", "", "project version (empty removes it)"),
		remote:  fs.String("remote", "", "remote URL"),
		ref:     fs.String("ref", "", "branch, tag or commit the clone tracks"),
		refType: fs.String("ref-type", "", "branch, tag or commit"),
		pathArg: fs.String("path", "", "re-point the profile to another existing clone"),
		editor:  fs.Bool("editor", false, "edit the entry in $VISUAL or $EDITOR (split on whitespace, no quoting; a path with a space works only without arguments)"),
	}
}

// runEdit is `repo edit <target> [flags]` (REPO-07).
func runEdit(a *App, args []string) int {
	ef := newEditFlags(a)
	if err := ef.fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			printUsage(a.Stdout)
			return 0
		}
		fmt.Fprintf(a.Stderr, "repo edit: %v\n", err)
		return 2
	}
	target, code := resolveOne(a, "edit", ef.fs.Args())
	if code != 0 {
		return code
	}
	if *ef.editor || ef.fs.NFlag() == 0 {
		// D-03: no flags opens the form on a terminal, --editor the editor.
		if *ef.editor && ef.fs.NFlag() > 1 {
			fmt.Fprintln(a.Stderr, "repo edit: --editor cannot be combined with field flags")
			return 2
		}
		return a.editInteractive(target, *ef.editor)
	}

	// Values that can never be empty are checked before the lock is taken.
	for _, m := range []struct{ flag, value string }{
		{"project", *ef.project}, {"remote", *ef.remote}, {"ref", *ef.ref}, {"ref-type", *ef.refType}, {"path", *ef.pathArg},
	} {
		if ef.fs.Changed(m.flag) && m.value == "" {
			fmt.Fprintf(a.Stderr, "repo edit: --%s must not be empty\n", m.flag)
			return 2
		}
	}
	var newParent, newDir string
	if ef.fs.Changed("path") {
		dir := ExpandHome(*ef.pathArg, a.Home)
		dir, err := filepath.Abs(dir)
		if err != nil {
			fmt.Fprintf(a.Stderr, "repo: %v\n", err)
			return 1
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			fmt.Fprintf(a.Stderr, "repo: %s is not a directory\n", matcher.Sanitize(dir))
			return 1
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
			fmt.Fprintf(a.Stderr, "repo: %s is not a git clone (no .git)\n", matcher.Sanitize(dir))
			return 1
		}
		newParent, newDir = CollapseHome(filepath.Dir(dir), a.Home), filepath.Base(dir)
	}

	return a.applyEdit(target, func(p *Profile) error {
		if ef.fs.Changed("alias") {
			p.Alias = *ef.alias
		}
		if ef.fs.Changed("project") {
			p.Project = *ef.project
		}
		if ef.fs.Changed("version") {
			p.Version = *ef.version
		}
		if ef.fs.Changed("remote") {
			p.Remote = *ef.remote
		}
		if ef.fs.Changed("ref") {
			p.Ref = *ef.ref
		}
		if ef.fs.Changed("ref-type") {
			p.RefType = *ef.refType
		}
		if ef.fs.Changed("path") {
			p.Parent, p.Dir = newParent, newDir
		}
		return nil
	}, ef.fs.Changed("remote"))
}

// applyEdit changes the stored profile that was target through the node-editing
// Update, moves its recent-use entry when its path changed, and reports it.
func (a *App) applyEdit(target Profile, mutate func(*Profile) error, remoteChanged bool) int {
	oldPath := target.Path(a.Home)
	updated, err := a.Store.Update(func(p Profile) bool { return p.Path(a.Home) == oldPath }, mutate)
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	if newPath := updated.Path(a.Home); newPath != oldPath {
		if err := Rename(a.Ctx.StateDir, oldPath, newPath); err != nil {
			fmt.Fprintf(a.Stderr, "repo: warning: cannot move the recent-use entry: %v\n", err)
		}
	}
	if remoteChanged && HasPassword(updated.Remote) {
		fmt.Fprintf(a.Stderr, "repo: warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", matcher.Sanitize(updated.Name()))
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
			return editFailure(a.Stderr, "edit", err)
		}
		if !changed {
			fmt.Fprintln(a.Stderr, "repo: no changes")
			return 0
		}
	} else {
		if terr != nil {
			fmt.Fprintln(a.Stderr, editNoFlags)
			return 2
		}
		edited = target
		err := profileForm(tty, "Edit "+matcher.Sanitize(target.Name()), &edited, allFields)
		if errors.Is(err, ErrFormCancelled) {
			fmt.Fprintln(a.Stderr, "repo edit: cancelled; nothing written")
			return exitCancelled
		}
		if err != nil {
			fmt.Fprintf(a.Stderr, "repo edit: %v\n", err)
			return 1
		}
		if edited == target {
			fmt.Fprintln(a.Stderr, "repo: no changes")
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
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return Profile{}, 1
	}
	res, err := Resolve(ps, args)
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo %s: %v\n", verb, err)
		return Profile{}, 2
	}
	query := matcher.Sanitize(res.Query)
	switch res.Kind {
	case KindAll:
		fmt.Fprintf(a.Stderr, "repo %s: give the profile to change: an alias, a directory name, or project and version\n", verb)
		return Profile{}, 2
	case KindNone:
		if len(args) > 0 && query == "" {
			query = matcher.Sanitize(args[0])
		}
		fmt.Fprintf(a.Stderr, "repo: no profile matches %q\n", query)
		return Profile{}, 1
	case KindMany:
		rec, rerr := LoadRecent(a.Ctx.StateDir)
		if rerr != nil {
			fmt.Fprintln(a.Stderr, "repo: warning: recent.json unreadable, ignoring it")
		}
		ordered := Order(res.Candidates, rec, a.Home)
		rows := make([][]string, len(ordered))
		marks := make([]string, len(ordered))
		for i, p := range ordered {
			rows[i] = Cells(p, a.Home)
			if Missing(p, a.Home) {
				marks[i] = "✗"
			}
		}
		WriteTable(a.Stderr, Header, rows, marks)
		fmt.Fprintf(a.Stderr, "repo: %s: %q matches several profiles; use an alias or a more exact name\n", verb, query)
		return Profile{}, 2
	}
	if res.Subpath != "" {
		fmt.Fprintf(a.Stderr, "repo %s: the target is a profile, not a directory inside it (%q)\n", verb, matcher.Sanitize(res.Subpath))
		return Profile{}, 2
	}
	if res.Fuzzy {
		fmt.Fprintf(a.Stderr, "repo: %s: %q only matches %s approximately; use its alias or exact name\n",
			verb, query, matcher.Sanitize(res.Profile.Name()))
		return Profile{}, 2
	}
	return res.Profile, 0
}

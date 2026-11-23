package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names: []string{"add", "register"},
		usage: topUsage(addSpec(&addOptions{})),
		run:   (*App).add,
		spec:  func() addonsdk.CommandSpec { return addSpec(&addOptions{}) },
	})
}

// addOptions holds the values of `repo add`'s flags.
type addOptions struct {
	path, alias, project, version, remote, ref, refType string
	editor                                              bool
}

// addSpec is the one definition of `repo add`: its flag set bound to o, and the
// text of its help and usage errors (D-01, D-02).
func addSpec(o *addOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("add", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.StringVar(&o.path, "path", "", "the clone's directory (default: the current directory)")
	fs.StringVar(&o.alias, "alias", "", "short name")
	fs.StringVar(&o.project, "project", "", "project name")
	fs.StringVar(&o.version, "version", "", "project version")
	fs.StringVar(&o.remote, "remote", "", "remote URL")
	fs.StringVar(&o.ref, "ref", "", "branch, tag or commit the clone tracks")
	fs.StringVar(&o.refType, "ref-type", "", "branch, tag or commit")
	fs.BoolVar(&o.editor, "editor", false, "edit the entry in $VISUAL or $EDITOR (split on whitespace, no quoting; a path with a space works only without arguments)")
	return addonsdk.CommandSpec{
		Sub:     "add",
		Summary: "register an existing clone (or a checkout without a remote)",
		Usage:   "add [--path DIR] [--alias A] [--project P] [--version V] [--remote URL] [--ref REF] [--ref-type branch|tag|commit] [--editor]",
		Examples: []string{
			"add --path ~/work/prod-7.2 --alias p72",
			"add --path ~/work/solo --project solo",
			"add --editor",
		},
		Flags:   fs,
		MinArgs: 0,
		MaxArgs: 0,
	}
}

// addNoFlags is the refusal when `add` got no flags and there is no terminal for
// the form, in the user's names.
func (a *App) addNoFlags() string {
	return a.prefix("add") + ": no flags given and no terminal for the form; use --path, --project and --ref (optionally --remote, --alias, --version, --ref-type)"
}

// add registers an existing clone (REPO-03). With flags it takes them and fills
// every one it was not given from the checkout; with no flags on a terminal it
// opens a form prefilled the same way (D-03).
func (a *App) add(args []string) int {
	var o addOptions
	spec := addSpec(&o)
	if _, code, done := spec.Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr); done {
		return code
	}
	fs := spec.Flags
	useForm := fs.NFlag() == 0
	var tty *os.File
	if useForm {
		var err error
		if tty, err = openTTY(); err != nil {
			fmt.Fprintln(a.Stderr, a.addNoFlags())
			return 2
		}
		defer tty.Close()
	}

	dir := o.path
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			a.errRepo("%v\n", err)
			return 1
		}
		dir = wd
	}
	dir = ExpandHome(dir, a.Home)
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
	p := Profile{
		Alias:   o.alias,
		Parent:  CollapseHome(filepath.Dir(dir), a.Home),
		Dir:     filepath.Base(dir),
		Project: o.project,
		Version: o.version,
		Remote:  o.remote,
		Ref:     o.ref,
		RefType: o.refType,
	}

	// Whatever was not given comes from the checkout. A clone git cannot read
	// leaves the fields empty: the flags still decide, and a form asks.
	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errRepo("%s\n", w)
	}
	var inferErr error
	if p.Project == "" || p.Version == "" || p.Remote == "" || p.Ref == "" || p.RefType == "" {
		inferErr = inferInto(&p, dir, st)
	}
	if p.RefType == "" {
		p.RefType = "branch"
	}

	if o.editor {
		// The editor needs a terminal, but may run on this process's own streams.
		tty, _ := openTTY()
		if tty != nil {
			defer tty.Close()
		}
		edited, changed, err := editProfile(p, os.Getenv, tty)
		if err != nil {
			return a.editFailure("add", err)
		}
		if !changed {
			a.errRepo("no changes; nothing registered\n")
			return 0
		}
		p = edited
	}
	if useForm {
		err := profileForm(tty, "Register "+CollapseHome(dir, a.Home), &p, allFields)
		if errors.Is(err, ErrFormCancelled) {
			a.errSub("add", "cancelled; nothing written\n")
			return exitCancelled
		}
		if err != nil {
			a.errSub("add", "%v\n", err)
			return 1
		}
	}

	var missing []string
	for _, m := range []struct{ flag, value string }{{"--project", p.Project}, {"--ref", p.Ref}} {
		if m.value == "" {
			missing = append(missing, m.flag)
		}
	}
	if len(missing) > 0 {
		a.errSub("add", "missing required flag(s): %s\n", strings.Join(missing, ", "))
		if inferErr != nil {
			a.errSub("add", "could not read the checkout: %v\n", inferErr)
		}
		return 2
	}

	if _, err := a.Store.Add([]Profile{p}, AddOptions{}); err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	if HasPassword(p.Remote) {
		a.errRepo("warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", p.Name())
	}
	if p.Remote == "" {
		a.errRepo("note: %s has no remote; it cannot be re-cloned after a move\n", p.Name())
	}
	a.errf("registered %s (%s)\n", p.Name(), CollapseHome(dir, a.Home))
	return 0
}

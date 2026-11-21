package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"
)

func init() {
	register(subcommand{
		names: []string{"add", "register"},
		usage: "repo add [--path DIR] [--alias A] [--project P] [--version V] [--remote URL] [--ref REF] [--ref-type branch|tag|commit] [--editor]\n" +
			"                        register an existing clone",
		run: (*App).add,
	})
}

const addNoFlags = "repo add: no flags given and no terminal for the form; use --path, --project, --remote and --ref (optionally --alias, --version, --ref-type)"

// add registers an existing clone (REPO-03). With flags it takes them and fills
// every one it was not given from the checkout; with no flags on a terminal it
// opens a form prefilled the same way (D-03).
func (a *App) add(args []string) int {
	fs := pflag.NewFlagSet("repo add", pflag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.SetInterspersed(true)
	fs.Usage = func() {}
	path := fs.String("path", "", "the clone's directory (default: the current directory)")
	alias := fs.String("alias", "", "short name")
	project := fs.String("project", "", "project name")
	version := fs.String("version", "", "project version")
	remote := fs.String("remote", "", "remote URL")
	ref := fs.String("ref", "", "branch, tag or commit the clone tracks")
	refType := fs.String("ref-type", "", "branch, tag or commit")
	useEditor := fs.Bool("editor", false, "edit the entry in $VISUAL or $EDITOR")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			printUsage(a.Stdout)
			return 0
		}
		fmt.Fprintf(a.Stderr, "repo add: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(a.Stderr, "repo add: unexpected argument %q (profile fields are flags)\n", fs.Arg(0))
		return 2
	}
	useForm := fs.NFlag() == 0
	var tty *os.File
	if useForm {
		var err error
		if tty, err = openTTY(); err != nil {
			fmt.Fprintln(a.Stderr, addNoFlags)
			return 2
		}
		defer tty.Close()
	}

	dir := *path
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(a.Stderr, "repo: %v\n", err)
			return 1
		}
		dir = wd
	}
	dir = ExpandHome(dir, a.Home)
	dir, err := filepath.Abs(dir)
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		fmt.Fprintf(a.Stderr, "repo: %s is not a directory\n", dir)
		return 1
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		fmt.Fprintf(a.Stderr, "repo: %s is not a git clone (no .git)\n", dir)
		return 1
	}
	p := Profile{
		Alias:   *alias,
		Parent:  CollapseHome(filepath.Dir(dir), a.Home),
		Dir:     filepath.Base(dir),
		Project: *project,
		Version: *version,
		Remote:  *remote,
		Ref:     *ref,
		RefType: *refType,
	}

	// Whatever was not given comes from the checkout. A clone git cannot read
	// leaves the fields empty: the flags still decide, and a form asks.
	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "repo: %s\n", w)
	}
	var inferErr error
	if p.Project == "" || p.Version == "" || p.Remote == "" || p.Ref == "" || p.RefType == "" {
		inferErr = inferInto(&p, dir, st)
	}
	if p.RefType == "" {
		p.RefType = "branch"
	}

	if *useEditor {
		// The editor needs a terminal, but may run on this process's own streams.
		tty, _ := openTTY()
		if tty != nil {
			defer tty.Close()
		}
		edited, changed, err := editProfile(p, os.Getenv, tty)
		if err != nil {
			return editFailure(a.Stderr, "add", err)
		}
		if !changed {
			fmt.Fprintln(a.Stderr, "repo: no changes; nothing registered")
			return 0
		}
		p = edited
	}
	if useForm {
		err := profileForm(tty, "Register "+CollapseHome(dir, a.Home), &p, allFields)
		if errors.Is(err, ErrFormCancelled) {
			fmt.Fprintln(a.Stderr, "repo add: cancelled; nothing written")
			return exitCancelled
		}
		if err != nil {
			fmt.Fprintf(a.Stderr, "repo add: %v\n", err)
			return 1
		}
	}

	var missing []string
	for _, m := range []struct{ flag, value string }{{"--project", p.Project}, {"--remote", p.Remote}, {"--ref", p.Ref}} {
		if m.value == "" {
			missing = append(missing, m.flag)
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(a.Stderr, "repo add: missing required flag(s): %s\n", strings.Join(missing, ", "))
		if inferErr != nil {
			fmt.Fprintf(a.Stderr, "repo add: could not read the checkout: %v\n", inferErr)
		}
		return 2
	}

	if _, err := a.Store.Add([]Profile{p}, AddOptions{}); err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	if HasPassword(p.Remote) {
		fmt.Fprintf(a.Stderr, "repo: warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", p.Name())
	}
	fmt.Fprintf(a.Stderr, "registered %s (%s)\n", p.Name(), CollapseHome(dir, a.Home))
	return 0
}

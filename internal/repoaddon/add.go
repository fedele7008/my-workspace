package repoaddon

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"
)

func init() {
	register(subcommand{
		names: []string{"add", "register"},
		usage: "repo add [--path DIR] [--alias A] [--project P] [--version V] [--remote URL] [--ref REF] [--ref-type branch|tag|commit]\n" +
			"                        register an existing clone",
		run: (*App).add,
	})
}

const addNoFlags = "repo add: no flags given and no terminal for the form; use --path, --project, --remote and --ref (optionally --alias, --version, --ref-type)"

// add registers an existing clone from flags (REPO-03).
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
	refType := fs.String("ref-type", "branch", "branch, tag or commit")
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
	if fs.NFlag() == 0 {
		// D-03: Plan 02-09 adds the form for a terminal. Until then a terminal gets
		// the same message as a pipe.
		fmt.Fprintln(a.Stderr, addNoFlags)
		return 2
	}
	var missing []string
	for _, m := range []struct{ flag, value string }{{"--project", *project}, {"--remote", *remote}, {"--ref", *ref}} {
		if m.value == "" {
			missing = append(missing, m.flag)
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(a.Stderr, "repo add: missing required flag(s): %s\n", strings.Join(missing, ", "))
		return 2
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
	if _, err := a.Store.Add([]Profile{p}, AddOptions{}); err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	if remoteHasPassword(p.Remote) {
		fmt.Fprintf(a.Stderr, "repo: warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", p.Name())
	}
	fmt.Fprintf(a.Stderr, "registered %s (%s)\n", p.Name(), CollapseHome(dir, a.Home))
	return 0
}

// remoteHasPassword reports whether a URL remote carries a password. It never
// returns or logs the password itself.
func remoteHasPassword(remote string) bool {
	u, err := url.Parse(remote)
	if err != nil || u.User == nil {
		return false
	}
	_, ok := u.User.Password()
	return ok
}

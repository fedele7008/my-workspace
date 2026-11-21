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
		names: []string{"clone"},
		usage: "repo clone <url> <ref> [--dir NAME] [--alias A] [--project P] [--version V] [--parent DIR] [--no-cd]\n" +
			"                        make a single-branch clone, register it and cd into it",
		run: (*App).clone,
	})
}

// cloneTmpPattern names the hidden temporary directory a clone is made in, next
// to its final place so the closing rename never crosses a filesystem.
const cloneTmpPattern = ".mw-clone-*"

// clone is REPO-02: a single-branch clone of ref into the work folder,
// registered with its ref type, then a cd into it (D-15..D-20). The clone is
// made in a hidden temporary directory and moved into place only together with
// the registration, under the repo.yaml lock, so a failed clone leaves neither
// a directory nor a profile.
func (a *App) clone(args []string) int {
	fs := pflag.NewFlagSet("repo clone", pflag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.SetInterspersed(true)
	fs.Usage = func() {}
	dirFlag := fs.String("dir", "", "directory name inside the parent (default: from dir_template)")
	alias := fs.String("alias", "", "short name")
	project := fs.String("project", "", "project name (default: from the remote URL)")
	version := fs.String("version", "", "project version (default: from the ref)")
	parentFlag := fs.String("parent", "", "parent directory (default: settings work_root)")
	noCd := fs.Bool("no-cd", false, "do not cd into the clone")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			printUsage(a.Stdout)
			return 0
		}
		fmt.Fprintf(a.Stderr, "repo clone: %v\n", err)
		return 2
	}
	if fs.NArg() != 2 {
		fmt.Fprintln(a.Stderr, "repo clone: usage: repo clone <url> <ref> [--dir NAME] [--alias A] [--project P] [--version V] [--parent DIR] [--no-cd]")
		return 2
	}
	url, ref := fs.Arg(0), fs.Arg(1)
	if code := a.checkCloneArgs(url, ref, *alias, *dirFlag); code != 0 {
		return code
	}

	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "repo: %s\n", w)
	}
	proj := *project
	if proj == "" {
		proj = ProjectFromRemote(url)
	}
	if proj == "" {
		fmt.Fprintf(a.Stderr, "repo clone: cannot infer the project name from %q; pass --project\n", RedactURL(url))
		return 2
	}
	ver := *version
	if ver == "" {
		ver = VersionFromRef(st.VersionRegex, ref)
	}
	parent := st.WorkRoot
	if *parentFlag != "" {
		parent = ExpandHome(*parentFlag, a.Home)
	}
	parent, err := filepath.Abs(parent)
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	dir := *dirFlag
	if dir == "" {
		dir, err = DirName(st.DirTemplate, proj, ver, ref)
		if err != nil {
			fmt.Fprintf(a.Stderr, "repo clone: %v (pass --dir or fix dir_template)\n", err)
			return 2
		}
	}
	final := filepath.Join(parent, dir)
	shown := CollapseHome(final, a.Home)

	// Everything that can be refused is refused before the network is touched
	// and before anything is created.
	if _, err := os.Lstat(final); err == nil {
		fmt.Fprintf(a.Stderr, "repo: target %s already exists; nothing was cloned\n", shown)
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	profile := Profile{
		Alias:   *alias,
		Parent:  CollapseHome(parent, a.Home),
		Dir:     dir,
		Project: proj,
		Version: ver,
		Remote:  url,
		Ref:     ref,
	}
	if *alias != "" {
		ps, err := a.load()
		if err != nil {
			fmt.Fprintf(a.Stderr, "repo: %v\n", err)
			return 1
		}
		for _, p := range ps {
			if p.Alias == *alias {
				fmt.Fprintf(a.Stderr, "repo: alias %q is already used by %s; nothing was cloned\n", *alias, CollapseHome(p.Path(a.Home), a.Home))
				return 1
			}
		}
	}
	if HasPassword(url) {
		fmt.Fprintf(a.Stderr, "repo: warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", profile.Name())
	}

	refType, err := LsRemoteType(url, ref)
	if errors.Is(err, ErrUnknownRef) {
		fmt.Fprintf(a.Stderr, "repo: ref %q is neither a branch nor a tag on %s (a commit SHA cannot be cloned with --single-branch)\n", ref, RedactURL(url))
		return 1
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	profile.RefType = refType

	if err := os.MkdirAll(parent, 0o755); err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	tmp, err := os.MkdirTemp(parent, cloneTmpPattern)
	if err != nil {
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	// From here on tmp is this run's own directory; it is the only thing, with
	// the target after its own rename, that this function ever removes.
	clone, err := Clone(url, ref, filepath.Join(tmp, "repo"))
	if err == nil {
		err = clone.Wait()
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
		fmt.Fprintf(a.Stderr, "repo: clone failed: %v\n", err)
		return 1
	}

	renamed := false
	_, err = a.Store.Add([]Profile{profile}, AddOptions{InLock: func([]Profile) error {
		if _, err := os.Lstat(final); err == nil {
			return fmt.Errorf("target %s already exists; nothing was kept", shown)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(filepath.Join(tmp, "repo"), final); err != nil {
			return err
		}
		renamed = true
		return nil
	}})
	if err != nil {
		if renamed {
			_ = os.RemoveAll(final)
		}
		_ = os.RemoveAll(tmp)
		fmt.Fprintf(a.Stderr, "repo: %v\n", err)
		return 1
	}
	_ = os.Remove(tmp)

	if !*noCd {
		if err := a.Ctx.Cd(final); err != nil {
			fmt.Fprintf(a.Stderr, "repo: %v\n", err)
			return 1
		}
	}
	fmt.Fprintf(a.Stderr, "cloned %s (%s) into %s; registered as %s\n", ref, refType, shown, profile.Name())
	return 0
}

// checkCloneArgs rejects arguments that must never reach git or the file system
// (T-02-19, T-02-20): an option-looking url or ref, control characters, a bad
// alias, a --dir that is not one visible path component.
func (a *App) checkCloneArgs(url, ref, alias, dir string) int {
	bad := func(format string, args ...any) int {
		fmt.Fprintf(a.Stderr, "repo clone: "+format+"\n", args...)
		return 2
	}
	for _, v := range []struct{ name, val string }{{"url", url}, {"ref", ref}} {
		switch {
		case v.val == "":
			return bad("the %s is empty", v.name)
		case strings.HasPrefix(v.val, "-"):
			return bad("the %s must not start with '-'", v.name)
		case strings.ContainsFunc(v.val, func(r rune) bool { return r < 0x20 || r == 0x7f }):
			return bad("the %s contains a control character", v.name)
		}
	}
	if alias != "" {
		if err := ValidateAlias(alias); err != nil {
			return bad("%v", err)
		}
	}
	if dir != "" {
		if err := ValidateDir(dir); err != nil {
			return bad("--dir: %v", err)
		}
		if strings.HasPrefix(dir, ".") {
			return bad("--dir: %q must not start with '.'", dir)
		}
	}
	return 0
}

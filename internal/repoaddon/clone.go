package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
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

var errCloneInterrupted = errors.New("clone interrupted")

// cloneSignals are the signals that interrupt a clone: caught while git runs,
// and recognised when they are what git died of.
var cloneSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM}

// killedBy returns the signal a Wait error says git was killed by, when it is
// one of cloneSignals, and nil otherwise.
func killedBy(err error) os.Signal {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return nil
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() || !slices.Contains(cloneSignals, os.Signal(ws.Signal())) {
		return nil
	}
	return ws.Signal()
}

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
		a.errf("repo clone: %v\n", err)
		return 2
	}
	if fs.NArg() != 2 {
		fmt.Fprintln(a.Stderr, "repo clone: usage: repo clone <url> <ref> [--dir NAME] [--alias A] [--project P] [--version V] [--parent DIR] [--no-cd]")
		return 2
	}
	url, ref := fs.Arg(0), fs.Arg(1)
	if code := a.checkCloneArgs(url, ref, *alias, *dirFlag, *project, *version); code != 0 {
		return code
	}

	// ls-remote and clone run in different directories: make a local path
	// absolute once, before both git calls and before it is stored (WR-01).
	url = AbsLocalRemote(url)

	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errf("repo: %s\n", w)
	}
	proj := *project
	if proj == "" {
		proj = ProjectFromRemote(url)
	}
	ver := *version
	if ver == "" {
		ver = VersionFromRef(st.VersionRegex, ref)
	}
	if proj == "" {
		// D-15: what cannot be inferred is asked on a terminal, before anything is
		// created; without one the flag is required.
		tty, terr := openTTY()
		if terr != nil {
			a.errf("repo clone: cannot infer the project name from %q; pass --project\n", RedactURL(url))
			return 2
		}
		ans := Profile{Alias: *alias, Version: ver}
		err := profileForm(tty, "Clone "+RedactURL(url)+" "+ref, &ans, []string{fieldAlias, fieldProject, fieldVersion})
		_ = tty.Close()
		if errors.Is(err, ErrFormCancelled) {
			fmt.Fprintln(a.Stderr, "repo clone: cancelled; nothing was cloned")
			return exitCancelled
		}
		if err != nil {
			a.errf("repo clone: %v\n", err)
			return 1
		}
		*alias, proj, ver = ans.Alias, ans.Project, ans.Version
	}
	parent := st.WorkRoot
	if *parentFlag != "" {
		parent = ExpandHome(*parentFlag, a.Home)
	}
	parent, err := filepath.Abs(parent)
	if err != nil {
		a.errf("repo: %v\n", err)
		return 1
	}
	dir := *dirFlag
	if dir == "" {
		dir, err = DirName(st.DirTemplate, proj, ver, ref)
		if err != nil {
			a.errf("repo clone: %v (pass --dir or fix dir_template)\n", err)
			return 2
		}
	}
	final := filepath.Join(parent, dir)
	shown := CollapseHome(final, a.Home)

	// Everything that can be refused is refused before the network is touched
	// and before anything is created.
	if _, err := os.Lstat(final); err == nil {
		a.errf("repo: target %s already exists; nothing was cloned\n", shown)
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		a.errf("repo: %v\n", err)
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
			a.errf("repo: %v\n", err)
			return 1
		}
		for _, p := range ps {
			if p.Alias == *alias {
				a.errf("repo: alias %q is already used by %s; nothing was cloned\n", *alias, matcher.Sanitize(CollapseHome(p.Path(a.Home), a.Home)))
				return 1
			}
		}
	}
	if HasPassword(url) {
		a.errf("repo: warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", profile.Name())
	}

	refType, err := LsRemoteType(url, ref)
	if errors.Is(err, ErrUnknownRef) {
		a.errf("repo: ref %q is neither a branch nor a tag on %s (a commit SHA cannot be cloned with --single-branch)\n", ref, RedactURL(url))
		return 1
	}
	if err != nil {
		a.errf("repo: %v\n", err)
		return 1
	}
	profile.RefType = refType

	// Ctrl-C reaches the whole foreground process group, so git has already got
	// its own SIGINT. Catching it here (never ignoring it: an ignored disposition
	// survives exec and git would inherit it) lets this process wait for git, clean
	// up and exit 128+signal, instead of dying with the temporary directory still
	// on disk. The catch stays on until the clone is committed or abandoned.
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, cloneSignals...)
	defer signal.Stop(sigs)
	pending := func() os.Signal {
		select {
		case s := <-sigs:
			return s
		default:
			return nil
		}
	}

	if err := os.MkdirAll(parent, 0o755); err != nil {
		a.errf("repo: %v\n", err)
		return 1
	}
	tmp, err := os.MkdirTemp(parent, cloneTmpPattern)
	if err != nil {
		a.errf("repo: %v\n", err)
		return 1
	}
	// From here on tmp is this run's own directory; it is the only thing, with
	// the target after its own rename, that this function ever removes.
	interrupted := func(s os.Signal) int {
		_ = os.RemoveAll(tmp)
		fmt.Fprintln(a.Stderr, "repo: clone interrupted; nothing was kept")
		if sig, ok := s.(syscall.Signal); ok {
			return 128 + int(sig)
		}
		return 130
	}
	gitCmd, err := Clone(url, ref, filepath.Join(tmp, "repo"))
	var got os.Signal
	if err == nil {
		done := make(chan error, 1)
		go func() { done <- gitCmd.Wait() }()
		for waiting := true; waiting; {
			select {
			case err = <-done:
				waiting = false
			case s := <-sigs:
				// Forward it (a SIGTERM sent to this process alone never reached
				// git) and keep waiting for git to finish dying.
				got = s
				_ = gitCmd.Process.Signal(s)
			}
		}
	}
	if got == nil {
		got = pending()
	}
	if got == nil {
		// os/signal delivers asynchronously: the same Ctrl-C can kill git and get
		// git reaped before this process's own copy is on sigs. git's exit status
		// says what happened either way.
		got = killedBy(err)
	}
	if got != nil {
		return interrupted(got)
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
		a.errf("repo: clone failed: %v\n", err)
		return 1
	}

	renamed := false
	var late os.Signal
	_, err = a.Store.Add([]Profile{profile}, AddOptions{InLock: func([]Profile) error {
		// A signal that arrived after git finished abandons the clone here, before
		// anything is moved into place.
		if late = pending(); late != nil {
			return errCloneInterrupted
		}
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
		if errors.Is(err, errCloneInterrupted) {
			return interrupted(late)
		}
		_ = os.RemoveAll(tmp)
		a.errf("repo: %v\n", err)
		return 1
	}
	_ = os.Remove(tmp)

	if !*noCd {
		if err := a.Ctx.Cd(final); err != nil {
			a.errf("repo: %v\n", err)
			return 1
		}
	}
	a.errf("cloned %s (%s) into %s; registered as %s\n", ref, refType, shown, profile.Name())
	return 0
}

// checkCloneArgs rejects arguments that must never reach git or the file system
// (T-02-19, T-02-20): an option-looking url or ref, control characters, a bad
// alias, a --dir that is not one visible path component.
func (a *App) checkCloneArgs(url, ref, alias, dir, project, version string) int {
	bad := func(format string, args ...any) int {
		a.errf("repo clone: "+format+"\n", args...)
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
	// --project and --version end up in the directory name and in repo.yaml.
	for _, v := range []struct{ name, val string }{{"--project", project}, {"--version", version}} {
		if err := noControl(v.val); err != nil {
			return bad("%s %v", v.name, err)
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

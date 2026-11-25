package repoaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"charm.land/huh/v2"
	"github.com/spf13/pflag"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func init() {
	register(subcommand{
		names: []string{"clone"},
		usage: topUsage(cloneSpec(&cloneOptions{})),
		run:   (*App).clone,
		spec:  func() addonsdk.CommandSpec { return cloneSpec(&cloneOptions{}) },
	})
}

// cloneTmpPattern names the hidden temporary directory a clone is made in, next
// to its final place so the closing rename never crosses a filesystem.
const cloneTmpPattern = ".mw-clone-*"

// cloneSignals are the signals that interrupt a clone: caught while git runs,
// and recognised when they are what git died of.
var cloneSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM}

// interruptedError is what cloneInto returns when SIGINT or SIGTERM ended the
// clone: nothing was kept.
type interruptedError struct{ sig os.Signal }

func (e *interruptedError) Error() string { return "clone interrupted" }

// exitCode is the shell convention for a process ended by a signal.
func (e *interruptedError) exitCode() int {
	if sig, ok := e.sig.(syscall.Signal); ok {
		return 128 + int(sig)
	}
	return 130
}

// allowedProtocols limits the transports a bundle-supplied remote may use.
const allowedProtocols = "file:git:http:https:ssh"

// importGitEnv is the environment of a clone made by import: the add-on's own,
// with GIT_ALLOW_PROTOCOL forced to allowedProtocols so a hostile remote can
// never name ext:: or another helper, whatever the caller's value was.
func importGitEnv() []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_ALLOW_PROTOCOL=") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_ALLOW_PROTOCOL="+allowedProtocols)
}

// cloneInto makes a full-branch clone (D-07) checked out at ref from url in a hidden temporary
// directory inside parent (created 0755 when missing), then hands the finished
// checkout to commit, which moves it into place. git's output goes to stderr's
// writer of the caller's choice. SIGINT and SIGTERM, which reach the whole
// foreground process group, are caught for as long as the clone runs (never
// ignored: an ignored disposition survives exec and git would inherit it),
// forwarded to git, and answered with an *interruptedError once git is gone.
// Any failure or interrupt removes the temporary directory; after a successful
// commit it is removed too. The temp directory is the only thing this function
// ever removes.
func cloneInto(stderr io.Writer, url, ref, parent string, single bool, commit func(cloned string) error) error {
	return cloneWith(nil, stderr, url, ref, parent, single, commit)
}

// cloneWith is cloneInto with an explicit git environment (nil: inherited).
// single makes the clone single-branch (D-07's opt-out) instead of full.
func cloneWith(env []string, stderr io.Writer, url, ref, parent string, single bool, commit func(cloned string) error) error {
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
		return err
	}
	tmp, err := os.MkdirTemp(parent, cloneTmpPattern)
	if err != nil {
		return err
	}
	cloned := filepath.Join(tmp, "repo")
	gitCmd, err := startClone(env, stderr, url, ref, cloned, single)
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
		_ = os.RemoveAll(tmp)
		return &interruptedError{sig: got}
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("clone failed: %w", err)
	}
	// A signal that arrived after git finished abandons the clone here, before
	// anything is moved into place.
	if late := pending(); late != nil {
		_ = os.RemoveAll(tmp)
		return &interruptedError{sig: late}
	}
	if err := commit(cloned); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	_ = os.RemoveAll(tmp)
	return nil
}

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

// cloneOptions holds the values of `repo clone`'s flags.
type cloneOptions struct {
	dir, alias, project, version, ref, parent string
	noCd, singleBranch                        bool
}

// cloneSpec is the one definition of `repo clone`: its flag set bound to o and
// the text of its help and usage errors (D-01, D-02).
func cloneSpec(o *cloneOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("clone", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.StringVar(&o.dir, "dir", "", "directory name inside the parent (default: from dir_template)")
	fs.StringVar(&o.alias, "alias", "", "short name")
	fs.StringVar(&o.project, "project", "", "project name (default: from the remote URL)")
	fs.StringVar(&o.version, "version", "", "project version (default: from the ref)")
	fs.StringVar(&o.ref, "ref", "", "branch or tag to check out (default: pick one, or the remote's default branch)")
	fs.StringVar(&o.parent, "parent", "", "parent directory (default: settings work_root)")
	fs.BoolVar(&o.noCd, "no-cd", false, "do not cd into the clone")
	fs.BoolVar(&o.singleBranch, "single-branch", false, "clone only the chosen ref (default: settings single_branch, else all branches)")
	return addonsdk.CommandSpec{
		Sub:     "clone",
		Summary: "clone a repo (all branches; --single-branch for one), register it and cd into it",
		Usage:   "clone <url> [<ref>] [--ref REF] [--dir NAME] [--alias A] [--project P] [--version V] [--parent DIR] [--single-branch] [--no-cd]",
		Examples: []string{
			"clone git@host:prod.git release/7.2 --alias p72",
			"clone https://host/notes.git",
			"clone git@host:prod.git --single-branch --ref main",
		},
		Flags:   fs,
		MinArgs: 1,
		MaxArgs: 2,
	}
}

// clone is REPO-02: a full-branch clone checked out at ref (a tag detached) into
// the work folder, registered with its ref type, then a cd into it (D-07,
// D-15..D-20). The ref is optional (D-08): on a terminal the core picker offers
// the remote's branches and tags (D-09), without one the remote's default branch
// is cloned. The clone is
// made in a hidden temporary directory and moved into place only together with
// the registration, under the repo.yaml lock, so a failed clone leaves neither
// a directory nor a profile.
func (a *App) clone(args []string) int {
	var o cloneOptions
	spec := cloneSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, "repo", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	fs := spec.Flags
	url, ref := rest[0], o.ref
	refGiven := fs.Changed("ref")
	if len(rest) == 2 {
		if refGiven {
			a.errSub("clone", "give the ref once: as an argument or with --ref\n")
			return 2
		}
		ref, refGiven = rest[1], true
	}
	if code := a.checkCloneArgs(url, ref, refGiven, o.alias, o.dir, o.project, o.version); code != 0 {
		return code
	}

	// ls-remote and clone run in different directories: make a local path
	// absolute once, before both git calls and before it is stored (WR-01).
	url = AbsLocalRemote(url)

	st, warns := LoadSettings(a.Ctx, a.Home)
	for _, w := range warns {
		a.errRepo("%s\n", w)
	}
	// --single-branch[=false] on the call wins over the single_branch setting.
	single := st.SingleBranch
	if fs.Changed("single-branch") {
		single = o.singleBranch
	}

	// With no ref the remote is asked first (one ls-remote call), because the
	// directory name, the version and the registration all depend on the ref.
	var refType string
	if !refGiven {
		var code int
		ref, refType, code = a.chooseRef(url)
		if code != 0 {
			return code
		}
	}
	proj := o.project
	if proj == "" {
		proj = ProjectFromRemote(url)
	}
	ver := o.version
	if ver == "" {
		ver = VersionFromRef(st.VersionRegex, ref)
	}
	if proj == "" {
		// D-15: what cannot be inferred is asked on a terminal, before anything is
		// created; without one the flag is required.
		tty, terr := openTTY()
		if terr != nil {
			a.errSub("clone", "cannot infer the project name from %q; pass --project\n", RedactURL(url))
			return 2
		}
		ans := Profile{Alias: o.alias, Version: ver}
		err := profileForm(tty, "Clone "+RedactURL(url)+" "+ref, &ans, []string{fieldAlias, fieldProject, fieldVersion})
		_ = tty.Close()
		if errors.Is(err, ErrFormCancelled) {
			a.errSub("clone", "cancelled; nothing was cloned\n")
			return exitCancelled
		}
		if err != nil {
			a.errSub("clone", "%v\n", err)
			return 1
		}
		o.alias, proj, ver = ans.Alias, ans.Project, ans.Version
	}
	parent := st.WorkRoot
	if o.parent != "" {
		parent = ExpandHome(o.parent, a.Home)
	}
	parent, err := filepath.Abs(parent)
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	// D-06: a second copy of a remote and ref that is already registered needs
	// its own alias, asked (or refused) before the target is chosen and before
	// anything is cloned.
	ps, err := a.load()
	if err != nil {
		a.errRepo("%v\n", err)
		return 1
	}
	var dupDir string
	if dup, ok := duplicateOf(ps, url, ref); ok {
		if o.alias == "" {
			var code int
			o.alias, code = a.duplicateAlias(ps, dup, url, ref)
			if code != 0 {
				return code
			}
		}
		dupDir = aliasDir(proj, o.alias)
	}

	// An alias that is taken is refused first, whichever folder it would use.
	if o.alias != "" {
		for _, p := range ps {
			if p.Alias == o.alias || (dupDir != "" && p.Name() == o.alias) {
				a.errRepo("alias %q is already used by %s; nothing was cloned\n", o.alias, matcher.Sanitize(CollapseHome(p.Path(a.Home), a.Home)))
				return 1
			}
		}
	}

	// D-05: the folder is the first free candidate; an explicit --dir is the one
	// candidate and never falls back.
	candidates := []string{o.dir}
	if o.dir == "" {
		candidates, err = cloneTargets(st.DirTemplate, proj, ver, ref, dupDir)
		if err != nil {
			a.errSub("clone", "%v (pass --dir or fix dir_template)\n", err)
			return 2
		}
	}
	dir, final, code := a.freeTarget(parent, candidates)
	if code != 0 {
		return code
	}
	shown := CollapseHome(final, a.Home)

	profile := Profile{
		Alias:   o.alias,
		Parent:  CollapseHome(parent, a.Home),
		Dir:     dir,
		Project: proj,
		Version: ver,
		Remote:  url,
		Ref:     ref,
	}
	if HasPassword(url) {
		a.errRepo("warning: the remote of %s contains a password; prefer an ssh remote or a git credential helper\n", profile.Name())
	}

	if refGiven {
		rr, err := ListRemoteRefs(url)
		if err != nil {
			a.errRepo("%v\n", err)
			return 1
		}
		refType, err = typeFromLsRemote(rr.Raw, ref)
		if errors.Is(err, ErrUnknownRef) {
			a.errRepo("ref %q is neither a branch nor a tag on %s; a commit cannot be cloned directly: clone a branch or tag, then check out the commit\n", matcher.Sanitize(ref), RedactURL(url))
			return 1
		}
		if err != nil {
			a.errRepo("%v\n", err)
			return 1
		}
	}
	profile.RefType = refType

	// The clone is made in a hidden temporary directory and moved into place by
	// commit, together with the registration, under the repo.yaml lock.
	renamed := false
	err = cloneInto(os.Stderr, url, ref, parent, single, func(cloned string) error {
		_, err := a.Store.Add([]Profile{profile}, AddOptions{InLock: func([]Profile) error {
			if _, err := os.Lstat(final); err == nil {
				return fmt.Errorf("target %s already exists; nothing was kept", shown)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.Rename(cloned, final); err != nil {
				return err
			}
			renamed = true
			return nil
		}})
		if err != nil && renamed {
			_ = os.RemoveAll(final)
		}
		return err
	})
	var ie *interruptedError
	switch {
	case errors.As(err, &ie):
		a.errRepo("clone interrupted; nothing was kept\n")
		return ie.exitCode()
	case err != nil:
		a.errRepo("%v\n", err)
		return 1
	}

	if !o.noCd {
		if err := a.Ctx.Cd(final); err != nil {
			a.errRepo("%v\n", err)
			return 1
		}
	}
	a.errf("cloned %s (%s) into %s; registered as %s\n", ref, refType, shown, profile.Name())
	return 0
}

// duplicateOf returns the first registered profile that is a copy of the same
// remote at the same ref (D-06): the remotes are equal after NormalizeRemote
// (D-16) and a profile without a remote never matches.
func duplicateOf(ps []Profile, url, ref string) (Profile, bool) {
	want := NormalizeRemote(url)
	for _, p := range ps {
		if p.Remote != "" && p.Ref == ref && NormalizeRemote(p.Remote) == want {
			return p, true
		}
	}
	return Profile{}, false
}

// aliasTaken reports whether name is already the alias or the display name of a
// loaded profile.
func aliasTaken(ps []Profile, name string) bool {
	return slices.ContainsFunc(ps, func(p Profile) bool { return p.Alias == name || p.Name() == name })
}

// suggestAlias is the first free <name>-N, N from 2, offered as the alias of a
// second copy so that Enter is enough.
func suggestAlias(ps []Profile, name string) string {
	for n := 2; ; n++ {
		if c := fmt.Sprintf("%s-%d", name, n); !aliasTaken(ps, c) {
			return c
		}
	}
}

// aliasDir is the folder of a second copy: {project}-{alias}, or the alias
// itself when it already starts with {project}-. An empty alias gives none.
func aliasDir(project, alias string) string {
	switch {
	case alias == "":
		return ""
	case strings.HasPrefix(alias, project+"-"):
		return alias
	}
	return project + "-" + alias
}

// duplicateAlias is D-06 for a clone without --alias: without a terminal it
// refuses (exit 2); on one it asks for the alias of the second copy, prefilled
// with the first free <name>-N. Esc cancels (exit 130). Nothing has been
// created or contacted yet.
func (a *App) duplicateAlias(ps []Profile, dup Profile, url, ref string) (string, int) {
	shown := matcher.Sanitize(RedactURL(url) + " " + ref)
	tty, err := openTTY()
	if err != nil {
		a.errSub("clone", "%s is already registered as %s; pass --alias to clone a second copy\n", shown, matcher.Sanitize(dup.Name()))
		return "", 2
	}
	defer tty.Close()
	accessible := isAccessible()
	value := suggestAlias(ps, dup.Name())
	validate := func(in string) error {
		if in == "" && accessible {
			// Line mode judges the raw line before it substitutes the default.
			in = value
		}
		if err := required("alias")(in); err != nil {
			return err
		}
		in = strings.TrimSpace(in)
		if err := ValidateAlias(in); err != nil {
			return err
		}
		if aliasTaken(ps, in) {
			return fmt.Errorf("alias %q is already used", in)
		}
		return nil
	}
	spec := fieldSpec{fieldAlias, "Alias", &value, validate}
	title := "Second copy of " + shown + ": choose an alias"
	input := formrun.NewHintedInput(huh.NewInput().Title(spec.Title).Value(spec.Value).Validate(spec.Validate), 1)
	if accessible {
		fmt.Fprintln(tty, title)
	}
	form := huh.NewForm(huh.NewGroup(input).Title(title))
	err = runFormWith(tty, form, specFilter(form, []huh.Field{input}, []fieldSpec{spec}))
	if errors.Is(err, ErrFormCancelled) {
		a.errSub("clone", "cancelled; nothing was cloned\n")
		return "", exitCancelled
	}
	if err != nil {
		a.errSub("clone", "%v\n", err)
		return "", 1
	}
	return strings.TrimSpace(value), 0
}

// cloneTargets lists the folder names a clone may use, in the order they are
// tried (D-05), without duplicates: aliasDir when not empty (a second copy named
// by its alias), the dir_template name, then {project}-{ref slug}, which tells
// branches of one version apart. A template that does not give a valid name is
// an error; the last fallback is skipped silently when it is not valid.
func cloneTargets(tmpl, project, version, ref, aliasDir string) ([]string, error) {
	var out []string
	add := func(name string) {
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if aliasDir != "" {
		if err := ValidateDir(aliasDir); err != nil {
			return nil, err
		}
		add(aliasDir)
	}
	name, err := DirName(tmpl, project, version, ref)
	if err != nil {
		return nil, err
	}
	add(name)
	if byRef, err := DirName("{project}-{ref}", project, version, ref); err == nil {
		add(byRef)
	}
	return out, nil
}

// freeTarget picks the first candidate folder inside parent that does not exist
// (D-05) and returns its name and absolute path. When it had to pass over the
// first, it says so; when none is free it prints the refusal and returns the
// exit code. It runs before any network call and creates nothing.
func (a *App) freeTarget(parent string, candidates []string) (dir, final string, code int) {
	paths := make([]string, len(candidates))
	for i, c := range candidates {
		paths[i] = filepath.Join(parent, c)
	}
	for i, p := range paths {
		_, err := os.Lstat(p)
		switch {
		case err == nil:
			continue
		case !errors.Is(err, os.ErrNotExist):
			a.errRepo("%v\n", err)
			return "", "", 1
		}
		if i > 0 {
			a.errRepo("note: %s already exists; cloning into %s instead\n", CollapseHome(paths[0], a.Home), CollapseHome(p, a.Home))
		}
		return candidates[i], p, 0
	}
	shown := make([]string, len(paths))
	for i, p := range paths {
		shown[i] = CollapseHome(p, a.Home)
	}
	switch len(shown) {
	case 1:
		a.errRepo("target %s already exists; nothing was cloned\n", shown[0])
	case 2:
		a.errRepo("target %s already exists, and so does %s; nothing was cloned\n", shown[0], shown[1])
	default:
		a.errRepo("target %s already exists, and so do %s and %s; nothing was cloned\n", shown[0], strings.Join(shown[1:len(shown)-1], ", "), shown[len(shown)-1])
	}
	return "", "", 1
}

// chooseRef is D-08 and D-09: with no ref given it asks the remote for its
// branches and tags once, then on a terminal lets the user pick one with the
// core picker (the default branch first, Enter takes it), and without a terminal
// takes the default branch and says so. It returns the ref, its type and a
// non-zero exit code after printing why not.
func (a *App) chooseRef(url string) (ref, refType string, code int) {
	shown := RedactURL(url)
	// The core opens its own terminal for the picker; this only probes for one.
	tty, terr := openTTY()
	if terr == nil {
		_ = tty.Close()
	}
	rr, err := ListRemoteRefs(url)
	if err != nil {
		a.errRepo("%v\n", err)
		return "", "", 1
	}
	if terr != nil {
		if len(rr.Refs) == 0 {
			a.errSub("clone", "%s has no branches or tags; nothing was cloned\n", shown)
			return "", "", 1
		}
		if !safeRef(rr.Default) {
			a.errSub("clone", "%s has no default branch; pass a ref: %s <url> <ref>\n", shown, a.prefix("clone"))
			return "", "", 2
		}
		ref = rr.Default
		a.errRepo("note: no ref given and no terminal; cloning the default branch %s\n", matcher.Sanitize(ref))
	} else {
		req, dropped := refPickRequest(rr)
		req.Title = a.prefix("clone") + ": choose a ref" // D-04: the user's own command name
		if len(req.Items) == 0 {
			a.errSub("clone", "%s has no branches or tags; nothing was cloned\n", shown)
			return "", "", 1
		}
		if dropped > 0 {
			a.errRepo("note: the picker shows %d of %d refs; pass the ref to clone one that is not shown\n", len(req.Items), len(req.Items)+dropped)
		}
		id, perr := a.Ctx.Pick(req)
		switch {
		case errors.Is(perr, addonsdk.ErrCancelled):
			a.errSub("clone", "cancelled; nothing was cloned\n")
			return "", "", exitCancelled
		case errors.Is(perr, addonsdk.ErrNoTTY):
			return "", "", protocol.PickExitNoTTY
		case perr != nil:
			a.errRepo("%v\n", perr)
			return "", "", 1
		}
		ref = strings.TrimPrefix(strings.TrimPrefix(id, "refs/heads/"), "refs/tags/")
		if !safeRef(ref) {
			a.errRepo("the picker returned an unusable ref\n")
			return "", "", 1
		}
	}
	// A name that is both a branch and a tag is a branch, which is what
	// `git clone --branch` checks out.
	refType, err = typeFromLsRemote(rr.Raw, ref)
	if err != nil {
		a.errRepo("ref %q is neither a branch nor a tag on %s\n", matcher.Sanitize(ref), shown)
		return "", "", 1
	}
	return ref, refType, 0
}

// checkCloneArgs rejects arguments that must never reach git or the file system
// (T-02-19, T-02-20): an option-looking url or ref, control characters, a bad
// alias, a --dir that is not one visible path component.
func (a *App) checkCloneArgs(url, ref string, refGiven bool, alias, dir, project, version string) int {
	bad := func(format string, args ...any) int {
		a.errSub("clone", format+"\n", args...)
		return 2
	}
	checks := []struct{ name, val string }{{"url", url}}
	if refGiven {
		checks = append(checks, struct{ name, val string }{"ref", ref})
	}
	for _, v := range checks {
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

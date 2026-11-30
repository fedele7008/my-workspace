package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/embedded"
	"my-workspace/internal/formrun"
	"my-workspace/internal/install"
	"my-workspace/internal/matcher"
	"my-workspace/internal/rchook"
	"my-workspace/pkg/protocol"
)

func init() { addCommand(newInstallCmd) }

// noEmbeddedMsg and noEmbeddedHint are the refusal of a dev build asked to
// install add-ons, one 80-column line each.
const (
	noEmbeddedMsg  = "this my-workspace build has no embedded add-ons (dev build)"
	noEmbeddedHint = "my-workspace: use a release binary to install add-ons"
	// noEmbeddedFromHint is the hint when add-ons were named: a source works too.
	noEmbeddedFromHint = "my-workspace: use a release binary, or pass --from SRC to download them"
)

// Seams for tests: the embedded payload's index and the embedded-or-download
// choice. A dev build embeds nothing, so unit tests stand in a payload here.
var (
	embeddedIndex = embedded.Index
	obtainAddon   = install.Obtain
)

// installOpts are the flags of `my-workspace install`. addonsGiven tells an
// explicit --addons (even "none") from no flag at all.
type installOpts struct {
	prefix, addons, from, shells string
	noHook, yes                  bool
	shadows                      []string
	addonsGiven                  bool
}

// newInstallCmd is `my-workspace install`: the core copies itself into
// <prefix>/bin, places the chosen add-ons (the copies it carries, or a
// verified download when it carries none of that version), records everything
// in installed.yaml, enables the add-ons and offers the shell hook (D-01, D-06,
// D-07, D-08, D-10, D-18). Re-running it repairs, upgrades or downgrades in
// place. Every human message goes to stderr.
func newInstallCmd() *cobra.Command {
	var (
		o      installOpts
		addons []string
	)
	cmd := &cobra.Command{
		Use:   "install [--prefix DIR] [--addons a,b|all|none] [--from SRC] [--shell bash,zsh,fish] [--no-hook] [--yes] [--allow-shadow ID]...",
		Short: "Install this my-workspace binary and its add-ons",
		Long: "Copy this binary to ~/.local/bin/my-workspace (or <prefix>/bin), place the\n" +
			"chosen add-ons in ~/.local/lib/my-workspace/addons (MW_ADDON_DIR wins; with\n" +
			"--prefix, <prefix>/lib/my-workspace/addons), record what was installed in\n" +
			"installed.yaml, enable the add-ons and offer the shell hook. The add-ons come\n" +
			"from the binary itself, so no network is needed. Running it again repairs or\n" +
			"upgrades in place; an older binary asks first (--yes without a terminal).\n" +
			"Without --addons a re-install keeps the installed add-ons (with no record,\n" +
			"as under sudo, those already in the add-on dir), a first install on\n" +
			"a terminal asks which ones, and without a terminal installs the core only.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.addonsGiven = cmd.Flags().Changed("addons")
			o.addons = strings.Join(addons, ",")
			return runInstall(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.prefix, "prefix", "", "install under DIR (an absolute path) instead of ~/.local")
	f.StringSliceVar(&addons, "addons", nil, "add-ons to install: a,b or all or none")
	f.StringVar(&o.from, "from", "", "where to download add-ons this binary does not carry (URL, folder or .tar.gz)")
	f.StringVar(&o.shells, "shell", "", "shells to hook, comma separated (default: $SHELL and every shell with an rc file)")
	f.BoolVar(&o.noHook, "no-hook", false, "do not offer the shell hook")
	f.BoolVar(&o.yes, "yes", false, "answer yes to every question")
	f.StringArrayVar(&o.shadows, "allow-shadow", nil, "let the add-on command with this id hide a command of the same name (repeatable)")
	return cmd
}

// parseInstallShells splits the --shell value into shells, keeping their order and
// dropping repeats. An unknown shell is a usage error.
func parseInstallShells(raw string) ([]dialect.Shell, error) {
	var out []dialect.Shell
	seen := map[dialect.Shell]bool{}
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		sh, err := dialect.Parse(s)
		if err != nil {
			return nil, usageErrorf("--shell: %v", err)
		}
		if !seen[sh] {
			seen[sh] = true
			out = append(out, sh)
		}
	}
	return out, nil
}

// change is one component's version change, for the status lines and the
// downgrade question.
type change struct {
	label, old, new, action, path string
}

// line is the status line of c: `core 9.9.8 -> 9.9.9 (upgrade) at ~/...`, or
// `core 9.9.9 (new) at ~/...` for a first install.
func (c change) line(home string) string {
	at := tildePath(c.path, home)
	if c.action == "new" {
		return fmt.Sprintf("%s %s (new) at %s", c.label, matcher.Sanitize(c.new), matcher.Sanitize(at))
	}
	old := c.old
	if old == "" {
		old = "unknown"
	}
	return fmt.Sprintf("%s %s -> %s (%s) at %s", c.label, matcher.Sanitize(old), matcher.Sanitize(c.new), c.action, matcher.Sanitize(at))
}

// versionAction names the step from old to new: new (nothing there), replace
// (a version that is not a release version on either side, or unknown),
// repair, upgrade or downgrade. Compare's "unknown" is never a downgrade.
func versionAction(exists bool, old, new string) string {
	if !exists {
		return "new"
	}
	if old == "" {
		return "replace"
	}
	c, ok := install.Compare(new, old)
	switch {
	case !ok:
		return "replace"
	case c == 0:
		return "repair"
	case c > 0:
		return "upgrade"
	}
	return "downgrade"
}

// coreChange is what installing this core does to the one at the layout's core
// path: the recorded version when the record describes that path, else the
// answer of the file there (`<core> version`), else nothing there.
func (e *installEnv) coreChange(rec install.Record, exe string) change {
	c := change{label: "core", new: Version, path: e.layout.CorePath}
	exists := false
	if rec.Core != nil && rec.Core.Version != "" && (rec.Core.Path == "" || rec.Core.Path == e.layout.CorePath) {
		exists, c.old = true, rec.Core.Version
	} else if fi, err := os.Stat(e.layout.CorePath); err == nil && fi.Mode().IsRegular() {
		exists = true
		if self, err := os.Stat(exe); err == nil && os.SameFile(self, fi) {
			c.old = Version
		} else if v, ok := install.ExistingCoreVersion(e.layout.CorePath); ok {
			c.old = v
		}
	}
	c.action = versionAction(exists, c.old, c.new)
	return c
}

// addonChange is what placing add-on name does: the recorded version, else a
// file already there of unknown version, else nothing there. The new version is
// the embedded copy's, else the core's (what Obtain will fetch).
func (e *installEnv) addonChange(rec install.Record, name string) change {
	c := change{label: "add-on " + name, new: Version, path: e.layout.AddonPath(name)}
	entries, _, _ := embeddedIndex()
	for _, en := range entries {
		if en.Name == name {
			c.new = en.Version
		}
	}
	exists := false
	if a, ok := rec.Addons[name]; ok && a.Version != "" {
		exists, c.old = true, a.Version
	} else if _, err := os.Lstat(c.path); err == nil {
		exists = true
	}
	c.action = versionAction(exists, c.old, c.new)
	return c
}

// coreSource is what the record says the core came from: the cleaned --from or
// MW_INSTALL_SOURCE (install.sh sets it) when one was given, else self.
func coreSource(from string) string {
	if from != "" {
		return install.CleanSource(from)
	}
	if v := os.Getenv(install.EnvInstallSource); v != "" {
		return install.CleanSource(v)
	}
	return install.SourceSelf
}

func runInstall(cmd *cobra.Command, o installOpts) error {
	// Every human message goes to stderr, the enable listing included: stdout
	// stays empty for scripts.
	cmd.SetOut(cmd.ErrOrStderr())
	shells, err := parseInstallShells(o.shells)
	if err != nil {
		return err
	}
	e, err := openInstallEnv(cmd, o.prefix)
	if err != nil {
		return err
	}
	if o.prefix == "" {
		if err := e.refuseRootInUserHome("pass --prefix /usr/local, or run without sudo"); err != nil {
			return err
		}
	}
	exe, err := resolveCorePath()
	if err != nil {
		return e.fail(1, "%v", err)
	}
	rec := install.Record{Schema: install.RecordSchema}
	if !e.root {
		// Root's state dir is not the user's: under root the record is neither
		// read nor written.
		if rec, err = install.LoadRecord(e.dirs.State); err != nil {
			return e.fail(1, "%v", err)
		}
	}
	names, err := e.addonSet(o, rec)
	if err != nil {
		return err
	}

	// The downgrade gate runs before anything is written (D-07).
	coreCh := e.coreChange(rec, exe)
	var downs []change
	if coreCh.action == "downgrade" {
		downs = append(downs, coreCh)
	}
	for _, n := range names {
		if c := e.addonChange(rec, n); c.action == "downgrade" {
			downs = append(downs, c)
		}
	}
	if len(downs) > 0 && !o.yes {
		for _, d := range downs {
			fmt.Fprintf(e.stderr, "downgrade: %s %s -> %s\n", d.label, matcher.Sanitize(d.old), matcher.Sanitize(d.new))
		}
		ok, haveTTY := confirmInstall("Install the older versions above? [y/N] ")
		switch {
		case !haveTTY:
			return exitNeedsYes(e.stderr, "a downgrade needs --yes without a terminal; nothing was changed")
		case !ok:
			return e.fail(1, "nothing was changed")
		}
	}

	home := os.Getenv("HOME")
	now := time.Now().UTC()
	failed := false
	placed := map[string]install.Component{}
	manifests := map[string]protocol.Manifest{}
	var order []string
	interrupted := false
	err = e.lock(func() error {
		// Signals are caught only while the files are placed (not while waiting
		// for the lock, nor for the questions asked later), so Ctrl-C and
		// SIGTERM keep their default effect there.
		stop := e.notify()
		defer func() {
			interrupted = e.interrupted()
			stop()
		}()
		if e.interrupted() {
			return e.failInterrupted()
		}
		core, err := install.InstallCore(exe, e.layout)
		if err != nil {
			return e.fail(1, "%v", err)
		}
		core.Version, core.InstalledAt, core.Source = Version, now, coreSource(o.from)
		fmt.Fprintln(e.stderr, coreCh.line(home))
		for _, n := range names {
			if e.interrupted() {
				break
			}
			ch := e.addonChange(rec, n)
			c, m, err := e.placeAddon(n, o.from)
			if err != nil {
				if e.interrupted() {
					break
				}
				failed = true
				fmt.Fprintf(e.stderr, "my-workspace: add-on %s: %s\n", n, matcher.Sanitize(err.Error()))
				continue
			}
			c.InstalledAt = now
			placed[n], manifests[n] = c, m
			order = append(order, n)
			ch.new = c.Version
			ch.action = versionAction(ch.action != "new", ch.old, ch.new)
			fmt.Fprintln(e.stderr, ch.line(home))
		}
		if e.root {
			return nil
		}
		// The one record write, under the whole-operation lock and through the
		// locked read-modify-write (Plans 09 and 10 share installed.yaml).
		if err := install.UpdateRecord(e.dirs.State, func(r *install.Record) error {
			c := core
			r.Core = &c
			if len(placed) > 0 && r.Addons == nil {
				r.Addons = map[string]install.Component{}
			}
			for n, c := range placed {
				r.Addons[n] = c
			}
			return nil
		}); err != nil {
			return e.fail(1, "write the install record: %v", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if interrupted {
		return e.failInterrupted()
	}

	if e.root {
		e.pathAdvice()
		e.rootFollowUp(order)
		return installStatus(failed)
	}

	// Enable through the one enable path; a refusal leaves the add-on
	// installed and makes the exit 1 (adopted A8). On a terminal without --yes
	// it is the guided enable, so shadow questions are asked there.
	used := map[string]bool{}
	for _, n := range order {
		sh := shadowsFor(manifests[n], o.shadows)
		for _, id := range sh {
			used[id] = true
		}
		ok, err := installEnable(e, n, o.yes, sh)
		if err != nil {
			return err
		}
		if !ok {
			failed = true
		}
	}
	for _, id := range o.shadows {
		if !used[id] {
			fmt.Fprintf(e.stderr, "my-workspace: --allow-shadow %s matches no installed add-on\n", matcher.Sanitize(id))
		}
	}

	if !o.noHook {
		if !e.offerHook(installHookShells(shells, os.Getenv), o.yes) {
			failed = true
		}
	}
	e.pathAdvice()
	fmt.Fprintln(e.stderr, "open a new terminal (or run exec $SHELL) to get the new functions")
	return installStatus(failed)
}

// installEnable is (*installEnv).enable behind a seam, so a test can see
// which shadows reach which add-on.
var installEnable = func(e *installEnv, name string, yes bool, shadows []string) (bool, error) {
	return e.enable(name, yes, shadows)
}

// shadowsFor keeps the --allow-shadow ids that name a command of the add-on
// with manifest m (a command id, or a wrapped command's original), so each id
// reaches only the add-on that has it.
func shadowsFor(m protocol.Manifest, ids []string) []string {
	known := map[string]bool{}
	for _, c := range m.Commands {
		known[c.ID] = true
	}
	for _, w := range m.Wraps {
		known[w.Command+originalSuffix] = true
	}
	var out []string
	for _, id := range ids {
		if known[id] && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// installHookShells is the shells the install offers the hook to: the --shell
// list, else the shell $SHELL names plus every shell whose rc file exists, in
// bash, zsh, fish order.
func installHookShells(given []dialect.Shell, getenv func(string) string) []dialect.Shell {
	if len(given) > 0 {
		return given
	}
	want := map[dialect.Shell]bool{}
	if sh, err := dialect.Parse(filepath.Base(getenv("SHELL"))); err == nil {
		want[sh] = true
	}
	var out []dialect.Shell
	for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
		if !want[sh] {
			if p, err := rchook.TargetFor(sh, getenv); err == nil {
				if _, err := os.Stat(p); err == nil {
					want[sh] = true
				}
			}
		}
		if want[sh] {
			out = append(out, sh)
		}
	}
	return out
}

// initLine is the init line of the hook block for sh calling ref.
func initLine(sh dialect.Shell, ref string) string {
	lines := strings.Split(rchook.Block(sh, ref), "\n")
	if len(lines) < 3 {
		return ""
	}
	return lines[2]
}

// offerHook offers the hook for the installed core (never the copy install
// runs from) in the rc file of every shell in shells (D-08): with --yes it is
// written; on a terminal the change is shown and one y/N decides; without a
// terminal only the line to add is printed, and the exit status is not
// affected (unlike `hook install`). It reports false when a shell could not be
// planned or a write failed.
func (e *installEnv) offerHook(shells []dialect.Shell, yes bool) bool {
	if len(shells) == 0 {
		fmt.Fprintln(e.stderr, "hook: no shell found; add it later with: my-workspace hook install bash")
		return true
	}
	plans, failed := planHooks(e.stderr, shells, e.layout.CorePath, false)
	home := os.Getenv("HOME")
	var changing []rchook.Plan
	for _, p := range plans {
		switch {
		case p.Action.Changes():
			changing = append(changing, p)
		case p.Action == rchook.Unmanaged:
			rchook.Preview(e.stderr, p, home)
		}
	}
	if len(changing) == 0 {
		if len(plans) > 0 {
			fmt.Fprintln(e.stderr, "hook: already installed")
		}
		return !failed
	}
	apply := yes
	if !yes {
		if !installHasTTY() {
			for _, p := range changing {
				ref, err := rchook.CoreRef(p.Shell, e.layout.CorePath, os.Getenv)
				if err != nil {
					fmt.Fprintf(e.stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
					failed = true
					continue
				}
				fmt.Fprintf(e.stderr, "add this line to %s:\n  %s\n", matcher.Sanitize(tildePath(p.Path, home)), initLine(p.Shell, ref))
			}
			fmt.Fprintln(e.stderr, "or run: my-workspace hook install")
			return !failed
		}
		for _, p := range changing {
			rchook.Preview(e.stderr, p, home)
		}
		ok, haveTTY := confirmInstall("Add the my-workspace hook to these files? [y/N] ")
		apply = ok && haveTTY
		if !apply {
			fmt.Fprintln(e.stderr, "hook: not added; add it later with: my-workspace hook install")
		}
	}
	if apply {
		if err := applyHooks(e.stderr, e.dirs.State, changing, false); err != nil {
			fmt.Fprintf(e.stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
			return false
		}
	}
	return !failed
}

// installHasTTY reports whether a terminal can be opened for a question.
func installHasTTY() bool {
	tty, err := openInstallTTY()
	if err != nil || tty == nil {
		return false
	}
	_ = tty.Close()
	return true
}

// pathAdvice prints the exact line that puts the layout's bin dir on PATH for
// the user's shell ($SHELL, else bash) when PATH does not hold it.
func (e *installEnv) pathAdvice() {
	if install.OnPath(e.layout.BinDir, os.Getenv("PATH")) {
		return
	}
	sh, err := dialect.Parse(filepath.Base(os.Getenv("SHELL")))
	if err != nil {
		sh = dialect.Bash
	}
	home := os.Getenv("HOME")
	line := install.PathLine(sh, e.layout.BinDir, home)
	if line == "" {
		return
	}
	where := "your shell's rc file"
	if !e.root {
		if rc, err := rchook.TargetFor(sh, os.Getenv); err == nil {
			where = tildePath(rc, home)
		}
	}
	fmt.Fprintf(e.stderr, "%s is not on PATH; add this line to %s:\n  %s\n",
		matcher.Sanitize(tildePath(e.layout.BinDir, home)), matcher.Sanitize(where), line)
}

// installStatus is the exit of a finished install: 1 when something was left
// undone (an add-on not placed or not enabled), else success.
func installStatus(failed bool) error {
	if failed {
		return &exitError{code: 1}
	}
	return nil
}

// rootFollowUp tells a root run what its user still has to do: nothing was
// written in any home (no enable, hook or record), because root's HOME is not
// the user's (research Pitfall 7).
func (e *installEnv) rootFollowUp(names []string) {
	fmt.Fprintln(e.stderr, "running as root: installed files only; as your own user run:")
	for _, n := range names {
		fmt.Fprintf(e.stderr, "  my-workspace addons enable %s\n", matcher.Sanitize(n))
	}
	fmt.Fprintln(e.stderr, "  my-workspace hook install")
}

// placeAddon obtains add-on name at the core's version (the embedded copy when
// it is that version, else a verified download from the install source) and
// puts it in place; see placeAddonVersion (addons_install.go).
func (e *installEnv) placeAddon(name, from string) (install.Component, protocol.Manifest, error) {
	return e.placeAddonVersion(name, "", from)
}

// addonSet is the add-ons an install places (adopted open question 1):
//
//   - --addons as given (a,b, all or none); every name checked, and a name this
//     build does not carry needs an install source to download it from;
//   - no flag on a re-install (a record exists): the installed set;
//   - no flag on a first install with a terminal: the multi-select of the
//     embedded add-ons (with --yes no form: its default selection);
//   - no flag on a first install without a terminal: none, with a hint.
//
// Nothing is written here.
func (e *installEnv) addonSet(o installOpts, rec install.Record) ([]string, error) {
	entries, _, have := embeddedIndex()
	have = have && len(entries) > 0
	var embeddedNames []string
	carried := map[string]bool{}
	for _, en := range entries {
		embeddedNames = append(embeddedNames, en.Name)
		carried[en.Name] = true
	}
	noEmbedded := func(hint string) error {
		err := e.fail(1, noEmbeddedMsg)
		fmt.Fprintln(e.stderr, hint)
		return err
	}

	if o.addonsGiven {
		switch v := strings.TrimSpace(o.addons); v {
		case "", "none":
			return nil, nil
		case "all":
			if !have {
				return nil, noEmbedded(noEmbeddedHint)
			}
			return embeddedNames, nil
		}
		names, err := installNames([]string{o.addons})
		if err != nil {
			return nil, err
		}
		// What this build does not carry is downloaded, so it needs a source:
		// --from, MW_INSTALL_SOURCE, core.install_source or the built-in one.
		for _, n := range names {
			if carried[n] {
				continue
			}
			_, origin, err := install.ResolveSource(o.from, os.Getenv(install.EnvInstallSource), e.cfg.Core.InstallSource)
			switch {
			case !have && devCore():
				// A development core cannot say which add-on version it goes
				// with (Obtain would refuse after the core was already copied).
				return nil, noEmbedded(noEmbeddedHint)
			case err != nil && !have:
				return nil, noEmbedded(noEmbeddedFromHint)
			case err != nil:
				return nil, e.fail(1, "add-on %s is not embedded in this build; pass --from to download it", n)
			case origin == install.OriginDefault:
				fmt.Fprintf(e.stderr, "add-on %s is not in this build: fetched from the built-in source\n", matcher.Sanitize(n))
			}
		}
		return names, nil
	}

	// A re-install keeps what is installed: what the record says, else (root
	// writes no record, a hand install has none) the add-ons already in the
	// add-on dir, or a core already at the target (B-WR-03).
	kept := e.keptAddons(rec, carried)
	if rec.Core != nil || len(rec.Addons) > 0 || len(kept) > 0 || coreFile(e.layout.CorePath) {
		if !have && len(kept) > 0 {
			fmt.Fprintf(e.stderr, "add-ons left as they are (this build carries none): %s\n",
				matcher.Sanitize(strings.Join(kept, ", ")))
			return nil, nil
		}
		return kept, nil
	}

	if !have {
		return nil, nil
	}
	tty, err := openInstallTTY()
	if err != nil || tty == nil {
		fmt.Fprintf(e.stderr, "add add-ons with: my-workspace addons install <name> (available: %s)\n",
			matcher.Sanitize(strings.Join(embeddedNames, ", ")))
		return nil, nil
	}
	defer tty.Close()
	if o.yes {
		// --yes answers every question: the form's own defaults, no form.
		pre := preselectAddons(entries)
		var got []string
		for _, en := range entries {
			if pre[en.Name] {
				got = append(got, en.Name)
			}
		}
		if len(got) == 0 {
			fmt.Fprintln(e.stderr, "add-ons chosen by --yes: none (their commands are not on PATH)")
			fmt.Fprintln(e.stderr, "add some with: my-workspace addons install <name>")
			return nil, nil
		}
		fmt.Fprintf(e.stderr, "add-ons chosen by --yes: %s\n", matcher.Sanitize(strings.Join(got, ", ")))
		return got, nil
	}
	got, err := chooseAddons(tty, entries, preselectAddons(entries))
	if errors.Is(err, formrun.ErrFormCancelled) {
		return nil, e.fail(1, "nothing was installed")
	}
	if err != nil {
		return nil, e.fail(1, "add-on form: %v", err)
	}
	return got, nil
}

// keptAddons are the add-ons a re-install places again, sorted: the recorded
// ones; with no record at all, the add-ons already in the layout's add-on dir as
// plain files that this build carries (a symlink there is the user's own, and a
// file this build cannot supply is left as it is).
func (e *installEnv) keptAddons(rec install.Record, carried map[string]bool) []string {
	var kept []string
	switch {
	case rec.Core != nil || len(rec.Addons) > 0:
		for n := range rec.Addons {
			if config.ValidAddonName(n) {
				kept = append(kept, n)
			}
		}
	default:
		for _, f := range install.Inventory([]string{e.layout.AddonDir}) {
			if fi, err := os.Lstat(f.Path); err == nil && fi.Mode().IsRegular() && carried[f.Name] {
				kept = append(kept, f.Name)
			}
		}
	}
	sort.Strings(kept)
	return kept
}

// devCore reports whether this core's version is not a release version.
func devCore() bool {
	_, ok := install.Compare(Version, Version)
	return !ok
}

// installNames splits, checks and de-duplicates the --addons values, keeping
// their order. Whether this build carries them is checked by the caller.
func installNames(raw []string) ([]string, error) {
	var names []string
	seen := map[string]bool{}
	for _, r := range raw {
		for _, n := range strings.Split(r, ",") {
			n = strings.TrimSpace(n)
			if n == "" {
				continue
			}
			if !config.ValidAddonName(n) {
				return nil, usageErrorf("%q is not a valid add-on name (lower-case letters, digits and -, a letter first)", matcher.Sanitize(n))
			}
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	return names, nil
}

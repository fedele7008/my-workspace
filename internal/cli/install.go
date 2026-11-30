package cli

import (
	"errors"
	"fmt"
	"os"
	"runtime"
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
	"my-workspace/pkg/protocol"
)

func init() { addCommand(newInstallCmd) }

// noEmbeddedMsg and noEmbeddedHint are the refusal of a dev build asked to
// install add-ons, one 80-column line each.
const (
	noEmbeddedMsg  = "this my-workspace build has no embedded add-ons (dev build)"
	noEmbeddedHint = "my-workspace: use a release binary to install add-ons"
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
			"Without --addons a re-install keeps the installed add-ons, a first install on\n" +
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
	err = e.lock(func() error {
		core, err := install.InstallCore(exe, e.layout)
		if err != nil {
			return e.fail(1, "%v", err)
		}
		core.Version, core.InstalledAt, core.Source = Version, now, coreSource(o.from)
		fmt.Fprintln(e.stderr, coreCh.line(home))
		for _, n := range names {
			ch := e.addonChange(rec, n)
			c, m, err := e.placeAddon(n, o.from)
			if err != nil {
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

	if e.root {
		e.rootFollowUp(order)
		return installStatus(failed)
	}

	for _, n := range order {
		ok, err := e.enable(n, o.yes, nil)
		if err != nil {
			return err
		}
		if !ok {
			failed = true
		}
	}
	_ = shells
	_ = manifests
	return installStatus(failed)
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

// placeAddon obtains add-on name (the embedded copy when it is this core's
// version, else a verified download from the install source) and puts it in
// place through the checked staging of PlaceAddon. The manifest the add-on
// reported while it was checked is returned too.
func (e *installEnv) placeAddon(name, from string) (install.Component, protocol.Manifest, error) {
	o, err := obtainAddon(install.ObtainRequest{
		Name:        name,
		CoreVersion: Version,
		Arch:        runtime.GOARCH,
		StageDir:    e.layout.AddonDir,
		Source:      e.source(from, Version),
	})
	if err != nil {
		return install.Component{}, protocol.Manifest{}, err
	}
	if o.Cleanup != nil {
		defer o.Cleanup()
	}
	var m protocol.Manifest
	check := e.check(name)
	c, err := install.PlaceAddon(install.PlaceRequest{
		Name:    name,
		Open:    o.Open,
		WantSHA: o.SHA256,
		Layout:  e.layout,
		Check: func(path string) (protocol.Manifest, error) {
			got, err := check(path)
			m = got
			return got, err
		},
		WantVersion: o.Version,
		Source:      o.Source,
	})
	return c, m, err
}

// addonSet is the add-ons an install places (adopted open question 1):
//
//   - --addons as given (a,b, all or none); every name checked, and a name this
//     build does not carry needs an install source to download it from;
//   - no flag on a re-install (a record exists): the installed set;
//   - no flag on a first install with a terminal: the multi-select of the
//     embedded add-ons;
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
	noEmbedded := func() error {
		err := e.fail(1, noEmbeddedMsg)
		fmt.Fprintln(e.stderr, noEmbeddedHint)
		return err
	}

	if o.addonsGiven {
		switch v := strings.TrimSpace(o.addons); v {
		case "", "none":
			return nil, nil
		case "all":
			if !have {
				return nil, noEmbedded()
			}
			return embeddedNames, nil
		}
		names, err := installNames([]string{o.addons})
		if err != nil {
			return nil, err
		}
		if len(names) > 0 && !have {
			return nil, noEmbedded()
		}
		for _, n := range names {
			if carried[n] {
				continue
			}
			if _, _, err := install.ResolveSource(o.from, os.Getenv(install.EnvInstallSource), e.cfg.Core.InstallSource); err != nil {
				return nil, e.fail(1, "add-on %s is not embedded in this build; pass --from to download it", n)
			}
		}
		return names, nil
	}

	if rec.Core != nil || len(rec.Addons) > 0 {
		kept := make([]string, 0, len(rec.Addons))
		for n := range rec.Addons {
			if config.ValidAddonName(n) {
				kept = append(kept, n)
			}
		}
		sort.Strings(kept)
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
	got, err := chooseAddons(tty, entries, preselectAddons(entries))
	if errors.Is(err, formrun.ErrFormCancelled) {
		return nil, e.fail(1, "nothing was installed")
	}
	if err != nil {
		return nil, e.fail(1, "add-on form: %v", err)
	}
	return got, nil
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

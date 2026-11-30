package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/config"
	"my-workspace/internal/embedded"
	"my-workspace/internal/install"
	"my-workspace/internal/matcher"
	"my-workspace/internal/picker"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// chooseInstallAddon asks which add-on to install with the core's picker on
// tty and returns the picked item's ID. It returns addonsdk.ErrCancelled for
// Esc or Ctrl-C. req is already Sanitized. Tests replace it.
var chooseInstallAddon = func(tty *os.File, req protocol.PickRequest) (string, error) {
	return picker.RunWith(req, tty, os.Environ(), pickerOptions(loadPickUI(), os.Getenv))
}

// addonWant is one `addons install` argument: an add-on name and the version
// asked for ("" means the core's own).
type addonWant struct{ name, version string }

// newAddonsInstallCmd is `addons install [name[@version]...]` (D-10, D-12,
// D-13): each add-on comes from the copy this binary carries when that is the
// wanted version, else from the install source, verified against the
// release's checksums; it is placed, recorded in installed.yaml and enabled.
func newAddonsInstallCmd() *cobra.Command {
	var (
		from    string
		yes     bool
		shadows []string
	)
	cmd := &cobra.Command{
		Use:   "install [name[@version]...] [--from SRC] [--yes] [--allow-shadow ID]...",
		Short: "Install add-ons and enable them",
		Long: "Install add-ons into the add-on dir, record them in installed.yaml and enable\n" +
			"them. An add-on at this binary's version comes from the copy the binary\n" +
			"carries, so no network is needed. name@version asks for another version: it is\n" +
			"downloaded from the install source (--from, else MW_INSTALL_SOURCE, else\n" +
			"core.install_source in config.yaml, else the built-in source), checked against\n" +
			"the release's checksums.txt, and refused when its add-on protocol does not\n" +
			"work with this my-workspace.\n\n" +
			"With no name, a picker on the terminal lists the add-ons this binary carries\n" +
			"that are not installed. Without a terminal they are listed on stderr and the\n" +
			"command exits 75. An add-on that cannot be enabled (its wrapped command is not\n" +
			"on PATH, say) stays installed and the command exits 1.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAddonsInstall(cmd, args, from, yes, shadows)
		},
	}
	f := cmd.Flags()
	f.StringVar(&from, "from", "", "where to download add-ons this binary does not carry (URL, folder or .tar.gz)")
	f.BoolVar(&yes, "yes", false, "answer yes to every question")
	f.StringArrayVar(&shadows, "allow-shadow", nil, "let the add-on command with this id hide a command of the same name (repeatable)")
	return cmd
}

// parseAddonArgs checks and de-duplicates the name[@version] arguments,
// keeping their order. A bad name or version, or one add-on asked for at two
// versions, is a usage error.
func parseAddonArgs(args []string) ([]addonWant, error) {
	var out []addonWant
	at := map[string]int{}
	for _, a := range args {
		name, ver, hasVer := strings.Cut(a, "@")
		if !config.ValidAddonName(name) {
			return nil, usageErrorf("%q is not a valid add-on name (lower-case letters, digits and -, a letter first)", matcher.Sanitize(name))
		}
		if hasVer && !install.VersionRE.MatchString(ver) {
			return nil, usageErrorf("%q: %q is not a valid version", matcher.Sanitize(a), matcher.Sanitize(ver))
		}
		if i, ok := at[name]; ok {
			if out[i].version != ver {
				return nil, usageErrorf("add-on %s is named twice with different versions", name)
			}
			continue
		}
		at[name] = len(out)
		out = append(out, addonWant{name: name, version: ver})
	}
	return out, nil
}

// installedAddon is an add-on `addons install` placed or found in place, with
// the manifest it reported while it was checked (haveManifest false when it
// was already installed and nothing ran).
type installedAddon struct {
	name         string
	manifest     protocol.Manifest
	haveManifest bool
}

func runAddonsInstall(cmd *cobra.Command, args []string, from string, yes bool, shadows []string) error {
	// Every human message goes to stderr, the enable listing included, like
	// `install`: stdout stays empty for scripts.
	cmd.SetOut(cmd.ErrOrStderr())
	wants, err := parseAddonArgs(args)
	if err != nil {
		return err
	}
	e, err := openInstallEnv(cmd, "")
	if err != nil {
		return err
	}
	if v := os.Getenv("MW_ADDON_DIR"); v == "" || !filepath.IsAbs(v) {
		if err := e.refuseRootInUserHome("set MW_ADDON_DIR to a shared folder, or run without sudo"); err != nil {
			return err
		}
	}
	if len(wants) == 0 {
		name, err := e.pickInstallable()
		if err != nil {
			return err
		}
		wants = []addonWant{{name: name}}
	}

	failed := false
	var done []installedAddon
	interrupted := false
	err = e.lock(func() error {
		// Signals are caught only while add-ons are placed (not while waiting
		// for the lock, nor for the questions asked later), so Ctrl-C and
		// SIGTERM keep their default effect there.
		stop := e.notify()
		defer func() {
			interrupted = e.interrupted()
			stop()
		}()
		rec := install.Record{Schema: install.RecordSchema}
		if !e.root {
			// Root's state dir is not the user's: no record under root.
			r, err := install.LoadRecord(e.dirs.State)
			if err != nil {
				return e.fail(1, "%v", err)
			}
			rec = r
		}
		placed := map[string]install.Component{}
		for _, w := range wants {
			if e.interrupted() {
				break
			}
			want := w.version
			if want == "" {
				want = Version
			}
			if !e.root && e.alreadyInstalled(rec, w.name, want) {
				fmt.Fprintf(e.stderr, "%s %s is already installed\n", w.name, matcher.Sanitize(want))
				done = append(done, installedAddon{name: w.name})
				continue
			}
			c, m, err := e.placeAddonVersion(w.name, w.version, from)
			if err != nil {
				if e.interrupted() {
					break
				}
				failed = true
				e.reportInstallFailure(w, want, err)
				continue
			}
			placed[w.name] = c
			done = append(done, installedAddon{name: w.name, manifest: m, haveManifest: true})
			fmt.Fprintf(e.stderr, "add-on %s %s installed from %s\n", w.name, matcher.Sanitize(c.Version), matcher.Sanitize(c.Source))
		}
		if e.root || len(placed) == 0 {
			return nil
		}
		// The one record write, under the whole-operation lock and through the
		// locked read-modify-write (`install` shares installed.yaml).
		if err := install.UpdateRecord(e.dirs.State, func(r *install.Record) error {
			if r.Addons == nil {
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
		// No enable under root: config.yaml is the user's (research Pitfall 7).
		if len(done) > 0 {
			fmt.Fprintln(e.stderr, "running as root: installed files only; as your own user run:")
			for _, a := range done {
				fmt.Fprintf(e.stderr, "  my-workspace addons enable %s\n", a.name)
			}
		}
		return installStatus(failed)
	}

	used := map[string]bool{}
	for _, a := range done {
		m := a.manifest
		if !a.haveManifest && len(shadows) > 0 {
			// Already in place: its command ids are needed only to route the
			// --allow-shadow ids; enable runs it for its manifest anyway.
			if got, err := e.check(a.name)(e.layout.AddonPath(a.name)); err == nil {
				m = got
			}
		}
		sh := shadowsFor(m, shadows)
		for _, id := range sh {
			used[id] = true
		}
		ok, err := installEnable(e, a.name, yes, sh)
		if err != nil {
			return err
		}
		if !ok {
			failed = true
		}
	}
	for _, id := range shadows {
		if !used[id] {
			fmt.Fprintf(e.stderr, "my-workspace: --allow-shadow %s matches no installed add-on\n", matcher.Sanitize(id))
		}
	}
	return installStatus(failed)
}

// reportInstallFailure prints why add-on w was not installed. A missing
// install source gets a second line saying where one can come from.
func (e *installEnv) reportInstallFailure(w addonWant, want string, err error) {
	if errors.Is(err, install.ErrNoSource) {
		fmt.Fprintf(e.stderr, "my-workspace: add-on %s: this build does not carry %s %s\n", w.name, w.name, matcher.Sanitize(want))
		fmt.Fprintln(e.stderr, "download it with --from SRC, MW_INSTALL_SOURCE or core.install_source")
		return
	}
	fmt.Fprintf(e.stderr, "my-workspace: add-on %s: %s\n", w.name, matcher.Sanitize(err.Error()))
}

// alreadyInstalled reports whether the record says add-on name is installed
// at version want in this layout and the file there still has the recorded
// sha256 (anything else is re-placed: a repair).
func (e *installEnv) alreadyInstalled(rec install.Record, name, want string) bool {
	c, ok := rec.Addons[name]
	p := e.layout.AddonPath(name)
	if !ok || c.Version != want || c.SHA256 == "" || (c.Path != "" && c.Path != p) {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, install.MaxBinaryBytes+1)); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == strings.ToLower(c.SHA256)
}

// placeAddonVersion obtains add-on name at version ("" means the core's: the
// embedded copy when it is that version, else a verified download from the
// install source) and puts it in place through the checked staging of
// PlaceAddon. The manifest the add-on reported while it was checked is
// returned too.
func (e *installEnv) placeAddonVersion(name, version, from string) (install.Component, protocol.Manifest, error) {
	want := version
	if want == "" {
		want = Version
	}
	o, err := obtainAddon(install.ObtainRequest{
		Name:        name,
		Version:     version,
		CoreVersion: Version,
		Arch:        runtime.GOARCH,
		StageDir:    e.layout.AddonDir,
		Source:      e.source(from, want),
		Ctx:         e.context(),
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

// installedAddons are the add-ons the record names (not under root) or a
// managed dir holds: what `addons install` does not offer again and `addons
// uninstall` offers. Directory entries only; nothing runs.
func (e *installEnv) installedAddons(rec install.Record) map[string]bool {
	out := map[string]bool{}
	for n := range rec.Addons {
		if config.ValidAddonName(n) {
			out[n] = true
		}
	}
	for _, f := range install.Inventory(e.managedFor(rec)) {
		out[f.Name] = true
	}
	return out
}

// pickInstallable is the add-on a bare `addons install` installs: the one
// picked on the terminal from the add-ons this binary carries that are not
// installed. With none it fails with 1; without a terminal it lists them on
// stderr in the picker's plain format and fails with 75; Esc or Ctrl-C is 130.
// Nothing is written on any of these paths.
func (e *installEnv) pickInstallable() (string, error) {
	entries, _, ok := embeddedIndex()
	if !ok || len(entries) == 0 {
		err := e.fail(1, noEmbeddedMsg)
		fmt.Fprintln(e.stderr, "my-workspace: name it: addons install <name>@<version> --from SRC")
		return "", err
	}
	rec := install.Record{}
	if !e.root {
		rec, _ = install.LoadRecord(e.dirs.State)
	}
	installed := e.installedAddons(rec)
	var choices []embedded.Entry
	for _, en := range entries {
		if !installed[en.Name] && config.ValidAddonName(en.Name) {
			choices = append(choices, en)
		}
	}
	if len(choices) == 0 {
		return "", e.fail(1, "every add-on this core carries is installed")
	}
	req := protocol.PickRequest{Title: "which add-on to install?", Header: []string{"add-on", "version", "summary"}}
	for _, en := range choices {
		req.Items = append(req.Items, protocol.PickItem{
			ID:     en.Name,
			Cells:  []string{en.Name, en.Version, en.Summary},
			Search: []string{en.Name, en.Summary},
		})
	}
	req = picker.Sanitized(req)
	tty, err := openInstallTTY()
	if err != nil || tty == nil {
		picker.WritePlainWith(e.stderr, req, pickerOptions(loadPickUI(), os.Getenv))
		return "", e.fail(exitNoTerminal, "no terminal to pick on; name the add-on: addons install <name>")
	}
	id, err := chooseInstallAddon(tty, req)
	tty.Close()
	if errors.Is(err, addonsdk.ErrCancelled) {
		return "", e.fail(exitInterrupted, "no add-on chosen; nothing changed")
	}
	if err != nil {
		return "", e.fail(1, "%v", err)
	}
	for _, en := range choices {
		if en.Name == id {
			return en.Name, nil
		}
	}
	return "", e.fail(1, "picker answered %q, which is not one of the add-ons", id)
}

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/install"
	"my-workspace/internal/matcher"
	"my-workspace/internal/picker"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// chooseUninstallAddon asks which add-on to uninstall with the core's picker
// on tty and returns the picked item's ID. It returns addonsdk.ErrCancelled for
// Esc or Ctrl-C. req is already Sanitized. Tests replace it.
var chooseUninstallAddon = func(tty *os.File, req protocol.PickRequest) (string, error) {
	return picker.RunWith(req, tty, os.Environ(), pickerOptions(loadPickUI(), os.Getenv))
}

// newAddonsUninstallCmd is `addons uninstall [name...]` (D-10, D-11): disable
// the add-on, remove its executable from the managed add-on dir and its
// install record entry; its settings and data stay unless --purge.
func newAddonsUninstallCmd() *cobra.Command {
	var purge, yes bool
	cmd := &cobra.Command{
		Use:   "uninstall [name...] [--purge] [--yes]",
		Short: "Uninstall add-ons, keeping their settings and data",
		Long: "Disable each add-on, remove its executable from the add-on dir and its entry\n" +
			"from installed.yaml. Its settings in config.yaml (addons.<name>, now\n" +
			"enabled: false) and its data files stay, so `addons install` brings it back\n" +
			"as it was. An add-on found only on PATH is never removed: remove it by hand.\n\n" +
			"--purge also deletes the data files the add-on declares (inside the config\n" +
			"dir only). It lists them and asks y/N on the terminal; without a terminal it\n" +
			"needs --yes, else it exits 2 before anything changes.\n\n" +
			"With no name, a picker on the terminal lists the installed add-ons. Without a\n" +
			"terminal they are listed on stderr and the command exits 75.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAddonsUninstall(cmd, args, purge, yes)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&purge, "purge", false, "also delete the data files the add-on declares")
	f.BoolVar(&yes, "yes", false, "answer yes to every question")
	return cmd
}

// uninstallTarget is one add-on to uninstall and the files --purge deletes.
type uninstallTarget struct {
	name  string
	purge []string // absolute paths inside the config dir, regular files
}

func runAddonsUninstall(cmd *cobra.Command, args []string, purge, yes bool) error {
	cmd.SetOut(cmd.ErrOrStderr())
	var names []string
	seen := map[string]bool{}
	for _, n := range args {
		if !config.ValidAddonName(n) {
			return usageErrorf("%q is not a valid add-on name (lower-case letters, digits and -, a letter first)", matcher.Sanitize(n))
		}
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	e, err := openInstallEnv(cmd, "")
	if err != nil {
		return err
	}
	rec := install.Record{Schema: install.RecordSchema}
	if !e.root {
		if rec, err = install.LoadRecord(e.dirs.State); err != nil {
			return e.fail(1, "%v", err)
		}
	}
	if len(names) == 0 {
		n, err := e.pickInstalled(rec)
		if err != nil {
			return err
		}
		names = []string{n}
	}

	// Every name is checked, and the purge consent given, before anything
	// changes (T-04.2-29, T-04.2-30).
	var targets []uninstallTarget
	for _, n := range names {
		path := managedAddonPath(n, e.managedFor(rec, n))
		_, recorded := rec.Addons[n]
		if path == "" && !recorded {
			if exe, err := addon.Resolve(n, e.dirs, os.Getenv("PATH")); err == nil {
				err := e.fail(1, "add-on %s is not managed by my-workspace; remove it by hand:", n)
				fmt.Fprintf(e.stderr, "  %s\n", matcher.Sanitize(exe))
				return err
			}
			return e.fail(1, "add-on %s is not installed", n)
		}
		t := uninstallTarget{name: n}
		if purge {
			t.purge = e.purgeList(n, path)
		}
		targets = append(targets, t)
	}
	if purge && !yes {
		home := os.Getenv("HOME")
		var all []string
		for _, t := range targets {
			all = append(all, t.purge...)
		}
		if len(all) > 0 {
			fmt.Fprintln(e.stderr, "--purge deletes these files:")
			for _, p := range all {
				fmt.Fprintf(e.stderr, "  %s\n", matcher.Sanitize(tildePath(p, home)))
			}
			ok, haveTTY := confirmInstall("Delete these files? [y/N] ")
			switch {
			case !haveTTY:
				return exitNeedsYes(e.stderr, "--purge needs --yes without a terminal; nothing was changed")
			case !ok:
				return e.fail(1, "nothing was changed")
			}
		}
	}

	failed := false
	var removed, dropRecord []string
	changed := false // something was removed or disabled
	home := os.Getenv("HOME")
	cfgDir := tildePath(e.dirs.Config, home)
	err = e.lock(func() error {
		for _, t := range targets {
			disabled := false
			if !e.root && e.cfg.Addons[t.name].Enabled {
				// The enable path's own write; its messages are replaced by
				// the one line below, its errors still reach stderr.
				var quiet bytes.Buffer
				cmd.SetOut(&quiet)
				derr := runAddonsDisable(cmd, t.name)
				cmd.SetOut(e.stderr)
				if derr != nil {
					failed = true
					fmt.Fprintf(e.stderr, "my-workspace: add-on %s was not disabled, so it stays installed\n", t.name)
					continue
				}
				disabled = true
				changed = true
			}
			rm := removeAddon(t.name, e.managedFor(rec, t.name))
			if rm.err != nil {
				// Some or all copies stay: the add-on is still installed, so
				// its record entry stays too (unless the file it names is gone)
				// and no data is purged.
				failed = true
				e.reportRemoval(t.name, rm)
				if disabled {
					fmt.Fprintf(e.stderr, "my-workspace: add-on %s is disabled but still installed\n", t.name)
					fmt.Fprintf(e.stderr, "enable it again with: my-workspace addons enable %s\n", t.name)
				}
				if len(rm.removed) > 0 {
					changed = true
					if rm.recordPathGone(rec, t.name) {
						dropRecord = append(dropRecord, t.name)
					}
				}
				continue
			}
			dropRecord = append(dropRecord, t.name)
			if rm.absent {
				fmt.Fprintf(e.stderr, "add-on %s: its file was already gone\n", t.name)
			} else {
				removed = append(removed, t.name)
				changed = true
			}
			for _, p := range t.purge {
				if err := e.purgeFile(p); err != nil {
					failed = true
					fmt.Fprintf(e.stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
					continue
				}
				fmt.Fprintf(e.stderr, "deleted %s\n", matcher.Sanitize(tildePath(p, home)))
			}
			// Two short lines, so each fits 80 columns whatever the dir.
			switch {
			case rm.absent:
				fmt.Fprintf(e.stderr, "add-on %s dropped from the install record\n", t.name)
			case disabled:
				fmt.Fprintf(e.stderr, "add-on %s disabled and uninstalled\n", t.name)
			default:
				fmt.Fprintf(e.stderr, "add-on %s uninstalled\n", t.name)
			}
			if purge {
				fmt.Fprintf(e.stderr, "addons.%s stays in config.yaml\n", t.name)
			} else {
				fmt.Fprintf(e.stderr, "its settings and data are kept in %s\n", matcher.Sanitize(cfgDir))
			}
		}
		if e.root || len(dropRecord) == 0 {
			return nil
		}
		if err := install.UpdateRecord(e.dirs.State, func(r *install.Record) error {
			for _, n := range dropRecord {
				delete(r.Addons, n)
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
	if e.root && len(removed) > 0 {
		fmt.Fprintln(e.stderr, "running as root: files removed only; as your own user run:")
		for _, n := range removed {
			fmt.Fprintf(e.stderr, "  my-workspace addons disable %s\n", n)
		}
	}
	if changed {
		fmt.Fprintln(e.stderr, "functions stay defined in open shells until you open a new one")
	}
	return installStatus(failed)
}

// managedAddonPath is the first managed dir's my-workspace-<name> entry (a
// file or a symlink, judged by Lstat), or "".
func managedAddonPath(name string, managed []string) string {
	for _, d := range managed {
		p := filepath.Join(d, addon.Prefix+name)
		if fi, err := os.Lstat(p); err == nil && (fi.Mode().IsRegular() || fi.Mode()&fs.ModeSymlink != 0) {
			return p
		}
	}
	return ""
}

// purgeList is the files --purge deletes for add-on name: the files its
// manifest declares (read by running the installed file once, through the
// hardened runner) that resolve inside the config dir and are regular files
// now (T-04.2-29). A declared path that escapes the config dir or is not a
// regular file is skipped with a warning; one that does not exist is skipped
// silently. A manifest that cannot be read only means there is nothing to
// purge.
func (e *installEnv) purgeList(name, path string) []string {
	if path == "" {
		fmt.Fprintf(e.stderr, "my-workspace: add-on %s: its file is gone; no data files to delete\n", name)
		return nil
	}
	m, err := e.check(name)(path)
	if err != nil {
		fmt.Fprintf(e.stderr, "my-workspace: add-on %s: cannot read its file list; nothing to delete\n", name)
		return nil
	}
	var out []string
	for _, f := range m.Files {
		abs, err := insideConfigDir(e.dirs.Config, f.Path)
		if err != nil {
			fmt.Fprintf(e.stderr, "my-workspace: %s: skipping %s: outside the config dir\n", name, matcher.Sanitize(f.Path))
			continue
		}
		fi, err := os.Lstat(abs)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			fmt.Fprintf(e.stderr, "my-workspace: %s: skipping %s: %s\n", name, matcher.Sanitize(f.Path), matcher.Sanitize(err.Error()))
			continue
		case !fi.Mode().IsRegular():
			fmt.Fprintf(e.stderr, "my-workspace: %s: skipping %s: not a regular file\n", name, matcher.Sanitize(f.Path))
			continue
		}
		out = append(out, abs)
	}
	sort.Strings(out)
	return out
}

// purgeFile deletes p when it still resolves inside the config dir and is a
// regular file (checked again right before the delete).
func (e *installEnv) purgeFile(p string) error {
	rel, err := filepath.Rel(e.dirs.Config, p)
	if err != nil {
		return fmt.Errorf("%s: not inside the config directory; kept", p)
	}
	abs, err := insideConfigDir(e.dirs.Config, rel)
	if err != nil || abs != p {
		return fmt.Errorf("%s: not inside the config directory; kept", p)
	}
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file; kept", p)
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete %s: %v", p, err)
	}
	return nil
}

// pickInstalled is the add-on a bare `addons uninstall` acts on: the one
// picked on the terminal from the installed add-ons (record or managed dir).
// With none it fails with 1; without a terminal it lists them on stderr and
// fails with 75; Esc or Ctrl-C is 130. Nothing is changed on these paths.
func (e *installEnv) pickInstalled(rec install.Record) (string, error) {
	installed := e.installedAddons(rec)
	names := make([]string, 0, len(installed))
	for n := range installed {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "", e.fail(1, "no add-on is installed")
	}
	home := os.Getenv("HOME")
	managed := e.managedFor(rec)
	req := protocol.PickRequest{Title: "which add-on to uninstall?", Header: []string{"add-on", "version", "path"}}
	for _, n := range names {
		version, where := "-", "not found"
		if c, ok := rec.Addons[n]; ok && c.Version != "" {
			version = c.Version
		}
		if p := managedAddonPath(n, managed); p != "" {
			where = tildePath(p, home)
		}
		req.Items = append(req.Items, protocol.PickItem{ID: n, Cells: []string{n, version, where}, Search: []string{n}})
	}
	req = picker.Sanitized(req)
	tty, err := openInstallTTY()
	if err != nil || tty == nil {
		picker.WritePlainWith(e.stderr, req, pickerOptions(loadPickUI(), os.Getenv))
		return "", e.fail(exitNoTerminal, "no terminal to pick on; name the add-on: addons uninstall <name>")
	}
	id, err := chooseUninstallAddon(tty, req)
	tty.Close()
	if errors.Is(err, addonsdk.ErrCancelled) {
		return "", e.fail(exitInterrupted, "no add-on chosen; nothing changed")
	}
	if err != nil {
		return "", e.fail(1, "%v", err)
	}
	if installed[id] {
		return id, nil
	}
	return "", e.fail(1, "picker answered %q, which is not one of the add-ons", id)
}

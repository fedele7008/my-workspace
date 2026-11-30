package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/install"
	"my-workspace/internal/matcher"
	"my-workspace/internal/rchook"
)

func init() { addCommand(newUninstallCmd) }

// removeCore removes the core binary, the last step of an uninstall. Removing
// a running binary works on Linux. It is a variable so a test can see that it
// runs after every other step.
var removeCore = os.Remove

// The D-17 lines: shells opened before the uninstall keep their functions, and
// the wrappers fall through to the original command once the core is gone.
// Two lines so each fits 80 columns.
const (
	uninstallShellLine1 = "open a new terminal (or run exec $SHELL) to drop the old functions;"
	uninstallShellLine2 = "the original rbt and kubectl keep working"
)

// lastGoodPrefix and lastGoodSuffix name the init snapshots in the cache dir
// (initgen: <cache>/init-last-good-<shell>.json).
const (
	lastGoodPrefix = "init-last-good-"
	lastGoodSuffix = ".json"
)

// sharedHomeDirs are folders under $HOME that other programs share; --purge
// never deletes one of them whole, whatever MW_*_DIR says.
var sharedHomeDirs = []string{".config", ".local", ".local/state", ".local/share", ".local/bin", ".local/lib", ".cache"}

// newUninstallCmd is `my-workspace uninstall` (D-14 to D-17): remove the hook
// blocks, every installed add-on, the cache entries, the install record and
// the core binary (last); config and data stay unless --purge.
func newUninstallCmd() *cobra.Command {
	var (
		prefix     string
		purge, yes bool
	)
	cmd := &cobra.Command{
		Use:   "uninstall [--prefix DIR] [--purge] [--yes]",
		Short: "Remove my-workspace, its add-ons and its shell hook",
		Long: "Remove the my-workspace block from ~/.bashrc, ~/.zshrc and fish's\n" +
			"config.fish (a backup is kept), every installed add-on, the cache entries,\n" +
			"the install record and, last, the core binary. Your config and data stay,\n" +
			"and their folder is printed. A hand-written init line is reported and left\n" +
			"alone. What will go is shown first and asked y/N on the terminal; without a\n" +
			"terminal it needs --yes, else it exits 2 before anything changes.\n\n" +
			"--purge also deletes the config folder (add-on data included) and the\n" +
			"tool's state, except the rc backups under <state>/backups. It is a second\n" +
			"y/N on the terminal and needs --yes too without one.\n\n" +
			"As root only the files under the prefix are removed; nothing in a home\n" +
			"folder is touched. The same holds for a --prefix that is not the install\n" +
			"the install record describes: only the files under it go (and a hook block\n" +
			"that calls that core by its path); hooks, cache and record stay.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUninstall(cmd, prefix, purge, yes)
		},
	}
	f := cmd.Flags()
	f.StringVar(&prefix, "prefix", "", "the prefix my-workspace was installed under (default ~/.local)")
	f.BoolVar(&purge, "purge", false, "also delete the config folder and the tool's state (rc backups kept)")
	f.BoolVar(&yes, "yes", false, "answer yes to every question")
	return cmd
}

// purgeTarget is one folder --purge deletes; keep, when set, is a path inside
// it that stays (the rc backups).
type purgeTarget struct {
	dir, what, keep string
}

// uninstallPlan is everything an uninstall removes, computed before any write.
type uninstallPlan struct {
	hooks   []rchook.Plan // the plans that change their rc file
	addons  []string      // names, sorted
	managed []string      // the dirs add-ons are removed from
	cache   []string      // existing cache entries
	record  []string      // the record file and its lock, when present
	core    string        // "" when there is no core to remove
	rec     install.Record
	// leftHooks are the shell files whose hook block could not be planned and
	// so stays.
	leftHooks []string
	purge     []purgeTarget
}

func (p uninstallPlan) empty() bool {
	return len(p.hooks) == 0 && len(p.addons) == 0 && len(p.cache) == 0 &&
		len(p.record) == 0 && p.core == "" && len(p.purge) == 0
}

func runUninstall(cmd *cobra.Command, prefix string, purge, yes bool) error {
	cmd.SetOut(cmd.ErrOrStderr())
	e, err := openInstallEnv(cmd, prefix)
	if err != nil {
		return err
	}
	home := os.Getenv("HOME")
	p, err := e.planUninstall(prefix, purge)
	if err != nil {
		return err
	}
	if p.empty() {
		if len(p.leftHooks) > 0 {
			e.reportLeftHooks(p.leftHooks, home)
			return &exitError{code: 1}
		}
		fmt.Fprintln(e.stderr, "nothing to remove: my-workspace is not installed here")
		return nil
	}
	e.printUninstallPlan(p, home)

	if !yes {
		n := len(p.addons)
		noun := "add-ons"
		if n == 1 {
			noun = "add-on"
		}
		ok, haveTTY := confirmInstall(fmt.Sprintf("Remove my-workspace and %d %s? [y/N] ", n, noun))
		switch {
		case !haveTTY && len(p.purge) > 0:
			return exitNeedsYes(e.stderr, "uninstall --purge needs --yes without a terminal; nothing was changed")
		case !haveTTY:
			return exitNeedsYes(e.stderr, "uninstall needs --yes without a terminal; nothing was changed")
		case !ok:
			return e.fail(1, "nothing was changed")
		}
		if len(p.purge) > 0 {
			if ok, _ := confirmInstall("Delete these folders? [y/N] "); !ok {
				return e.fail(1, "nothing was changed")
			}
		}
	}

	failed := false
	err = e.lock(func() error {
		// New shells stop sourcing the hook first; a failed rc write stops
		// the uninstall before anything else is removed.
		if len(p.hooks) > 0 {
			if err := applyHooks(e.stderr, e.dirs.State, p.hooks, true); err != nil {
				fmt.Fprintf(e.stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
				return e.fail(1, "the hook was not removed, so nothing else was")
			}
		}
		stays := map[string]bool{} // add-ons with a copy left on disk
		for _, n := range p.addons {
			rm := removeAddon(n, p.managed)
			switch {
			case rm.err != nil:
				failed = true
				stays[n] = true
				e.reportRemoval(n, rm)
			case rm.absent:
				fmt.Fprintf(e.stderr, "add-on %s: its file was already gone\n", n)
			default:
				fmt.Fprintf(e.stderr, "add-on %s removed\n", n)
			}
		}
		if len(p.cache) > 0 {
			ok := true
			for _, c := range p.cache {
				if err := os.RemoveAll(c); err != nil {
					ok, failed = false, true
					fmt.Fprintf(e.stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
				}
			}
			// Only an empty cache dir goes: it may be a folder the user chose.
			_ = os.Remove(e.dirs.Cache)
			if ok {
				fmt.Fprintln(e.stderr, "cache cleared")
			}
		}
		if len(p.record) > 0 {
			if keep := recordedStays(p.rec, stays); len(keep) > 0 {
				// An add-on that could not be removed is still installed: the
				// record keeps it (the core goes, so its entry does too).
				if err := install.UpdateRecord(e.dirs.State, func(r *install.Record) error {
					r.Core = nil
					for n := range r.Addons {
						if !slices.Contains(keep, n) {
							delete(r.Addons, n)
						}
					}
					return nil
				}); err != nil {
					failed = true
					fmt.Fprintf(e.stderr, "my-workspace: write the install record: %s\n", matcher.Sanitize(err.Error()))
				} else {
					fmt.Fprintf(e.stderr, "install record kept for the add-ons that stay: %s\n", matcher.Sanitize(strings.Join(keep, ", ")))
				}
			} else {
				for _, r := range p.record {
					if err := os.Remove(r); err != nil && !errors.Is(err, fs.ErrNotExist) {
						failed = true
						fmt.Fprintf(e.stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
					}
				}
				fmt.Fprintln(e.stderr, "install record removed")
			}
		}
		for _, t := range p.purge {
			if err := removeAllExcept(t.dir, t.keep); err != nil {
				failed = true
				fmt.Fprintf(e.stderr, "my-workspace: %s\n", matcher.Sanitize(err.Error()))
				continue
			}
			fmt.Fprintf(e.stderr, "deleted %s\n", matcher.Sanitize(tildePath(t.dir, home)+t.what))
		}
		if p.core != "" {
			if err := removeCore(p.core); err != nil && !errors.Is(err, fs.ErrNotExist) {
				failed = true
				fmt.Fprintf(e.stderr, "my-workspace: remove %s: %s\n", matcher.Sanitize(p.core), matcher.Sanitize(pathErrReason(err)))
			} else {
				fmt.Fprintf(e.stderr, "core removed: %s\n", matcher.Sanitize(tildePath(p.core, home)))
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	if e.root {
		fmt.Fprintf(e.stderr, "running as root: only files under %s were removed;\n", matcher.Sanitize(e.layout.Prefix))
		fmt.Fprintln(e.stderr, "hooks, config and caches in home folders were not touched")
	} else {
		if len(p.purge) == 0 {
			fmt.Fprintf(e.stderr, "kept: %s (config and data)\n", matcher.Sanitize(tildePath(e.dirs.Config, home)))
		}
		backups := filepath.Join(e.dirs.State, "backups")
		if fi, err := os.Stat(backups); err == nil && fi.IsDir() {
			fmt.Fprintf(e.stderr, "rc backups: %s\n", matcher.Sanitize(tildePath(backups, home)))
		}
	}
	if len(p.leftHooks) > 0 {
		failed = true
		e.reportLeftHooks(p.leftHooks, home)
	}
	fmt.Fprintln(e.stderr, uninstallShellLine1)
	fmt.Fprintln(e.stderr, uninstallShellLine2)
	return installStatus(failed)
}

// reportLeftHooks names the shell files that still hold the hook because their
// block could not be planned.
func (e *installEnv) reportLeftHooks(rcs []string, home string) {
	for _, rc := range rcs {
		fmt.Fprintf(e.stderr, "my-workspace: the hook is still in %s; remove it by hand\n", matcher.Sanitize(tildePath(rc, home)))
	}
}

// planUninstall computes what runUninstall removes; nothing is written. Under
// root only the core and add-ons under the prefix are planned.
func (e *installEnv) planUninstall(prefix string, purge bool) (uninstallPlan, error) {
	var p uninstallPlan
	home := os.Getenv("HOME")
	rec := install.Record{Schema: install.RecordSchema}
	if !e.root {
		r, err := install.LoadRecord(e.dirs.State)
		if err != nil {
			// The record only names paths; the adopt rule still finds the
			// files, and the record file itself is removed.
			fmt.Fprintf(e.stderr, "my-workspace: %s; going on without it\n", matcher.Sanitize(err.Error()))
		} else {
			rec = r
		}
	}

	p.rec = rec
	// A --prefix that is not where the record says the core is describes some
	// other install: only the files under that prefix are planned, never the
	// user-level hook, cache and record of the install in the record (B-WR-01).
	scoped := !e.root && prefix != "" && !(rec.Core != nil && rec.Core.Path != "" && filepath.Clean(rec.Core.Path) == e.layout.CorePath)
	if scoped {
		rec = install.Record{Schema: install.RecordSchema}
	}
	p.core = e.uninstallCore(rec, prefix)
	p.managed = install.ManagedDirs(e.layout)
	if scoped {
		// MW_ADDON_DIR is the recorded install's add-on dir, not the prefix's.
		p.managed = install.ManagedDirs(install.Layout{CorePath: e.layout.CorePath})
	}
	if p.core != "" && p.core != e.layout.CorePath {
		for _, d := range install.ManagedDirs(install.Layout{CorePath: p.core}) {
			if !containsString(p.managed, d) {
				p.managed = append(p.managed, d)
			}
		}
	}
	// Add-ons installed under another --prefix are recorded with their real
	// path; their dirs are removable too (B-CR-01).
	p.managed = managedWithRecord(p.managed, rec)
	names := map[string]bool{}
	if !e.root && !scoped {
		for n := range rec.Addons {
			if config.ValidAddonName(n) {
				names[n] = true
			}
		}
	}
	for _, f := range install.Inventory(p.managed) {
		names[f.Name] = true
	}
	for n := range names {
		p.addons = append(p.addons, n)
	}
	sort.Strings(p.addons)

	if scoped {
		e.scopedPlan(&p, purge)
		return p, nil
	}
	if e.root {
		if purge {
			fmt.Fprintln(e.stderr, "running as root: --purge does nothing (config and data are per user)")
		}
		return p, nil
	}

	plans, hookFailed := planHooks(e.stderr, []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish}, "", true)
	if hookFailed {
		// A shell file whose block cannot be planned keeps its hook. The rest is
		// still uninstalled, but the hook is reported at the end and the exit
		// is 1, never a silent success (B-WR-02).
		planned := map[dialect.Shell]bool{}
		for _, pl := range plans {
			planned[pl.Shell] = true
		}
		for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
			if planned[sh] {
				continue
			}
			if rc, err := rchook.TargetFor(sh, os.Getenv); err == nil {
				p.leftHooks = append(p.leftHooks, rc)
			}
		}
	}
	for _, pl := range plans {
		if pl.Action.Changes() {
			p.hooks = append(p.hooks, pl)
		}
		if _, act, line, err := rchook.Compute(pl.New, rchook.Block(pl.Shell, "my-workspace")); err == nil && act == rchook.Unmanaged {
			fmt.Fprintf(e.stderr, "%s: line %d runs my-workspace init by hand; left alone\n",
				matcher.Sanitize(tildePath(pl.Path, home)), line)
		}
	}

	p.cache = cacheEntries(e.dirs.Cache)
	rp := install.RecordPath(e.dirs.State)
	for _, r := range []string{rp, filepath.Join(filepath.Dir(rp), "."+filepath.Base(rp)+".lock")} {
		if _, err := os.Lstat(r); err == nil {
			p.record = append(p.record, r)
		}
	}

	if purge {
		backups := filepath.Join(e.dirs.State, "backups")
		for _, t := range []purgeTarget{
			{dir: e.dirs.Config, what: " (config and add-on data)", keep: backups},
			{dir: e.dirs.State, what: " (all but backups/)", keep: backups},
		} {
			if err := purgeGuard(t.dir, home); err != nil {
				return p, e.fail(1, "--purge refused: %v; nothing was changed", err)
			}
			if _, err := os.Lstat(t.dir); err == nil {
				p.purge = append(p.purge, t)
			}
		}
	}
	return p, nil
}

// scopedPlan finishes the plan of an uninstall of a --prefix that the install
// record does not describe: the core and add-ons under the prefix are already
// planned; the hook, cache, record and --purge of the recorded install stay, and
// the output says so. A hook block that calls the core being removed by its
// path goes with it, since it would point at nothing.
func (e *installEnv) scopedPlan(p *uninstallPlan, purge bool) {
	home := os.Getenv("HOME")
	fmt.Fprintf(e.stderr, "%s is not the install the record describes:\n", matcher.Sanitize(tildePath(e.layout.Prefix, home)))
	fmt.Fprintln(e.stderr, "only files under it go; hooks, cache and record stay")
	if purge {
		fmt.Fprintln(e.stderr, "--purge does nothing for another prefix (config and data stay)")
	}
	if p.core == "" {
		return
	}
	plans, _ := planHooks(e.stderr, []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish}, "", true)
	for _, pl := range plans {
		if pl.Action.Changes() && bytes.Contains(pl.Old, []byte(p.core)) {
			p.hooks = append(p.hooks, pl)
		}
	}
}

// printUninstallPlan shows what goes and what stays.
func (e *installEnv) printUninstallPlan(p uninstallPlan, home string) {
	w := e.stderr
	fmt.Fprintln(w, "my-workspace uninstall will remove:")
	for _, h := range p.hooks {
		fmt.Fprintf(w, "  hook block in %s\n", matcher.Sanitize(tildePath(h.Path, home)))
	}
	for _, n := range p.addons {
		where := "(file already gone)"
		if path := managedAddonPath(n, p.managed); path != "" {
			where = tildePath(path, home)
		}
		fmt.Fprintf(w, "  add-on %s: %s\n", n, matcher.Sanitize(where))
	}
	if len(p.cache) > 0 {
		fmt.Fprintf(w, "  cache entries in %s\n", matcher.Sanitize(tildePath(e.dirs.Cache, home)))
	}
	if len(p.record) > 0 {
		fmt.Fprintf(w, "  install record: %s\n", matcher.Sanitize(tildePath(p.record[0], home)))
	}
	if p.core != "" {
		fmt.Fprintf(w, "  core: %s\n", matcher.Sanitize(tildePath(p.core, home)))
	}
	if len(p.purge) > 0 {
		fmt.Fprintln(w, "--purge also deletes these folders:")
		for _, t := range p.purge {
			fmt.Fprintf(w, "  %s%s\n", matcher.Sanitize(tildePath(t.dir, home)), t.what)
		}
	}
	if e.root {
		return
	}
	var keep []string
	if len(p.purge) == 0 {
		keep = append(keep, "config and data: "+tildePath(e.dirs.Config, home))
	}
	backups := filepath.Join(e.dirs.State, "backups")
	if _, err := os.Stat(backups); err == nil || len(p.hooks) > 0 {
		keep = append(keep, "rc backups: "+tildePath(backups, home))
	}
	if len(keep) > 0 {
		fmt.Fprintln(w, "will keep:")
		for _, k := range keep {
			fmt.Fprintf(w, "  %s\n", matcher.Sanitize(k))
		}
	}
}

// uninstallCore is the core binary to remove: the recorded core path (when no
// --prefix is given and it is a file named my-workspace), else the layout's
// core path when a file is there, else the running binary when it is named
// my-workspace and lives in the layout's bin dir. "" means none.
func (e *installEnv) uninstallCore(rec install.Record, prefix string) string {
	if !e.root && prefix == "" && rec.Core != nil && coreFile(rec.Core.Path) {
		return filepath.Clean(rec.Core.Path)
	}
	if coreFile(e.layout.CorePath) {
		return e.layout.CorePath
	}
	if exe, err := resolveCorePath(); err == nil && filepath.Base(exe) == "my-workspace" {
		if bin, err := filepath.EvalSymlinks(e.layout.BinDir); err == nil && filepath.Dir(exe) == bin {
			return exe
		}
	}
	return ""
}

// coreFile reports whether p is an absolute path named my-workspace holding a
// regular file or a symlink (judged by Lstat, never followed).
func coreFile(p string) bool {
	if p == "" || !filepath.IsAbs(p) || filepath.Base(p) != "my-workspace" {
		return false
	}
	fi, err := os.Lstat(p)
	return err == nil && (fi.Mode().IsRegular() || fi.Mode()&fs.ModeSymlink != 0)
}

// cacheEntries are the known entries of the cache dir that exist: the add-on
// manifest cache (manifests/) and the init snapshots (init-last-good-*.json).
// Only these are removed, never the whole folder the user may have chosen.
func cacheEntries(cache string) []string {
	var out []string
	if cache == "" || !filepath.IsAbs(cache) {
		return nil
	}
	m := filepath.Join(cache, "manifests")
	if _, err := os.Lstat(m); err == nil {
		out = append(out, m)
	}
	ents, err := os.ReadDir(cache)
	if err != nil {
		return out
	}
	for _, en := range ents {
		n := en.Name()
		if strings.HasPrefix(n, lastGoodPrefix) && strings.HasSuffix(n, lastGoodSuffix) && !en.IsDir() {
			out = append(out, filepath.Join(cache, n))
		}
	}
	return out
}

// purgeTargetOK refuses a folder --purge must never delete whole: one that is
// not an absolute path, /, home itself, a folder that holds home, or a folder
// under home other programs share (~/.config, ~/.local, ~/.cache ...). home
// must be an absolute path.
func purgeTargetOK(dir, home string) error {
	if home == "" || !filepath.IsAbs(home) {
		return errors.New("HOME is not an absolute path")
	}
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("%q is not an absolute path", dir)
	}
	d, h := filepath.Clean(dir), filepath.Clean(home)
	switch {
	case d == "/":
		return errors.New("/ is the root folder")
	case d == h:
		return fmt.Errorf("%s is your home folder", d)
	case strings.HasPrefix(h, d+"/"):
		return fmt.Errorf("%s holds your home folder", d)
	}
	for _, rel := range sharedHomeDirs {
		if d == filepath.Join(h, rel) {
			return fmt.Errorf("%s is shared with other programs", d)
		}
	}
	return nil
}

// purgeGuard is purgeTargetOK for dir as given and, when it exists, for where
// its symlinks lead (home resolved too), plus the XDG base folders themselves.
func purgeGuard(dir, home string) error {
	if err := purgeTargetOK(dir, home); err != nil {
		return err
	}
	d := filepath.Clean(dir)
	for _, v := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		if x := os.Getenv(v); x != "" && filepath.IsAbs(x) && filepath.Clean(x) == d {
			return fmt.Errorf("%s is %s, shared with other programs", d, v)
		}
	}
	rd, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil // missing: nothing to delete
	}
	rh, err := filepath.EvalSymlinks(home)
	if err != nil {
		rh = home
	}
	return purgeTargetOK(rd, rh)
}

// removeAllExcept deletes root and everything in it, except keep (a path
// inside root) and the folders leading to it. Symlinks are removed, never
// followed.
func removeAllExcept(root, keep string) error {
	root = filepath.Clean(root)
	if keep != "" {
		keep = filepath.Clean(keep)
	}
	if keep == root {
		return nil
	}
	if keep == "" || !strings.HasPrefix(keep, root+"/") {
		return os.RemoveAll(root)
	}
	fi, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return os.Remove(root)
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, en := range ents {
		p := filepath.Join(root, en.Name())
		switch {
		case p == keep:
		case strings.HasPrefix(keep, p+"/") && en.IsDir():
			if err := removeAllExcept(p, keep); err != nil {
				return err
			}
		default:
			if err := os.RemoveAll(p); err != nil {
				return err
			}
		}
	}
	return nil
}

// pathErrReason is the reason of a path error without the path it names.
func pathErrReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// recordedStays are the recorded add-ons (sorted) that still have a file on
// disk after the uninstall, so the record must keep describing them.
func recordedStays(rec install.Record, stays map[string]bool) []string {
	var out []string
	for n := range stays {
		if _, ok := rec.Addons[n]; ok {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

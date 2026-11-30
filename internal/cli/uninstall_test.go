package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
	"my-workspace/internal/install"
	"my-workspace/internal/rchook"
)

// uninstallFixture is a home with a recorded install: the core at the default
// path, add-on repo in MW_ADDON_DIR, the hook block in .bashrc and .zshrc
// (each after the user's own lines, kept in before), the cache entries and a
// config.yaml.
type uninstallFixture struct {
	home, core, addonFile, cache, state, config string
	before                                      map[string][]byte // rc file -> content before the hook
}

func newUninstallFixture(t *testing.T) *uninstallFixture {
	t.Helper()
	home := addonsInstallHome(t)
	f := &uninstallFixture{
		home:      home,
		core:      corePathIn(home),
		addonFile: filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo"),
		cache:     os.Getenv("MW_CACHE_DIR"),
		state:     os.Getenv("MW_STATE_DIR"),
		config:    os.Getenv("MW_CONFIG_DIR"),
		before:    map[string][]byte{},
	}
	writeExe(t, filepath.Dir(f.core), "my-workspace", "#!/bin/sh\n")
	writeExe(t, filepath.Dir(f.addonFile), "my-workspace-repo", "#!/bin/sh\n")
	if err := install.UpdateRecord(f.state, func(r *install.Record) error {
		r.Core = &install.Component{Version: "9.9.9-test", Path: f.core, Source: install.SourceSelf}
		r.Addons = map[string]install.Component{"repo": {Version: "9.9.9-test", Path: f.addonFile, Source: install.SourceEmbedded}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh} {
		f.hookRC(t, sh, "# mine: "+string(sh)+"\nalias ll='ls -l'\n")
	}
	writeFile(t, filepath.Join(f.cache, "manifests", "repo.json"), "{}")
	writeFile(t, filepath.Join(f.cache, "init-last-good-bash.json"), "{}")
	writeFile(t, filepath.Join(f.config, "config.yaml"), "schema: 1\n")
	writeFile(t, filepath.Join(f.config, "repo.yaml"), "schema: 1\n")
	return f
}

// hookRC writes own into the rc file of sh, then adds the hook block the way
// hook install does, and remembers own as the file's content before the hook.
func (f *uninstallFixture) hookRC(t *testing.T, sh dialect.Shell, own string) string {
	t.Helper()
	rc, err := rchook.TargetFor(sh, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	next, act, _, err := rchook.Compute([]byte(own), rchook.Block(sh, f.core))
	if err != nil || act != rchook.Insert {
		t.Fatalf("compute %s: %v %v", sh, act, err)
	}
	writeFile(t, rc, string(next))
	f.before[rc] = []byte(own)
	return rc
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func runUninstallCLI(t *testing.T, args ...string) (int, string) {
	t.Helper()
	rc, out, errs := runCLI(append([]string{"uninstall"}, args...)...)
	if out != "" {
		t.Errorf("uninstall wrote to stdout: %q", out)
	}
	return rc, errs
}

// stubRemoveCore records when the core is removed and what was still there.
func stubRemoveCore(t *testing.T, check func(p string)) *[]string {
	t.Helper()
	var calls []string
	old := removeCore
	removeCore = func(p string) error {
		calls = append(calls, p)
		if check != nil {
			check(p)
		}
		return os.Remove(p)
	}
	t.Cleanup(func() { removeCore = old })
	return &calls
}

// TestUninstallPlanAndOrder (D-14): the plan is shown, then hook blocks, the
// add-on, the cache entries and the record go, and the core goes last; config
// stays and is printed.
func TestUninstallPlanAndOrder(t *testing.T) {
	f := newUninstallFixture(t)
	calls := stubRemoveCore(t, func(string) {
		for rc, own := range f.before {
			if got := readOrEmpty(t, rc); got != string(own) {
				t.Errorf("core removed before the hook left %s: %q", rc, got)
			}
		}
		for _, p := range []string{f.addonFile, filepath.Join(f.cache, "manifests"),
			filepath.Join(f.cache, "init-last-good-bash.json"), install.RecordPath(f.state)} {
			if exists(p) {
				t.Errorf("core removed before %s", p)
			}
		}
	})
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if len(*calls) != 1 || (*calls)[0] != f.core {
		t.Errorf("core removals = %v, want [%s]", *calls, f.core)
	}
	for rc, own := range f.before {
		if got := readOrEmpty(t, rc); got != string(own) {
			t.Errorf("%s = %q, want %q", rc, got, own)
		}
	}
	for _, p := range []string{f.core, f.addonFile, f.cache, install.RecordPath(f.state)} {
		if exists(p) {
			t.Errorf("still there: %s", p)
		}
	}
	for _, p := range []string{filepath.Join(f.config, "config.yaml"), filepath.Join(f.config, "repo.yaml")} {
		if !exists(p) {
			t.Errorf("config removed: %s", p)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(f.state, "backups"))
	if len(ents) != 1 {
		t.Errorf("backup sessions = %d, want 1", len(ents))
	}
	for _, want := range []string{
		"will remove:", "repo", "~/.local/bin/my-workspace", "will keep:",
		"kept: ~/config", "rc backups: ~/state/backups",
		"open a new terminal (or run exec $SHELL) to drop the old functions",
		"the original rbt and kubectl keep working",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	for _, l := range strings.Split(strings.TrimRight(stderr, "\n"), "\n") {
		if !strings.Contains(l, f.home) && len([]rune(l)) > 80 {
			t.Errorf("line over 80 columns: %q", l)
		}
	}
}

// TestUninstallNoTTY (D-16): without a terminal --yes is needed (with --purge
// too), else exit 2 and nothing changes.
func TestUninstallNoTTY(t *testing.T) {
	for _, args := range [][]string{nil, {"--purge"}} {
		t.Run(strings.Join(append([]string{"args"}, args...), " "), func(t *testing.T) {
			f := newUninstallFixture(t)
			before := treeOf(t, f.home)
			code, stderr := runUninstallCLI(t, args...)
			if code != 2 || !strings.Contains(stderr, "needs --yes") {
				t.Fatalf("rc = %d\n%s", code, stderr)
			}
			sameTree(t, "no --yes", before, treeOf(t, f.home))
		})
	}
	t.Run("purge yes", func(t *testing.T) {
		f := newUninstallFixture(t)
		code, stderr := runUninstallCLI(t, "--purge", "--yes")
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, stderr)
		}
		if exists(f.config) || exists(f.core) {
			t.Errorf("purge --yes left the config dir or the core")
		}
	})
}

// TestUninstallTTYNo: n on the terminal is exit 1 and nothing changes; with
// --purge the second question lists the folders.
func TestUninstallTTYNo(t *testing.T) {
	f := newUninstallFixture(t)
	old := confirmApply
	t.Cleanup(func() { confirmApply = old })
	var asked []string
	confirmApply = func(p string) (bool, bool) { asked = append(asked, p); return false, true }
	before := treeOf(t, f.home)
	code, stderr := runUninstallCLI(t)
	if code != 1 || !strings.Contains(stderr, "nothing was changed") {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if len(asked) != 1 || asked[0] != "Remove my-workspace and 1 add-on? [y/N] " {
		t.Errorf("asked %q", asked)
	}
	sameTree(t, "n", before, treeOf(t, f.home))

	// y to the first, n to the purge question: still nothing changes.
	asked = nil
	confirmApply = func(p string) (bool, bool) { asked = append(asked, p); return len(asked) == 1, true }
	code, stderr = runUninstallCLI(t, "--purge")
	if code != 1 || len(asked) != 2 || asked[1] != "Delete these folders? [y/N] " {
		t.Fatalf("purge n: rc = %d asked %q\n%s", code, asked, stderr)
	}
	if !strings.Contains(stderr, "  ~/config (config and add-on data)") {
		t.Errorf("the purge question does not name the config dir:\n%s", stderr)
	}
	sameTree(t, "purge n", before, treeOf(t, f.home))

	// y to both.
	confirmApply = func(string) (bool, bool) { return true, true }
	if code, stderr := runUninstallCLI(t, "--purge"); code != 0 || exists(f.config) {
		t.Errorf("y y: rc = %d\n%s", code, stderr)
	}
}

// TestUninstallHandLineReported: a hand-written init line is reported with its
// file and left alone (not an error); a broken marker pair stays too, but that
// is reported at the end and makes the exit 1.
func TestUninstallHandLineReported(t *testing.T) {
	f := newUninstallFixture(t)
	bashrc := filepath.Join(f.home, ".bashrc")
	hand := "# mine\neval \"$(my-workspace init bash)\"\n"
	writeFile(t, bashrc, hand)
	zshrc := filepath.Join(f.home, ".zshrc")
	broken := "# mine\n" + rchook.BeginMarker + "\neval \"$(my-workspace init zsh)\"\n"
	writeFile(t, zshrc, broken)
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 1 { // the broken zsh block stays: reported, exit 1 (B-WR-02)
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "~/.bashrc") || !strings.Contains(stderr, "left alone") {
		t.Errorf("hand line not reported:\n%s", stderr)
	}
	if !strings.Contains(stderr, zshrc) {
		t.Errorf("broken block not reported:\n%s", stderr)
	}
	if got := readOrEmpty(t, bashrc); got != hand {
		t.Errorf(".bashrc = %q", got)
	}
	if got := readOrEmpty(t, zshrc); got != broken {
		t.Errorf(".zshrc = %q", got)
	}
	if exists(f.core) || exists(f.addonFile) {
		t.Error("the rest was not uninstalled")
	}
}

// TestUninstallAdopts: with no record, the my-workspace-* files in the add-on
// dir and the core at the layout's path are removed.
func TestUninstallAdopts(t *testing.T) {
	home := addonsInstallHome(t)
	core := writeExe(t, filepath.Dir(corePathIn(home)), "my-workspace", "#!/bin/sh\n")
	add := writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-repo", "#!/bin/sh\n")
	other := writeExe(t, os.Getenv("MW_ADDON_DIR"), "notes.txt", "keep\n")
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if exists(core) || exists(add) {
		t.Errorf("core or add-on left:\n%s", stderr)
	}
	if !exists(other) {
		t.Error("a file that is not an add-on was removed")
	}
}

// TestUninstallRecordedCoreElsewhere: a recorded core path not named
// my-workspace is never removed.
func TestUninstallRecordedCoreElsewhere(t *testing.T) {
	home := addonsInstallHome(t)
	odd := writeExe(t, filepath.Join(home, "bin"), "not-the-core", "#!/bin/sh\n")
	if err := install.UpdateRecord(os.Getenv("MW_STATE_DIR"), func(r *install.Record) error {
		r.Core = &install.Component{Version: "9.9.9-test", Path: odd}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, stderr := runUninstallCLI(t, "--yes"); code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if !exists(odd) {
		t.Error("a recorded file not named my-workspace was removed")
	}
}

func TestPurgeTargetOK(t *testing.T) {
	home := "/home/u"
	for _, c := range []struct {
		dir string
		ok  bool
	}{
		{"/", false},
		{"/home/u", false},
		{"/home/u/", false},
		{"/home", false},
		{"/home/u/../u", false},
		{"relative/dir", false},
		{"", false},
		{"/home/u/.config/my-workspace", true},
		{"/home/u/.local/state/my-workspace", true},
		{"/srv/mw", true},
	} {
		err := purgeTargetOK(c.dir, home)
		if (err == nil) != c.ok {
			t.Errorf("purgeTargetOK(%q) = %v, want ok %v", c.dir, err, c.ok)
		}
	}
	if err := purgeTargetOK("/srv/mw", ""); err == nil {
		t.Error("an unset HOME was accepted")
	}
}

// TestUninstallPurge: --purge deletes the config dir and the state dir except
// backups/ (printed); a config dir that is $HOME is refused before anything
// changes.
func TestUninstallPurge(t *testing.T) {
	t.Run("purge", func(t *testing.T) {
		f := newUninstallFixture(t)
		writeFile(t, filepath.Join(f.state, "pending", "index.yaml"), "x\n")
		writeFile(t, filepath.Join(f.state, "backups", "old", "f"), "old\n")
		code, stderr := runUninstallCLI(t, "--purge", "--yes")
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, stderr)
		}
		if exists(f.config) {
			t.Error("config dir kept")
		}
		ents, err := os.ReadDir(f.state)
		if err != nil || len(ents) != 1 || ents[0].Name() != "backups" {
			var names []string
			for _, e := range ents {
				names = append(names, e.Name())
			}
			t.Errorf("state dir holds %v (%v), want only backups", names, err)
		}
		if !exists(filepath.Join(f.state, "backups", "old", "f")) {
			t.Error("an older backup was deleted")
		}
		if !strings.Contains(stderr, "rc backups: ~/state/backups") || strings.Contains(stderr, "kept: ") {
			t.Errorf("stderr:\n%s", stderr)
		}
	})
	t.Run("home refused", func(t *testing.T) {
		f := newUninstallFixture(t)
		t.Setenv("MW_CONFIG_DIR", f.home)
		before := treeOf(t, f.home)
		code, stderr := runUninstallCLI(t, "--purge", "--yes")
		if code != 1 || !strings.Contains(stderr, "nothing was changed") {
			t.Fatalf("rc = %d\n%s", code, stderr)
		}
		sameTree(t, "refused purge", before, treeOf(t, f.home))
	})
	t.Run("symlink to home refused", func(t *testing.T) {
		f := newUninstallFixture(t)
		link := filepath.Join(t.TempDir(), "cfg")
		if err := os.Symlink(f.home, link); err != nil {
			t.Fatal(err)
		}
		t.Setenv("MW_CONFIG_DIR", link)
		before := treeOf(t, f.home)
		if code, stderr := runUninstallCLI(t, "--purge", "--yes"); code != 1 {
			t.Fatalf("rc = %d\n%s", code, stderr)
		}
		sameTree(t, "refused purge", before, treeOf(t, f.home))
	})
}

// TestUninstallRoot: under euid 0 only the files under the prefix go.
func TestUninstallRoot(t *testing.T) {
	f := newUninstallFixture(t)
	geteuid = func() int { return 0 }
	prefix := filepath.Join(t.TempDir(), "usr", "local")
	t.Setenv("MW_ADDON_DIR", "")
	core := writeExe(t, filepath.Join(prefix, "bin"), "my-workspace", "#!/bin/sh\n")
	add := writeExe(t, filepath.Join(prefix, "lib", "my-workspace", "addons"), "my-workspace-repo", "#!/bin/sh\n")
	before := treeOf(t, f.home)
	code, stderr := runUninstallCLI(t, "--prefix", prefix, "--yes", "--purge")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if exists(core) || exists(add) {
		t.Error("prefix files left")
	}
	sameTree(t, "home under root", before, treeOf(t, f.home))
	if !strings.Contains(stderr, "running as root") {
		t.Errorf("no root note:\n%s", stderr)
	}
}

// TestUninstallNothing: nothing installed is not an error.
func TestUninstallNothing(t *testing.T) {
	addonsInstallHome(t)
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "nothing to remove") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

// TestUninstallRecordedAddonElsewhere (B-CR-01): an add-on whose recorded path
// is in none of the layout's dirs is still removed.
func TestUninstallRecordedAddonElsewhere(t *testing.T) {
	f := newUninstallFixture(t)
	odd := writeExe(t, filepath.Join(f.home, "odd", "addons"), "my-workspace-repo", "#!/bin/sh\n")
	if err := install.UpdateRecord(f.state, func(r *install.Record) error {
		c := r.Addons["repo"]
		c.Path = odd
		r.Addons["repo"] = c
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if exists(odd) || exists(f.addonFile) {
		t.Errorf("add-on left behind:\n%s", stderr)
	}
}

// TestUninstallAddonAlreadyGone: an add-on only the record knows is not
// reported as removed.
func TestUninstallAddonAlreadyGone(t *testing.T) {
	f := newUninstallFixture(t)
	if err := os.Remove(f.addonFile); err != nil {
		t.Fatal(err)
	}
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if strings.Contains(stderr, "add-on repo removed") || !strings.Contains(stderr, "add-on repo: its file was already gone") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

// TestUninstallPartialKeepsRecord (A-WR-06): an add-on that could only be
// partly removed is reported as such, the exit is 1 and the record keeps
// exactly that add-on (and no core, which is removed).
func TestUninstallPartialKeepsRecord(t *testing.T) {
	f := newUninstallFixture(t)
	gone := filepath.Join(f.home, "other", "my-workspace-repo")
	stubRemoveAddon(t, func(string, []string) (string, error) {
		return gone, &install.PartialRemoveError{Removed: []string{gone}, Remaining: []string{f.addonFile}, Err: errors.New("remove " + f.addonFile + ": permission denied")}
	})
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 1 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	for _, w := range []string{"only partly removed", "still there: ~/addons/my-workspace-repo", "install record kept for the add-ons that stay: repo"} {
		if !strings.Contains(stderr, w) {
			t.Errorf("stderr lacks %q:\n%s", w, stderr)
		}
	}
	if strings.Contains(stderr, "add-on repo removed") || strings.Contains(stderr, "install record removed") {
		t.Errorf("claims a removal that did not happen:\n%s", stderr)
	}
	rec := readRecord(t)
	if _, ok := rec.Addons["repo"]; !ok || rec.Core != nil {
		t.Errorf("record = %+v, core %+v", rec.Addons, rec.Core)
	}
	if exists(f.core) {
		t.Error("the core stays although it was asked to go")
	}
}

// TestUninstallBrokenRCReported (B-WR-02): a shell file whose hook block cannot
// be planned (a BEGIN marker without END) is left alone, the rest is
// uninstalled, and the leftover hook is named and the exit is 1, not 0.
func TestUninstallBrokenRCReported(t *testing.T) {
	f := newUninstallFixture(t)
	rc, err := rchook.TargetFor(dialect.Zsh, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	broken := "# mine\n" + rchook.BeginMarker + "\n"
	writeFile(t, rc, broken)
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 1 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "the hook is still in ~/.zshrc; remove it by hand") {
		t.Errorf("stderr lacks the leftover hook:\n%s", stderr)
	}
	if got := readOrEmpty(t, rc); got != broken {
		t.Errorf("the broken rc file was touched: %q", got)
	}
	if exists(f.core) || exists(f.addonFile) {
		t.Error("the rest was not uninstalled")
	}
}

// TestUninstallOnlyBrokenRC: nothing else installed, one unreadable block:
// still exit 1 and the hook is named, not "nothing to remove".
func TestUninstallOnlyBrokenRC(t *testing.T) {
	addonsInstallHome(t)
	rc, err := rchook.TargetFor(dialect.Zsh, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, rc, "# mine\n"+rchook.BeginMarker+"\n")
	code, stderr := runUninstallCLI(t, "--yes")
	if code != 1 || !strings.Contains(stderr, "the hook is still in ~/.zshrc") || strings.Contains(stderr, "nothing to remove") {
		t.Errorf("rc = %d\n%s", code, stderr)
	}
}

// TestUninstallPrefixElsewhere (B-WR-01): --prefix X with nothing installed at X
// leaves the user's hook, cache and record alone and removes nothing.
func TestUninstallPrefixElsewhere(t *testing.T) {
	f := newUninstallFixture(t)
	before := treeOf(t, f.home)
	prefix := filepath.Join(f.home, "usr", "local")
	code, stderr := runUninstallCLI(t, "--prefix", prefix, "--yes")
	if code != 0 || !strings.Contains(stderr, "nothing to remove") {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	sameTree(t, "home", before, treeOf(t, f.home))
}

// TestUninstallPrefixOnlyThatPrefix (B-WR-01): with a core and an add-on at X,
// only those go; the install the record describes (hook, cache, record, its
// add-on) stays, and the output says so. --purge does nothing there.
func TestUninstallPrefixOnlyThatPrefix(t *testing.T) {
	f := newUninstallFixture(t)
	t.Setenv("MW_ADDON_DIR", "")
	prefix := filepath.Join(f.home, "opt")
	core := writeExe(t, filepath.Join(prefix, "bin"), "my-workspace", "#!/bin/sh\n")
	add := writeExe(t, filepath.Join(prefix, "lib", "my-workspace", "addons"), "my-workspace-rbt", "#!/bin/sh\n")
	code, stderr := runUninstallCLI(t, "--prefix", prefix, "--purge", "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if exists(core) || exists(add) {
		t.Errorf("the prefix install is still there:\n%s", stderr)
	}
	for _, p := range []string{f.core, f.addonFile, install.RecordPath(f.state), filepath.Join(f.cache, "manifests"),
		filepath.Join(f.config, "config.yaml")} {
		if !exists(p) {
			t.Errorf("%s was removed by an uninstall of another prefix", p)
		}
	}
	for rc := range f.before {
		if !strings.Contains(readOrEmpty(t, rc), "my-workspace") {
			t.Errorf("the hook left %s", rc)
		}
	}
	for _, w := range []string{"hooks, cache and record stay", "--purge does nothing"} {
		if !strings.Contains(stderr, w) {
			t.Errorf("stderr lacks %q:\n%s", w, stderr)
		}
	}
}

// TestUninstallPrefixOfTheRecord: --prefix naming the install the record
// describes is the full uninstall.
func TestUninstallPrefixOfTheRecord(t *testing.T) {
	f := newUninstallFixture(t)
	code, stderr := runUninstallCLI(t, "--prefix", filepath.Join(f.home, ".local"), "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	for _, p := range []string{f.core, f.addonFile, install.RecordPath(f.state)} {
		if exists(p) {
			t.Errorf("still there: %s", p)
		}
	}
	for rc, own := range f.before {
		if got := readOrEmpty(t, rc); got != string(own) {
			t.Errorf("%s = %q, want %q", rc, got, own)
		}
	}
}

// TestUninstallPrefixHookOfThatCore: a hook block that calls the core being
// removed by path goes with it, even for another prefix's uninstall.
func TestUninstallPrefixHookOfThatCore(t *testing.T) {
	f := newUninstallFixture(t)
	t.Setenv("MW_ADDON_DIR", "")
	prefix := filepath.Join(f.home, "opt")
	core := writeExe(t, filepath.Join(prefix, "bin"), "my-workspace", "#!/bin/sh\n")
	rc, err := rchook.TargetFor(dialect.Fish, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	own := "# mine\n"
	next, _, _, err := rchook.Compute([]byte(own), rchook.Block(dialect.Fish, core))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, rc, string(next))
	code, stderr := runUninstallCLI(t, "--prefix", prefix, "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if got := readOrEmpty(t, rc); got != own {
		t.Errorf("fish hook of the removed core stays: %q", got)
	}
	for rc2 := range f.before {
		if !strings.Contains(readOrEmpty(t, rc2), "my-workspace") {
			t.Errorf("the hook left %s", rc2)
		}
	}
}

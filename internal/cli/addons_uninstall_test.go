package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/install"
	"my-workspace/pkg/protocol"
)

// fakeAddonWithFiles is a fake release add-on whose manifest declares the
// config files paths (relative to the config dir) as its own.
func fakeAddonWithFiles(name, version string, paths ...string) fakeAddon {
	fs := make([]string, 0, len(paths))
	for i, p := range paths {
		fs = append(fs, fmt.Sprintf(`{"id":"f%d","path":"%s"}`, i, p))
	}
	m := fmt.Sprintf(`{"protocol":1,"name":"%s","version":"%s","summary":"%s things",`+
		`"commands":[{"id":"%s","default_name":"%sj","summary":"jump"}],"files":[%s]}`,
		name, version, name, name, name, strings.Join(fs, ","))
	body := "#!/bin/sh\nif [ \"$1\" = __manifest ]; then\n  printf '%s\\n' '" + m + "'\nfi\n"
	return fakeAddon{name: name, version: version, body: body, sha: shaOf(body)}
}

// installForUninstall installs a (enabled, recorded) through `addons install`.
func installForUninstall(t *testing.T, adds ...fakeAddon) {
	t.Helper()
	stubEmbedded(t, adds...)
	for _, a := range adds {
		if rc, _, errOut := addonsRun(t, "addons", "install", a.name, "--yes"); rc != 0 {
			t.Fatalf("install %s: rc = %d\n%s", a.name, rc, errOut)
		}
	}
}

func cfgDirFile(name string) string { return filepath.Join(os.Getenv("MW_CONFIG_DIR"), name) }

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// treeOf maps every path under root to its mode, size and content, so a
// test can prove a tree did not change.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		v := fi.Mode().String()
		if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			v += " " + string(b)
		}
		out[p] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	for p, v := range before {
		if after[p] != v {
			t.Errorf("%s: %s changed or vanished", what, p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%s: %s appeared", what, p)
		}
	}
}

// TestAddonsUninstallKeepsData (D-11): the executable and the record entry go;
// config.yaml keeps the add-on's block with enabled: false and its data files
// stay.
func TestAddonsUninstallKeepsData(t *testing.T) {
	addonsInstallHome(t)
	installForUninstall(t, fakeAddonWithFiles("repo", "9.9.9-test", "repo.yaml"))
	writeFile(t, cfgDirFile("repo.yaml"), "schema: 1\n")
	exe := filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")

	rc, out, errOut := addonsRun(t, "addons", "uninstall", "repo")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	if out != "" {
		t.Errorf("stdout not empty: %q", out)
	}
	if _, err := os.Lstat(exe); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("executable still there: %v", err)
	}
	if _, ok := readRecord(t).Addons["repo"]; ok {
		t.Error("record entry still there")
	}
	cfg, _ := os.ReadFile(cfgDirFile("config.yaml"))
	if !strings.Contains(string(cfg), "  repo:\n    enabled: false") || !strings.Contains(string(cfg), "    commands:") {
		t.Errorf("config.yaml:\n%s", cfg)
	}
	if _, err := os.Stat(cfgDirFile("repo.yaml")); err != nil {
		t.Errorf("data file gone: %v", err)
	}
	for _, w := range []string{"add-on repo disabled and uninstalled\nits settings and data are kept in ",
		"functions stay defined in open shells until you open a new one"} {
		if !strings.Contains(errOut, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errOut)
		}
	}

	// A second uninstall: nothing is installed any more.
	if rc, _, errOut := addonsRun(t, "addons", "uninstall", "repo"); rc != 1 || !strings.Contains(errOut, "add-on repo is not installed") {
		t.Errorf("again: rc = %d\n%s", rc, errOut)
	}
}

// TestAddonsUninstallPurge (D-11, adopted A9, T-04.2-29): --purge --yes
// deletes the declared files that resolve inside the config dir and nothing
// else; a declared path that escapes through a symlink is skipped with a
// warning.
func TestAddonsUninstallPurge(t *testing.T) {
	home := addonsInstallHome(t)
	installForUninstall(t, fakeAddonWithFiles("repo", "9.9.9-test", "repo.yaml", "sub/x.yaml", "absent.yaml"))
	writeFile(t, cfgDirFile("repo.yaml"), "schema: 1\n")
	writeFile(t, cfgDirFile("keep.yaml"), "mine\n")
	outside := filepath.Join(home, "outside")
	writeFile(t, filepath.Join(outside, "x.yaml"), "not the add-on's\n")
	if err := os.Symlink(outside, cfgDirFile("sub")); err != nil {
		t.Fatal(err)
	}
	outBefore := treeOf(t, outside)

	rc, _, errOut := addonsRun(t, "addons", "uninstall", "repo", "--purge", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	if _, err := os.Lstat(cfgDirFile("repo.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("repo.yaml not deleted: %v", err)
	}
	for _, keep := range []string{"keep.yaml", "config.yaml", "sub"} {
		if _, err := os.Lstat(cfgDirFile(keep)); err != nil {
			t.Errorf("%s deleted: %v", keep, err)
		}
	}
	sameTree(t, "outside the config dir", outBefore, treeOf(t, outside))
	if !strings.Contains(errOut, "skipping sub/x.yaml: outside the config dir") {
		t.Errorf("no warning for the escaping path:\n%s", errOut)
	}
	cfg, _ := os.ReadFile(cfgDirFile("config.yaml"))
	if !strings.Contains(string(cfg), "  repo:\n    enabled: false") {
		t.Errorf("addons.repo block not kept disabled:\n%s", cfg)
	}
}

// TestAddonsUninstallPurgeNoTTY (D-16): --purge without --yes and without a
// terminal is exit 2 before anything changes.
func TestAddonsUninstallPurgeNoTTY(t *testing.T) {
	home := addonsInstallHome(t)
	installForUninstall(t, fakeAddonWithFiles("repo", "9.9.9-test", "repo.yaml"))
	writeFile(t, cfgDirFile("repo.yaml"), "schema: 1\n")
	before := treeOf(t, home)

	rc, _, errOut := addonsRun(t, "addons", "uninstall", "repo", "--purge")
	if rc != 2 || !strings.Contains(errOut, "--purge needs --yes without a terminal; nothing was changed") {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	if !strings.Contains(errOut, "repo.yaml") {
		t.Errorf("the files to delete were not listed:\n%s", errOut)
	}
	after := treeOf(t, home)
	// The manifest read may refresh the add-on cache; everything else stays.
	cache := os.Getenv("MW_CACHE_DIR")
	for p := range before {
		if strings.HasPrefix(p, cache) {
			delete(before, p)
		}
	}
	for p := range after {
		if strings.HasPrefix(p, cache) {
			delete(after, p)
		}
	}
	sameTree(t, "home", before, after)
}

// TestAddonsUninstallPathOnly (T-04.2-30): an add-on found only on PATH is not
// managed and is never removed.
func TestAddonsUninstallPathOnly(t *testing.T) {
	addonsInstallHome(t)
	stubEmbedded(t)
	p := writeExe(t, os.Getenv("PATH"), "my-workspace-zz", "#!/bin/sh\necho zz\n")
	rc, _, errOut := addonsRun(t, "addons", "uninstall", "zz")
	if rc != 1 || !strings.Contains(errOut, "add-on zz is not managed by my-workspace; remove it by hand:") ||
		!strings.Contains(errOut, p) {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "#!/bin/sh\necho zz\n" {
		t.Errorf("PATH add-on touched: %v", err)
	}
	for _, line := range strings.Split(strings.TrimRight(errOut, "\n"), "\n") {
		if !strings.HasPrefix(line, "  ") && len(line) > 80 {
			t.Errorf("line longer than 80 columns: %q", line)
		}
	}
}

// TestAddonsUninstallNoName: with no name the installed add-ons are picked on
// a terminal; without one they are listed on stderr and the exit is 75.
func TestAddonsUninstallNoName(t *testing.T) {
	addonsInstallHome(t)
	installForUninstall(t, newFakeAddon("repo", "9.9.9-test"))
	rc, _, errOut := addonsRun(t, "addons", "uninstall")
	if rc != exitNoTerminal || !strings.Contains(errOut, "repo") || !strings.Contains(errOut, "no terminal to pick on") {
		t.Fatalf("no terminal: rc = %d\n%s", rc, errOut)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")); err != nil {
		t.Fatalf("removed without a pick: %v", err)
	}

	oldTTY := openInstallTTY
	openInstallTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	t.Cleanup(func() { openInstallTTY = oldTTY })
	chooseUninstallAddon = func(_ *os.File, r protocol.PickRequest) (string, error) {
		if len(r.Items) != 1 || r.Items[0].ID != "repo" {
			t.Errorf("pick request %+v", r)
		}
		return "repo", nil
	}
	if rc, _, errOut := addonsRun(t, "addons", "uninstall"); rc != 0 {
		t.Fatalf("picked: rc = %d\n%s", rc, errOut)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")); err == nil {
		t.Error("picked add-on not removed")
	}
}

// TestAddonsUninstallPrefixInstall (B-CR-01): an add-on installed under a
// non-default --prefix is really removed, not just forgotten by the record.
func TestAddonsUninstallPrefixInstall(t *testing.T) {
	home := addonsInstallHome(t)
	t.Setenv("MW_ADDON_DIR", "")
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"))
	prefix := filepath.Join(home, "opt")
	if rc, errOut := runInstallCLI(t, "--prefix", prefix, "--addons", "repo", "--yes", "--no-hook"); rc != 0 {
		t.Fatalf("install: rc = %d\n%s", rc, errOut)
	}
	exe := filepath.Join(prefix, "lib", "my-workspace", "addons", "my-workspace-repo")
	if _, err := os.Lstat(exe); err != nil {
		t.Fatalf("not installed under the prefix: %v", err)
	}

	rc, out, errOut := addonsRun(t, "addons", "uninstall", "repo")
	if rc != 0 || out != "" {
		t.Fatalf("rc = %d, stdout %q\n%s", rc, out, errOut)
	}
	if _, err := os.Lstat(exe); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the prefixed add-on is still there: %v\n%s", err, errOut)
	}
	if _, ok := readRecord(t).Addons["repo"]; ok {
		t.Error("record entry still there")
	}
	if !strings.Contains(errOut, "uninstalled") {
		t.Errorf("stderr lacks the uninstalled line:\n%s", errOut)
	}
}

// TestAddonsUninstallFileAlreadyGone (B-CR-01): a recorded add-on whose file is
// gone is dropped from the record, but never reported as uninstalled.
func TestAddonsUninstallFileAlreadyGone(t *testing.T) {
	home := addonsInstallHome(t)
	recordAddon(t, "repo", "9.9.9-test", "embedded", filepath.Join(home, "addons", "my-workspace-repo"))
	rc, _, errOut := addonsRun(t, "addons", "uninstall", "repo")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	if !strings.Contains(errOut, "its file was already gone") || strings.Contains(errOut, "uninstalled") {
		t.Errorf("stderr:\n%s", errOut)
	}
	if _, ok := readRecord(t).Addons["repo"]; ok {
		t.Error("record entry still there")
	}
}

// stubRemoveAddon replaces the file removal of the installer commands.
func stubRemoveAddon(t *testing.T, fn func(name string, managed []string) (string, error)) {
	t.Helper()
	old := removeAddonFiles
	removeAddonFiles = fn
	t.Cleanup(func() { removeAddonFiles = old })
}

// TestAddonsUninstallPartial (A-WR-06): some copies removed, some not. The
// message names both, the exit is 1, nothing says "uninstalled", and the record
// keeps the entry whose file stays.
func TestAddonsUninstallPartial(t *testing.T) {
	home := addonsInstallHome(t)
	installForUninstall(t, fakeAddonWithFiles("repo", "9.9.9-test"))
	rec := readRecord(t)
	stay := rec.Addons["repo"].Path
	gone := filepath.Join(filepath.Dir(stay), "other", "my-workspace-repo")
	stubRemoveAddon(t, func(string, []string) (string, error) {
		return gone, &install.PartialRemoveError{Removed: []string{gone}, Remaining: []string{stay}, Err: errors.New("remove " + stay + ": permission denied")}
	})

	rc, out, errOut := addonsRun(t, "addons", "uninstall", "repo")
	if rc != 1 || out != "" {
		t.Fatalf("rc = %d, stdout %q\n%s", rc, out, errOut)
	}
	for _, w := range []string{"only partly removed", "removed:     " + tildePath(gone, home), "still there: " + tildePath(stay, home), "permission denied",
		"disabled but still installed", "my-workspace addons enable repo"} {
		if !strings.Contains(errOut, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errOut)
		}
	}
	if strings.Contains(errOut, "uninstalled") {
		t.Errorf("claims an uninstall:\n%s", errOut)
	}
	if _, ok := readRecord(t).Addons["repo"]; !ok {
		t.Error("the record forgot an add-on whose file stays")
	}
}

// TestAddonsUninstallRemoveFails: a removal that fails outright leaves the
// record entry and says the add-on stays installed.
func TestAddonsUninstallRemoveFails(t *testing.T) {
	addonsInstallHome(t)
	installForUninstall(t, fakeAddonWithFiles("repo", "9.9.9-test"))
	stubRemoveAddon(t, func(string, []string) (string, error) { return "", errors.New("remove /x: permission denied") })
	rc, _, errOut := addonsRun(t, "addons", "uninstall", "repo")
	if rc != 1 || !strings.Contains(errOut, "was not removed") || !strings.Contains(errOut, "disabled but still installed") {
		t.Errorf("rc = %d\n%s", rc, errOut)
	}
	if _, ok := readRecord(t).Addons["repo"]; !ok {
		t.Error("the record forgot an add-on that is still installed")
	}
}

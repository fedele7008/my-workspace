package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/install"
	"my-workspace/internal/paths"
)

// TestIsolateInstallEnv: the one helper every installer host test starts with
// leaves nothing pointing at the developer's real home: the dirs, the default
// install layout and PATH all live in the test's temp tree, and no terminal or
// picker can be reached.
func TestIsolateInstallEnv(t *testing.T) {
	home := isolateInstallEnv(t)
	inside := func(what, p string) {
		t.Helper()
		if p != home && !strings.HasPrefix(p, home+string(filepath.Separator)) {
			t.Errorf("%s = %s, outside the temp home %s", what, p, home)
		}
	}
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
		"MW_CONFIG_DIR", "MW_STATE_DIR", "MW_CACHE_DIR", "MW_ADDON_DIR"} {
		inside(k, os.Getenv(k))
	}
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		inside("PATH entry", d)
	}
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	for what, p := range map[string]string{"Config": dirs.Config, "State": dirs.State, "Cache": dirs.Cache, "Addon": dirs.Addon} {
		inside("dirs."+what, p)
	}
	l, err := install.ResolveLayout("", os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	for what, p := range map[string]string{"Prefix": l.Prefix, "BinDir": l.BinDir, "CorePath": l.CorePath, "AddonDir": l.AddonDir} {
		inside("layout."+what, p)
	}
	for _, d := range install.ManagedDirs(l) {
		inside("managed dir", d)
	}
	if tty, err := openInstallTTY(); err == nil {
		tty.Close()
		t.Error("openInstallTTY opened a terminal")
	}
}

// addonsRun runs the core with args and returns the exit status, stdout and
// stderr.
func addonsRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	rc := Run(args, &out, &errb)
	return rc, out.String(), errb.String()
}

// recordAddon writes add-on name at version into the install record, as
// installed from source at path.
func recordAddon(t *testing.T, name, version, source, path string) {
	t.Helper()
	sum := ""
	if b, err := os.ReadFile(path); err == nil {
		h := sha256.Sum256(b)
		sum = hex.EncodeToString(h[:])
	}
	err := install.UpdateRecord(stateDir(t), func(r *install.Record) error {
		if r.Addons == nil {
			r.Addons = map[string]install.Component{}
		}
		r.Addons[name] = install.Component{Version: version, Path: path, SHA256: sum, Source: source,
			InstalledAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Protocol: 1}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// listRows is the `addons list` table as rows of fields, keyed by the first.
func listRows(t *testing.T, out string) (header []string, rows map[string][]string) {
	t.Helper()
	rows = map[string][]string{}
	for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		f := strings.Fields(line)
		if i == 0 {
			header = f
			continue
		}
		if len(f) > 0 {
			rows[f[0]] = f
		}
	}
	return header, rows
}

// TestAddonsListColumns (D-10, CONTEXT mock-up): `addons list` shows every
// add-on the record, the managed dirs, PATH, config.yaml and the embedded copies
// know, with installed, enabled, version and source.
func TestAddonsListColumns(t *testing.T) {
	home := isolateInstallEnv(t)
	setVersion(t, "9.9.9-test")
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"), newFakeAddon("rbt", "9.9.9-test", "rbt"),
		newFakeAddon("kube", "9.9.9-test"))
	addonDir := os.Getenv("MW_ADDON_DIR")
	repo := writeExe(t, addonDir, "my-workspace-repo", fakeAddonBody("repo", "9.9.9-test", nil))
	recordAddon(t, "repo", "9.9.9-test", install.SourceEmbedded, repo)
	logs := filepath.Join(home, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExe(t, addonDir, "my-workspace-rbt", loggedAddonScript("rbt", filepath.Join(logs, "rbt")))
	writeExe(t, filepath.Join(home, "pathbin"), "my-workspace-zz", loggedAddonScript("zz", filepath.Join(logs, "zz")))
	writeConfigYAML(t, "schema: 1\naddons:\n  repo:\n    enabled: true\n  rbt:\n    enabled: false\n")

	rc, out, errOut := addonsRun(t, "addons", "list")
	if rc != 0 {
		t.Fatalf("rc = %d\nstdout:\n%s\nstderr:\n%s", rc, out, errOut)
	}
	if !strings.HasPrefix(out, "name  installed  enabled  version") {
		t.Errorf("header line:\n%s", out)
	}
	header, rows := listRows(t, out)
	if got := strings.Join(header, " "); got != "name installed enabled version source" {
		t.Errorf("header = %q", got)
	}
	want := map[string]string{
		"repo": "repo yes yes 9.9.9-test embedded",
		"rbt":  "rbt yes no - manual",
		"zz":   "zz path no - PATH",
		"kube": "kube no - 9.9.9-test available (embedded)",
	}
	for name, w := range want {
		if got := strings.Join(rows[name], " "); got != w {
			t.Errorf("row %s = %q, want %q", name, got, w)
		}
	}
	if len(rows) != len(want) {
		t.Errorf("%d rows, want %d:\n%s", len(rows), len(want), out)
	}
	for _, n := range []string{"rbt", "zz"} {
		if _, err := os.Stat(filepath.Join(logs, n)); err == nil {
			t.Errorf("add-on %s ran during the listing", n)
		}
	}
}

// TestAddonsListNeverRunsDisabled (T-04.2-28): only enabled add-ons may run
// (for their manifest); a disabled, an unconfigured and a PATH-only add-on are
// listed from their directory entries alone.
func TestAddonsListNeverRunsDisabled(t *testing.T) {
	home := isolateInstallEnv(t)
	stubEmbedded(t)
	addonDir := os.Getenv("MW_ADDON_DIR")
	logs := filepath.Join(home, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	logOf := func(n string) string { return filepath.Join(logs, n) }
	writeExe(t, addonDir, "my-workspace-off", loggedAddonScript("off", logOf("off")))
	writeExe(t, addonDir, "my-workspace-stray", loggedAddonScript("stray", logOf("stray")))
	writeExe(t, filepath.Join(home, "pathbin"), "my-workspace-pathy", loggedAddonScript("pathy", logOf("pathy")))
	writeExe(t, addonDir, "my-workspace-on", loggedAddonScript("on", logOf("on")))
	writeConfigYAML(t, "schema: 1\naddons:\n  on:\n    enabled: true\n  off:\n    enabled: false\n")

	rc, out, errOut := addonsRun(t, "addons", "list")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s\n%s", rc, out, errOut)
	}
	for _, n := range []string{"off", "stray", "pathy"} {
		if _, err := os.Stat(logOf(n)); err == nil {
			t.Errorf("add-on %s ran during the listing", n)
		}
	}
	_, rows := listRows(t, out)
	// The enabled, unrecorded add-on's version comes from its manifest.
	if got := strings.Join(rows["on"], " "); got != "on yes yes 2.5 manual" {
		t.Errorf("row on = %q\n%s", got, out)
	}
	if got := strings.Join(rows["off"], " "); got != "off yes no - manual" {
		t.Errorf("row off = %q", got)
	}
	if got := strings.Join(rows["pathy"], " "); got != "pathy path no - PATH" {
		t.Errorf("row pathy = %q", got)
	}
}

// TestAddonsListEmpty: nothing known anywhere is one line, exit 0.
func TestAddonsListEmpty(t *testing.T) {
	isolateInstallEnv(t)
	stubEmbedded(t)
	rc, out, errOut := addonsRun(t, "addons", "list")
	if rc != 0 || !strings.Contains(out, "no add-ons installed, configured or available") {
		t.Errorf("rc = %d\nstdout:\n%s\nstderr:\n%s", rc, out, errOut)
	}
}

package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"my-workspace/internal/install"
	"my-workspace/pkg/protocol"
)

// shaOf is the lowercase hex sha256 of s.
func shaOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// mkAddonRelease writes a release folder holding add-on name at version for
// this CPU (manifest.json speaking proto, checksums.txt and the asset whose
// bytes are body) inside the test's temp tree and returns its path.
func mkAddonRelease(t *testing.T, name, version string, proto int, body string) string {
	t.Helper()
	dir := t.TempDir()
	arch := runtime.GOARCH
	asset := install.AddonAsset(name, version, arch)
	var m install.Manifest
	m.Schema = install.ManifestSchema
	m.Version = version
	m.Released = "2026-01-01T00:00:00Z"
	m.Protocol = 1
	m.Addons = map[string]install.AddonRelease{name: {
		Version: version, Protocol: proto,
		Files: map[string]install.File{install.Platform(arch): {Name: asset, SHA256: shaOf(body), Size: int64(len(body))}},
	}}
	mb, err := install.MarshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	for f, b := range map[string]string{
		install.ManifestFile:  string(mb),
		install.ChecksumsFile: shaOf(body) + "  " + asset + "\n",
		asset:                 body,
	} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// addonsInstallHome is installHome (isolateInstallEnv, a plain user, PATH only
// temp folders) for a 9.9.9-test core.
func addonsInstallHome(t *testing.T) string {
	t.Helper()
	home := installHome(t)
	setVersion(t, "9.9.9-test")
	return home
}

func readRecord(t *testing.T) install.Record {
	t.Helper()
	rec, err := install.LoadRecord(stateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestAddonsInstallArgs(t *testing.T) {
	got, err := parseAddonArgs([]string{"repo@9.9.8-test", "rbt", "repo@9.9.8-test"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 2 || got[0] != (addonWant{"repo", "9.9.8-test"}) || got[1] != (addonWant{"rbt", ""}) {
		t.Errorf("parsed %+v", got)
	}
	for _, bad := range []string{"Repo", "repo@", "repo@1.0;x", "../x", "@1.0", "repo@1@2"} {
		_, err := parseAddonArgs([]string{bad})
		var ue *usageError
		if !errors.As(err, &ue) {
			t.Errorf("%q: err = %v, want a usage error", bad, err)
		}
	}
	if _, err := parseAddonArgs([]string{"repo@9.9.8-test", "repo@9.9.9-test"}); err == nil {
		t.Error("two versions of one add-on accepted")
	}

	isolateInstallEnv(t)
	for _, bad := range []string{"Repo", "repo@", "repo@1.0;x", "../x"} {
		if rc, _, errOut := addonsRun(t, "addons", "install", bad); rc != 2 {
			t.Errorf("addons install %s: rc = %d, want 2\n%s", bad, rc, errOut)
		}
	}
}

// TestAddonsInstallEmbedded (D-02, D-04): the add-on at the core's version
// comes from the copy the core carries, is recorded as embedded and enabled;
// no install source is consulted.
func TestAddonsInstallEmbedded(t *testing.T) {
	home := addonsInstallHome(t)
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"))
	inner := obtainAddon
	obtainAddon = func(r install.ObtainRequest) (install.Origin, error) {
		if r.Version != "" || r.CoreVersion != "9.9.9-test" {
			t.Errorf("obtain request %+v", r)
		}
		return inner(r)
	}
	// A source that cannot be opened: touching it would fail the install.
	t.Setenv(install.EnvInstallSource, filepath.Join(home, "no-such-release"))

	rc, out, errOut := addonsRun(t, "addons", "install", "repo", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	if out != "" {
		t.Errorf("stdout not empty: %q", out)
	}
	if !strings.Contains(errOut, "add-on repo 9.9.9-test installed from embedded") {
		t.Errorf("stderr:\n%s", errOut)
	}
	p := filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("not placed: %v", err)
	}
	c, ok := readRecord(t).Addons["repo"]
	if !ok || c.Source != install.SourceEmbedded || c.Version != "9.9.9-test" || c.Path != p {
		t.Errorf("record entry %+v", c)
	}
	cfg, _ := os.ReadFile(filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml"))
	if !strings.Contains(string(cfg), "  repo:\n    enabled: true") {
		t.Errorf("not enabled:\n%s", cfg)
	}
}

// TestAddonsInstallPinned (D-12): name@version that the core does not carry
// is downloaded from --from, verified, and recorded with the cleaned source.
func TestAddonsInstallPinned(t *testing.T) {
	addonsInstallHome(t)
	rel := mkAddonRelease(t, "repo", "9.9.8-test", 1, fakeAddonBody("repo", "9.9.8-test", nil))

	rc, _, errOut := addonsRun(t, "addons", "install", "repo@9.9.8-test", "--from", rel, "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	want := install.CleanSource(rel)
	if !strings.Contains(errOut, "add-on repo 9.9.8-test installed from "+want) {
		t.Errorf("stderr:\n%s", errOut)
	}
	c := readRecord(t).Addons["repo"]
	if c.Version != "9.9.8-test" || c.Source != want {
		t.Errorf("record entry %+v", c)
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("MW_ADDON_DIR"), ".mw-stage-*")); len(left) != 0 {
		t.Errorf("staging left behind: %v", left)
	}
}

// TestAddonsInstallProtocol (D-12): a pinned version speaking a protocol this
// core does not support is refused before anything is placed.
func TestAddonsInstallProtocol(t *testing.T) {
	addonsInstallHome(t)
	rel := mkAddonRelease(t, "repo", "9.9.8-test", 2, fakeAddonBody("repo", "9.9.8-test", nil))
	rc, _, errOut := addonsRun(t, "addons", "install", "repo@9.9.8-test", "--from", rel, "--yes")
	if rc != 1 || !strings.Contains(errOut, "protocol 2") {
		t.Errorf("rc = %d\n%s", rc, errOut)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")); err == nil {
		t.Error("placed although the protocol is not supported")
	}
	if _, ok := readRecord(t).Addons["repo"]; ok {
		t.Error("recorded although refused")
	}
}

// TestAddonsInstallAlready: the same version with the recorded sha is left
// alone; a file whose bytes changed is repaired.
func TestAddonsInstallAlready(t *testing.T) {
	addonsInstallHome(t)
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"))
	if rc, _, errOut := addonsRun(t, "addons", "install", "repo", "--yes"); rc != 0 {
		t.Fatalf("first install: rc = %d\n%s", rc, errOut)
	}
	p := filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")
	before, _ := os.Stat(p)

	rc, _, errOut := addonsRun(t, "addons", "install", "repo", "--yes")
	if rc != 0 || !strings.Contains(errOut, "repo 9.9.9-test is already installed") {
		t.Fatalf("again: rc = %d\n%s", rc, errOut)
	}
	if after, _ := os.Stat(p); !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Error("the installed file was replaced")
	}

	if err := os.WriteFile(p, []byte("#!/bin/sh\necho changed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rc, _, errOut = addonsRun(t, "addons", "install", "repo", "--yes")
	if rc != 0 || !strings.Contains(errOut, "add-on repo 9.9.9-test installed from embedded") {
		t.Fatalf("repair: rc = %d\n%s", rc, errOut)
	}
	b, _ := os.ReadFile(p)
	if shaOf(string(b)) != readRecord(t).Addons["repo"].SHA256 {
		t.Error("the changed file was not repaired")
	}
}

// TestAddonsInstallNoName (D-10, Phase 04.4 picker rule): with no name the
// installable add-ons are picked on a terminal; without one they are listed on
// stderr and the exit is 75.
func TestAddonsInstallNoName(t *testing.T) {
	addonsInstallHome(t)
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"), newFakeAddon("rbt", "9.9.9-test", "rbt"))

	rc, _, errOut := addonsRun(t, "addons", "install")
	if rc != exitNoTerminal {
		t.Fatalf("no terminal: rc = %d\n%s", rc, errOut)
	}
	for _, w := range []string{"rbt", "repo", "no terminal to pick on"} {
		if !strings.Contains(errOut, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errOut)
		}
	}

	oldTTY := openInstallTTY
	openInstallTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	t.Cleanup(func() { openInstallTTY = oldTTY })
	var req protocol.PickRequest
	chooseInstallAddon = func(_ *os.File, r protocol.PickRequest) (string, error) { req = r; return "rbt", nil }
	writeExe(t, os.Getenv("PATH"), "rbt", "#!/bin/sh\n") // installHome: PATH is one temp folder
	rc, _, errOut = addonsRun(t, "addons", "install", "--yes", "--allow-shadow", "rbt")
	if rc != 0 {
		t.Fatalf("picked: rc = %d\n%s", rc, errOut)
	}
	if strings.Join(req.Header, ",") != "add-on,version,summary" || len(req.Items) != 2 {
		t.Errorf("pick request %+v", req)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-rbt")); err != nil {
		t.Errorf("rbt not installed: %v", err)
	}

	// Installed add-ons are not offered again; with none left it says so.
	if rc, _, errOut := addonsRun(t, "addons", "install", "repo", "--yes"); rc != 0 {
		t.Fatalf("repo: rc = %d\n%s", rc, errOut)
	}
	chooseInstallAddon = func(*os.File, protocol.PickRequest) (string, error) {
		t.Error("picker opened with nothing to install")
		return "", errors.New("unexpected")
	}
	rc, _, errOut = addonsRun(t, "addons", "install")
	if rc != 1 || !strings.Contains(errOut, "every add-on this core carries is installed") {
		t.Errorf("none left: rc = %d\n%s", rc, errOut)
	}
}

// TestAddonsInstallPartial (adopted A8): an add-on whose wrapped command is
// missing is installed and recorded but not enabled, and the exit is 1.
func TestAddonsInstallPartial(t *testing.T) {
	addonsInstallHome(t)
	stubEmbedded(t, newFakeAddon("rbt", "9.9.9-test", "rbt"))
	rc, _, errOut := addonsRun(t, "addons", "install", "rbt", "--yes")
	if rc != 1 {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-rbt")); err != nil {
		t.Errorf("not placed: %v", err)
	}
	if _, ok := readRecord(t).Addons["rbt"]; !ok {
		t.Error("not recorded")
	}
	if !strings.Contains(errOut, "my-workspace addons enable rbt") {
		t.Errorf("no enable hint:\n%s", errOut)
	}
}

// TestAddonsInstallRoot (research Pitfall 7): under euid 0 only the file is
// placed; no record, no enable.
func TestAddonsInstallRoot(t *testing.T) {
	addonsInstallHome(t)
	geteuid = func() int { return 0 }
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"))
	rc, _, errOut := addonsRun(t, "addons", "install", "repo", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, errOut)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")); err != nil {
		t.Errorf("not placed: %v", err)
	}
	if _, err := os.Stat(install.RecordPath(stateDir(t))); err == nil {
		t.Error("record written under root")
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml")); err == nil {
		t.Error("config written under root")
	}
	if !strings.Contains(errOut, "my-workspace addons enable repo") {
		t.Errorf("no follow-up:\n%s", errOut)
	}
}

package initgen

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/paths"
)

// checkWith runs Check against the fixture, with the same environment generate
// uses, and returns the report and what Check wrote to the Stderr it was given.
func (f *fixture) check(extra map[string]string) (Report, string) {
	f.t.Helper()
	m := map[string]string{
		"HOME": f.home, "MW_CONFIG_DIR": f.conf, "MW_CACHE_DIR": f.cache, "TMPDIR": f.tmp,
	}
	for k, v := range extra {
		m[k] = v
	}
	var errb bytes.Buffer
	r := Check(Options{Shell: dialect.Bash, CorePath: "/opt/mw/bin/my-workspace", Getenv: env(m), Stderr: &errb})
	return r, errb.String()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// TestCheckDoesNotPersist: Check never writes the init snapshot or the add-on
// manifest cache, never reads the cache, and says nothing on stderr, while
// Generate with the same inputs still writes both (T-03-31).
func TestCheckDoesNotPersist(t *testing.T) {
	a := newAddonFixture(t, fakeManifest("", false), ":", "")
	extra := map[string]string{"MW_ADDON_DIR": a.dir, "PATH": "/usr/bin:/bin"}
	snap := filepath.Join(a.cache, "init-last-good-bash.json")
	manifest := filepath.Join(a.cache, "manifests", "fake.json")

	r, stderr := a.check(extra)
	if stderr != "" {
		t.Errorf("Check wrote to Stderr: %q", stderr)
	}
	if exists(a.cache) {
		t.Errorf("Check created the cache dir")
	}
	if !strings.Contains(r.Script, "function mw {") || !strings.Contains(r.Script, "fake-cmd") {
		t.Errorf("Check did not generate the script:\n%s", r.Script)
	}
	if len(r.Addons) != 1 || r.Addons[0].Name != "fake" || r.Addons[0].Manifest.Version != "1" {
		t.Errorf("Addons = %+v", r.Addons)
	}
	if r.EntryName != "mw" || len(r.Specs) != 1 || r.Specs[0].Name != "fake-cmd" || !r.ConfigLoaded {
		t.Errorf("report = entry %q specs %+v loaded %v", r.EntryName, r.Specs, r.ConfigLoaded)
	}

	// Generate with the same inputs writes the snapshot and the manifest cache.
	script, _ := a.generate(extra)
	if script != r.Script {
		t.Errorf("Check and Generate disagree:\n%s\n%s", r.Script, script)
	}
	if !exists(snap) || !exists(manifest) {
		t.Fatalf("Generate no longer persists: snapshot %v manifest %v", exists(snap), exists(manifest))
	}

	// With both present, Check leaves their bytes alone and does not take the
	// manifest from the cache: the add-on is asked again.
	snapBefore, manBefore := readFile(t, snap), readFile(t, manifest)
	a.writeConfig("schema: 1\ncore:\n  entry_name: ws\naddons:\n  fake:\n    enabled: true\n")
	verbs := len(a.verbs())
	r2, _ := a.check(extra)
	if readFile(t, snap) != snapBefore || readFile(t, manifest) != manBefore {
		t.Errorf("Check changed the snapshot or the manifest cache")
	}
	if got := len(a.verbs()); got != verbs+1 {
		t.Errorf("Check made %d add-on calls, want 1 (no cache read)", got-verbs)
	}
	if r2.EntryName != "ws" {
		t.Errorf("entry name = %q, want ws", r2.EntryName)
	}
	verbs = len(a.verbs())
	a.generate(extra)
	if got := len(a.verbs()); got != verbs {
		t.Errorf("Generate stopped using the manifest cache (%d calls)", got-verbs)
	}
}

// TestCheckBrokenConfig: a config.yaml that does not parse sets Broken and
// returns the script init would replay.
func TestCheckBrokenConfig(t *testing.T) {
	f := newFixture(t)
	f.writeConfig("schema: 1\n")
	good, _ := f.generate(nil)
	f.writeConfig("schema: 1\ncore:\n\tentry_name: ws\n")
	r, _ := f.check(nil)
	if r.Broken == nil || r.Broken.Line == 0 || r.ConfigLoaded {
		t.Errorf("Broken = %+v loaded %v", r.Broken, r.ConfigLoaded)
	}
	if r.Script != good {
		t.Errorf("replay script = %q, want the last good one %q", r.Script, good)
	}
	// Nothing persisted, the snapshot is what Generate left.
	if readFile(t, filepath.Join(f.cache, "init-last-good-bash.json")) == "" {
		t.Errorf("snapshot lost")
	}

	g := newFixture(t)
	g.writeConfig("schema: 1\ncore:\n\tentry_name: ws\n")
	r, _ = g.check(nil)
	if r.Broken == nil || !strings.Contains(r.Script, "function mw {") {
		t.Errorf("without a snapshot only the entry function is expected: %+v %q", r.Broken, r.Script)
	}
}

// TestCheckIgnoresDisable: doctor reports MW_DISABLE itself, so Check generates
// whatever Generate would without it.
func TestCheckIgnoresDisable(t *testing.T) {
	f := newFixture(t)
	r, _ := f.check(map[string]string{"MW_DISABLE": "1"})
	if !strings.Contains(r.Script, "function mw {") {
		t.Errorf("Check honoured MW_DISABLE: %q", r.Script)
	}
	if script, _ := f.generate(map[string]string{"MW_DISABLE": "1"}); script != "" {
		t.Errorf("Generate must stay a no-op under MW_DISABLE")
	}
}

// TestCheckRecoversPanic: an internal error becomes Report.Panic.
func TestCheckRecoversPanic(t *testing.T) {
	f := newFixture(t)
	f.writeConfig("schema: 1\naddons:\n  x:\n    enabled: true\n")
	withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) { panic("boom") })
	r, stderr := f.check(nil)
	if r.Panic != "boom" || stderr != "" {
		t.Errorf("Panic = %q stderr = %q", r.Panic, stderr)
	}
}

// TestCheckWarningsGrouped: the warnings come back in their groups, in the
// order Generate prints them.
func TestCheckWarningsGrouped(t *testing.T) {
	f := newFixture(t)
	f.writeConfig("schema: 1\ncore:\n  colour: red\n  entry_name: cd\naddons:\n  ghost:\n    enabled: true\n")
	r, _ := f.check(map[string]string{"MW_ADDON_DIR": filepath.Join(f.home, "none"), "PATH": "/usr/bin:/bin"})
	if len(r.Warnings.Config) != 1 || !strings.Contains(r.Warnings.Config[0].Msg, "unknown key") {
		t.Errorf("config warnings = %+v", r.Warnings.Config)
	}
	if len(r.Warnings.Addons) != 1 || r.Warnings.Addons[0].Source != "addons.ghost" || !strings.Contains(r.Warnings.Addons[0].Msg, "not found") {
		t.Errorf("add-on warnings = %+v", r.Warnings.Addons)
	}
	if len(r.Warnings.Names) != 1 || r.EntryName != "" {
		t.Errorf("names = %+v entry %q", r.Warnings.Names, r.EntryName)
	}
}

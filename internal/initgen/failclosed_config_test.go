package initgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/paths"
)

// seedRecord runs one generation in which kube (and rbt) load, so the record
// names kubectl and a last-good snapshot exists.
func seedRecord(t *testing.T, f *fixture, extra map[string]string) {
	t.Helper()
	withLoader(t, loaded(kubeLike(), plainRbt()))
	if _, stderr := f.generate(extra); stderr != "" {
		t.Fatalf("seed generation warned: %q", stderr)
	}
}

// wantStub checks that script defines the refusing kubectl and its escape
// hatch, and that stderr said once that kubectl refuses.
func wantStub(t *testing.T, script, stderr string) {
	t.Helper()
	for _, want := range []string{"function kubectl {", "did not load at shell start;", "function kubectl-ordinary {"} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "--fail-closed 'kube'") {
		t.Errorf("the stub calls the core:\n%s", script)
	}
	if n := strings.Count(stderr, "kubectl refuses"); n != 1 {
		t.Errorf("the stub warning appears %d times, want 1:\n%s", n, stderr)
	}
}

// TestFailClosedUnusableConfig (C-CR-02): when config.yaml cannot be used,
// nothing says which add-ons are on, so the fail-closed record decides: every
// add-on in it gets its refusing stub. That holds for a file init will not
// read, and for one that does not parse with no last-good snapshot. With a
// snapshot, a recorded add-on the snapshot's config does not enable (it was
// enabled after the snapshot) is stubbed on top of the replay; one the
// snapshot enables already has its guard in the replay. The record is never
// rewritten from an unusable config.
func TestFailClosedUnusableConfig(t *testing.T) {
	t.Run("config cannot be read", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		seedRecord(t, f, extra)
		before := readFile(t, rec)
		f.writeConfig("schema: 1\n" + strings.Repeat("#", config.MaxFileBytes))
		withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
			return nil, nil // the defaults enable nothing
		})
		script, stderr := f.generate(extra)
		wantStub(t, script, stderr)
		if !strings.Contains(stderr, "using built-in defaults") {
			t.Errorf("no warning about the unreadable config:\n%s", stderr)
		}
		if !strings.Contains(script, "function mw {") {
			t.Errorf("the entry function is gone:\n%s", script)
		}
		if after := readFile(t, rec); after != before {
			t.Errorf("an unreadable config rewrote the record:\nbefore %s\nafter  %s", before, after)
		}
		r, _ := f.check(extra)
		if len(r.Stubs) != 1 || r.Stubs[0].Name != "kube" {
			t.Errorf("Check stubs = %+v, want kube", r.Stubs)
		}
	})

	t.Run("broken, no snapshot", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeRbtEnabled)
		seedRecord(t, f, extra)
		before := readFile(t, rec)
		removeSnapshots(t, f)
		f.writeConfig("schema: [\n")
		withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
			t.Error("a broken config loaded add-ons")
			return nil, nil
		})
		script, stderr := f.generate(extra)
		wantStub(t, script, stderr)
		if !strings.Contains(script, "function mw {") || !strings.Contains(stderr, "no cached init") {
			t.Errorf("want the entry function and the no-cache warning:\n%s\nstderr: %s", script, stderr)
		}
		if after := readFile(t, rec); after != before {
			t.Errorf("a broken config rewrote the record")
		}
	})

	t.Run("broken, snapshot guards kube", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, kubeRbtEnabled)
		seedRecord(t, f, extra)
		f.writeConfig("schema: [\n")
		script, stderr := f.generate(extra)
		if !strings.Contains(stderr, "using last good init") {
			t.Fatalf("no replay:\n%s", stderr)
		}
		if strings.Contains(script, "did not load at shell start") || strings.Contains(stderr, "refuses") {
			t.Errorf("a replay whose snapshot guards kubectl got a stub too:\n%s", script)
		}
		if !strings.Contains(script, "--fail-closed 'kube'") {
			t.Errorf("the replay lost the guard:\n%s", script)
		}
	})

	t.Run("broken, snapshot predates kube", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, "schema: 1\naddons:\n  rbt:\n    enabled: true\n")
		withLoader(t, loaded(plainRbt()))
		f.generate(extra) // the snapshot: rbt only
		// kube is enabled later and recorded (as addons enable does), but
		// never loads before config.yaml breaks.
		if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
			t.Fatal(err)
		}
		body := `{"schema":1,"addons":{"kube":{"commands":[{"id":"kubectl","default_name":"kubectl"}],"wraps":[{"command":"kubectl","fail_closed":true}]}}}`
		if err := os.WriteFile(rec, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		f.writeConfig("schema: [\n")
		script, stderr := f.generate(extra)
		if !strings.Contains(stderr, "using last good init") {
			t.Fatalf("no replay:\n%s", stderr)
		}
		wantStub(t, script, stderr)
		if !strings.Contains(script, "function rbt {") {
			t.Errorf("the replay lost rbt:\n%s", script)
		}
	})

	t.Run("internal error", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, kubeRbtEnabled)
		seedRecord(t, f, extra)
		withLoader(t, func(config.Config, paths.Dirs, Options) ([]loadedAddon, []diag.Warning) {
			panic("boom")
		})
		script, stderr := f.generate(extra)
		if !strings.Contains(stderr, "internal error") || !strings.Contains(script, "function mw {") {
			t.Fatalf("not the panic path:\n%s\nstderr: %s", script, stderr)
		}
		wantStub(t, script, stderr)
	})
}

// removeSnapshots deletes every last-good snapshot of the fixture.
func removeSnapshots(t *testing.T, f *fixture) {
	t.Helper()
	ms, _ := filepath.Glob(filepath.Join(f.cache, "init-last-good-*.json"))
	if len(ms) == 0 {
		t.Fatal("no snapshot to remove")
	}
	for _, m := range ms {
		if err := os.Remove(m); err != nil {
			t.Fatal(err)
		}
	}
}

// kubeMarked is config.yaml with kube enabled and its kubectl wrap marked
// fail_closed, as addons enable writes it (C-CR-03).
const kubeMarked = "schema: 1\naddons:\n  kube:\n    enabled: true\n    wraps:\n      kubectl:\n        mode: override\n        original: kubectl-ordinary\n        fail_closed: true\n"

// TestFailClosedFromConfig (C-CR-03): a wrap marked fail_closed in config.yaml
// fails closed before the add-on has ever loaded. An enabled add-on that does
// not load and has no record entry (first start after enable, a new machine,
// a wiped state dir, an unusable record) gets the refusing stub from config,
// with the config's names. The mark also makes a loaded wrapper fail closed
// when its manifest does not say so (a stricter choice is the user's), and a
// disabled add-on gets nothing.
func TestFailClosedFromConfig(t *testing.T) {
	t.Run("never loaded", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeMarked)
		withLoader(t, failedLoad("kube"))
		script, stderr := f.generate(extra)
		wantStub(t, script, stderr)
		if exists(rec) {
			t.Errorf("a start where nothing loaded wrote the record: %s", readFile(t, rec))
		}
	})
	t.Run("renamed hatch", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, strings.Replace(kubeMarked, "original: kubectl-ordinary", "original: kraw", 1))
		withLoader(t, failedLoad("kube"))
		script, _ := f.generate(extra)
		if !strings.Contains(script, "function kraw {") || !strings.Contains(script, "reachable as ''kraw'") {
			t.Errorf("the stub does not use the configured escape hatch:\n%s", script)
		}
	})
	t.Run("unusable record", func(t *testing.T) {
		f, extra, rec := failClosedFixture(t, kubeMarked)
		if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rec, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		withLoader(t, failedLoad("kube"))
		script, stderr := f.generate(extra)
		if !strings.Contains(script, "function kubectl {") {
			t.Errorf("an unusable record cost the stub config.yaml asks for:\n%s", script)
		}
		if !strings.Contains(stderr, failClosedFile) {
			t.Errorf("no warning about the unusable record:\n%s", stderr)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, strings.Replace(kubeMarked, "enabled: true", "enabled: false", 1))
		withLoader(t, loaded())
		script, stderr := f.generate(extra)
		if strings.Contains(script, "kubectl") || strings.Contains(stderr, "refuses") {
			t.Errorf("a disabled add-on got a stub:\n%s\nstderr: %s", script, stderr)
		}
	})
	t.Run("mark on a loaded wrap", func(t *testing.T) {
		f, extra, _ := failClosedFixture(t, "schema: 1\naddons:\n  rbt:\n    enabled: true\n    wraps:\n      rbt:\n        fail_closed: true\n")
		withLoader(t, loaded(plainRbt()))
		script, _ := f.generate(extra)
		if !strings.Contains(script, "--fail-closed 'rbt'") {
			t.Errorf("a wrap marked fail_closed in config.yaml does not fail closed:\n%s", script)
		}
	})
}

// TestFailClosedWarningWidth: the shell-start lines about a refusing stub fit
// 80 columns, and they still name the command and point to doctor.
func TestFailClosedWarningWidth(t *testing.T) {
	f, extra, _ := failClosedFixture(t, kubeMarked)
	withLoader(t, failedLoad("kube"))
	_, stderr := f.generate(extra)
	var stub []string
	for _, line := range strings.Split(strings.TrimRight(stderr, "\n"), "\n") {
		if strings.Contains(line, "refuses") || strings.Contains(line, "doctor") {
			stub = append(stub, line)
			if len(line) > 80 {
				t.Errorf("line over 80 columns (%d): %q", len(line), line)
			}
		}
	}
	joined := strings.Join(stub, "\n")
	for _, want := range []string{"kubectl refuses until it loads", "see: my-workspace doctor"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the stub lines lack %q:\n%s", want, joined)
		}
	}
}

// TestFailClosedReplayWithoutGuard (C-CR-02): a replayed snapshot whose
// config enables a recorded add-on but whose script does not define that
// add-on's fail-closed wrapper (written by an older core that dropped it, for
// example) still gets the refusing stub, so the replay never leaves the
// command unguarded.
func TestFailClosedReplayWithoutGuard(t *testing.T) {
	f, extra, _ := failClosedFixture(t, kubeRbtEnabled)
	seedRecord(t, f, extra)
	lg := LastGood{Script: "function mw { :; }\n"}
	lg.Config = config.Default()
	lg.Config.Addons = map[string]config.Addon{"kube": {Enabled: true}}
	data, err := json.Marshal(lg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.cache, "init-last-good-bash.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeConfig("schema: [\n")
	script, stderr := f.generate(extra)
	if !strings.Contains(stderr, "using last good init") {
		t.Fatalf("no replay:\n%s", stderr)
	}
	wantStub(t, script, stderr)
}

//go:build linux

package shelltest

import (
	"os"
	"strings"
	"testing"
)

// installFormEnv is the environment of the installer's terminal runs: the
// full-screen forms need a TERM that is not dumb.
var installFormEnv = append([]string{"TERM=xterm-256color"}, installEnv...)

// TestInstallTTY (truth 2, D-08, D-10): a first install on a terminal without
// --addons shows the multi-select of the embedded add-ons (repo, which wraps
// nothing, is ticked; rbt, whose rbt is not on PATH, is not), installs what was
// ticked, runs the guided enable and asks once before writing the hook.
func TestInstallTTY(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	res := ptyRunExe(t, h, embeddedCore, installFormEnv, []string{"install"}, []Key{
		{WaitFor: "Install which add-ons?", Send: ""},
		{WaitFor: "install", Send: "\r"},
		{WaitFor: "enable add-on repo? [y/N]", Send: "y\r"},
		{WaitFor: "(command jump)", Send: "\r"},
		{WaitFor: "submit", Send: "\r"},
		{WaitFor: "Add the my-workspace hook to these files? [y/N]", Send: "y\r"},
	})
	if res.Code != 0 {
		t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
	}
	for _, rel := range []string{".local/bin/my-workspace", ".local/lib/my-workspace/addons/my-workspace-repo"} {
		if _, err := os.Stat(h.Path(rel)); err != nil {
			t.Errorf("not installed: %v\n%s", err, res.Transcript)
		}
	}
	if _, err := os.Stat(h.Path(".local/lib/my-workspace/addons/my-workspace-rbt")); err == nil {
		t.Errorf("rbt installed although it was not ticked\n%s", res.Transcript)
	}
	rc, err := os.ReadFile(h.Path(".bashrc"))
	if err != nil || !strings.Contains(string(rc), "# >>> my-workspace >>>") ||
		!strings.Contains(string(rc), h.Path(".local/bin/my-workspace")) {
		t.Errorf("hook block missing (%v):\n%s\n%s", err, rc, res.Transcript)
	}
	if cfg := enableConfig(t, h); !strings.Contains(cfg, "enabled: true") {
		t.Errorf("repo not enabled:\n%s", cfg)
	}
}

// TestInstallDowngradeTTY (D-07): an older binary asks y/N on the terminal; n
// keeps the newer core, y installs the older one.
func TestInstallDowngradeTTY(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	if r := runExe(t, h, embeddedCore, installEnv, "install", "--addons", "none", "--yes", "--no-hook"); r.RC != 0 {
		t.Fatalf("install 9.9.9-test: rc = %d\n%s", r.RC, r.Stderr)
	}
	old := copyExe(t, h, oldReleaseCore(), "old-core")
	record := func() string {
		b, _ := os.ReadFile(h.Path(".local/state/my-workspace/installed.yaml"))
		return string(b)
	}

	res := ptyRunExe(t, h, old, installFormEnv, []string{"install", "--no-hook"}, []Key{
		{WaitFor: "Install the older versions above? [y/N]", Send: "n\r"},
	})
	if res.Code != 1 || !strings.Contains(res.Transcript, "downgrade: core 9.9.9-test -> 9.9.8-test") ||
		!strings.Contains(res.Transcript, "nothing was changed") {
		t.Fatalf("n: rc = %d\n%s", res.Code, res.Transcript)
	}
	if rec := record(); !strings.Contains(rec, "version: 9.9.9-test") {
		t.Errorf("record after n:\n%s", rec)
	}
	if out, _ := runOut(t, h, h.Path(".local/bin/my-workspace"), "version"); !strings.Contains(out, "9.9.9-test") {
		t.Errorf("core after n: %q", out)
	}

	res = ptyRunExe(t, h, old, installFormEnv, []string{"install", "--no-hook"}, []Key{
		{WaitFor: "Install the older versions above? [y/N]", Send: "y\r"},
	})
	if res.Code != 0 || !strings.Contains(res.Transcript, "core 9.9.9-test -> 9.9.8-test (downgrade)") {
		t.Fatalf("y: rc = %d\n%s", res.Code, res.Transcript)
	}
	if out, _ := runOut(t, h, h.Path(".local/bin/my-workspace"), "version"); !strings.Contains(out, "9.9.8-test") {
		t.Errorf("core after y: %q", out)
	}
}

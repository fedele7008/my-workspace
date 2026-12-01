//go:build linux

package shelltest

import (
	"os"
	"strings"
	"testing"
)

// installCoreOnly installs the 9.9.9-test core (with the given add-ons) into
// home h without a terminal and returns the installed core's path.
func installCoreOnly(t *testing.T, h *Home, addons string) string {
	t.Helper()
	if r := runExe(t, h, embeddedCore, installEnv, "install", "--addons", addons, "--yes", "--no-hook"); r.RC != 0 {
		t.Fatalf("install: rc = %d\n%s", r.RC, r.Stderr)
	}
	return h.Path(".local/bin/my-workspace")
}

// TestAddonsInstallPickTTY (D-10, Phase 04.4 picker rule): with no name on a
// terminal, `addons install` opens the core picker over the add-ons the core
// carries that are not installed; the pick is installed and goes through the
// guided enable (y/N, then the names form).
func TestAddonsInstallPickTTY(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	core := installCoreOnly(t, h, "none")
	res := ptyRunExe(t, h, core, installFormEnv, []string{"addons", "install"}, []Key{
		{WaitFor: "which add-on to install?", Send: ""},
		// "re" would also match rbt's summary ("wrapper and review"): the
		// picker matches every cell, so type the whole name.
		// The image ships repo, rbt and kube.
		{WaitFor: "3/3", Send: "repo"},
		{WaitFor: "1/3", Send: "\r"},
		{WaitFor: "enable add-on repo? [y/N]", Send: "y\r"},
		{WaitFor: "(command jump)", Send: "\r"},
		{WaitFor: "submit", Send: "\r"},
	})
	if res.Code != 0 {
		t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
	}
	if !strings.Contains(res.Transcript, "add-on repo 9.9.9-test installed from embedded") {
		t.Errorf("transcript lacks the install line:\n%s", res.Transcript)
	}
	if _, err := os.Stat(h.Path(".local/lib/my-workspace/addons/my-workspace-repo")); err != nil {
		t.Errorf("repo not installed: %v\n%s", err, res.Transcript)
	}
	if _, err := os.Stat(h.Path(".local/lib/my-workspace/addons/my-workspace-rbt")); err == nil {
		t.Errorf("rbt installed although it was not picked\n%s", res.Transcript)
	}
	if cfg := enableConfig(t, h); !strings.Contains(cfg, "  repo:\n    enabled: true") {
		t.Errorf("repo not enabled:\n%s", cfg)
	}
	rec, _ := os.ReadFile(h.Path(".local/state/my-workspace/installed.yaml"))
	if !strings.Contains(string(rec), "    repo:\n") {
		t.Errorf("repo not recorded:\n%s", rec)
	}
}

// TestAddonsPurgeTTY (D-11): `addons uninstall --purge` lists the files it
// would delete and asks y/N on the terminal; n changes nothing (exit 1), y
// deletes the declared file and removes the add-on.
func TestAddonsPurgeTTY(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	core := installCoreOnly(t, h, "repo")
	data := h.Path(".config/my-workspace/repo.yaml")
	if err := os.WriteFile(data, []byte("schema: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := h.Path(".local/lib/my-workspace/addons/my-workspace-repo")
	ask := "Delete these files? [y/N]"

	res := ptyRunExe(t, h, core, installFormEnv, []string{"addons", "uninstall", "repo", "--purge"}, []Key{
		{WaitFor: ask, Send: "n\r"},
	})
	if res.Code != 1 || !strings.Contains(res.Transcript, "nothing was changed") ||
		!strings.Contains(res.Transcript, "~/.config/my-workspace/repo.yaml") {
		t.Fatalf("n: rc = %d\n%s", res.Code, res.Transcript)
	}
	for _, p := range []string{data, exe} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("n removed %s: %v", p, err)
		}
	}
	if cfg := enableConfig(t, h); !strings.Contains(cfg, "  repo:\n    enabled: true") {
		t.Errorf("n disabled repo:\n%s", cfg)
	}

	res = ptyRunExe(t, h, core, installFormEnv, []string{"addons", "uninstall", "repo", "--purge"}, []Key{
		{WaitFor: ask, Send: "y\r"},
	})
	if res.Code != 0 || !strings.Contains(res.Transcript, "deleted ~/.config/my-workspace/repo.yaml") {
		t.Fatalf("y: rc = %d\n%s", res.Code, res.Transcript)
	}
	for _, p := range []string{data, exe} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("y kept %s", p)
		}
	}
	if cfg := enableConfig(t, h); !strings.Contains(cfg, "  repo:\n    enabled: false") {
		t.Errorf("y: addons.repo not kept disabled:\n%s", cfg)
	}
}

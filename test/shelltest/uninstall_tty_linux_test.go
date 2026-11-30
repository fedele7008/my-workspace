//go:build linux

package shelltest

import (
	"os"
	"strings"
	"testing"
)

// TestUninstallTTY (D-15, D-16): on a terminal uninstall asks y/N; n keeps
// everything (exit 1), y removes it.
func TestUninstallTTY(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	if r := runExe(t, h, embeddedCore, installEnv, "install", "--addons", "repo", "--yes", "--shell", "bash"); r.RC != 0 {
		t.Fatalf("install: rc = %d\n%s", r.RC, r.Stderr)
	}
	core := h.Path(".local/bin/my-workspace")
	addon := h.Path(".local/lib/my-workspace/addons/my-workspace-repo")
	rcBefore, err := os.ReadFile(h.Path(".bashrc"))
	if err != nil {
		t.Fatal(err)
	}

	res := ptyRunExe(t, h, core, installFormEnv, []string{"uninstall"}, []Key{
		{WaitFor: "Remove my-workspace and 1 add-on? [y/N]", Send: "n\r"},
	})
	if res.Code != 1 || !strings.Contains(res.Transcript, "nothing was changed") {
		t.Fatalf("n: rc = %d\n%s", res.Code, res.Transcript)
	}
	for _, p := range []string{core, addon} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("n removed %s: %v", p, err)
		}
	}
	if b, _ := os.ReadFile(h.Path(".bashrc")); string(b) != string(rcBefore) {
		t.Errorf(".bashrc changed after n:\n%s", b)
	}

	res = ptyRunExe(t, h, core, installFormEnv, []string{"uninstall"}, []Key{
		{WaitFor: "Remove my-workspace and 1 add-on? [y/N]", Send: "y\r"},
	})
	if res.Code != 0 || !strings.Contains(res.Transcript, "core removed: ~/.local/bin/my-workspace") {
		t.Fatalf("y: rc = %d\n%s", res.Code, res.Transcript)
	}
	for _, p := range []string{core, addon} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("y left %s (%v)", p, err)
		}
	}
	if b, _ := os.ReadFile(h.Path(".bashrc")); strings.Contains(string(b), "# >>> my-workspace >>>") {
		t.Errorf(".bashrc still hooked:\n%s", b)
	}
}

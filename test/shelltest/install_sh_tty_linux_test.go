//go:build linux

package shelltest

import (
	"os"
	"strings"
	"testing"
)

// TestInstallShPipedTTY (research Pitfall 8, D-05): under `curl | sh` the
// script itself arrives on the shell's stdin, so the core's questions must use
// the terminal. Without --yes the guided enable (y/N, then the names form)
// and the hook question are answered on the pty, and the hook lands in
// ~/.bashrc.
func TestInstallShPipedTTY(t *testing.T) {
	RequireContainer(t)
	if Lane() == "busybox" {
		t.Skip("the busybox one-shot runs TestInstallShBusybox")
	}
	m := startMirror(t)
	h := newInstallShHome(t)
	h.WriteFile(".bashrc", "# the user's own bashrc\nalias ll='ls -l'\n")
	env := append(installShEnv(h, m.URL+"/9.9.9-test/install.sh", "--addons repo",
		"MW_INSTALL_SOURCE="+m.URL+"/9.9.9-test"), "TERM=xterm-256color")
	res := ptyRunExe(t, h, "/bin/sh", env, []string{"-c", curlPipe}, []Key{
		{WaitFor: "enable add-on repo? [y/N]", Send: "y\r"},
		{WaitFor: "(command jump)", Send: "\r"},
		{WaitFor: "submit", Send: "\r"},
		{WaitFor: "Add the my-workspace hook", Send: "y\r"},
	})
	if res.Code != 0 {
		t.Fatalf("rc = %d\n%s", res.Code, res.Transcript)
	}
	rc, err := os.ReadFile(h.Path(".bashrc"))
	if err != nil || !strings.Contains(string(rc), "# >>> my-workspace >>>") ||
		!strings.Contains(string(rc), h.Path(".local/bin/my-workspace")) {
		t.Errorf("hook block missing (%v):\n%s\n%s", err, rc, res.Transcript)
	}
	if !strings.HasPrefix(string(rc), "# the user's own bashrc\n") {
		t.Errorf("the user's lines were not kept:\n%s", rc)
	}
	if cfg := enableConfigOf(t, h); !strings.Contains(cfg, "  repo:\n    enabled: true") {
		t.Errorf("repo not enabled:\n%s", cfg)
	}
	assertTmpEmpty(t, h)
}

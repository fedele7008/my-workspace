package shelltest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// Installer fixtures (Plan 07): the release-style core carrying the 9.9.9-test
// add-ons, and the 9.9.8-test release core for this CPU.
const embeddedCore = "/opt/mw/embedded/bin/my-workspace"

func oldReleaseCore() string {
	return "/opt/mw/release/9.9.8-test/my-workspace_linux_" + runtime.GOARCH
}

// installEnv is what an installer run adds to the home's environment: the
// default add-on dir (D-06) instead of the harness's /opt/mw/addons, and bash
// as the user's shell.
var installEnv = []string{"MW_ADDON_DIR=", "SHELL=/bin/bash"}

// runExe runs exe directly (no shell, no pty, stdin /dev/null) in home h with
// the home's environment plus extra.
func runExe(t *testing.T, h *Home, exe string, extra []string, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(exe, args...)
	cmd.Dir = h.Dir
	cmd.Env = mergeEnv(h.Env(), extra)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	rc := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %s %v: %v", exe, args, err)
		}
		rc = ee.ExitCode()
	}
	return runResult{RC: rc, Stderr: stderr.String()}
}

// runOut runs exe directly in home h and returns its stdout and exit status.
func runOut(t *testing.T, h *Home, exe string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(exe, args...)
	cmd.Dir = h.Dir
	cmd.Env = h.Env()
	out, err := cmd.Output()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &ee):
		return string(out), ee.ExitCode()
	}
	t.Fatalf("run %s %v: %v", exe, args, err)
	return "", 0
}

// copyExe copies src into the home as an executable and returns its path.
func copyExe(t *testing.T, h *Home, src, rel string) string {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	p := h.Path(rel)
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestInstallHookStartsShell (D-08, INST-02): after `install --addons repo
// --yes` in a fresh home, a new interactive or login shell of every kind reads
// the hook block install wrote and has the repo add-on's function.
func TestInstallHookStartsShell(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	r := runExe(t, h, embeddedCore, installEnv, "install", "--addons", "repo", "--yes", "--shell", "bash,zsh,fish")
	if r.RC != 0 {
		t.Fatalf("install --addons repo --yes: rc = %d\n%s", r.RC, r.Stderr)
	}
	for _, rc := range []string{".bashrc", "z/.zshrc", ".config/fish/config.fish"} {
		b, err := os.ReadFile(h.Path(rc))
		if err != nil {
			t.Fatalf("install did not write %s: %v\n%s", rc, err, r.Stderr)
		}
		if strings.Contains(string(b), "/opt/mw/") || !strings.Contains(string(b), h.Path(".local/bin/my-workspace")) {
			t.Errorf("%s does not hook the installed core:\n%s", rc, b)
		}
	}
	ForEachShellModeIn(t, []Mode{Interactive, Login}, func(t *testing.T, sh Shell, mode Mode) {
		s := Start(t, h, sh, mode, StartOpts{KeepRC: true, ExtraEnv: []string{"MW_ADDON_DIR="}})
		if got := s.TypeOf("rj"); got != "function" {
			t.Errorf("TypeOf(rj) = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
	})
}

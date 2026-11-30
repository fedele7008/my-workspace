package shelltest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// rootOneshotEnv switches TestInstallAsRoot on. Only the root one-shot of
// `make test-install-oneshots` sets it (test-only, never read by a binary).
const rootOneshotEnv = "MW_ROOT_ONESHOT"

// rootPrefix and rootHome are tmpfs mounts of the root one-shot.
const (
	rootPrefix = "/srv/mw"
	rootHome   = "/root"
)

// runAsRoot runs exe with the root one-shot's environment (HOME=/root, the
// real XDG defaults under it, bash as the shell) and stdin /dev/null.
func runAsRoot(t *testing.T, exe string, args ...string) shResult {
	t.Helper()
	cmd := exec.Command(exe, args...)
	cmd.Dir = rootHome
	cmd.Env = []string{
		"HOME=" + rootHome,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"TERM=dumb",
		"LANG=C.UTF-8",
		"SHELL=/bin/bash",
		"USER=root",
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := shResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %s %v: %v", exe, args, err)
		}
		res.RC = ee.ExitCode()
	}
	return res
}

// rootHomeEntries lists everything under /root, relative to it.
func rootHomeEntries(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(rootHome, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != rootHome {
			rel, _ := filepath.Rel(rootHome, p)
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestInstallAsRoot (research Pitfall 7, INST-13): a sudo-style install with
// --prefix places the core and the add-on under the prefix only, asks nothing
// about a hook and writes nothing in root's home; the installed core finds the
// add-on next to itself; a root uninstall removes both files again. It runs
// only as root in the root one-shot (MW_ROOT_ONESHOT=1, HOME=/root a tmpfs).
func TestInstallAsRoot(t *testing.T) {
	if os.Getenv(rootOneshotEnv) != "1" || os.Geteuid() != 0 {
		t.Skipf("runs only as root with %s=1 (make test-install-oneshots)", rootOneshotEnv)
	}
	if _, err := os.Stat(containerSentinel); err != nil {
		t.Fatalf("%s=1 outside a test container (%s missing): refusing to run as root", rootOneshotEnv, containerSentinel)
	}
	if os.Getenv("HOME") != rootHome {
		t.Fatalf("HOME=%q, want %s (a tmpfs in the one-shot)", os.Getenv("HOME"), rootHome)
	}
	if before := rootHomeEntries(t); len(before) > 0 {
		t.Fatalf("%s is not empty before the test: %v", rootHome, before)
	}
	core := rootPrefix + "/bin/my-workspace"
	repo := rootPrefix + "/lib/my-workspace/addons/my-workspace-repo"

	r := runAsRoot(t, embeddedCore, "install", "--prefix", rootPrefix, "--addons", "repo", "--yes")
	if r.RC != 0 {
		t.Fatalf("install: rc = %d\n%s", r.RC, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "running as root") {
		t.Errorf("install did not say it runs as root:\n%s", r.Stderr)
	}
	for _, p := range []string{core, repo} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v (mode %v), want an executable 0755 file", p, err, fi)
		}
	}
	if got := rootHomeEntries(t); len(got) > 0 {
		t.Errorf("install wrote in %s: %v\n%s", rootHome, got, r.Stderr)
	}

	if strings.Contains(r.Stderr, "Add the my-workspace hook") {
		t.Errorf("a root install offered the hook:\n%s", r.Stderr)
	}

	// The installed core finds the add-on next to itself (core-relative
	// lookup), with no MW_ADDON_DIR and nothing in root's home.
	r = runAsRoot(t, core, "addons", "list")
	seen := false
	for _, line := range strings.Split(r.Stdout, "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "repo" && f[1] == "yes" {
			seen = true
		}
	}
	if r.RC != 0 || !seen {
		t.Errorf("addons list: rc = %d, want repo installed\nstdout:\n%s\nstderr:\n%s", r.RC, r.Stdout, r.Stderr)
	}
	if got := rootHomeEntries(t); len(got) > 0 {
		t.Errorf("addons list wrote in %s: %v", rootHome, got)
	}

	r = runAsRoot(t, core, "uninstall", "--prefix", rootPrefix, "--yes")
	if r.RC != 0 {
		t.Fatalf("uninstall: rc = %d\n%s", r.RC, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "running as root") {
		t.Errorf("uninstall did not say it runs as root:\n%s", r.Stderr)
	}
	for _, p := range []string{core, repo} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("uninstall left %s", p)
		}
	}
	if got := rootHomeEntries(t); len(got) > 0 {
		t.Errorf("%s is not empty after the uninstall: %v", rootHome, got)
	}
	var left []string
	_ = filepath.WalkDir(rootPrefix, func(p string, _ os.DirEntry, err error) error {
		if err == nil && p != rootPrefix {
			left = append(left, p)
		}
		return nil
	})
	t.Logf("left under %s after the uninstall: %v", rootPrefix, left)
}

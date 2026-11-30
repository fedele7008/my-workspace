package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// distCheckRepo is a throwaway git repository holding a copy of the Makefile
// (and the two files it includes), a tracked folder cmd/, an ignored dist/ and
// build/, so make release-dist-check can be run against it without touching the
// real checkout. It never runs the real release-snapshot recipe: that deletes
// RELEASE_DIST.
func distCheckRepo(t *testing.T) string {
	t.Helper()
	for _, bin := range []string{"make", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not installed", bin)
		}
	}
	dir := t.TempDir()
	for _, rel := range []string{"Makefile", "test/rb/images.env", "test/release/images.env"} {
		b := readRepoFile(t, rel)
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for rel, body := range map[string]string{
		".gitignore":      "/dist/\n/build/\n",
		"cmd/main.go":     "package main\n",
		"tools/x/x.go":    "package x\n",
		"dist/old/a":      "old\n",
		"stray/keep.txt":  "untracked, not ignored\n",
		"hold/.keep":      "",
		"build/out/b.txt": "ignored\n",
	} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", ".gitignore", "cmd", "tools"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// runDistCheck runs make release-dist-check with RELEASE_DIST=value in dir and
// returns the exit code and stderr.
func runDistCheck(t *testing.T, dir, value string) (int, string) {
	t.Helper()
	cmd := exec.Command("make", "-s", "release-dist-check", "RELEASE_DIST="+value)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH")}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("make: %v", err)
		}
		return ee.ExitCode(), stderr.String()
	}
	return 0, stderr.String()
}

// C-WR-03: release-snapshot deletes RELEASE_DIST first, so the path must be a
// folder this recipe may delete: no source, nothing git tracks, nothing it
// cannot get back, and no character that reaches the shell or buildx.
func TestReleaseDistGuard(t *testing.T) {
	dir := distCheckRepo(t)
	refused := []string{
		"", ".", "./", "/tmp/x", "..", "../x", "a/../b", "-rf", ".git", ".git/hooks", "./.git",
		"cmd", "cmd/", "./cmd", "tools", "tools/x", ".gitignore",
		"stray", // exists, not empty, not ignored: unrecoverable
		"a b", "a,b", "a'b", `a"b`, "a;b", "a`b`", "a\\b", "a\nb",
		"dist,type=tar", // would add a buildx output option
	}
	for _, v := range refused {
		code, stderr := runDistCheck(t, dir, v)
		if code == 0 || !strings.Contains(stderr, "RELEASE_DIST") {
			t.Errorf("RELEASE_DIST=%q: exit %d, want a refusal naming RELEASE_DIST\n%s", v, code, stderr)
		}
	}
	accepted := []string{
		"dist",         // ignored and not empty
		"dist/",        // the same, with a slash
		"build/out",    // ignored and not empty
		"build/new",    // does not exist
		"fresh",        // does not exist
		"emptydir",     // exists but empty
		"a.b_c-d/e/f2", // allowed characters only
	}
	for _, v := range accepted {
		if code, stderr := runDistCheck(t, dir, v); code != 0 {
			t.Errorf("RELEASE_DIST=%q: exit %d, want it accepted\n%s", v, code, stderr)
		}
	}
	// Nothing was deleted or created by the check.
	for _, rel := range []string{"cmd/main.go", "stray/keep.txt", "dist/old/a", "build/out/b.txt", "tools/x/x.go"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Errorf("%s is gone: %v", rel, err)
		}
	}
}

// The recipe must run the guard before it deletes anything, and must pass the
// value to the shell through the environment, not through recipe text.
func TestReleaseSnapshotUsesGuard(t *testing.T) {
	mk := string(readRepoFile(t, "Makefile"))
	if !strings.Contains(mk, "\nrelease-snapshot: release-dist-check\n") {
		t.Error("release-snapshot does not depend on release-dist-check")
	}
	if strings.Contains(mk, `rm -rf "$(RELEASE_DIST)"`) || strings.Contains(mk, "dest=$(RELEASE_DIST)") {
		t.Error("RELEASE_DIST is expanded into recipe text; use $$RELEASE_DIST")
	}
}

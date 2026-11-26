package rb

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// WR-02: seed-git.sh builds each demo repository under a temporary name and moves it into
// place at the end, and a repository without its last branch is rebuilt, so a run that died
// half way is repaired by the next one. SEED_REPOS stands in for /repos.

func seedGit(t *testing.T, repos string) string {
	t.Helper()
	cmd := exec.Command("sh", "test/rb/seed-git.sh")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "SEED_REPOS="+repos, "SEED_HOME="+t.TempDir())
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("seed-git.sh: %v\n%s", err, b)
	}
	return string(b)
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, b)
	}
	return strings.TrimSpace(string(b))
}

func TestSeedGitIsRepairableAndIdempotent(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repos := t.TempDir()
	seedGit(t, repos)
	for _, r := range []string{"demo-core", "demo-tools"} {
		dir := filepath.Join(repos, r+".git")
		for _, br := range []string{"master", "with-rc"} {
			gitIn(t, dir, "rev-parse", "--verify", "refs/heads/"+br)
		}
	}
	entries, _ := os.ReadDir(repos)
	if len(entries) != 2 {
		t.Errorf("repos holds %d entries after a clean run, want 2 (no temporary leftovers): %v", len(entries), entries)
	}

	// A second run changes nothing.
	core := filepath.Join(repos, "demo-core.git")
	before := gitIn(t, core, "rev-parse", "master", "with-rc")
	seedGit(t, repos)
	if after := gitIn(t, core, "rev-parse", "master", "with-rc"); after != before {
		t.Errorf("a second run changed the refs: %q -> %q", before, after)
	}

	// A run that died after `git init --bare`: an empty repository, plus a leftover temporary one.
	tools := filepath.Join(repos, "demo-tools.git")
	if err := os.RemoveAll(tools); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "master", tools).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	stale := filepath.Join(repos, ".demo-tools.git.new")
	if err := os.MkdirAll(filepath.Join(stale, "junk"), 0o755); err != nil {
		t.Fatal(err)
	}
	seedGit(t, repos)
	for _, br := range []string{"master", "with-rc"} {
		gitIn(t, tools, "rev-parse", "--verify", "refs/heads/"+br)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Errorf("the leftover temporary repository %s survived", stale)
	}
}

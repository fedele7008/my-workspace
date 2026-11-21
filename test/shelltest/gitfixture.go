package shelltest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The git fixture builds a bare remote that every ref-typing case of `repo clone`
// and `repo scan` can use. It sticks to git 2.25 (the fish31 lane's floor): no
// `init -b` (2.28), no GIT_CONFIG_GLOBAL (2.32).
//
//	branches  main, release/7.2, release/7.10, feature/release/7.2, dup
//	tags      v7.2.1 (lightweight, on release/7.2)
//	          rel-7.3 (annotated, on release/7.10)
//	          dup (lightweight, on a commit other than branch dup)
//
// Each commit holds a BRANCH file naming the branch it was made on, so a test
// can tell from the checked-out tree which ref was cloned. The commit behind tag
// dup holds `dup-tag`.

// buildRemote creates the bare remote at dir. env is the process environment of
// the git calls (HOME and PATH at least); the fixture adds GIT_CONFIG_NOSYSTEM
// and GIT_TERMINAL_PROMPT so no host or system git configuration leaks in.
func buildRemote(dir string, env []string) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, ".fixture-work-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	env = append(append([]string(nil), env...), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	git := func(args ...string) error {
		full := append([]string{"-c", "user.name=mw", "-c", "user.email=mw@test",
			"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)
		cmd := exec.Command("git", full...)
		cmd.Dir = work
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %v\n%s", args, err, out)
		}
		return nil
	}
	commit := func(branchFile string) error {
		if err := os.WriteFile(filepath.Join(work, "BRANCH"), []byte(branchFile+"\n"), 0o644); err != nil {
			return err
		}
		if err := git("add", "BRANCH"); err != nil {
			return err
		}
		return git("commit", "-q", "-m", "on "+branchFile)
	}

	steps := []func() error{
		func() error { return git("init", "-q", ".") },
		func() error { return git("symbolic-ref", "HEAD", "refs/heads/main") },
		func() error { return commit("main") },
	}
	for _, b := range []string{"release/7.2", "release/7.10", "feature/release/7.2", "dup"} {
		steps = append(steps,
			func() error { return git("checkout", "-q", "-b", b, "refs/heads/main") },
			func() error { return commit(b) },
		)
	}
	steps = append(steps,
		func() error { return git("tag", "v7.2.1", "refs/heads/release/7.2") },
		func() error { return git("tag", "-a", "-m", "release 7.3", "rel-7.3", "refs/heads/release/7.10") },
		// tag dup: a commit that no branch points at.
		func() error { return git("checkout", "-q", "--detach", "refs/heads/main") },
		func() error { return commit("dup-tag") },
		func() error { return git("tag", "dup") },
		func() error { return git("checkout", "-q", "main") },
		func() error { return git("clone", "-q", "--bare", ".", dir) },
	)
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// makeRemote builds the fixture remote at <home>/remotes/prod.git.
func makeRemote(t *testing.T, h *Home) string {
	t.Helper()
	dir := h.Path("remotes/prod.git")
	if err := buildRemote(dir, h.Env()); err != nil {
		t.Fatalf("build git fixture: %v", err)
	}
	return dir
}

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

// buildVersionRemote creates a second bare remote at dir, for the clone-collision
// cases (D-05, D-06): HEAD -> main and branches main, 1.0.0 and 1.0.0-temp, one
// commit each writing its branch name to BRANCH. It is separate from buildRemote
// so the shared fixture's ref list never changes under the other tests.
func buildVersionRemote(dir string, env []string) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, ".fixture-work-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	commit := func(branch string) error {
		if err := os.WriteFile(filepath.Join(work, "BRANCH"), []byte(branch+"\n"), 0o644); err != nil {
			return err
		}
		if err := gitIn(work, env, "add", "BRANCH"); err != nil {
			return err
		}
		return gitIn(work, env, "commit", "-q", "-m", "on "+branch)
	}
	steps := []func() error{
		func() error { return gitIn(work, env, "init", "-q", ".") },
		func() error { return gitIn(work, env, "symbolic-ref", "HEAD", "refs/heads/main") },
		func() error { return commit("main") },
	}
	for _, b := range []string{"1.0.0", "1.0.0-temp"} {
		steps = append(steps,
			func() error { return gitIn(work, env, "checkout", "-q", "-b", b, "refs/heads/main") },
			func() error { return commit(b) },
		)
	}
	steps = append(steps,
		func() error { return gitIn(work, env, "checkout", "-q", "main") },
		func() error { return gitIn(work, env, "clone", "-q", "--bare", ".", dir) },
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

// gitIn runs git in dir with the fixture's neutral identity and config, so no
// host or system configuration leaks in. env is the process environment (HOME and
// PATH at least).
func gitIn(dir string, env []string, args ...string) error {
	env = append(append([]string(nil), env...), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	full := append([]string{"-c", "user.name=mw", "-c", "user.email=mw@test",
		"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return nil
}

// buildScanTree lays out the existing clones `repo scan` is tested on, under root
// (absolute), all cloned from remote (the bare fixture remote of buildRemote).
//
//	prod-7.2             clone -b release/7.2     (depth 1)
//	prod/7.10            clone -b release/7.10    (depth 2)
//	tagged               detached at tag v7.2.1
//	detached             detached at a new commit no tag points to
//	dupclone             branch dup, while a tag dup exists
//	noremote             git init plus one commit, no origin
//	.hidden/x            a clone inside a hidden directory (never reported)
//	prod-7.2/vendor/inner  a repository nested inside a clone (never reported)
//	deep/a/b             a clone at depth 3 (reported only with --depth 3)
//	fsmon                a clone whose core.fsmonitor is a script that creates
//	                     root/FSMON_RAN: the trap that proves scan runs no git
//	                     command that reads the index or the working tree
func buildScanTree(remote, root string, env []string) error {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	clone := func(ref, rel string) error {
		dest := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		args := []string{"clone", "-q"}
		if ref != "" {
			args = append(args, "-b", ref)
		}
		return gitIn(root, env, append(args, "--", remote, dest)...)
	}
	steps := []func() error{
		func() error { return clone("release/7.2", "prod-7.2") },
		func() error { return clone("release/7.10", "prod/7.10") },
		func() error { return clone("v7.2.1", "tagged") },
		func() error { return clone("", "detached") },
		func() error {
			d := filepath.Join(root, "detached")
			if err := os.WriteFile(filepath.Join(d, "BRANCH"), []byte("detached\n"), 0o644); err != nil {
				return err
			}
			if err := gitIn(d, env, "add", "BRANCH"); err != nil {
				return err
			}
			if err := gitIn(d, env, "commit", "-q", "-m", "on detached"); err != nil {
				return err
			}
			return gitIn(d, env, "checkout", "-q", "--detach", "HEAD")
		},
		func() error { return clone("dup", "dupclone") },
		func() error {
			d := filepath.Join(root, "noremote")
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
			if err := gitIn(d, env, "init", "-q", "."); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(d, "README"), []byte("noremote\n"), 0o644); err != nil {
				return err
			}
			if err := gitIn(d, env, "add", "README"); err != nil {
				return err
			}
			return gitIn(d, env, "commit", "-q", "-m", "first")
		},
		func() error { return clone("main", ".hidden/x") },
		func() error {
			d := filepath.Join(root, "prod-7.2", "vendor", "inner")
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
			return gitIn(d, env, "init", "-q", ".")
		},
		func() error { return clone("main", "deep/a/b") },
		func() error {
			if err := clone("main", "fsmon"); err != nil {
				return err
			}
			hook := filepath.Join(root, "fsmon-hook.sh")
			script := "#!/bin/sh\ntouch '" + filepath.Join(root, "FSMON_RAN") + "'\nexit 0\n"
			if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
				return err
			}
			return gitIn(filepath.Join(root, "fsmon"), env, "config", "core.fsmonitor", hook)
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

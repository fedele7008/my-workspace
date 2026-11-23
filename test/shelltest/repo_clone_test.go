package shelltest

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestLaneGit: every lane has a real git of at least 2.25 at /usr/bin/git. The
// argv-logging fake under /opt/mw/fixtures/bin is opt-in and must not shadow it.
func TestLaneGit(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	if _, err := os.Stat("/usr/bin/git"); err != nil {
		t.Fatalf("/usr/bin/git: %v", err)
	}
	cmd := exec.Command("git", "--version")
	cmd.Env = h.Env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git --version: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`git version (\d+)\.(\d+)`).FindStringSubmatch(string(out))
	if m == nil {
		t.Fatalf("cannot parse %q", out)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 2 || (major == 2 && minor < 25) {
		t.Fatalf("lane git is %s.%s, want >= 2.25", m[1], m[2])
	}
	t.Logf("lane %s: %s", Lane(), strings.TrimSpace(string(out)))

	// `repo clone` with no ref reads the remote's default branch from
	// `git ls-remote --symref` (D-08): every lane's git must print the HEAD symref.
	remote := makeRemote(t, h)
	ls := exec.Command("git", "ls-remote", "--symref", "--", remote)
	ls.Env = h.Env()
	lsOut, err := ls.CombinedOutput()
	if err != nil {
		t.Fatalf("git ls-remote --symref: %v\n%s", err, lsOut)
	}
	if !strings.Contains(string(lsOut), "ref: refs/heads/main\tHEAD\n") {
		t.Fatalf("git ls-remote --symref lacks the HEAD symref line:\n%s", lsOut)
	}
}

// TestRepoClone (SC1, REPO-02): in a live shell `repo clone ~/remotes/prod.git
// release/7.10` makes a full-branch clone in ~/work/prod-7.10, registers it
// and cds the shell into it.
func TestRepoClone(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			makeRemote(t, h)
			enableRepo(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.Run("repo clone ~/remotes/prod.git release/7.10")
			if r.RC != 0 {
				t.Fatalf("repo clone rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			want := h.Path("work/prod-7.10")
			if r.PWD != want {
				t.Fatalf("PWD after repo clone = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
			if got := readFile(t, want+"/BRANCH"); got != "release/7.10\n" {
				t.Errorf("BRANCH = %q, want %q", got, "release/7.10\n")
			}
			yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml"))
			for _, w := range []string{"dir: prod-7.10", "ref_type: branch", "ref: release/7.10", "parent: ~/work"} {
				if !strings.Contains(yaml, w) {
					t.Errorf("repo.yaml lacks %q:\n%s", w, yaml)
				}
			}
		})
	}
}

// TestRepoCloneInterrupted (REPO-02): Ctrl-C during the clone, delivered the way
// a terminal does it (SIGINT to the whole foreground process group), makes the
// add-on wait for git, remove its hidden temporary directory and exit 130. No
// directory, no temp directory, no stray git and no profile is left behind.
func TestRepoCloneInterrupted(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	remote := makeRemote(t, h)
	enableRepo(h)
	ready := h.Path("clone.ready")
	// A git that, for `clone`, leaves a partial directory (its last argument),
	// says it is ready and then sleeps; anything else runs the real git.
	h.WriteFile("fakebin/git", "#!/bin/sh\n"+
		"for a in \"$@\"; do\n"+
		"\tif [ \"$a\" = clone ]; then\n"+
		"\t\tfor last; do :; done\n"+
		"\t\tmkdir -p \"$last\" && echo partial > \"$last/partial.txt\"\n"+
		"\t\t: > '"+ready+"'\n"+
		"\t\texec sleep 31\n"+
		"\tfi\n"+
		"done\n"+
		"exec /usr/bin/git \"$@\"\n")
	if err := os.Chmod(h.Path("fakebin/git"), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(coreBin, "run", "repo", "repo", "--", "clone", remote, "release/7.10")
	cmd.Dir = h.Dir
	env := h.Env()
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + h.Path("fakebin") + ":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin"
		}
	}
	cmd.Env = append(env, "MW_SHELL=bash")
	// stderr goes to a file, not a pipe: Wait must not hang on a stray sleeper
	// holding a pipe open, and a failure shows the add-on's own message.
	errFile, err := os.Create(h.Path("core.stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()
	cmd.Stderr = errFile
	coreStderr := func() string {
		data, _ := os.ReadFile(h.Path("core.stderr"))
		return string(data)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(stepTimeout)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			t.Fatalf("the clone never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 130 {
			t.Fatalf("core exit = %v, want exit status 130\nstderr:\n%s", err, coreStderr())
		}
	case <-time.After(stepTimeout):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatalf("core did not exit after SIGINT\nstderr:\n%s", coreStderr())
	}
	if msg := "repo: clone interrupted; nothing was kept"; !strings.Contains(coreStderr(), msg) {
		t.Errorf("stderr lacks %q:\n%s", msg, coreStderr())
	}

	if _, err := os.Stat(h.Path("work/prod-7.10")); err == nil {
		t.Errorf("work/prod-7.10 exists after an interrupted clone")
	}
	ents, err := os.ReadDir(h.Path("work"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, e := range ents {
		t.Errorf("left behind under work/: %s", e.Name())
	}
	if data, err := os.ReadFile(h.Path(".config/my-workspace/repo.yaml")); err == nil && strings.Contains(string(data), "prod-7.10") {
		t.Errorf("repo.yaml registers the interrupted clone:\n%s", data)
	}
	if pids := sleepersOwnedByUs(t, "31"); len(pids) != 0 {
		t.Errorf("stray sleepers left behind: %v", pids)
	}
}

// TestRepoClonePicker (FB-07, D-08, D-09): `repo clone <url>` with no ref, in a
// live shell, opens the core picker over the remote's branches and tags with the
// default branch on the first row. Enter on the empty query takes it, typing
// narrows to another ref, and Esc cancels with exit 130 and nothing cloned.
func TestRepoClonePicker(t *testing.T) {
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			t.Run("default", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				makeRemote(t, h)
				enableRepo(h)
				s := Start(t, h, sh, Interactive, StartOpts{})

				r := s.RunKeys("repo clone ~/remotes/prod.git", Key{WaitFor: "(default)", Send: "\r"})
				if r.RC != 0 {
					t.Fatalf("repo clone rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if want := h.Path("work/prod-main"); r.PWD != want {
					t.Fatalf("PWD = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
				}
				// D-04: the picker names the command the user typed.
				if !strings.Contains(s.Transcript(), "repo clone: choose a ref") {
					t.Errorf("the ref picker shows no title\ntranscript:\n%s", s.Transcript())
				}
				yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml"))
				for _, w := range []string{"ref: main", "ref_type: branch"} {
					if !strings.Contains(yaml, w) {
						t.Errorf("repo.yaml lacks %q:\n%s", w, yaml)
					}
				}
			})
			t.Run("typed", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				makeRemote(t, h)
				enableRepo(h)
				s := Start(t, h, sh, Interactive, StartOpts{})

				r := s.RunKeys("repo clone ~/remotes/prod.git", Key{WaitFor: "(default)", Send: "7.10\r"})
				if r.RC != 0 {
					t.Fatalf("repo clone rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if want := h.Path("work/prod-7.10"); r.PWD != want {
					t.Fatalf("PWD = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
				}
				if yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml")); !strings.Contains(yaml, "ref: release/7.10") {
					t.Errorf("repo.yaml lacks ref: release/7.10:\n%s", yaml)
				}
			})
			t.Run("cancel", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				makeRemote(t, h)
				enableRepo(h)
				s := Start(t, h, sh, Interactive, StartOpts{})

				r := s.RunKeys("repo clone ~/remotes/prod.git", Key{WaitFor: "(default)", Send: "\x1b"})
				if r.RC != 130 {
					t.Fatalf("repo clone rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if _, err := os.Stat(h.Path("work/prod-main")); err == nil {
					t.Errorf("work/prod-main exists after a cancelled picker")
				}
				if data, err := os.ReadFile(h.Path(".config/my-workspace/repo.yaml")); err == nil && strings.Contains(string(data), "prod-main") {
					t.Errorf("repo.yaml registers the cancelled clone:\n%s", data)
				}
			})
		})
	}
}

// TestRepoCloneDuplicateAlias (FB-05, D-06): a second clone of a remote and ref
// that is already registered asks for an alias before anything is cloned,
// prefilled with the first free <name>-N. Enter takes it and the copy lands in
// its own folder under its own name; Esc cancels with exit 130 and clones nothing.
func TestRepoCloneDuplicateAlias(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			if err := buildVersionRemote(h.Path("remotes/proj.git"), h.Env()); err != nil {
				t.Fatalf("build git fixture: %v", err)
			}
			enableRepo(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.Run("repo clone ~/remotes/proj.git 1.0.0")
			if r.RC != 0 {
				t.Fatalf("first repo clone rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if want := h.Path("work/proj-1.0.0"); r.PWD != want {
				t.Fatalf("PWD after the first clone = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}

			// Esc cancels: exit 130, no second folder, nothing registered.
			r = s.RunKeys(fullScreenCmd(sh, "repo clone ~/remotes/proj.git 1.0.0"),
				Key{WaitFor: "choose an alias", Send: "\x1b"})
			if r.RC != 130 {
				t.Fatalf("cancelled repo clone rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if _, err := os.Stat(h.Path("work/proj-1.0.0-2")); err == nil {
				t.Errorf("work/proj-1.0.0-2 exists after a cancelled alias prompt")
			}
			if yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml")); strings.Contains(yaml, "proj-1.0.0-2") {
				t.Errorf("repo.yaml registers the cancelled copy:\n%s", yaml)
			}

			// Enter accepts the prefilled alias.
			r = s.RunKeys(fullScreenCmd(sh, "repo clone ~/remotes/proj.git 1.0.0"),
				Key{WaitFor: "choose an alias", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("second repo clone rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if want := h.Path("work/proj-1.0.0-2"); r.PWD != want {
				t.Fatalf("PWD after the second clone = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
			wantYAML(t, h, "alias: proj-1.0.0-2", "dir: proj-1.0.0-2")
		})
	}
}

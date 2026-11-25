package rbtaddon

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
)

// execCall is one call of the execRbt seam.
type execCall struct {
	path string
	argv []string
	env  []string
}

// wrapEnv is a test fixture: an App whose stderr is captured and whose Getenv
// reads env, with the lookRbt and execRbt seams replaced so the test never reads
// the developer's PATH and never replaces the test process with a real exec.
type wrapEnv struct {
	a      *App
	stderr *bytes.Buffer
	execs  []execCall
}

// newWrapEnv installs the seams and restores them, and the wrapFault hook and the
// verb registry, when the test ends. lookErr, when set, is what lookRbt fails
// with; execErr is what execRbt returns (nil pretends the exec started rbt).
func newWrapEnv(t *testing.T, env map[string]string, lookErr, execErr error) *wrapEnv {
	t.Helper()
	w := &wrapEnv{stderr: &bytes.Buffer{}}
	w.a = &App{
		Ctx:    addonsdk.Context{},
		Stdout: &bytes.Buffer{},
		Stderr: w.stderr,
		Getenv: func(k string) string { return env[k] },
	}
	oldLook, oldExec, oldFault, oldSubs, oldChild := lookRbt, execRbt, wrapFault, slices.Clone(subcommands), runChildFn
	t.Cleanup(func() {
		lookRbt, execRbt, wrapFault, subcommands, runChildFn = oldLook, oldExec, oldFault, oldSubs, oldChild
	})
	lookRbt = func() (string, error) {
		if lookErr != nil {
			return "", lookErr
		}
		return "/fake/bin/rbt", nil
	}
	execRbt = func(path string, argv, envv []string) error {
		w.execs = append(w.execs, execCall{path: path, argv: slices.Clone(argv), env: slices.Clone(envv)})
		return execErr
	}
	// A call that runs rbt as a waited child (the verb post, a run hook) is recorded
	// the same way as an exec, and rbt prints nothing and exits 0.
	runChildFn = func(path string, argv, envv []string, tee bool) (int, []byte, error) {
		w.execs = append(w.execs, execCall{path: path, argv: slices.Clone(argv), env: slices.Clone(envv)})
		return 0, nil, execErr
	}
	wrapFault = nil
	return w
}

// registerTestVerb adds a verb that records that it ran.
func registerTestVerb(name string, ran *bool) {
	register(subcommand{names: []string{name}, summary: "test verb", run: func(a *App, args []string) int {
		*ran = true
		return 0
	}})
}

// TestSafeWrapNestedPassesVerbThrough: a call made while MW_RBT_WRAP_ACTIVE is set
// is nested, so even a registered wrapper verb goes to real rbt, with the
// arguments unchanged (WRAP-03, T-04-02). Without the variable the verb runs and
// rbt is not started.
func TestSafeWrapNestedPassesVerbThrough(t *testing.T) {
	t.Run("nested", func(t *testing.T) {
		w := newWrapEnv(t, map[string]string{envWrapActive: "1"}, nil, nil)
		var ran bool
		registerTestVerb("zzverb", &ran)
		if rc := w.a.safeWrap([]string{"zzverb", "a b", "--x"}); rc != 0 {
			t.Fatalf("rc = %d, want 0", rc)
		}
		if ran {
			t.Error("the wrapper verb ran in a nested call; it must go to rbt")
		}
		if len(w.execs) != 1 {
			t.Fatalf("execRbt calls = %d, want 1", len(w.execs))
		}
		if want := []string{"rbt", "zzverb", "a b", "--x"}; !slices.Equal(w.execs[0].argv, want) {
			t.Errorf("argv = %q, want %q", w.execs[0].argv, want)
		}
	})
	t.Run("not nested", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		var ran bool
		registerTestVerb("zzverb", &ran)
		if rc := w.a.safeWrap([]string{"zzverb"}); rc != 0 {
			t.Fatalf("rc = %d, want 0", rc)
		}
		if !ran {
			t.Error("the registered verb did not run")
		}
		if len(w.execs) != 0 {
			t.Errorf("execRbt was called %d times for a wrapper verb", len(w.execs))
		}
	})
}

// TestSafeWrapPanicBeforeLaunchRunsRbt: a bug in the wrapper before anything is
// launched still ends in real rbt with the original arguments (T-04-03).
func TestSafeWrapPanicBeforeLaunchRunsRbt(t *testing.T) {
	w := newWrapEnv(t, nil, nil, nil)
	var fired bool
	wrapFault = func(phase string) {
		if phase == "before" {
			fired = true
			panic("boom before launch")
		}
	}
	args := []string{"status", "--all", "it's"}
	if rc := w.a.safeWrap(args); rc != 0 {
		t.Fatalf("rc = %d, want 0\nstderr: %s", rc, w.stderr)
	}
	if !fired {
		t.Fatal("the before-launch fault hook was never reached")
	}
	if len(w.execs) != 1 {
		t.Fatalf("execRbt calls = %d, want 1\nstderr: %s", len(w.execs), w.stderr)
	}
	if want := append([]string{"rbt"}, args...); !slices.Equal(w.execs[0].argv, want) {
		t.Errorf("argv = %q, want %q", w.execs[0].argv, want)
	}
	if !strings.Contains(w.stderr.String(), "internal error") {
		t.Errorf("stderr = %q, want a note that the wrapper had an internal error", w.stderr)
	}
}

// TestSafeWrapPanicAfterLaunchDoesNotRunRbtTwice: once rbt has been started a
// later fault must not start it again.
func TestSafeWrapPanicAfterLaunchDoesNotRunRbtTwice(t *testing.T) {
	w := newWrapEnv(t, nil, nil, nil)
	var fired bool
	wrapFault = func(phase string) {
		if phase == "after" {
			fired = true
			panic("boom after launch")
		}
	}
	_ = w.a.safeWrap([]string{"status"})
	if !fired {
		t.Fatal("the after-launch fault hook was never reached")
	}
	if len(w.execs) != 1 {
		t.Errorf("execRbt calls = %d, want exactly 1 (no second launch after a late panic)", len(w.execs))
	}
}

// TestSafeWrapPassthroughExecInput: execRbt gets real rbt's path, the argv
// ["rbt", args...] and an environment that carries MW_RBT_WRAP_ACTIVE=1 on top of
// the process environment.
func TestSafeWrapPassthroughExecInput(t *testing.T) {
	t.Setenv("MW_TEST_MARKER", "kept")
	w := newWrapEnv(t, nil, nil, nil)
	if rc := w.a.safeWrap([]string{"post", "-r", "42"}); rc != 0 {
		t.Fatalf("rc = %d, want 0", rc)
	}
	if len(w.execs) != 1 {
		t.Fatalf("execRbt calls = %d, want 1", len(w.execs))
	}
	c := w.execs[0]
	if c.path != "/fake/bin/rbt" {
		t.Errorf("path = %q, want the path lookRbt found", c.path)
	}
	if want := []string{"rbt", "post", "-r", "42"}; !slices.Equal(c.argv, want) {
		t.Errorf("argv = %q, want %q", c.argv, want)
	}
	if !slices.Contains(c.env, envWrapActive+"=1") {
		t.Errorf("env lacks %s=1", envWrapActive)
	}
	if !slices.Contains(c.env, "MW_TEST_MARKER=kept") {
		t.Error("env lost the process environment")
	}
}

// TestSafeWrapRbtNotFound: with no rbt on PATH the wrapper says so in the D-30
// wording, exits 127 and starts nothing.
func TestSafeWrapRbtNotFound(t *testing.T) {
	w := newWrapEnv(t, nil, errors.New("not found"), nil)
	if rc := w.a.safeWrap([]string{"status"}); rc != 127 {
		t.Errorf("rc = %d, want 127", rc)
	}
	if len(w.execs) != 0 {
		t.Errorf("execRbt was called %d times with no rbt on PATH", len(w.execs))
	}
	// The call is a status, so the profile note (D-14) comes first; the D-30 line
	// is the last thing printed.
	if got, want := w.stderr.String(), "no rbt profile applies here\nrbt: rbt not found on PATH\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

// TestSafeWrapExecError: a failing exec returns 126.
func TestSafeWrapExecError(t *testing.T) {
	w := newWrapEnv(t, nil, nil, errors.New("exec format error"))
	if rc := w.a.safeWrap([]string{"status"}); rc != 126 {
		t.Errorf("rc = %d, want 126\nstderr: %s", rc, w.stderr)
	}
}

package shelltest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"my-workspace/internal/dialect"
)

const coreBin = "/opt/mw/bin/my-workspace"

// runResult is one direct (pty-less) invocation of `my-workspace run`.
type runResult struct {
	RC     int
	Stderr string
}

// runCore runs the core directly with the home's explicit environment, extra
// entries appended (a later duplicate wins). No shell and no pty are involved:
// this drives `run` itself, the layer under the generated functions.
func runCore(t *testing.T, h *Home, extraEnv []string, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(coreBin, args...)
	cmd.Dir = h.Dir
	cmd.Env = append(h.Env(), extraEnv...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	rc := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %v: %v", args, err)
		}
		rc = ee.ExitCode()
	}
	return runResult{RC: rc, Stderr: stderr.String()}
}

// directiveFile creates a fresh empty 0600 file in $HOME/tmp, as the generated
// function's mktemp would.
func directiveFile(t *testing.T, h *Home) string {
	t.Helper()
	h.WriteFile("tmp/.keep", "")
	f, err := os.CreateTemp(h.Path("tmp"), "mw.")
	if err != nil {
		t.Fatalf("create directive file: %v", err)
	}
	_ = f.Close()
	return f.Name()
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

// enableExample enables the example add-on and maps bookmark work to $HOME/work.
func enableExample(h *Home) {
	h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n")
	h.WriteFile(".config/my-workspace/example.yaml", "schema: 1\nbookmarks:\n  work: "+h.Path("work")+"\n")
}

var runShells = []struct {
	name string
	sh   dialect.Shell
}{
	{"bash", dialect.Bash},
	{"zsh", dialect.Zsh},
	{"fish", dialect.Fish},
}

// TestRunExample: `run example go -- go work` leaves exactly the dialect lines
// for cd and export in the directive file (D-17), for every shell.
func TestRunExample(t *testing.T) {
	for _, tc := range runShells {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHome(t)
			enableExample(h)
			df := directiveFile(t, h)
			r := runCore(t, h, []string{"MW_DIRECTIVE_FILE=" + df, "MW_SHELL=" + tc.name},
				"run", "example", "go", "--", "go", "work")
			if r.RC != 0 {
				t.Fatalf("run rc = %d, want 0\nstderr:\n%s", r.RC, r.Stderr)
			}
			cd, err := tc.sh.RenderCd(h.Path("work"))
			if err != nil {
				t.Fatal(err)
			}
			ex, err := tc.sh.RenderExport("MW_EXAMPLE_LAST", "work")
			if err != nil {
				t.Fatal(err)
			}
			if got, want := readFile(t, df), cd+ex; got != want {
				t.Fatalf("directive file mismatch\n got: %q\nwant: %q", got, want)
			}
		})
	}
}

// TestRunNotEnabled: an add-on that config.yaml does not enable is never
// executed (ADDON-01, T-01-03). The logger add-on records every invocation, so
// an absent log proves nothing ran.
func TestRunNotEnabled(t *testing.T) {
	for _, tc := range []struct{ name, config string }{
		{"absent", "schema: 1\n"},
		{"disabled", "schema: 1\naddons:\n  logger:\n    enabled: false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHome(t)
			h.WriteConfig(tc.config)
			log := h.Path("invocations-logger")
			h.WriteFile("addons/my-workspace-logger", "#!/bin/sh\necho \"$@\" >> '"+log+"'\n")
			if err := os.Chmod(h.Path("addons/my-workspace-logger"), 0o755); err != nil {
				t.Fatal(err)
			}
			df := directiveFile(t, h)
			r := runCore(t, h, []string{"MW_ADDON_DIR=" + h.Path("addons"), "MW_DIRECTIVE_FILE=" + df, "MW_SHELL=bash"},
				"run", "logger", "main", "--", "x")
			if r.RC != 127 {
				t.Fatalf("run rc = %d, want 127\nstderr:\n%s", r.RC, r.Stderr)
			}
			if !strings.Contains(r.Stderr, "is not enabled") {
				t.Fatalf("stderr lacks \"is not enabled\":\n%s", r.Stderr)
			}
			if _, err := os.Stat(log); err == nil {
				t.Fatalf("add-on was executed: invocation log %s exists:\n%s", log, readFile(t, log))
			}
		})
	}
}

// TestRunAddonEnv: the add-on receives the protocol environment, a core-owned
// MW_DIRECTIVES file and an MW_ADDON_CONFIG path the core never opens, and never
// sees the shell-facing MW_DIRECTIVE_FILE (CONF-02, D-01, T-01-05).
func TestRunAddonEnv(t *testing.T) {
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  envdump:\n    enabled: true\n")
	dump := h.Path("envdump.out")
	h.WriteFile("addons/my-workspace-envdump", "#!/bin/sh\nenv > '"+dump+"'\n")
	if err := os.Chmod(h.Path("addons/my-workspace-envdump"), 0o755); err != nil {
		t.Fatal(err)
	}
	df := directiveFile(t, h)
	r := runCore(t, h, []string{"MW_ADDON_DIR=" + h.Path("addons"), "MW_DIRECTIVE_FILE=" + df, "MW_SHELL=fish"},
		"run", "envdump", "main", "--", "a")
	if r.RC != 0 {
		t.Fatalf("run rc = %d\nstderr:\n%s", r.RC, r.Stderr)
	}
	env := map[string]string{}
	for _, kv := range strings.Split(readFile(t, dump), "\n") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	if _, ok := env["MW_DIRECTIVE_FILE"]; ok {
		t.Errorf("add-on sees MW_DIRECTIVE_FILE=%q", env["MW_DIRECTIVE_FILE"])
	}
	want := map[string]string{
		"MW_PROTOCOL":     "1",
		"MW_CORE":         coreBin,
		"MW_ADDON":        "envdump",
		"MW_COMMAND_ID":   "main",
		"MW_SHELL":        "fish",
		"MW_CONFIG_DIR":   h.Path(".config/my-workspace"),
		"MW_STATE_DIR":    h.Path(".local/state/my-workspace"),
		"MW_CACHE_DIR":    h.Path(".cache/my-workspace"),
		"MW_ADDON_CONFIG": h.Path(".config/my-workspace/envdump.yaml"),
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	if env["MW_CORE_VERSION"] == "" {
		t.Errorf("MW_CORE_VERSION is empty")
	}
	if d := env["MW_DIRECTIVES"]; !strings.HasPrefix(d, h.Path("tmp")+"/mw.addon.") {
		t.Errorf("MW_DIRECTIVES = %q, want a mw.addon.* file next to the directive file", d)
	}
	if _, err := os.Stat(env["MW_DIRECTIVES"]); err == nil {
		t.Errorf("MW_DIRECTIVES file %s was not removed on exit", env["MW_DIRECTIVES"])
	}
	if _, err := os.Stat(h.Path(".config/my-workspace/envdump.yaml")); err == nil {
		t.Errorf("the core created the add-on's config file")
	}
}

// TestRunNoDirectiveFile: without MW_DIRECTIVE_FILE (run by hand, not through
// the shell function) directives are not applied and the user is told.
func TestRunNoDirectiveFile(t *testing.T) {
	h := NewHome(t)
	enableExample(h)
	r := runCore(t, h, []string{"MW_SHELL=bash"}, "run", "example", "go", "--", "go", "work")
	if r.RC != 0 {
		t.Fatalf("run rc = %d, want 0\nstderr:\n%s", r.RC, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "2 directive(s) not applied (run through the shell function)") {
		t.Fatalf("stderr lacks the not-applied message:\n%s", r.Stderr)
	}
}

// TestRunUnknownBookmark: the add-on fails with 1 and emits nothing, so the
// directive file stays empty.
func TestRunUnknownBookmark(t *testing.T) {
	h := NewHome(t)
	enableExample(h)
	df := directiveFile(t, h)
	r := runCore(t, h, []string{"MW_DIRECTIVE_FILE=" + df, "MW_SHELL=bash"}, "run", "example", "go", "--", "go", "nowhere")
	if r.RC != 1 {
		t.Fatalf("run rc = %d, want 1\nstderr:\n%s", r.RC, r.Stderr)
	}
	if got := readFile(t, df); got != "" {
		t.Fatalf("directive file = %q, want 0 bytes", got)
	}
}

// TestRunBrokenConfig: an unusable config.yaml with no last-good snapshot is the
// fail-closed case: exit 78 and nothing executed (it stays so after Plan 01-07
// adds the snapshot fallback, because no init has run here).
func TestRunBrokenConfig(t *testing.T) {
	h := NewHome(t)
	h.WriteConfig("addons: [unclosed\n")
	h.WriteFile(".config/my-workspace/example.yaml", "schema: 1\nbookmarks:\n  work: "+h.Path("work")+"\n")
	df := directiveFile(t, h)
	r := runCore(t, h, []string{"MW_DIRECTIVE_FILE=" + df, "MW_SHELL=bash"}, "run", "example", "go", "--", "go", "work")
	if r.RC != 78 {
		t.Fatalf("run rc = %d, want 78\nstderr:\n%s", r.RC, r.Stderr)
	}
	if !strings.HasPrefix(r.Stderr, "my-workspace: ") {
		t.Fatalf("stderr does not start with \"my-workspace: \":\n%s", r.Stderr)
	}
	if got := readFile(t, df); got != "" {
		t.Fatalf("directive file = %q, want 0 bytes", got)
	}
}

// TestRunRejectedDirectives: an add-on that emits an unknown op beside valid
// ones gets the whole batch rejected (D-14): nothing written, exit 65.
func TestRunRejectedDirectives(t *testing.T) {
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  bad:\n    enabled: true\n")
	h.WriteFile("addons/my-workspace-bad", "#!/bin/sh\n"+
		"printf '%s\\n' '{\"op\":\"export\",\"name\":\"A\",\"value\":\"1\"}' '{\"op\":\"teleport\"}' >> \"$MW_DIRECTIVES\"\n")
	if err := os.Chmod(h.Path("addons/my-workspace-bad"), 0o755); err != nil {
		t.Fatal(err)
	}
	df := directiveFile(t, h)
	r := runCore(t, h, []string{"MW_ADDON_DIR=" + h.Path("addons"), "MW_DIRECTIVE_FILE=" + df, "MW_SHELL=bash"},
		"run", "bad", "main", "--", "x")
	if r.RC != 65 {
		t.Fatalf("run rc = %d, want 65\nstderr:\n%s", r.RC, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "unknown op") {
		t.Fatalf("stderr lacks the rejection reason:\n%s", r.Stderr)
	}
	if got := readFile(t, df); got != "" {
		t.Fatalf("directive file = %q, want 0 bytes", got)
	}
}

// TestRunNonZeroAddonKeepsDirectives: valid directives are applied even when the
// add-on exits non-zero, and its code wins (CONTEXT discretion default).
func TestRunNonZeroAddonKeepsDirectives(t *testing.T) {
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  half:\n    enabled: true\n")
	h.WriteFile("addons/my-workspace-half", "#!/bin/sh\n"+
		"printf '%s\\n' '{\"op\":\"export\",\"name\":\"A\",\"value\":\"1\"}' >> \"$MW_DIRECTIVES\"\nexit 3\n")
	if err := os.Chmod(h.Path("addons/my-workspace-half"), 0o755); err != nil {
		t.Fatal(err)
	}
	df := directiveFile(t, h)
	r := runCore(t, h, []string{"MW_ADDON_DIR=" + h.Path("addons"), "MW_DIRECTIVE_FILE=" + df, "MW_SHELL=bash"},
		"run", "half", "main", "--", "x")
	if r.RC != 3 {
		t.Fatalf("run rc = %d, want 3\nstderr:\n%s", r.RC, r.Stderr)
	}
	if got, want := readFile(t, df), "export A='1'\n"; got != want {
		t.Fatalf("directive file = %q, want %q", got, want)
	}
}

// TestRunCtrlCReachesAddon: SIGINT sent to the add-on's process group reaches
// the add-on (the core must not leave it deaf to Ctrl-C), and the core maps the
// signal death to 128+SIGINT.
func TestRunCtrlCReachesAddon(t *testing.T) {
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  waiter:\n    enabled: true\n")
	ready := h.Path("waiter.ready")
	h.WriteFile("addons/my-workspace-waiter", "#!/bin/sh\n: > '"+ready+"'\nexec sleep 30\n")
	if err := os.Chmod(h.Path("addons/my-workspace-waiter"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(coreBin, "run", "waiter", "main", "--")
	cmd.Dir = h.Dir
	cmd.Env = append(h.Env(), "MW_ADDON_DIR="+h.Path("addons"), "MW_SHELL=bash")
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
			t.Fatalf("add-on never signalled readiness")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// What the terminal does on Ctrl-C: SIGINT to the whole foreground group.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 128+int(syscall.SIGINT) {
			t.Fatalf("core exit = %v, want exit status %d", err, 128+int(syscall.SIGINT))
		}
	case <-time.After(stepTimeout):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatalf("core did not exit after SIGINT: the add-on never received it")
	}
}

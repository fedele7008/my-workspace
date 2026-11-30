package shelltest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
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

// manifestPrelude is the first lines of a fake add-on script: it answers the
// __manifest handshake `run` makes for the user's command names (Phase 03.2) and
// exits, so the rest of the script only ever runs as the `run` call the test
// signals. Without it the handshake would run the script's own body, and a
// readiness marker would be written before core has installed its signal
// handlers.
func manifestPrelude(name string) string {
	return "if [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"" + name + "\",\"version\":\"1\",\"commands\":[{\"id\":\"main\",\"default_name\":\"" + name + "\"}]}'\n" +
		"  exit 0\nfi\n"
}

// TestRunCtrlCReachesAddon: SIGINT sent to the add-on's process group reaches
// the add-on (the core must not leave it deaf to Ctrl-C), and the core maps the
// signal death to 128+SIGINT.
func TestRunCtrlCReachesAddon(t *testing.T) {
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  waiter:\n    enabled: true\n")
	ready := h.Path("waiter.ready")
	h.WriteFile("addons/my-workspace-waiter", "#!/bin/sh\n"+manifestPrelude("waiter")+": > '"+ready+"'\nexec sleep 30\n")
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

// coreKillGrace is core run's addonKillGrace (internal/cli/run.go): how long it
// waits, after the first SIGTERM, SIGHUP, SIGINT or SIGQUIT, before it sends SIGKILL
// to the add-on. The lanes run the shipped binary, so its default applies; the
// package test TestWaitAddonKillGrace shortens it. No environment or build-flag
// hook exists in production code for a test.
const coreKillGrace = 10 * time.Second

// selfExitBound is how long an add-on that ends by itself after a signal may
// take: well within the kill grace, so a case that is not meant to be killed can
// never pass on a kill at the bound.
const selfExitBound = coreKillGrace / 2

// ignoreAddon catches the named signal (TERM or INT) only to log it and keeps
// running: the add-on that ignores the request.
func ignoreAddon(ready, log, sig string) string {
	return "#!/bin/sh\n" + manifestPrelude("waiter") +
		"log='" + log + "'\n" +
		"trap 'echo " + sig + " >> \"$log\"' " + sig + "\n" +
		": > '" + ready + "'\n" +
		"while :; do sleep 0.1; done\n"
}

// trapAddon is an add-on whose cleanup only the test can let finish. It traps
// TERM, HUP and INT; each trap first holds (creates the held file and loops
// until the release file exists) and only then logs its signal. Because the
// hold depends on a file and not on how long a child process lives, the order
// "core outlives the add-on's cleanup" is observable even when a signal sent to
// the whole job reaches the add-on's children too. The traps and the
// background sleep 30 exist before the ready file does, so every signal the
// test sends is trapped and every trap can stop that sleep: TERM and HUP exit,
// INT kills $pid. A signal that lands before wait starts (and so does not
// interrupt it) therefore still ends it; the sleep 0.5 after the ready file
// holds that window open on every run (it once flaked int-job-once under the
// slow amd64 emulator: the INT trap ran before sleep 30 started and wait sat
// out the full 30 s). The sleep 1 window lets a duplicate SIGINT be logged a
// second time.
func trapAddon(ready, held, release, log string) string {
	return "#!/bin/sh\n" + manifestPrelude("waiter") +
		"log='" + log + "'\nheld='" + held + "'\nrelease='" + release + "'\npid=\n" +
		"hold() { : > \"$held\"; while [ ! -e \"$release\" ]; do sleep 0.05; done; }\n" +
		"trap 'hold; echo TERM >> \"$log\"; kill $pid 2>/dev/null; exit 143' TERM\n" +
		"trap 'hold; echo HUP >> \"$log\"; kill $pid 2>/dev/null; exit 129' HUP\n" +
		"trap 'hold; echo INT >> \"$log\"; kill $pid 2>/dev/null' INT\n" +
		"sleep 30 &\npid=$!\n" +
		": > '" + ready + "'\nsleep 0.5\n" +
		"wait $pid\n" +
		"sleep 1 &\npid=$!\nwait $pid\n" +
		"exit 130\n"
}

// TestRunSignalsReachAddon: core run must never end before its add-on, because
// the shell takes the terminal back as soon as core returns while the add-on
// may still be restoring it (UAT G-02-1: a line-mode repo form puts the
// terminal's suspend character back on the way out). The held cleanup makes
// that order observable whichever processes the signal reached; the plain
// add-on shows that core leaves the add-on's own default action in place.
func TestRunSignalsReachAddon(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind string // "trap", "plain" or "ignore"
		sig  syscall.Signal
		job  bool // signal the whole process group instead of core alone
		want int  // core's exit status
		line string
		once bool
	}{
		{name: "term-core", kind: "trap", sig: syscall.SIGTERM, want: 143, line: "TERM"},
		{name: "term-job", kind: "trap", sig: syscall.SIGTERM, job: true, want: 143, line: "TERM"},
		{name: "term-plain", kind: "plain", sig: syscall.SIGTERM, want: 143},
		// An add-on that ignores SIGTERM is sent SIGKILL coreKillGrace after core
		// received the signal; core reports 128 plus the signal's number.
		{name: "term-ignored", kind: "ignore", sig: syscall.SIGTERM, want: 143, line: "TERM"},
		// WR-01: Ctrl-C reaches an add-on that ignores it; core does not hold the
		// shell for ever either (128 plus SIGINT).
		{name: "int-ignored", kind: "ignore", sig: syscall.SIGINT, job: true, want: 130, line: "INT"},
		{name: "hup-core", kind: "trap", sig: syscall.SIGHUP, want: 129, line: "HUP"},
		{name: "hup-job", kind: "trap", sig: syscall.SIGHUP, job: true, want: 129, line: "HUP"},
		{name: "hup-plain", kind: "plain", sig: syscall.SIGHUP, job: true, want: 129},
		// Ctrl-C: the terminal signals the whole group; core must not be a second
		// sender, so the add-on logs INT exactly once.
		{name: "int-job-once", kind: "trap", sig: syscall.SIGINT, job: true, want: 130, line: "INT", once: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHome(t)
			h.WriteConfig("schema: 1\naddons:\n  waiter:\n    enabled: true\n")
			ready, held, release, log := h.Path("waiter.ready"), h.Path("waiter.held"), h.Path("waiter.release"), h.Path("waiter.log")
			script := "#!/bin/sh\n" + manifestPrelude("waiter") + ": > '" + ready + "'\nexec sleep 30\n"
			switch tc.kind {
			case "trap":
				script = trapAddon(ready, held, release, log)
			case "ignore":
				script = ignoreAddon(ready, log, tc.line)
			}
			h.WriteFile("addons/my-workspace-waiter", script)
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
			// Best effort: reaps leftover background sleeps.
			t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
			waitForFile(t, ready, "add-on never signalled readiness")
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			target := cmd.Process.Pid
			if tc.job {
				target = -target
			}
			sent := time.Now()
			if err := syscall.Kill(target, tc.sig); err != nil {
				t.Fatal(err)
			}
			if tc.kind == "trap" {
				deadline := time.After(stepTimeout)
				for {
					if _, err := os.Stat(held); err == nil {
						break
					}
					select {
					case err := <-done:
						t.Fatalf("core exited before its add-on caught the signal: %v", err)
					case <-deadline:
						t.Fatalf("add-on never caught the signal")
					case <-time.After(20 * time.Millisecond):
					}
				}
				select {
				case err := <-done:
					t.Fatalf("core exited while its add-on was still cleaning up: %v", err)
				case <-time.After(200 * time.Millisecond):
				}
				if err := os.WriteFile(release, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			bound := selfExitBound
			if tc.kind == "ignore" {
				bound = coreKillGrace + stepTimeout
			}
			var err error
			select {
			case err = <-done:
			case <-time.After(bound):
				t.Fatalf("core did not exit within %v", bound)
			}
			if tc.kind == "ignore" {
				if elapsed := time.Since(sent); elapsed < coreKillGrace-500*time.Millisecond {
					t.Fatalf("core ended %v after the signal, before the kill grace %v", elapsed, coreKillGrace)
				}
				if got := readFile(t, log); !strings.Contains(got, tc.line+"\n") {
					t.Fatalf("add-on log = %q, want it to hold %q (core passed the signal on)", got, tc.line)
				}
			}
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != tc.want {
				t.Fatalf("core exit = %v, want exit status %d", err, tc.want)
			}
			if tc.kind == "trap" {
				got := readFile(t, log)
				if !strings.Contains(got, tc.line+"\n") {
					t.Fatalf("add-on log = %q, want it to hold %q when core exits", got, tc.line)
				}
				if tc.once && strings.Count(got, tc.line+"\n") != 1 {
					t.Fatalf("add-on log = %q, want %q exactly once", got, tc.line)
				}
			}
		})
	}
}

// waitForFile polls for path until stepTimeout and fails with msg.
func waitForFile(t *testing.T, path, msg string) {
	t.Helper()
	deadline := time.Now().Add(stepTimeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(msg)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestRunKeepsInheritedHupIgnore: a run started with SIGHUP ignored (nohup)
// leaves it ignored for the add-on. Catching it would replace the inherited
// ignore, and exec resets a caught signal to its default action. The "default"
// subtest is the control: the add-on's shell does not ignore SIGHUP by itself.
func TestRunKeepsInheritedHupIgnore(t *testing.T) {
	// Go leaves an inherited SIG_IGN alone, and exec keeps it, so a test process
	// started under nohup (or by a CI wrapper or supervisor that ignores SIGHUP)
	// hands the ignore to core and the add-on even in the "default" control. The
	// control would then fail and point at core.
	hupIgnoredByRunner := signal.Ignored(syscall.SIGHUP)
	for _, tc := range []struct {
		name    string
		ignored bool
	}{
		{"nohup", true},
		{"default", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.ignored && hupIgnoredByRunner {
				t.Skip("the test process itself ignores SIGHUP (started under nohup?): the add-on would inherit it, so the default control cannot hold")
			}
			h := NewHome(t)
			h.WriteConfig("schema: 1\naddons:\n  probe:\n    enabled: true\n")
			status := h.Path("probe.status")
			h.WriteFile("addons/my-workspace-probe", "#!/bin/sh\n"+manifestPrelude("probe")+"cp /proc/$$/status '"+status+"'\n")
			if err := os.Chmod(h.Path("addons/my-workspace-probe"), 0o755); err != nil {
				t.Fatal(err)
			}
			args := []string{"run", "probe", "main", "--"}
			var cmd *exec.Cmd
			if tc.ignored {
				// The shell ignores SIGHUP and execs core with that ignore, as nohup does.
				cmd = exec.Command("/bin/sh", append([]string{"-c", `trap '' HUP; exec "$0" "$@"`, coreBin}, args...)...)
			} else {
				cmd = exec.Command(coreBin, args...)
			}
			cmd.Dir = h.Dir
			cmd.Env = append(h.Env(), "MW_ADDON_DIR="+h.Path("addons"), "MW_SHELL=bash")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("core run: %v", err)
				}
			case <-time.After(stepTimeout):
				t.Fatalf("core run did not finish")
			}
			var sigIgn uint64
			found := false
			for _, line := range strings.Split(readFile(t, status), "\n") {
				if v, ok := strings.CutPrefix(line, "SigIgn:"); ok {
					n, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
					if err != nil {
						t.Fatalf("parse %q: %v", line, err)
					}
					sigIgn, found = n, true
				}
			}
			if !found {
				t.Fatalf("no SigIgn line in the add-on's /proc status")
			}
			// Bit number SIGHUP-1 (mask 0x1).
			got := sigIgn&(1<<(uint(syscall.SIGHUP)-1)) != 0
			if got != tc.ignored {
				t.Fatalf("add-on SigIgn = %#x: SIGHUP ignored = %v, want %v", sigIgn, got, tc.ignored)
			}
		})
	}
}

package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
)

// mwVars parses `env` output into the MW_* variables it holds.
func mwVars(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && strings.HasPrefix(k, "MW_") {
			out[k] = v
		}
	}
	return out
}

// TestRunAndHandshakeShareProtocolEnv: the handshake (via `addons`) and `run`
// hand an add-on the same MW_* contract: MW_ADDON_DIR and MW_CORE_VERSION
// included, with the same values (WR-04). `run` adds only MW_COMMAND_ID and
// MW_DIRECTIVES.
func TestRunAndHandshakeShareProtocolEnv(t *testing.T) {
	isolateEnv(t)
	home := os.Getenv("HOME")
	addons := os.Getenv("MW_ADDON_DIR")
	logDir := filepath.Join(home, "envlogs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\n/usr/bin/env > '" + logDir + "/'\"$1\".env\n" +
		"if [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"probe\",\"version\":\"1\",\"commands\":[{\"id\":\"go\",\"default_name\":\"probe-go\"}]}'\n" +
		"fi\n"
	writeExe(t, addons, "my-workspace-probe", body)
	cfgDir := os.Getenv("MW_CONFIG_DIR")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("schema: 1\naddons:\n  probe:\n    enabled: true\n    settings: {label: hi, n: 2}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MW_SHELL", "bash")
	t.Setenv("PATH", "/usr/bin:/bin")
	oldVersion := Version
	Version = "v9.9.9-test"
	t.Cleanup(func() { Version = oldVersion })

	var out, errb bytes.Buffer
	if rc := Run([]string{"addons"}, &out, &errb); rc != 0 {
		t.Fatalf("addons rc = %d, stderr = %q", rc, errb.String())
	}
	if rc := Run([]string{"run", "probe", "go", "--"}, &out, &errb); rc != 0 {
		t.Fatalf("run rc = %d, stderr = %q", rc, errb.String())
	}
	hs := mwVars(t, filepath.Join(logDir, "__manifest.env"))
	run := mwVars(t, filepath.Join(logDir, "run.env"))

	for _, k := range []string{"MW_ADDON_DIR", "MW_CORE_VERSION", "MW_PROTOCOL", "MW_CORE", "MW_ADDON", "MW_SHELL", "MW_CONFIG_DIR", "MW_STATE_DIR", "MW_CACHE_DIR", "MW_ADDON_CONFIG", "MW_ADDON_SETTINGS"} {
		if hs[k] == "" {
			t.Errorf("handshake lacks %s", k)
		}
		if run[k] == "" {
			t.Errorf("run lacks %s", k)
		}
		if hs[k] != run[k] {
			t.Errorf("%s differs: handshake %q, run %q", k, hs[k], run[k])
		}
	}
	if run["MW_CORE_VERSION"] != "v9.9.9-test" {
		t.Errorf("MW_CORE_VERSION = %q, want v9.9.9-test", run["MW_CORE_VERSION"])
	}
	if want := `{"label":"hi","n":2}`; run["MW_ADDON_SETTINGS"] != want {
		t.Errorf("MW_ADDON_SETTINGS = %q, want %q", run["MW_ADDON_SETTINGS"], want)
	}
	if run["MW_ADDON_DIR"] != addons {
		t.Errorf("MW_ADDON_DIR = %q, want %q", run["MW_ADDON_DIR"], addons)
	}
	var extra []string
	for k := range run {
		if _, ok := hs[k]; !ok {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	if strings.Join(extra, ",") != "MW_COMMAND_ID,MW_COMMAND_NAMES,MW_DIRECTIVES,MW_UI" {
		t.Errorf("run-only variables = %v, want MW_COMMAND_ID, MW_COMMAND_NAMES, MW_DIRECTIVES and MW_UI", extra)
	}
	// The handshake carries no names (the manifest cache is keyed by stat); run
	// resolves them from the manifest default.
	if want := `{"go":"probe-go"}`; run["MW_COMMAND_NAMES"] != want {
		t.Errorf("MW_COMMAND_NAMES = %q, want %q", run["MW_COMMAND_NAMES"], want)
	}
}

// runUIProbe runs a fake add-on that records its environment under the given
// ui section and locale, with the user's own MW_UI set to forged, and returns
// the MW_UI the add-on saw.
func runUIProbe(t *testing.T, uiYAML, locale string) string {
	t.Helper()
	isolateEnv(t)
	home := os.Getenv("HOME")
	addons := os.Getenv("MW_ADDON_DIR")
	out := filepath.Join(home, "ui.env")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"probe\",\"version\":\"1\",\"commands\":[{\"id\":\"go\",\"default_name\":\"probe-go\"}]}'\n" +
		"  exit 0\nfi\n" +
		"/usr/bin/env > '" + out + "'\n"
	writeExe(t, addons, "my-workspace-probe", body)
	cfgDir := os.Getenv("MW_CONFIG_DIR")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "schema: 1\naddons:\n  probe:\n    enabled: true\n" + uiYAML
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MW_SHELL", "bash")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("LC_ALL", locale)
	t.Setenv("LC_CTYPE", "")
	t.Setenv("LANG", "")
	t.Setenv(protocol.EnvUI, "forged")
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"run", "probe", "go", "--"}, &stdout, &stderr); rc != 0 {
		t.Fatalf("run rc = %d, stderr = %q", rc, stderr.String())
	}
	return mwVars(t, out)[protocol.EnvUI]
}

// TestRunAddonUI: run hands the add-on the resolved symbols in MW_UI, from
// ui.symbols and the locale, and replaces any value the user exported (D-24,
// T-03.2-28).
func TestRunAddonUI(t *testing.T) {
	const ascii = `{"symbols":{"arrow":"->","ok":"ok","warn":"!","error":"x"}}`
	const unicode = `{"symbols":{"arrow":"→","ok":"✓","warn":"!","error":"✗"}}`
	for _, tc := range []struct {
		name, ui, locale, want string
	}{
		{"ascii setting", "ui:\n  symbols: ascii\n", "C.UTF-8", ascii},
		{"auto under a POSIX locale", "", "C", ascii},
		{"auto under a UTF-8 locale", "", "en_US.UTF-8", unicode},
		{"unicode setting under a POSIX locale", "ui:\n  symbols: unicode\n", "C", unicode},
		{"an invalid ui value keeps the default", "ui:\n  symbols: bogus\n", "C", ascii},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runUIProbe(t, tc.ui, tc.locale); got != tc.want {
				t.Errorf("MW_UI = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCatchSignalsKeepsInheritedIgnore: a signal the run was started with
// ignored is left out of the caught set, so its ignore reaches the add-on.
func TestCatchSignalsKeepsInheritedIgnore(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ignored func(os.Signal) bool
		want    []os.Signal
	}{
		{"none ignored", func(os.Signal) bool { return false },
			[]os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}},
		{"hup ignored", func(s os.Signal) bool { return s == syscall.SIGHUP },
			[]os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM}},
		{"int ignored", func(s os.Signal) bool { return s == syscall.SIGINT },
			[]os.Signal{syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := catchSignals(tc.ignored)
			if len(got) != len(tc.want) {
				t.Fatalf("catchSignals = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("catchSignals = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// TestWaitAddonKillGrace pins the bound on core's wait (addonKillGrace shortened
// to 2 s): the first SIGTERM, SIGHUP, SIGINT or SIGQUIT starts it, a repeat
// neither restarts nor extends it, an add-on that exits within it keeps its own
// status (Ctrl-C on a well-behaved add-on is its 130, not a kill). Not
// parallel: it changes a package variable.
func TestWaitAddonKillGrace(t *testing.T) {
	old := addonKillGrace
	addonKillGrace = 2 * time.Second
	t.Cleanup(func() { addonKillGrace = old })

	type step struct {
		at   time.Duration // after the first step
		sig  syscall.Signal
		real bool // also deliver it to the add-on, as the terminal does
	}
	const loop = ": > \"$ready\"\nwhile :; do sleep 0.05; done\n"
	for _, tc := range []struct {
		name    string
		traps   string
		steps   []step
		want    int
		min     time.Duration // returned no sooner than this after the first step
		max     time.Duration // and before this
		termLog int           // "TERM" lines expected
		intLog  int           // "INT" lines expected
		quitLog int           // "QUIT" lines expected
		sig     bool          // the add-on ended by a signal: core restores the terminal (WR-02)
	}{
		{
			name:  "term-ignored",
			traps: "trap 'echo TERM >> \"$log\"' TERM\ntrap 'echo INT >> \"$log\"' INT\n",
			// SIGINT is core's own Ctrl-C copy; the second SIGTERM must not extend the grace.
			steps: []step{{0, syscall.SIGTERM, false}, {800 * time.Millisecond, syscall.SIGINT, false}, {1600 * time.Millisecond, syscall.SIGTERM, false}},
			want:  143, min: 2 * time.Second, max: 3400 * time.Millisecond, termLog: 2, sig: true,
		},
		{
			name:  "hup-then-term",
			traps: "trap 'echo HUP >> \"$log\"' HUP\ntrap 'echo TERM >> \"$log\"' TERM\n",
			steps: []step{{0, syscall.SIGHUP, false}, {800 * time.Millisecond, syscall.SIGTERM, false}},
			want:  129, min: 2 * time.Second, max: 3400 * time.Millisecond, termLog: 1, sig: true,
		},
		{
			name:  "exits-in-grace",
			traps: "trap 'sleep 0.2; echo TERM >> \"$log\"; exit 7' TERM\n",
			steps: []step{{0, syscall.SIGTERM, false}},
			want:  7, max: 2 * time.Second, termLog: 1,
		},
		{
			name:  "ctrl-c-in-grace",
			traps: "trap 'echo TERM >> \"$log\"' TERM\ntrap 'echo INT >> \"$log\"; exit 130' INT\n",
			steps: []step{{0, syscall.SIGTERM, false}, {300 * time.Millisecond, syscall.SIGINT, true}},
			want:  130, max: 2 * time.Second, termLog: 1, intLog: 1,
		},
		{
			// WR-01: the terminal's Ctrl-C reached the add-on, which ignores it; core
			// must not hold the shell for ever. The first signal is SIGINT: 130.
			name:  "int-ignored",
			traps: "trap 'echo INT >> \"$log\"' INT\n",
			steps: []step{{0, syscall.SIGINT, true}, {800 * time.Millisecond, syscall.SIGINT, true}},
			want:  130, min: 2 * time.Second, max: 3400 * time.Millisecond, intLog: 2, sig: true,
		},
		{
			name:  "quit-ignored",
			traps: "trap 'echo QUIT >> \"$log\"' QUIT\n",
			steps: []step{{0, syscall.SIGQUIT, true}},
			want:  131, min: 2 * time.Second, max: 3400 * time.Millisecond, quitLog: 1, sig: true,
		},
		{
			// The grace is once only: a later signal of another kind does not extend
			// it and the status names the first one.
			name:  "int-then-term-ignored",
			traps: "trap 'echo INT >> \"$log\"' INT\ntrap 'echo TERM >> \"$log\"' TERM\n",
			steps: []step{{0, syscall.SIGINT, true}, {1200 * time.Millisecond, syscall.SIGTERM, false}},
			want:  130, min: 2 * time.Second, max: 3400 * time.Millisecond, intLog: 1, termLog: 1, sig: true,
		},
		{
			// Something outside core kills the add-on (SIGKILL cannot be caught, so
			// core never sees it): a death by signal, and so a terminal to restore.
			name:  "add-on-killed-from-outside",
			traps: "",
			steps: []step{{0, syscall.SIGKILL, true}},
			want:  137, max: 2 * time.Second, sig: true,
		},
		{
			// The normal Ctrl-C: the add-on ends by itself with its own 130.
			name:  "ctrl-c-add-on-exits",
			traps: "trap 'echo INT >> \"$log\"; exit 130' INT\n",
			steps: []step{{0, syscall.SIGINT, true}},
			want:  130, max: 2 * time.Second, intLog: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			ready, logFile := filepath.Join(dir, "ready"), filepath.Join(dir, "log")
			script := writeExe(t, dir, "addon.sh", "#!/bin/sh\nlog='"+logFile+"'\nready='"+ready+"'\n"+tc.traps+loop)
			child := exec.Command(script)
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = child.Process.Kill() })
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("add-on never signalled readiness")
				}
				time.Sleep(10 * time.Millisecond)
			}
			sigs := make(chan os.Signal, 4)
			type result struct {
				code     int
				signaled bool
				err      error
			}
			res := make(chan result, 1)
			go func() {
				code, signaled, err := waitAddon(child, sigs)
				res <- result{code, signaled, err}
			}()
			start := time.Now()
			for _, st := range tc.steps {
				time.Sleep(time.Until(start.Add(st.at)))
				if st.real {
					if err := syscall.Kill(child.Process.Pid, st.sig); err != nil {
						t.Fatal(err)
					}
				}
				if st.sig != syscall.SIGKILL { // never delivered to core
					sigs <- st.sig
				}
			}
			var r result
			select {
			case r = <-res:
			case <-time.After(10 * time.Second):
				t.Fatal("waitAddon did not return")
			}
			elapsed := time.Since(start)
			if r.err != nil || r.code != tc.want {
				t.Fatalf("waitAddon = (%d, %v), want (%d, nil)", r.code, r.err, tc.want)
			}
			if r.signaled != tc.sig {
				t.Fatalf("waitAddon reports ended-by-signal = %v, want %v", r.signaled, tc.sig)
			}
			if elapsed < tc.min || elapsed >= tc.max {
				t.Fatalf("waitAddon returned %v after the first signal, want [%v, %v)", elapsed, tc.min, tc.max)
			}
			logged, _ := os.ReadFile(logFile)
			if n := strings.Count(string(logged), "TERM\n"); n != tc.termLog {
				t.Fatalf("log %q holds TERM %d times, want %d", logged, n, tc.termLog)
			}
			if n := strings.Count(string(logged), "INT\n"); n != tc.intLog {
				t.Fatalf("log %q holds INT %d times, want %d", logged, n, tc.intLog)
			}
			if n := strings.Count(string(logged), "QUIT\n"); n != tc.quitLog {
				t.Fatalf("log %q holds QUIT %d times, want %d", logged, n, tc.quitLog)
			}
		})
	}
}

// TestChildEnv: the names and symbols channels belong to the core. A value in the
// user's own environment is dropped, a value the core sets replaces it, and the
// shell function's directive file never reaches the add-on (T-03.2-01).
func TestChildEnv(t *testing.T) {
	parent := []string{
		"HOME=/h", "MW_UI=x", "MW_COMMAND_NAMES=y", "MW_DIRECTIVE_FILE=/f", "MW_SHELL=zsh",
	}
	got := map[string]string{}
	for _, kv := range childEnv(parent, map[string]string{"MW_SHELL": "bash"}) {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	if got["HOME"] != "/h" || got["MW_SHELL"] != "bash" {
		t.Errorf("ordinary and core-set variables wrong: %v", got)
	}
	for _, k := range []string{"MW_UI", "MW_COMMAND_NAMES", "MW_DIRECTIVE_FILE"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s from the parent reached the child: %v", k, got)
		}
	}

	// When the core sets them, the core's values are the ones the child sees.
	set := map[string]string{protocol.EnvCommandNames: `{"a":"b"}`, protocol.EnvUI: `{}`}
	got = map[string]string{}
	for _, kv := range childEnv(parent, set) {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = v
	}
	if got["MW_COMMAND_NAMES"] != `{"a":"b"}` || got["MW_UI"] != `{}` {
		t.Errorf("core-set names/ui lost: %v", got)
	}
}

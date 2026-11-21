package shelltest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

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

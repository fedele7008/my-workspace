package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
)

// queryEnv is one isolated query world: a fake provider named fake in the
// add-on directory and a config.yaml. The provider appends its argv to log on
// every invocation, so an absent log proves it never ran.
type queryEnv struct {
	dir, log, depthFile, reqFile string
}

// fakeManifest is the provider's __manifest answer; provides is spliced in as
// the JSON array body.
func fakeManifest(provides string) string {
	return `{"protocol":1,"name":"fake","version":"1","commands":[{"id":"main","default_name":"fk"}],"provides":[` + provides + `]}`
}

// newQueryEnv installs the provider with the given __query body (POSIX sh) and
// __manifest answer, and writes the given config.yaml. queryBody may use $DEPTH
// and $REQ (files to record into).
func newQueryEnv(t *testing.T, manifest, queryBody, config string) queryEnv {
	t.Helper()
	isolateEnv(t)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv(protocol.EnvQueryDepth, "")
	t.Setenv("MW_SHELL", "")
	home := os.Getenv("HOME")
	e := queryEnv{
		dir:       home,
		log:       filepath.Join(home, "invocations.log"),
		depthFile: filepath.Join(home, "depth.txt"),
		reqFile:   filepath.Join(home, "req.json"),
	}
	queryBody = strings.NewReplacer("$DEPTH", "'"+e.depthFile+"'", "$REQ", "'"+e.reqFile+"'").Replace(queryBody)
	body := "#!/bin/sh\necho \"$@\" >> '" + e.log + "'\n" +
		"case \"$1\" in\n" +
		"__manifest) printf '%s\\n' '" + manifest + "' ;;\n" +
		"__query)\n" + queryBody + "\n;;\n" +
		"esac\n"
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-fake", body)
	if err := os.MkdirAll(os.Getenv("MW_CONFIG_DIR"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

const (
	enabledCfg  = "schema: 1\naddons:\n  fake:\n    enabled: true\n"
	disabledCfg = "schema: 1\naddons:\n  fake:\n    enabled: false\n"
	// goodQuery records the depth guard and the request, then answers.
	goodQuery = `echo "$MW_QUERY_DEPTH" > $DEPTH
cat > $REQ
printf '{"answer":42}\n'`
)

// runQueryCLI drives the hidden `query` command the way an add-on does: the
// request on stdin, the exit code from the command.
func runQueryCLI(t *testing.T, stdin string, args ...string) (rc int, stdout, stderr string) {
	t.Helper()
	root := NewRoot()
	var out, errb bytes.Buffer
	root.SetArgs(append([]string{"query"}, args...))
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&out)
	root.SetErr(&errb)
	_, err := root.ExecuteC()
	switch {
	case err == nil:
		rc = 0
	default:
		var xe *exitError
		if errors.As(err, &xe) {
			rc = xe.code
		} else {
			rc = 1
		}
	}
	return rc, out.String(), errb.String()
}

func (e queryEnv) ran(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(e.log)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestQueryCommand: every refusal of the hidden query command, with its exit
// code, and what the provider did or did not get to see.
func TestQueryCommand(t *testing.T) {
	const req = `{"path":"/work/x"}`

	t.Run("a good provider's answer is printed verbatim", func(t *testing.T) {
		e := newQueryEnv(t, fakeManifest(`"fake.ask"`), goodQuery, enabledCfg)
		rc, out, errb := runQueryCLI(t, req, "fake.ask")
		if rc != 0 || out != `{"answer":42}`+"\n" {
			t.Fatalf("rc %d out %q err %q", rc, out, errb)
		}
		if got, _ := os.ReadFile(e.depthFile); strings.TrimSpace(string(got)) != "1" {
			t.Errorf("provider saw MW_QUERY_DEPTH=%q, want 1", got)
		}
		if got, _ := os.ReadFile(e.reqFile); string(got) != req {
			t.Errorf("provider read request %q, want %q", got, req)
		}
		if !strings.Contains(e.ran(t), "__query fake.ask") {
			t.Errorf("invocation log = %q, want a __query fake.ask line", e.ran(t))
		}
	})

	type refusal struct {
		name   string
		stdin  string
		args   []string
		setup  func(t *testing.T) queryEnv
		code   int
		stderr string // substring
		ran    bool   // the provider is allowed to have been executed at all
		didAsk bool   // ... and to have been asked the question
	}
	provider := func(manifest, query, cfg string) func(t *testing.T) queryEnv {
		return func(t *testing.T) queryEnv { return newQueryEnv(t, manifest, query, cfg) }
	}
	good := provider(fakeManifest(`"fake.ask"`), goodQuery, enabledCfg)

	for _, tc := range []refusal{
		{name: "provider not enabled", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(`"fake.ask"`), goodQuery, disabledCfg), code: 127, stderr: "not enabled"},
		{name: "provider absent from config.yaml", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(`"fake.ask"`), goodQuery, "schema: 1\n"), code: 127, stderr: "not enabled"},
		{name: "provider not installed", stdin: req, args: []string{"ghost.ask"},
			setup: provider(fakeManifest(`"fake.ask"`), goodQuery, enabledCfg+"  ghost:\n    enabled: true\n"), code: 127, stderr: "ghost"},
		{name: "capability not in provides", stdin: req, args: []string{"fake.other"},
			setup: good, code: 127, stderr: "does not provide fake.other", ran: true},
		{name: "manifest without provides", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(``), goodQuery, enabledCfg), code: 127, stderr: "does not provide fake.ask", ran: true},
		{name: "malformed capability", stdin: req, args: []string{"bad"},
			setup: good, code: 2, stderr: `malformed capability "bad"`},
		{name: "capability with an uppercase letter", stdin: req, args: []string{"fake.Ask"},
			setup: good, code: 2, stderr: "malformed capability"},
		{name: "request is not JSON", stdin: `{`, args: []string{"fake.ask"},
			setup: good, code: 2, stderr: "not JSON"},
		{name: "empty request", stdin: ``, args: []string{"fake.ask"},
			setup: good, code: 2, stderr: "not JSON"},
		{name: "request larger than 64 KiB", stdin: `{"p":"` + strings.Repeat("a", protocol.QueryLimit) + `"}`, args: []string{"fake.ask"},
			setup: good, code: 2, stderr: "larger than 64 KiB"},
		{name: "provider exits 1", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(`"fake.ask"`), "cat >/dev/null\necho boom >&2\nexit 1", enabledCfg), code: 69, stderr: "exit status 1", ran: true, didAsk: true},
		{name: "provider answers more than 64 KiB", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(`"fake.ask"`), "cat >/dev/null\nhead -c 71680 /dev/zero | tr '\\0' a", enabledCfg), code: 69, stderr: "larger than 64 KiB", ran: true, didAsk: true},
		{name: "provider answers something that is not JSON", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(`"fake.ask"`), "cat >/dev/null\necho not json", enabledCfg), code: 69, stderr: "not JSON", ran: true, didAsk: true},
		{name: "provider answers two JSON values", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(`"fake.ask"`), "cat >/dev/null\nprintf '{}\\n{}\\n'", enabledCfg), code: 69, stderr: "not JSON", ran: true, didAsk: true},
		{name: "manifest claims another add-on's capability", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(`"fake.ask","other.ask"`), goodQuery, enabledCfg), code: 69, stderr: "provides[1]", ran: true},
		{name: "config unusable with no last-good snapshot", stdin: req, args: []string{"fake.ask"},
			setup: provider(fakeManifest(`"fake.ask"`), goodQuery, "schema: 1\naddons: [\n"), code: 78},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := tc.setup(t)
			rc, out, errb := runQueryCLI(t, tc.stdin, tc.args...)
			if rc != tc.code {
				t.Fatalf("rc = %d, want %d (stderr %q)", rc, tc.code, errb)
			}
			if out != "" {
				t.Errorf("stdout = %q, want nothing from a refused query", out)
			}
			if !strings.Contains(errb, tc.stderr) {
				t.Errorf("stderr = %q, want it to contain %q", errb, tc.stderr)
			}
			log := e.ran(t)
			switch {
			case !tc.ran && log != "":
				t.Errorf("the provider was executed (log %q), want it never run", log)
			case !tc.didAsk && strings.Contains(log, "__query"):
				t.Errorf("the provider was asked the question (log %q), want it refused before", log)
			}
		})
	}

	t.Run("a provider that outlives core.addon_timeout is killed", func(t *testing.T) {
		cfg := "schema: 1\ncore:\n  addon_timeout: 300ms\naddons:\n  fake:\n    enabled: true\n"
		e := newQueryEnv(t, fakeManifest(`"fake.ask"`), "cat >/dev/null\nsleep 30 &\nsleep 30", cfg)
		start := time.Now()
		rc, out, errb := runQueryCLI(t, req, "fake.ask")
		if rc != 69 || out != "" || !strings.Contains(errb, "timed out") {
			t.Fatalf("rc %d out %q err %q, want 69 and a timeout", rc, out, errb)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("took %s: the deadline did not bound the call", d)
		}
		if !strings.Contains(e.ran(t), "__query") {
			t.Errorf("log = %q, want the provider asked", e.ran(t))
		}
	})

	t.Run("a nested query is refused before the provider is touched", func(t *testing.T) {
		e := newQueryEnv(t, fakeManifest(`"fake.ask"`), goodQuery, enabledCfg)
		t.Setenv(protocol.EnvQueryDepth, "1")
		rc, out, errb := runQueryCLI(t, req, "fake.ask")
		if rc != 2 || out != "" || !strings.Contains(errb, "nested capability queries are not allowed") {
			t.Fatalf("rc %d out %q err %q", rc, out, errb)
		}
		if log := e.ran(t); log != "" {
			t.Errorf("provider ran during a nested query: %q", log)
		}
	})

	t.Run("the depth guard comes before every other check", func(t *testing.T) {
		// Malformed capability, disabled provider and unreadable request at once:
		// the nested-query refusal still wins, so a looping provider learns nothing
		// about the config.
		newQueryEnv(t, fakeManifest(`"fake.ask"`), goodQuery, disabledCfg)
		t.Setenv(protocol.EnvQueryDepth, "1")
		rc, _, errb := runQueryCLI(t, `{`, "bad")
		if rc != 2 || !strings.Contains(errb, "nested capability queries are not allowed") {
			t.Fatalf("rc %d err %q", rc, errb)
		}
	})

	t.Run("the syntax check comes before config, enable and request checks", func(t *testing.T) {
		e := newQueryEnv(t, fakeManifest(`"fake.ask"`), goodQuery, "schema: 1\naddons: [\n")
		rc, _, errb := runQueryCLI(t, `{`, "bad")
		if rc != 2 || !strings.Contains(errb, "malformed capability") {
			t.Fatalf("rc %d err %q, want 2 for the malformed name before the broken config", rc, errb)
		}
		if e.ran(t) != "" {
			t.Errorf("provider ran: %q", e.ran(t))
		}
	})

	t.Run("the enable gate comes before the request is read", func(t *testing.T) {
		e := newQueryEnv(t, fakeManifest(`"fake.ask"`), goodQuery, disabledCfg)
		rc, _, errb := runQueryCLI(t, `{`, "fake.ask")
		if rc != 127 || !strings.Contains(errb, "not enabled") {
			t.Fatalf("rc %d err %q, want 127 for the disabled provider before the bad request", rc, errb)
		}
		if e.ran(t) != "" {
			t.Errorf("provider ran: %q", e.ran(t))
		}
	})

	t.Run("exactly one argument", func(t *testing.T) {
		newQueryEnv(t, fakeManifest(`"fake.ask"`), goodQuery, enabledCfg)
		if rc, _, _ := runQueryCLI(t, req); rc == 0 {
			t.Error("query with no capability succeeded")
		}
		if rc, _, _ := runQueryCLI(t, req, "fake.ask", "fake.ask"); rc == 0 {
			t.Error("query with two capabilities succeeded")
		}
	})
}

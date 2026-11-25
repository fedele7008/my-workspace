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

// notifyWorld is one isolated notify world: fixture add-ons in the add-on
// directory (never the developer's) and a config.yaml enabling some of them.
// Every listener appends "<name> depth=<MW_EVENT_DEPTH>" and then its stdin to
// $HOME/heard, so an absent file proves nothing ran.
type notifyWorld struct{ heard string }

// listener installs add-on name whose manifest lists events (the JSON array
// body) and whose __event runs body (POSIX sh) after recording the call.
func (w notifyWorld) listener(t *testing.T, name, events, body string) {
	t.Helper()
	manifest := `{"protocol":1,"name":"` + name + `","version":"1","commands":[{"id":"go","default_name":"` + name + `go"}],"events":[` + events + `]}`
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"__manifest) printf '%s\\n' '" + manifest + "' ;;\n" +
		"__event)\n" +
		"  { printf '%s depth=%s ' '" + name + "' \"$MW_EVENT_DEPTH\"; cat; echo; } >> '" + w.heard + "'\n" +
		body + "\n;;\nesac\n"
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-"+name, script)
}

func newNotifyWorld(t *testing.T, config string) notifyWorld {
	t.Helper()
	isolateEnv(t)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv(protocol.EnvEventDepth, "")
	t.Setenv("MW_SHELL", "")
	if err := os.MkdirAll(os.Getenv("MW_CONFIG_DIR"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return notifyWorld{heard: filepath.Join(os.Getenv("HOME"), "heard")}
}

func (w notifyWorld) log(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(w.heard)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runNotifyCLI drives the hidden notify command the way an add-on does.
func runNotifyCLI(t *testing.T, stdin string, args ...string) (rc int, stderr string) {
	t.Helper()
	root := NewRoot()
	var out, errb bytes.Buffer
	root.SetArgs(append([]string{"notify"}, args...))
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&out)
	root.SetErr(&errb)
	if _, err := root.ExecuteC(); err != nil {
		var xe *exitError
		if errors.As(err, &xe) {
			rc = xe.code
		} else {
			rc = 1
		}
	}
	if out.Len() != 0 {
		t.Errorf("notify wrote to stdout: %q", out.String())
	}
	return rc, errb.String()
}

const (
	renamedData = `{"old":"p72","new":"p72b"}`
	okHandler   = `printf '{"ok":true}\n'`
	allEnabled  = "schema: 1\ncore:\n  addon_timeout: 1s\naddons:\n  repo:\n    enabled: true\n  alpha:\n    enabled: true\n  beta:\n    enabled: true\n  quiet:\n    enabled: true\n  idle:\n    enabled: false\n"
)

// TestNotify: who is called, who is never called, and that nothing a listener
// does changes notify's exit status or lasts longer than core.addon_timeout.
func TestNotify(t *testing.T) {
	t.Run("an enabled listener is called with the envelope and depth 1", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "alpha", `"repo.renamed"`, okHandler)
		rc, errb := runNotifyCLI(t, renamedData+"\n", "repo.renamed")
		if rc != 0 || errb != "" {
			t.Fatalf("rc %d stderr %q", rc, errb)
		}
		got := w.log(t)
		want := `alpha depth=1 {"schema":1,"event":"repo.renamed","data":{"old":"p72","new":"p72b"}}`
		if strings.TrimSpace(got) != want {
			t.Errorf("listener heard %q, want %q", got, want)
		}
	})

	t.Run("MW_EVENT_DEPTH set exits 2 and runs nothing", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "alpha", `"repo.renamed"`, okHandler)
		t.Setenv(protocol.EnvEventDepth, "1")
		rc, errb := runNotifyCLI(t, renamedData, "repo.renamed")
		if rc != 2 || !strings.Contains(errb, "nested event notifications are not allowed") {
			t.Errorf("rc %d stderr %q, want exit 2 naming the nesting", rc, errb)
		}
		if got := w.log(t); got != "" {
			t.Errorf("a listener ran: %q", got)
		}
	})

	t.Run("disabled, uninterested and the sender are never run", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "idle", `"repo.renamed"`, okHandler) // disabled in config
		w.listener(t, "quiet", `"repo.moved"`, okHandler)  // enabled, other event
		w.listener(t, "repo", `"repo.renamed"`, okHandler) // the sender itself
		w.listener(t, "beta", `"repo.renamed"`, okHandler) // the only one invited
		rc, errb := runNotifyCLI(t, renamedData, "repo.renamed")
		if rc != 0 || errb != "" {
			t.Fatalf("rc %d stderr %q", rc, errb)
		}
		lines := strings.Split(strings.TrimSpace(w.log(t)), "\n")
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "beta depth=1 ") {
			t.Errorf("heard %q, want only beta", lines)
		}
	})

	t.Run("listeners run in name order", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "beta", `"repo.renamed"`, okHandler)
		w.listener(t, "alpha", `"repo.renamed"`, okHandler)
		if rc, errb := runNotifyCLI(t, renamedData, "repo.renamed"); rc != 0 || errb != "" {
			t.Fatalf("rc %d stderr %q", rc, errb)
		}
		got := w.log(t)
		if a, b := strings.Index(got, "alpha "), strings.Index(got, "beta "); a < 0 || b < a {
			t.Errorf("order wrong: %q", got)
		}
	})

	t.Run("a failing listener is one line, exit 0, and the others still run", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "alpha", `"repo.renamed"`, `exit 7`)
		w.listener(t, "beta", `"repo.renamed"`, `printf '{"ok":true,"warnings":["linked it"]}\n'`)
		rc, errb := runNotifyCLI(t, renamedData, "repo.renamed")
		if rc != 0 {
			t.Errorf("rc = %d, want 0", rc)
		}
		if !strings.Contains(errb, "my-workspace: alpha: repo.renamed handler failed: exit status 7\n") {
			t.Errorf("stderr %q lacks alpha's failure line", errb)
		}
		if !strings.Contains(errb, "my-workspace: beta: repo.renamed: linked it\n") {
			t.Errorf("stderr %q lacks beta's warning", errb)
		}
		if got := w.log(t); !strings.Contains(got, "beta depth=1") {
			t.Errorf("beta did not run after alpha failed: %q", got)
		}
	})

	t.Run("ok false prints its sanitised message and exits 0", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "alpha", `"repo.renamed"`, `printf '{"ok":false,"message":"no\\u001b[2Jpe"}\n'`)
		rc, errb := runNotifyCLI(t, renamedData, "repo.renamed")
		if rc != 0 || strings.Contains(errb, "\x1b") || !strings.Contains(errb, "alpha: repo.renamed handler failed: no[2Jpe\n") {
			t.Errorf("rc %d stderr %q", rc, errb)
		}
	})

	t.Run("garbage output is one line and exit 0", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "alpha", `"repo.renamed"`, `echo SECRET garbage`)
		rc, errb := runNotifyCLI(t, renamedData, "repo.renamed")
		if rc != 0 || !strings.Contains(errb, "alpha: repo.renamed handler failed: answer is not JSON\n") || strings.Contains(errb, "SECRET") {
			t.Errorf("rc %d stderr %q", rc, errb)
		}
	})

	t.Run("a hanging listener costs at most core.addon_timeout and exits 0", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "alpha", `"repo.renamed"`, `exec /bin/sleep 30`)
		start := time.Now()
		rc, errb := runNotifyCLI(t, renamedData, "repo.renamed")
		if rc != 0 || !strings.Contains(errb, "alpha: repo.renamed handler failed: timed out after 1s\n") {
			t.Errorf("rc %d stderr %q", rc, errb)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("notify took %s, want about the 1s timeout", d)
		}
	})

	t.Run("stdin that is not one JSON object exits 2 and runs nothing", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "alpha", `"repo.renamed"`, okHandler)
		for name, in := range map[string]string{
			"array": `[1]`, "text": `old=a`, "null": `null`, "empty": ``, "string": `"x"`,
			"two objects": `{"a":1}{"b":2}`,
			"too large":   `{"old":"` + strings.Repeat("a", protocol.EventRequestLimit) + `"}`,
		} {
			if rc, _ := runNotifyCLI(t, in, "repo.renamed"); rc != 2 {
				t.Errorf("%s: rc = %d, want 2", name, rc)
			}
		}
		if got := w.log(t); got != "" {
			t.Errorf("a listener ran: %q", got)
		}
	})

	t.Run("a malformed event name exits 2", func(t *testing.T) {
		newNotifyWorld(t, allEnabled)
		for _, ev := range []string{"renamed", "Repo.renamed", "repo.", "../x.y"} {
			if rc, _ := runNotifyCLI(t, renamedData, ev); rc != 2 {
				t.Errorf("event %q: rc = %d, want 2", ev, rc)
			}
		}
	})

	t.Run("an enabled add-on that is not installed is skipped", func(t *testing.T) {
		w := newNotifyWorld(t, allEnabled)
		w.listener(t, "beta", `"repo.renamed"`, okHandler) // alpha, quiet: enabled, absent
		rc, errb := runNotifyCLI(t, renamedData, "repo.renamed")
		if rc != 0 || errb != "" || !strings.Contains(w.log(t), "beta depth=1") {
			t.Errorf("rc %d stderr %q heard %q", rc, errb, w.log(t))
		}
	})

	t.Run("an unusable config is a line, not a failure", func(t *testing.T) {
		w := newNotifyWorld(t, "schema: 1\naddons: [not, a, map\n")
		w.listener(t, "alpha", `"repo.renamed"`, okHandler)
		rc, errb := runNotifyCLI(t, renamedData, "repo.renamed")
		if rc != 0 || !strings.Contains(errb, "nobody was told") {
			t.Errorf("rc %d stderr %q", rc, errb)
		}
	})
}

package addonsdk

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/protocol"
)

// TestEventDispatch: __event reads one request, calls the handler and answers
// one JSON line; it is refused (exit 2) without a handler, without the event
// argument and for a request that is too large or not JSON; and Context.Notify
// goes through the core only.
func TestEventDispatch(t *testing.T) {
	const req = `{"schema":1,"event":"repo.renamed","data":{"old":"p72","new":"p72b"}}`

	t.Run("without a handler the verb is refused", func(t *testing.T) {
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{protocol.VerbEvent, "repo.renamed"}, testManifest, Handlers{Run: noRun}, strings.NewReader(req))
		})
		if rc != 2 || out != "" || !strings.Contains(errOut, "t: __event: not supported") {
			t.Errorf("rc %d out %q err %q, want exit 2 and `t: __event: not supported`", rc, out, errOut)
		}
	})

	t.Run("the handler gets the event and the data and its warnings are answered", func(t *testing.T) {
		var gotEvent string
		var gotData json.RawMessage
		h := Handlers{Run: noRun, Event: func(_ Context, event string, data json.RawMessage) ([]string, error) {
			gotEvent, gotData = event, data
			return []string{"relinked 2"}, nil
		}}
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{protocol.VerbEvent, "repo.renamed"}, testManifest, h, strings.NewReader(req))
		})
		if rc != 0 || errOut != "" || out != `{"ok":true,"warnings":["relinked 2"]}`+"\n" {
			t.Fatalf("rc %d out %q err %q", rc, out, errOut)
		}
		if gotEvent != "repo.renamed" || string(gotData) != `{"old":"p72","new":"p72b"}` {
			t.Errorf("handler saw %q %s", gotEvent, gotData)
		}
	})

	t.Run("a handler without warnings answers ok true", func(t *testing.T) {
		h := Handlers{Run: noRun, Event: func(Context, string, json.RawMessage) ([]string, error) { return nil, nil }}
		rc, out, _ := capture(t, func() int {
			return mainArgs([]string{protocol.VerbEvent, "repo.renamed"}, testManifest, h, strings.NewReader(req))
		})
		if rc != 0 || out != `{"ok":true}`+"\n" {
			t.Errorf("rc %d out %q", rc, out)
		}
	})

	t.Run("a handler error answers ok false with the message and exits 0", func(t *testing.T) {
		h := Handlers{Run: noRun, Event: func(Context, string, json.RawMessage) ([]string, error) {
			return nil, errors.New("rbt profile unreadable")
		}}
		rc, out, _ := capture(t, func() int {
			return mainArgs([]string{protocol.VerbEvent, "repo.renamed"}, testManifest, h, strings.NewReader(req))
		})
		if rc != 0 || out != `{"ok":false,"message":"rbt profile unreadable"}`+"\n" {
			t.Errorf("rc %d out %q", rc, out)
		}
	})

	t.Run("a missing event argument, a big request and garbage never reach the handler", func(t *testing.T) {
		called := false
		h := Handlers{Run: noRun, Event: func(Context, string, json.RawMessage) ([]string, error) {
			called = true
			return nil, nil
		}}
		big := `{"schema":1,"event":"x.y","data":{"a":"` + strings.Repeat("a", protocol.EventRequestLimit) + `"}}`
		for name, tc := range map[string]struct {
			args  []string
			stdin string
		}{
			"no event":  {[]string{protocol.VerbEvent}, req},
			"two args":  {[]string{protocol.VerbEvent, "a.b", "c.d"}, req},
			"too large": {[]string{protocol.VerbEvent, "repo.renamed"}, big},
			"garbage":   {[]string{protocol.VerbEvent, "repo.renamed"}, `not json`},
		} {
			rc, out, _ := capture(t, func() int { return mainArgs(tc.args, testManifest, h, strings.NewReader(tc.stdin)) })
			if rc != 2 || out != "" {
				t.Errorf("%s: rc %d out %q, want exit 2 and no output", name, rc, out)
			}
		}
		if called {
			t.Errorf("the handler was called for a refused request")
		}
	})

	t.Run("Notify without MW_CORE is an error", func(t *testing.T) {
		err := Context{}.Notify(protocol.EventRepoRenamed, protocol.RepoRenamed{Old: "a", New: "b"})
		if err == nil || !strings.Contains(err.Error(), protocol.EnvCore) {
			t.Errorf("err = %v, want it to name %s", err, protocol.EnvCore)
		}
	})

	t.Run("Notify runs the core's notify with the data on stdin", func(t *testing.T) {
		dir := t.TempDir()
		core := filepath.Join(dir, "core")
		log := filepath.Join(dir, "log")
		body := "#!/bin/sh\necho \"$@\" > '" + log + "'\ncat >> '" + log + "'\n"
		if err := os.WriteFile(core, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := (Context{Core: core}).Notify(protocol.EventRepoRenamed, protocol.RepoRenamed{Old: "p72", New: "p72b"}); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(log)
		if want := "notify repo.renamed\n{\"old\":\"p72\",\"new\":\"p72b\"}"; string(got) != want {
			t.Errorf("core saw %q, want %q", got, want)
		}
	})

	t.Run("Notify reports a refusal by the core", func(t *testing.T) {
		core := filepath.Join(t.TempDir(), "core")
		if err := os.WriteFile(core, []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		err := Context{Core: core}.Notify(protocol.EventRepoRenamed, protocol.RepoRenamed{})
		if err == nil || !strings.Contains(err.Error(), "exit status 2") {
			t.Errorf("err = %v, want the core's exit status", err)
		}
	})
}

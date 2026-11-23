package addonsdk

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"my-workspace/pkg/protocol"
)

// capture runs fn with os.Stdout and os.Stderr redirected and returns what it wrote.
func capture(t *testing.T, fn func() int) (rc int, stdout, stderr string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	ro, wo, _ := os.Pipe()
	re, we, _ := os.Pipe()
	os.Stdout, os.Stderr = wo, we
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	rc = fn()
	_ = wo.Close()
	_ = we.Close()
	bo, _ := io.ReadAll(ro)
	be, _ := io.ReadAll(re)
	return rc, string(bo), string(be)
}

var testManifest = protocol.Manifest{Protocol: 1, Name: "t", Version: "1", Commands: []protocol.Command{{ID: "c", DefaultName: "tc"}}}

func noRun(Context, string, []string) int { return 0 }

func TestMainWithInit(t *testing.T) {
	ds := []protocol.Directive{{Op: protocol.OpPathPrepend, Path: "/x"}}
	initFn := func(ctx Context, shell string) ([]protocol.Directive, error) {
		if shell != "fish" {
			t.Errorf("shell = %q, want fish", shell)
		}
		return ds, nil
	}
	rc, out, _ := capture(t, func() int {
		return mainArgs([]string{"__init", "--shell", "fish"}, testManifest, Handlers{Run: noRun, Init: initFn}, nil)
	})
	if rc != 0 || out != `{"directives":[{"op":"path_prepend","path":"/x"}]}`+"\n" {
		t.Errorf("rc %d out %q", rc, out)
	}

	// No directives is an empty list, not null.
	rc, out, _ = capture(t, func() int {
		return mainArgs([]string{"__init", "--shell", "bash"}, testManifest, Handlers{Run: noRun,
			Init: func(Context, string) ([]protocol.Directive, error) { return nil, nil }}, nil)
	})
	if rc != 0 || out != `{"directives":[]}`+"\n" {
		t.Errorf("rc %d out %q", rc, out)
	}

	// An error exits 1 with a message on stderr and nothing on stdout.
	rc, out, errOut := capture(t, func() int {
		return mainArgs([]string{"__init", "--shell", "bash"}, testManifest, Handlers{Run: noRun,
			Init: func(Context, string) ([]protocol.Directive, error) { return nil, errors.New("boom") }}, nil)
	})
	if rc != 1 || out != "" || !strings.Contains(errOut, "boom") {
		t.Errorf("rc %d out %q err %q", rc, out, errOut)
	}

	// --shell without a value and stray arguments exit 2.
	for _, args := range [][]string{{"__init", "--shell"}, {"__init", "--bogus"}} {
		if rc, _, _ := capture(t, func() int { return mainArgs(args, testManifest, Handlers{Run: noRun, Init: initFn}, nil) }); rc != 2 {
			t.Errorf("%v rc = %d, want 2", args, rc)
		}
	}
}

// TestMainWithoutInit: plain Main does not answer __init.
func TestMainWithoutInit(t *testing.T) {
	rc, out, errOut := capture(t, func() int {
		return mainArgs([]string{"__init", "--shell", "bash"}, testManifest, Handlers{Run: noRun}, nil)
	})
	if rc != 2 || out != "" || !strings.Contains(errOut, "unknown verb") {
		t.Errorf("rc %d out %q err %q", rc, out, errOut)
	}
}

// TestMainFullQuery: `__query <capability>` hands the stdin request to
// Handlers.Query and prints its answer as one JSON value; a capability the
// manifest does not list or a missing handler exits 2, a handler error exits 1,
// and nothing but the answer reaches stdout.
func TestMainFullQuery(t *testing.T) {
	m := testManifest
	m.Provides = []string{"t.resolve"}
	var gotCap string
	var gotReq json.RawMessage
	h := Handlers{Run: noRun, Query: func(_ Context, capability string, req json.RawMessage) (any, error) {
		gotCap, gotReq = capability, req
		return map[string]any{"found": true, "n": 2}, nil
	}}

	rc, out, errOut := capture(t, func() int {
		return mainArgs([]string{"__query", "t.resolve"}, m, h, strings.NewReader(`{"path":"/x"}`))
	})
	if rc != 0 || out != `{"found":true,"n":2}`+"\n" || errOut != "" {
		t.Fatalf("rc %d out %q err %q", rc, out, errOut)
	}
	if gotCap != "t.resolve" || string(gotReq) != `{"path":"/x"}` {
		t.Errorf("handler saw capability %q request %q", gotCap, gotReq)
	}

	for _, tc := range []struct {
		name string
		args []string
		m    protocol.Manifest
		h    Handlers
	}{
		{"capability not in Provides", []string{"__query", "t.other"}, m, h},
		{"manifest without Provides", []string{"__query", "t.resolve"}, testManifest, h},
		{"no Query handler", []string{"__query", "t.resolve"}, m, Handlers{Run: noRun}},
		{"no capability", []string{"__query"}, m, h},
		{"two capabilities", []string{"__query", "t.resolve", "t.resolve"}, m, h},
	} {
		gotCap = ""
		rc, out, _ := capture(t, func() int { return mainArgs(tc.args, tc.m, tc.h, strings.NewReader(`{}`)) })
		if rc != 2 || out != "" {
			t.Errorf("%s: rc %d out %q, want rc 2 and no stdout", tc.name, rc, out)
		}
		if gotCap != "" {
			t.Errorf("%s: the handler ran for %q", tc.name, gotCap)
		}
	}

	failing := Handlers{Run: noRun, Query: func(Context, string, json.RawMessage) (any, error) { return nil, errors.New("boom") }}
	rc, out, errOut = capture(t, func() int {
		return mainArgs([]string{"__query", "t.resolve"}, m, failing, strings.NewReader(`{}`))
	})
	if rc != 1 || out != "" || !strings.Contains(errOut, "boom") {
		t.Errorf("handler error: rc %d out %q err %q", rc, out, errOut)
	}

	unmarshalable := Handlers{Run: noRun, Query: func(Context, string, json.RawMessage) (any, error) { return make(chan int), nil }}
	rc, out, _ = capture(t, func() int {
		return mainArgs([]string{"__query", "t.resolve"}, m, unmarshalable, strings.NewReader(`{}`))
	})
	if rc != 1 || out != "" {
		t.Errorf("unmarshalable answer: rc %d out %q, want rc 1 and no stdout", rc, out)
	}

	big := `{"p":"` + strings.Repeat("a", protocol.QueryLimit) + `"}`
	gotCap = ""
	rc, out, _ = capture(t, func() int {
		return mainArgs([]string{"__query", "t.resolve"}, m, h, strings.NewReader(big))
	})
	if rc != 2 || out != "" || gotCap != "" {
		t.Errorf("oversize request: rc %d out %q handler ran %q, want rc 2, no stdout, no handler call", rc, out, gotCap)
	}
}

// IN-04: Handlers.Run is documented as required; a nil one is a refusal, not a
// nil dereference.
func TestMainNilRunHandler(t *testing.T) {
	rc, out, errOut := capture(t, func() int {
		return mainArgs([]string{"run", "main", "--", "x"}, testManifest, Handlers{}, nil)
	})
	if rc != 2 || out != "" || !strings.Contains(errOut, "no run handler") {
		t.Errorf("rc %d out %q err %q, want exit 2 naming the missing handler", rc, out, errOut)
	}
}

// TestFromEnvDoctorOnline: only the exact value 1 of MW_DOCTOR_ONLINE (set by
// `my-workspace doctor --online`) means the checks may use the network.
func TestFromEnvDoctorOnline(t *testing.T) {
	for _, tc := range []struct {
		set  bool
		val  string
		want bool
	}{
		{true, "1", true},
		{false, "", false},
		{true, "", false},
		{true, "0", false},
		{true, "true", false},
		{true, "yes", false},
	} {
		if tc.set {
			t.Setenv(protocol.EnvDoctorOnline, tc.val)
		} else {
			if old, ok := os.LookupEnv(protocol.EnvDoctorOnline); ok {
				t.Setenv(protocol.EnvDoctorOnline, old)
			}
			os.Unsetenv(protocol.EnvDoctorOnline)
		}
		if got := FromEnv().DoctorOnline; got != tc.want {
			t.Errorf("set=%v value=%q: DoctorOnline = %v, want %v", tc.set, tc.val, got, tc.want)
		}
	}
}

func TestCommandName(t *testing.T) {
	m := protocol.Manifest{Protocol: 1, Name: "t", Version: "1",
		Commands: []protocol.Command{{ID: "a", DefaultName: "ta"}, {ID: "b", DefaultName: "tb"}}}
	t.Setenv(protocol.EnvCommandNames, `{"a":"mine","b":""}`)
	c := FromEnv().withManifest(m)
	for id, want := range map[string]string{
		"a":       "mine", // map hit
		"b":       "tb",   // empty value: the manifest default
		"unknown": "unknown",
	} {
		if got := c.CommandName(id); got != want {
			t.Errorf("CommandName(%q) = %q, want %q", id, got, want)
		}
	}

	// Not JSON, or a non-string value: ignored as a whole.
	for _, bad := range []string{`not json`, `{"a":1}`, `["a"]`} {
		t.Setenv(protocol.EnvCommandNames, bad)
		c := FromEnv().withManifest(m)
		if got := c.CommandName("a"); got != "ta" {
			t.Errorf("MW_COMMAND_NAMES %q: CommandName(a) = %q, want the default ta", bad, got)
		}
	}

	// No variable at all (an older core) and no manifest (a bare Context).
	t.Setenv(protocol.EnvCommandNames, "")
	if got := FromEnv().withManifest(m).CommandName("b"); got != "tb" {
		t.Errorf("unset: CommandName(b) = %q, want tb", got)
	}
	if got := (Context{}).CommandName("b"); got != "b" {
		t.Errorf("bare Context: CommandName(b) = %q, want b", got)
	}
}

func TestSymbols(t *testing.T) {
	uni := protocol.Symbols{Arrow: "→", OK: "✓", Warn: "!", Error: "✗"}
	t.Setenv(protocol.EnvUI, "")
	if got := FromEnv().Symbols(); got != uni {
		t.Errorf("absent MW_UI: %+v, want the unicode set", got)
	}
	t.Setenv(protocol.EnvUI, `{"symbols":{"arrow":"->","ok":"ok","warn":"!!","error":"x"}}`)
	if got, want := FromEnv().Symbols(), (protocol.Symbols{Arrow: "->", OK: "ok", Warn: "!!", Error: "x"}); got != want {
		t.Errorf("ascii set: %+v, want %+v", got, want)
	}
	t.Setenv(protocol.EnvUI, `{"symbols":{"arrow":"->"}}`)
	if got, want := FromEnv().Symbols(), (protocol.Symbols{Arrow: "->", OK: "✓", Warn: "!", Error: "✗"}); got != want {
		t.Errorf("one field: %+v, want the other three to stay unicode", got)
	}
	t.Setenv(protocol.EnvUI, `not json`)
	if got := FromEnv().Symbols(); got != uni {
		t.Errorf("invalid MW_UI: %+v, want the unicode set", got)
	}
}

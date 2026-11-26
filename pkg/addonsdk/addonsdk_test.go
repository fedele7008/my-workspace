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

// TestMainArgsComplete (D-10): __complete <cmd-id> -- words reaches the handler
// with the separator stripped, the answer is one JSON line (a nil list is []), a
// handler error exits 1 and a missing handler exits 2.
func TestMainArgsComplete(t *testing.T) {
	var gotID string
	var gotWords []string
	h := Handlers{Run: noRun, Complete: func(_ Context, id string, words []string) (protocol.CompleteAnswer, error) {
		gotID, gotWords = id, words
		return protocol.CompleteAnswer{
			Candidates: []protocol.CompleteCandidate{{Value: "p72", Description: "prod"}},
			NoSpace:    true,
		}, nil
	}}
	rc, out, _ := capture(t, func() int {
		return mainArgs([]string{"__complete", "jump", "--", "a b", "p"}, testManifest, h, nil)
	})
	if rc != 0 || out != `{"candidates":[{"value":"p72","description":"prod"}],"no_space":true}`+"\n" {
		t.Errorf("rc %d out %q", rc, out)
	}
	if gotID != "jump" || len(gotWords) != 2 || gotWords[0] != "a b" || gotWords[1] != "p" {
		t.Errorf("handler saw id %q words %q", gotID, gotWords)
	}

	// Without the separator the words are passed as they are; with none, nil is fine.
	capture(t, func() int { return mainArgs([]string{"__complete", "jump", "x"}, testManifest, h, nil) })
	if len(gotWords) != 1 || gotWords[0] != "x" {
		t.Errorf("words without a separator = %q", gotWords)
	}

	// A nil candidate list is an empty list, never null.
	none := Handlers{Run: noRun, Complete: func(Context, string, []string) (protocol.CompleteAnswer, error) {
		return protocol.CompleteAnswer{}, nil
	}}
	rc, out, _ = capture(t, func() int { return mainArgs([]string{"__complete", "jump", "--"}, testManifest, none, nil) })
	if rc != 0 || out != `{"candidates":[]}`+"\n" {
		t.Errorf("empty answer: rc %d out %q", rc, out)
	}

	// A handler error is exit 1 with the message on stderr and nothing on stdout.
	bad := Handlers{Run: noRun, Complete: func(Context, string, []string) (protocol.CompleteAnswer, error) {
		return protocol.CompleteAnswer{}, errors.New("boom")
	}}
	rc, out, errOut := capture(t, func() int { return mainArgs([]string{"__complete", "jump", "--"}, testManifest, bad, nil) })
	if rc != 1 || out != "" || !strings.Contains(errOut, "boom") {
		t.Errorf("error: rc %d out %q err %q", rc, out, errOut)
	}

	// No command id is a usage error.
	rc, _, _ = capture(t, func() int { return mainArgs([]string{"__complete"}, testManifest, h, nil) })
	if rc != 2 {
		t.Errorf("no command id: rc %d, want 2", rc)
	}

	// No handler: exit 2, like the other optional verbs.
	rc, out, errOut = capture(t, func() int {
		return mainArgs([]string{"__complete", "jump", "--"}, testManifest, Handlers{Run: noRun}, nil)
	})
	if rc != 2 || out != "" || !strings.Contains(errOut, "not supported") {
		t.Errorf("no handler: rc %d out %q err %q", rc, out, errOut)
	}
}

// TestManifestFeatures: a Complete handler makes __manifest list the "complete"
// feature, exactly once, next to the features the add-on declared; without a
// handler the manifest is printed as given.
func TestManifestFeatures(t *testing.T) {
	features := func(m protocol.Manifest, h Handlers) []string {
		t.Helper()
		rc, out, _ := capture(t, func() int { return mainArgs([]string{"__manifest"}, m, h, nil) })
		if rc != 0 {
			t.Fatalf("rc %d", rc)
		}
		var got protocol.Manifest
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("manifest %q: %v", out, err)
		}
		return got.Features
	}
	complete := func(Context, string, []string) (protocol.CompleteAnswer, error) {
		return protocol.CompleteAnswer{}, nil
	}

	if got := features(testManifest, Handlers{Run: noRun}); len(got) != 0 {
		t.Errorf("without a handler: features = %q, want none", got)
	}
	if got := features(testManifest, Handlers{Run: noRun, Complete: complete}); len(got) != 1 || got[0] != protocol.FeatureComplete {
		t.Errorf("with a handler: features = %q, want [complete]", got)
	}
	withHelp := testManifest
	withHelp.Features = []string{protocol.FeatureHelp}
	if got := features(withHelp, Handlers{Run: noRun, Complete: complete}); len(got) != 2 || got[0] != protocol.FeatureHelp || got[1] != protocol.FeatureComplete {
		t.Errorf("with help declared: features = %q, want [help complete]", got)
	}
	both := testManifest
	both.Features = []string{protocol.FeatureComplete}
	if got := features(both, Handlers{Run: noRun, Complete: complete}); len(got) != 1 {
		t.Errorf("already declared: features = %q, want it listed once", got)
	}
	if len(withHelp.Features) != 1 {
		t.Errorf("the caller's manifest was changed: %q", withHelp.Features)
	}
}

// TestMainArgsValidate (D-16): `__validate` reads one bounded request on stdin,
// answers one JSON line, refuses what is too large or not a request, and the
// printed manifest lists "validate" exactly once when the handler is set.
func TestMainArgsValidate(t *testing.T) {
	var got protocol.ValidateRequest
	h := Handlers{Run: noRun, Validate: func(ctx Context, req protocol.ValidateRequest) (protocol.ValidateAnswer, error) {
		got = req
		return protocol.ValidateAnswer{OK: false, Problems: []protocol.ValidateProblem{{Line: 3, Message: "bad"}}}, nil
	}}

	t.Run("an answer is one JSON line", func(t *testing.T) {
		rc, out, _ := capture(t, func() int {
			return mainArgs([]string{"__validate"}, testManifest, h,
				strings.NewReader(`{"schema":1,"file":"profiles","path":"/c/repo.yaml"}`))
		})
		if rc != 0 || out != `{"ok":false,"problems":[{"line":3,"message":"bad"}]}`+"\n" {
			t.Errorf("rc %d out %q", rc, out)
		}
		if got != (protocol.ValidateRequest{Schema: 1, File: "profiles", Path: "/c/repo.yaml"}) {
			t.Errorf("handler got %+v", got)
		}
	})

	t.Run("a 5 KiB request exits 2 and the handler is not called", func(t *testing.T) {
		got = protocol.ValidateRequest{}
		big := `{"schema":1,"file":"x","path":"/` + strings.Repeat("a", 5<<10) + `"}`
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{"__validate"}, testManifest, h, strings.NewReader(big))
		})
		if rc != 2 || out != "" || !strings.Contains(errOut, "larger than 4 KiB") {
			t.Errorf("rc %d out %q err %q", rc, out, errOut)
		}
		if got != (protocol.ValidateRequest{}) {
			t.Errorf("handler was called with %+v", got)
		}
	})

	t.Run("a request that is not JSON exits 2", func(t *testing.T) {
		rc, out, _ := capture(t, func() int {
			return mainArgs([]string{"__validate"}, testManifest, h, strings.NewReader("nope"))
		})
		if rc != 2 || out != "" {
			t.Errorf("rc %d out %q", rc, out)
		}
	})

	t.Run("a handler error exits 1", func(t *testing.T) {
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{"__validate"}, testManifest, Handlers{Run: noRun,
				Validate: func(Context, protocol.ValidateRequest) (protocol.ValidateAnswer, error) {
					return protocol.ValidateAnswer{}, errors.New("boom")
				}}, strings.NewReader(`{"schema":1,"file":"a","path":"/p"}`))
		})
		if rc != 1 || out != "" || !strings.Contains(errOut, "boom") {
			t.Errorf("rc %d out %q err %q", rc, out, errOut)
		}
	})

	t.Run("without a handler the verb is refused", func(t *testing.T) {
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{"__validate"}, testManifest, Handlers{Run: noRun}, strings.NewReader("{}"))
		})
		if rc != 2 || out != "" || !strings.Contains(errOut, "not supported") {
			t.Errorf("rc %d out %q err %q", rc, out, errOut)
		}
	})

	t.Run("the manifest lists validate once", func(t *testing.T) {
		count := func(m protocol.Manifest, h Handlers) int {
			_, out, _ := capture(t, func() int { return mainArgs([]string{"__manifest"}, m, h, nil) })
			var back protocol.Manifest
			if err := json.Unmarshal([]byte(out), &back); err != nil {
				t.Fatalf("manifest %q: %v", out, err)
			}
			n := 0
			for _, f := range back.Features {
				if f == protocol.FeatureValidate {
					n++
				}
			}
			return n
		}
		if n := count(testManifest, h); n != 1 {
			t.Errorf("handler set: validate listed %d times, want 1", n)
		}
		declared := testManifest
		declared.Features = []string{protocol.FeatureValidate}
		if n := count(declared, h); n != 1 {
			t.Errorf("already declared: validate listed %d times, want 1", n)
		}
		if n := count(testManifest, Handlers{Run: noRun}); n != 0 {
			t.Errorf("no handler: validate listed %d times, want 0", n)
		}
	})
}

// TestSDKFill (D-32): `__fill` reads one bounded request on stdin, answers one
// JSON line, refuses what is too large or not a request, is not supported
// without a handler, and the printed manifest lists "fill" exactly once when
// the handler is set.
func TestSDKFill(t *testing.T) {
	var got protocol.FillRequest
	h := Handlers{Run: noRun, Fill: func(ctx Context, req protocol.FillRequest) (protocol.FillAnswer, error) {
		got = req
		return protocol.FillAnswer{Changed: true, Problems: []string{"note"}}, nil
	}}

	t.Run("an answer is one JSON line", func(t *testing.T) {
		rc, out, _ := capture(t, func() int {
			return mainArgs([]string{"__fill"}, testManifest, h,
				strings.NewReader(`{"schema":1,"file":"profiles","path":"/c/repo.yaml"}`))
		})
		if rc != 0 || out != `{"changed":true,"problems":["note"]}`+"\n" {
			t.Errorf("rc %d out %q", rc, out)
		}
		if got != (protocol.FillRequest{Schema: 1, File: "profiles", Path: "/c/repo.yaml"}) {
			t.Errorf("handler got %+v", got)
		}
	})

	t.Run("an unchanged file answers changed false", func(t *testing.T) {
		rc, out, _ := capture(t, func() int {
			return mainArgs([]string{"__fill"}, testManifest, Handlers{Run: noRun,
				Fill: func(Context, protocol.FillRequest) (protocol.FillAnswer, error) { return protocol.FillAnswer{}, nil }},
				strings.NewReader(`{"schema":1,"file":"a","path":"/p"}`))
		})
		if rc != 0 || out != `{"changed":false}`+"\n" {
			t.Errorf("rc %d out %q", rc, out)
		}
	})

	t.Run("a 5 KiB request exits 2 and the handler is not called", func(t *testing.T) {
		got = protocol.FillRequest{}
		big := `{"schema":1,"file":"x","path":"/` + strings.Repeat("a", 5<<10) + `"}`
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{"__fill"}, testManifest, h, strings.NewReader(big))
		})
		if rc != 2 || out != "" || !strings.Contains(errOut, "larger than 4 KiB") {
			t.Errorf("rc %d out %q err %q", rc, out, errOut)
		}
		if got != (protocol.FillRequest{}) {
			t.Errorf("handler was called with %+v", got)
		}
	})

	t.Run("a request that is not JSON exits 2", func(t *testing.T) {
		rc, out, _ := capture(t, func() int {
			return mainArgs([]string{"__fill"}, testManifest, h, strings.NewReader("nope"))
		})
		if rc != 2 || out != "" {
			t.Errorf("rc %d out %q", rc, out)
		}
	})

	t.Run("a handler error exits 1", func(t *testing.T) {
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{"__fill"}, testManifest, Handlers{Run: noRun,
				Fill: func(Context, protocol.FillRequest) (protocol.FillAnswer, error) {
					return protocol.FillAnswer{}, errors.New("boom")
				}}, strings.NewReader(`{"schema":1,"file":"a","path":"/p"}`))
		})
		if rc != 1 || out != "" || !strings.Contains(errOut, "boom") {
			t.Errorf("rc %d out %q err %q", rc, out, errOut)
		}
	})

	t.Run("without a handler the verb is not supported", func(t *testing.T) {
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{"__fill"}, testManifest, Handlers{Run: noRun}, strings.NewReader("{}"))
		})
		if rc != 2 || out != "" || !strings.Contains(errOut, "__fill: not supported") {
			t.Errorf("rc %d out %q err %q", rc, out, errOut)
		}
	})

	t.Run("the manifest lists fill once", func(t *testing.T) {
		count := func(m protocol.Manifest, h Handlers) int {
			_, out, _ := capture(t, func() int { return mainArgs([]string{"__manifest"}, m, h, nil) })
			var back protocol.Manifest
			if err := json.Unmarshal([]byte(out), &back); err != nil {
				t.Fatalf("manifest %q: %v", out, err)
			}
			n := 0
			for _, f := range back.Features {
				if f == protocol.FeatureFill {
					n++
				}
			}
			return n
		}
		if n := count(testManifest, h); n != 1 {
			t.Errorf("handler set: fill listed %d times, want 1", n)
		}
		declared := testManifest
		declared.Features = []string{protocol.FeatureFill}
		if n := count(declared, h); n != 1 {
			t.Errorf("already declared: fill listed %d times, want 1", n)
		}
		if n := count(testManifest, Handlers{Run: noRun}); n != 0 {
			t.Errorf("no handler: fill listed %d times, want 0", n)
		}
	})
}

package addonsdk

import (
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

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"

	"my-workspace/pkg/protocol"
)

// noTTY replaces openTTY with a failing open (ENXIO, what /dev/tty gives a
// process without a controlling terminal) for the test, so a host `go test`
// never grabs a developer's terminal, and fails the test if the picker would be
// drawn anyway.
func noTTY(t *testing.T) {
	t.Helper()
	old := openTTY
	openTTY = func() (*os.File, error) { return nil, &os.PathError{Op: "open", Path: "/dev/tty", Err: syscall.ENXIO} }
	t.Cleanup(func() { openTTY = old })
}

func pickRequest(t *testing.T, mutate func(*protocol.PickRequest)) string {
	t.Helper()
	req := protocol.PickRequest{
		Header: []string{"alias", "path"},
		Items: []protocol.PickItem{
			{ID: "/a", Cells: []string{"aa", "~/a"}, Search: []string{"aa"}},
			{ID: "/b", Cells: []string{"bb", "~/b"}, Search: []string{"bb"}, Mark: "✗"},
			{ID: "/c", Cells: []string{"cc", "~/c"}, Search: []string{"cc"}},
		},
	}
	if mutate != nil {
		mutate(&req)
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func runPickCmd(t *testing.T, stdin string) (rc int, stdout, stderr string) {
	t.Helper()
	noTTY(t)
	var out, errb bytes.Buffer
	rc = runWithStdin([]string{"pick"}, strings.NewReader(stdin), &out, &errb)
	return rc, out.String(), errb.String()
}

// TestPickInvalidRequests: a request the core cannot show exits 1 with a reason
// on stderr and nothing on stdout, before any terminal is touched.
func TestPickInvalidRequests(t *testing.T) {
	manyItems := pickRequest(t, func(r *protocol.PickRequest) {
		r.Items = nil
		for i := range protocol.PickMaxItems + 1 {
			r.Items = append(r.Items, protocol.PickItem{ID: fmt.Sprint(i), Cells: []string{"x", "y"}, Search: []string{"x"}})
		}
	})
	huge := pickRequest(t, func(r *protocol.PickRequest) {
		r.Items[0].Cells[0] = strings.Repeat("x", protocol.PickMaxBytes)
	})
	tests := []struct {
		name  string
		stdin string
		want  string
	}{
		{"not JSON", "{nope", "not valid JSON"},
		{"empty stdin", "", "not valid JSON"},
		{"zero items", pickRequest(t, func(r *protocol.PickRequest) { r.Items = nil }), "nothing to pick"},
		{"larger than 4 MiB", huge, "larger than 4 MiB"},
		{"more than 10000 items", manyItems, "items"},
		{"no header", pickRequest(t, func(r *protocol.PickRequest) { r.Header = nil }), "columns"},
		{"nine columns", pickRequest(t, func(r *protocol.PickRequest) { r.Header = make([]string, 9) }), "columns"},
		{"cells not matching the header", pickRequest(t, func(r *protocol.PickRequest) { r.Items[1].Cells = []string{"only"} }), "cells"},
		{"empty id", pickRequest(t, func(r *protocol.PickRequest) { r.Items[1].ID = "" }), "empty id"},
		{"duplicate id", pickRequest(t, func(r *protocol.PickRequest) { r.Items[1].ID = "/a" }), "repeats an id"},
		{"mark longer than one rune", pickRequest(t, func(r *protocol.PickRequest) { r.Items[1].Mark = "ab" }), "mark"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rc, stdout, stderr := runPickCmd(t, tc.stdin)
			if rc != 1 {
				t.Fatalf("rc = %d, want 1; stderr %q", rc, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr %q lacks %q", stderr, tc.want)
			}
		})
	}
}

// TestPickNoTTYListsPlain (D-13): without a terminal the three rows go to stderr
// as aligned plain columns, stdout stays empty and the exit code is 2.
func TestPickNoTTYListsPlain(t *testing.T) {
	rc, stdout, stderr := runPickCmd(t, pickRequest(t, nil))
	if rc != protocol.PickExitNoTTY {
		t.Fatalf("rc = %d, want %d; stderr %q", rc, protocol.PickExitNoTTY, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	want := "   alias  path\n   aa     ~/a\n✗  bb     ~/b\n   cc     ~/c\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if strings.Contains(stderr, "\x1b") {
		t.Errorf("stderr holds an escape sequence: %q", stderr)
	}
}

// TestPickNoTTYFiltersByQuery: the plain list holds only what matches the query,
// so `rj prod` without a terminal does not list unrelated repositories.
func TestPickNoTTYFiltersByQuery(t *testing.T) {
	rc, _, stderr := runPickCmd(t, pickRequest(t, func(r *protocol.PickRequest) { r.Query = "bb" }))
	if rc != protocol.PickExitNoTTY {
		t.Fatalf("rc = %d, want %d", rc, protocol.PickExitNoTTY)
	}
	if !strings.Contains(stderr, "bb") || strings.Contains(stderr, "aa") || strings.Contains(stderr, "cc") {
		t.Errorf("stderr = %q, want only the bb row", stderr)
	}
}

// TestPickNoTTYStripsEscapes (T-02-24): a cell, header or mark holding an ESC
// byte is printed without it, so a hostile repo.yaml cannot drive the terminal.
func TestPickNoTTYStripsEscapes(t *testing.T) {
	body := pickRequest(t, func(r *protocol.PickRequest) {
		r.Header[0] = "al\x1b[2Jias"
		r.Items[0].Cells[0] = "a\x1b[31ma"
		r.Items[0].Cells[1] = "\x1b]0;title\x07~/a"
	})
	rc, stdout, stderr := runPickCmd(t, body)
	if rc != protocol.PickExitNoTTY {
		t.Fatalf("rc = %d, want %d", rc, protocol.PickExitNoTTY)
	}
	if stdout != "" {
		t.Errorf("stdout = %q", stdout)
	}
	for _, c := range stderr {
		if c < 0x20 && c != '\n' {
			t.Fatalf("stderr holds control character %U: %q", c, stderr)
		}
	}
	if !strings.Contains(stderr, "al[2Jias") || !strings.Contains(stderr, "a[31ma") || !strings.Contains(stderr, "]0;title~/a") {
		t.Errorf("stderr = %q, want the cells printed without the ESC byte", stderr)
	}
}

// TestPickDoesNotOpenTheTerminalForABadRequest: validation runs before openTTY.
func TestPickDoesNotOpenTheTerminalForABadRequest(t *testing.T) {
	old := openTTY
	t.Cleanup(func() { openTTY = old })
	openTTY = func() (*os.File, error) {
		t.Error("openTTY called for an invalid request")
		return nil, errors.New("must not be called")
	}
	var out, errb bytes.Buffer
	if rc := runWithStdin([]string{"pick"}, strings.NewReader("{nope"), &out, &errb); rc != 1 {
		t.Fatalf("rc = %d, want 1", rc)
	}
}

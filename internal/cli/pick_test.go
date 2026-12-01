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

	"my-workspace/internal/config"
	"my-workspace/internal/picker"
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
		{"tone: loud", pickRequest(t, func(r *protocol.PickRequest) { r.Items[1].Tone = "loud" }), "tone"},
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

// TestPickNoTTYListsPlainTone (D-04): a danger item is listed as text without a
// terminal: no escape bytes, and its PROD cell carries the meaning.
func TestPickNoTTYListsPlainTone(t *testing.T) {
	rc, stdout, stderr := runPickCmd(t, pickRequest(t, func(r *protocol.PickRequest) {
		r.Header = []string{"NAME", "PROD"}
		r.Items = []protocol.PickItem{
			{ID: "dev-us", Cells: []string{"dev-us", "-"}, Search: []string{"dev-us"}},
			{ID: "prod-eu", Cells: []string{"prod-eu", "PROD"}, Search: []string{"prod-eu"}, Tone: protocol.ToneDanger},
		}
	}))
	if rc != protocol.PickExitNoTTY {
		t.Fatalf("rc = %d, want %d; stderr %q", rc, protocol.PickExitNoTTY, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	want := "   NAME     PROD\n   dev-us   -\n   prod-eu  PROD\n"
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

func TestPickerOptions(t *testing.T) {
	utf8 := func(k string) string {
		if k == "LANG" {
			return "en_US.UTF-8"
		}
		return ""
	}
	none := func(string) string { return "" }

	t.Run("defaults", func(t *testing.T) {
		o := pickerOptions(config.DefaultUI(), utf8)
		want := picker.Options{MaxRows: 10, Cursor: "▸"}
		if o != want {
			t.Errorf("options = %+v, want %+v", o, want)
		}
	})
	t.Run("zero ui is the defaults (old snapshot)", func(t *testing.T) {
		if o := pickerOptions(config.UI{}, utf8); o != (picker.Options{MaxRows: 10, Cursor: "▸"}) {
			t.Errorf("options = %+v", o)
		}
	})
	t.Run("every setting is mapped", func(t *testing.T) {
		u := config.DefaultUI()
		u.Theme = config.ThemeHighContrast
		u.Colors = config.UIColors{Accent: "33", Match: "#00ff00", Selected: "9"}
		u.Picker = config.PickerUI{MaxRows: 4, Layout: "fullscreen", Prompt: "bottom", Cursor: "*", Marker: "+"}
		o := pickerOptions(u, utf8)
		want := picker.Options{MaxRows: 4, Fullscreen: true, PromptBottom: true, Cursor: "*",
			Accent: "33", Match: "#00ff00", Selected: "9", HighContrast: true}
		if o != want {
			t.Errorf("options = %+v, want %+v", o, want)
		}
		u.Theme = config.ThemeMono
		if o := pickerOptions(u, utf8); !o.Mono || o.HighContrast {
			t.Errorf("mono options = %+v", o)
		}
	})
	t.Run("ascii symbols turn the default cursor into >", func(t *testing.T) {
		if o := pickerOptions(config.DefaultUI(), none); o.Cursor != ">" {
			t.Errorf("POSIX locale cursor = %q, want >", o.Cursor)
		}
		u := config.DefaultUI()
		u.Symbols = config.SymbolsASCII
		if o := pickerOptions(u, utf8); o.Cursor != ">" {
			t.Errorf("ascii symbols cursor = %q, want >", o.Cursor)
		}
		u.Symbols = config.SymbolsUnicode
		if o := pickerOptions(u, none); o.Cursor != "▸" {
			t.Errorf("unicode symbols cursor = %q, want ▸", o.Cursor)
		}
	})
	t.Run("the symbol set reaches the picker (C-WR-05)", func(t *testing.T) {
		if o := pickerOptions(config.DefaultUI(), none); !o.ASCII {
			t.Errorf("POSIX locale: ASCII = false, want true")
		}
		if o := pickerOptions(config.DefaultUI(), utf8); o.ASCII {
			t.Errorf("UTF-8 locale: ASCII = true, want false")
		}
		u := config.DefaultUI()
		u.Symbols = config.SymbolsASCII
		u.Picker.Cursor = "»"
		if o := pickerOptions(u, utf8); !o.ASCII || o.Cursor != "»" {
			t.Errorf("ascii symbols: %+v, want ASCII with the explicit cursor kept", o)
		}
	})
	t.Run("an explicit cursor is kept", func(t *testing.T) {
		u := config.DefaultUI()
		u.Picker.Cursor = "»"
		if o := pickerOptions(u, none); o.Cursor != "»" {
			t.Errorf("cursor = %q, want »", o.Cursor)
		}
	})
}

// TestPickReadsUITolerantly: pick takes the ui section from MW_CONFIG_DIR, and a
// config that cannot be read, or a bad ui value, only means defaults.
func TestPickReadsUITolerantly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MW_CONFIG_DIR", dir)
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(dir+"/config.yaml", []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("schema: 1\nui:\n  theme: mono\n  picker: {max_rows: 4}\n")
	if u := loadPickUI(); u.Theme != "mono" || u.Picker.MaxRows != 4 {
		t.Errorf("ui = %+v", u)
	}
	write("schema: 1\nui:\n  picker: {max_rows: 0}\n")
	if u := loadPickUI(); u.Picker.MaxRows != 10 {
		t.Errorf("bad max_rows gave %d rows, want the default 10", u.Picker.MaxRows)
	}
	write("schema: [unclosed\n")
	if u := loadPickUI(); u != config.DefaultUI() {
		t.Errorf("broken config gave %+v, want the defaults", u)
	}
	t.Setenv("HOME", "")
	t.Setenv("MW_CONFIG_DIR", "")
	if u := loadPickUI(); u != config.DefaultUI() {
		t.Errorf("no HOME gave %+v, want the defaults", u)
	}
}

// sectionedRequest is a two-section pick request as `review search` sends it.
func sectionedRequest(t *testing.T, mutate func(*protocol.PickRequest)) string {
	t.Helper()
	req := protocol.PickRequest{Title: "rv search", Sections: []protocol.PickSection{
		{Title: "review requests", Header: []string{"alias", "id", "server", "bugs"}, Items: []protocol.PickItem{
			{ID: "r:p72-fix", Cells: []string{"p72-fix", "#4567", "rb.test", "JIRA-1"}, Search: []string{"p72-fix"}},
		}},
		{Title: "bugs", Header: []string{"bug", "requests", "title"}, Items: []protocol.PickItem{
			{ID: "b:JIRA-1", Cells: []string{"JIRA-1", "1", "login is slow"}, Search: []string{"JIRA-1", "login is slow"}},
		}},
	}}
	if mutate != nil {
		mutate(&req)
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestPickSections (D-12): the pick command accepts a sectioned request, refuses
// one whose sections hold no item, and without a terminal lists both sections on
// stderr and exits 75.
func TestPickSections(t *testing.T) {
	t.Setenv("LC_ALL", "C.UTF-8")
	rc, stdout, stderr := runPickCmd(t, sectionedRequest(t, nil))
	if rc != protocol.PickExitNoTTY {
		t.Fatalf("rc = %d, want %d; stderr %q", rc, protocol.PickExitNoTTY, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	for _, want := range []string{"rv search\n", "── review requests ──\n", "   alias    id     server   bugs\n", "── bugs ──\n", "   bug     requests  title\n", "JIRA-1  1         login is slow"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q lacks %q", stderr, want)
		}
	}
	// C-WR-05: with the ASCII symbol set (here a POSIX locale) the listing's
	// section rules are ASCII.
	t.Setenv("LC_ALL", "C")
	if rc, _, stderr := runPickCmd(t, sectionedRequest(t, nil)); rc != protocol.PickExitNoTTY || !strings.Contains(stderr, "-- review requests --\n") || !strings.Contains(stderr, "-- bugs --\n") || strings.Contains(stderr, "──") {
		t.Errorf("ASCII listing: rc %d, stderr %q", rc, stderr)
	}
	empty := sectionedRequest(t, func(r *protocol.PickRequest) {
		r.Sections[0].Items, r.Sections[1].Items = nil, nil
	})
	rc, stdout, stderr = runPickCmd(t, empty)
	if rc != 1 || stdout != "" || !strings.Contains(stderr, "nothing to pick") {
		t.Errorf("empty sections: rc %d, stdout %q, stderr %q; want 1 and nothing to pick", rc, stdout, stderr)
	}
}

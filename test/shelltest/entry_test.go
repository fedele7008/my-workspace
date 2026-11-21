package shelltest

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// configListing is a stable listing (name, size, mtime) of the config dir, so a
// test can prove init created or changed nothing in it (D-09).
func configListing(t *testing.T, h *Home) string {
	t.Helper()
	ents, err := os.ReadDir(h.Path(".config/my-workspace"))
	if err != nil {
		t.Fatalf("list config dir: %v", err)
	}
	var b strings.Builder
	for _, e := range ents {
		info, err := e.Info()
		if err != nil {
			t.Fatalf("stat %s: %v", e.Name(), err)
		}
		fmt.Fprintf(&b, "%s %d %d\n", e.Name(), info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}

// TestEntryName: config.yaml renames the entry function (D-02, D-04). Bash
// only here; the conformance suite repeats the rename in every lane and shell.
func TestEntryName(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		RequireContainer(t)
		h := NewHome(t)
		h.WriteConfig("schema: 1\ncore:\n  entry_name: ws\n")
		s := Start(t, h, Bash, Interactive, StartOpts{})

		if got := s.TypeOf("ws"); got != "function" {
			t.Fatalf("type of ws = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		if got := s.TypeOf("mw"); got == "function" {
			t.Fatalf("mw is still a function after the rename\ntranscript:\n%s", s.Transcript())
		}
		if r := s.Run("ws version"); r.RC != 0 {
			t.Fatalf("ws version rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
	})
}

// TestEntryDefault: no config.yaml, or a 0-byte one, means the built-in
// defaults and init writes nothing into the config dir (D-09).
func TestEntryDefault(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			config *string
		}{
			{"missing", nil},
			{"empty", ptr("")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				if tc.config != nil {
					h.WriteConfig(*tc.config)
				}
				before := configListing(t, h)
				s := Start(t, h, Bash, Interactive, StartOpts{})

				if got := s.TypeOf("mw"); got != "function" {
					t.Fatalf("type of mw = %q, want function\ntranscript:\n%s", got, s.Transcript())
				}
				if r := s.Run("mw version"); r.RC != 0 {
					t.Fatalf("mw version rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if after := configListing(t, h); after != before {
					t.Fatalf("init changed the config dir\nbefore:\n%s\nafter:\n%s", before, after)
				}
				if strings.Contains(s.Transcript(), "my-workspace:") {
					t.Fatalf("unexpected warning line in transcript:\n%s", s.Transcript())
				}
			})
		}
	})
}

// TestEntryInvalid: an entry_name that fails the name guard registers no entry
// function, the shell still starts, and one warning names core.entry_name
// (D-05, D-10).
func TestEntryInvalid(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		RequireContainer(t)
		h := NewHome(t)
		h.WriteConfig("schema: 1\ncore:\n  entry_name: 1ws\n")
		s := Start(t, h, Bash, Interactive, StartOpts{})

		if !strings.Contains(s.Transcript(), "core.entry_name") {
			t.Fatalf("transcript lacks a warning naming core.entry_name:\n%s", s.Transcript())
		}
		if n := strings.Count(s.Transcript(), "my-workspace: "); n != 1 {
			t.Fatalf("want exactly one warning line, got %d:\n%s", n, s.Transcript())
		}
		for _, name := range []string{"mw", "1ws"} {
			if got := s.TypeOf(name); got == "function" {
				t.Fatalf("%s is a function, want none\ntranscript:\n%s", name, s.Transcript())
			}
		}
	})
}

func ptr(s string) *string { return &s }

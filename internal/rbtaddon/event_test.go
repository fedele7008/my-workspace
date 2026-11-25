package rbtaddon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// eventCtx is the context an __event call gets: rbt.yaml of s and a state
// directory of its own.
func eventCtx(t *testing.T, s *ProfileStore) addonsdk.Context {
	t.Helper()
	return addonsdk.Context{Addon: "rbt", AddonConfig: s.Path, StateDir: t.TempDir()}
}

func renamed(old, new string) json.RawMessage {
	b, _ := json.Marshal(protocol.RepoRenamed{Old: old, New: new})
	return b
}

func fileBytes(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestEvent (D-17): the receiving side of repo.renamed. An exact link follows its
// repo to the new name; a pattern link is never rewritten, and the user hears when
// a rename changes which profile applies through a pattern. Events are hints
// delivered at most once, so a second delivery changes nothing and says nothing.
func TestEvent(t *testing.T) {
	t.Run("an exact link follows the rename", func(t *testing.T) {
		s := linkStore(t, Link{"p72", "b"}, Link{"notes", "c"})
		ctx := eventCtx(t, s)
		warns, err := Event(ctx, protocol.EventRepoRenamed, renamed("p72", "p72b"))
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"renamed rbt profile link p72 -> p72b"}; !slices.Equal(warns, want) {
			t.Errorf("warnings = %q, want %q", warns, want)
		}
		if got, want := loadLinks(t, s), []Link{{"p72b", "b"}, {"notes", "c"}}; !slices.Equal(got, want) {
			t.Errorf("links = %v, want %v", got, want)
		}
	})

	t.Run("only a link whose key equals old byte for byte is rewritten", func(t *testing.T) {
		s := linkStore(t, Link{"p720", "a"}, Link{"p72", "b"}, Link{"xp72", "c"}, Link{"p7*", "a"})
		if _, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p72", "q")); err != nil {
			t.Fatal(err)
		}
		want := []Link{{"p720", "a"}, {"q", "b"}, {"xp72", "c"}, {"p7*", "a"}}
		if got := loadLinks(t, s); !slices.Equal(got, want) {
			t.Errorf("links = %v, want %v", got, want)
		}
	})

	t.Run("a pattern is warned about when the rename moves the repo out of it", func(t *testing.T) {
		s := linkStore(t, Link{"p7*", "b"})
		before := fileBytes(t, s.Path)
		warns, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p73", "q73"))
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"q73 no longer matches p7*; it now uses the default profile"}; !slices.Equal(warns, want) {
			t.Errorf("warnings = %q, want %q", warns, want)
		}
		if after := fileBytes(t, s.Path); after != before {
			t.Errorf("a pattern link was rewritten:\n%s", after)
		}
	})

	t.Run("with no default the warning says no profile", func(t *testing.T) {
		s := linkStore(t, Link{"p7*", "b"})
		if err := s.ClearDefault(); err != nil {
			t.Fatal(err)
		}
		warns, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p73", "q73"))
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"q73 no longer matches p7*; it now uses no profile"}; !slices.Equal(warns, want) {
			t.Errorf("warnings = %q, want %q", warns, want)
		}
	})

	t.Run("a rename inside the same pattern says nothing", func(t *testing.T) {
		s := linkStore(t, Link{"p7*", "b"})
		warns, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p73", "p74"))
		if err != nil || len(warns) != 0 {
			t.Errorf("warnings = %q, err = %v, want none", warns, err)
		}
	})

	t.Run("a rename that lands in another pattern names the profile it now uses", func(t *testing.T) {
		s := linkStore(t, Link{"p7*", "b"}, Link{"q*", "c"})
		warns, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p73", "q73"))
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"q73 no longer matches p7*; it now uses c"}; !slices.Equal(warns, want) {
			t.Errorf("warnings = %q, want %q", warns, want)
		}
	})

	t.Run("a rename into a pattern says so", func(t *testing.T) {
		s := linkStore(t, Link{"q*", "c"})
		warns, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p73", "q73"))
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"q73 now matches q* (rbt profile c)"}; !slices.Equal(warns, want) {
			t.Errorf("warnings = %q, want %q", warns, want)
		}
	})

	t.Run("a rename into two patterns says to add an exact link", func(t *testing.T) {
		s := linkStore(t, Link{"q*", "b"}, Link{"*3", "c"})
		warns, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p73", "q73"))
		if err != nil {
			t.Fatal(err)
		}
		if len(warns) != 1 || !strings.Contains(warns[0], "q73 now matches two rbt profile links: q*, *3") ||
			!strings.Contains(warns[0], "add an exact link") {
			t.Errorf("warnings = %q", warns)
		}
	})

	t.Run("a rename that touches no link and no pattern says nothing and writes nothing", func(t *testing.T) {
		s := linkStore(t, Link{"notes", "c"})
		before := fileBytes(t, s.Path)
		warns, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p72", "p72b"))
		if err != nil || len(warns) != 0 {
			t.Errorf("warnings = %q, err = %v, want none", warns, err)
		}
		if after := fileBytes(t, s.Path); after != before {
			t.Errorf("rbt.yaml changed:\n%s", after)
		}
	})

	t.Run("a missing rbt.yaml is not an error and is not created", func(t *testing.T) {
		s := &ProfileStore{Path: filepath.Join(t.TempDir(), "rbt.yaml")}
		warns, err := Event(eventCtx(t, s), protocol.EventRepoRenamed, renamed("p72", "p72b"))
		if err != nil || len(warns) != 0 {
			t.Errorf("warnings = %q, err = %v, want none", warns, err)
		}
		if _, err := os.Stat(s.Path); err == nil {
			t.Error("rbt.yaml was created")
		}
	})

	t.Run("the same event twice: the second says nothing and writes nothing", func(t *testing.T) {
		s := linkStore(t, Link{"p72", "b"}, Link{"p7*", "c"})
		ctx := eventCtx(t, s)
		if _, err := Event(ctx, protocol.EventRepoRenamed, renamed("p72", "p72b")); err != nil {
			t.Fatal(err)
		}
		once := fileBytes(t, s.Path)
		warns, err := Event(ctx, protocol.EventRepoRenamed, renamed("p72", "p72b"))
		if err != nil || len(warns) != 0 {
			t.Errorf("second delivery: warnings = %q, err = %v, want none", warns, err)
		}
		if twice := fileBytes(t, s.Path); twice != once {
			t.Errorf("second delivery changed rbt.yaml:\n%s", twice)
		}
	})

	t.Run("a declined link offer under either name is forgotten", func(t *testing.T) {
		s := linkStore(t, Link{"notes", "c"})
		ctx := eventCtx(t, s)
		now := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
		for _, k := range []string{"p72", "p72b", "other"} {
			if err := DeclineLink(ctx.StateDir, k, now); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Event(ctx, protocol.EventRepoRenamed, renamed("p72", "p72b")); err != nil {
			t.Fatal(err)
		}
		st, err := LoadState(ctx.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := st.DeclinedLinks["p72"]; ok {
			t.Error("the decline of the old name is still there")
		}
		if _, ok := st.DeclinedLinks["p72b"]; ok {
			t.Error("the decline of the new name is still there")
		}
		if _, ok := st.DeclinedLinks["other"]; !ok {
			t.Error("the decline of another repo was dropped")
		}
	})

	t.Run("a state.json from a newer version costs a warning, not the rename", func(t *testing.T) {
		s := linkStore(t, Link{"p72", "b"})
		ctx := eventCtx(t, s)
		writeState(t, ctx.StateDir, `{"version": 99, "declined_links": {"p72": "2026-11-25T09:00:00Z"}}`)
		warns, err := Event(ctx, protocol.EventRepoRenamed, renamed("p72", "p72b"))
		if err != nil {
			t.Fatal(err)
		}
		if len(warns) != 2 || warns[0] != "renamed rbt profile link p72 -> p72b" || !strings.HasPrefix(warns[1], "state.json") {
			t.Errorf("warnings = %q", warns)
		}
		if got := loadLinks(t, s); !slices.Equal(got, []Link{{"p72b", "b"}}) {
			t.Errorf("links = %v", got)
		}
	})

	t.Run("bad data is an error and writes nothing", func(t *testing.T) {
		s := linkStore(t, Link{"p72", "b"}, Link{"p7*", "c"})
		ctx := eventCtx(t, s)
		before := fileBytes(t, s.Path)
		cases := []struct {
			name, event string
			data        json.RawMessage
		}{
			{"empty old", protocol.EventRepoRenamed, renamed("", "p72b")},
			{"empty new", protocol.EventRepoRenamed, renamed("p72", "")},
			{"a pattern as old", protocol.EventRepoRenamed, renamed("p7*", "p72b")},
			{"a pattern as new", protocol.EventRepoRenamed, renamed("p72", "p7*")},
			{"a slash in new", protocol.EventRepoRenamed, renamed("p72", "a/b")},
			{"a control character in new", protocol.EventRepoRenamed, renamed("p72", "a\x1b[2Jb")},
			{"not JSON", protocol.EventRepoRenamed, json.RawMessage(`nope`)},
			{"not an object", protocol.EventRepoRenamed, json.RawMessage(`[1]`)},
			{"an unknown event", "repo.removed", renamed("p72", "p72b")},
			{"the sender's own other event", "rbt.renamed", renamed("p72", "p72b")},
		}
		for _, tc := range cases {
			warns, err := Event(ctx, tc.event, tc.data)
			if err == nil {
				t.Errorf("%s: no error (warnings %q)", tc.name, warns)
			}
			if strings.ContainsRune(errString(err), 0x1b) {
				t.Errorf("%s: the error carries a control character: %q", tc.name, err)
			}
			if after := fileBytes(t, s.Path); after != before {
				t.Fatalf("%s: rbt.yaml changed:\n%s", tc.name, after)
			}
		}
	})

	t.Run("an rbt.yaml that does not parse is an error naming the line, and is left alone", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "rbt.yaml")
		bad := "schema: 1\nprofiles: [a\nlinks: x: y\n"
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Event(addonsdk.Context{AddonConfig: path, StateDir: dir}, protocol.EventRepoRenamed, renamed("p72", "p72b"))
		if err == nil || !strings.Contains(err.Error(), "rbt.yaml line") {
			t.Errorf("err = %v, want one naming rbt.yaml line N", err)
		}
		if got := fileBytes(t, path); got != bad {
			t.Errorf("rbt.yaml was rewritten:\n%s", got)
		}
	})

	t.Run("no config path is an error", func(t *testing.T) {
		if _, err := Event(addonsdk.Context{}, protocol.EventRepoRenamed, renamed("p72", "p72b")); err == nil {
			t.Error("no error")
		}
	})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// TestEventRegistered (D-17): the manifest lists repo.renamed so the core calls
// this add-on, and the handler is the one that rewrites links.
func TestEventRegistered(t *testing.T) {
	m := Manifest("test")
	if !slices.Contains(m.Events, protocol.EventRepoRenamed) {
		t.Errorf("Manifest.Events = %q, want it to list %s", m.Events, protocol.EventRepoRenamed)
	}
	if Handlers().Event == nil {
		t.Error("Handlers().Event is nil")
	}
}

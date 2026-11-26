package rbtaddon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
)

// TestValidLinkKey (D-13): a key is one repo's name or one pattern: not empty, at
// most 64 bytes, no "/", no whitespace or control character, and a pattern
// path.Match can read.
func TestValidLinkKey(t *testing.T) {
	for _, bad := range []string{"", "a/b", "a b", "a\tb", "a\nb", "[", "a[", "[a-", `\`, strings.Repeat("x", 65)} {
		err := validLinkKey(bad)
		var r *refusal
		if err == nil || !errors.As(err, &r) {
			t.Errorf("validLinkKey(%q) = %v, want a refusal", bad, err)
		}
	}
	for _, good := range []string{"p72", "p7*", "prod-?.2", "[ab]1", strings.Repeat("x", 64)} {
		if err := validLinkKey(good); err != nil {
			t.Errorf("validLinkKey(%q) = %v, want ok", good, err)
		}
	}
}

// TestMatchLinks (D-13): the exact link is the one whose repo is the key byte for
// byte; the globs are the pattern links that match it, in file order.
func TestMatchLinks(t *testing.T) {
	links := []Link{{"p72", "a"}, {"p7*", "b"}, {"p*", "c"}, {"notes", "d"}, {"q?", "e"}}
	exact, globs := matchLinks(links, "p73")
	if exact != nil || !slices.Equal(globs, []Link{{"p7*", "b"}, {"p*", "c"}}) {
		t.Errorf("p73: exact = %v, globs = %v, want no exact and [p7* p*]", exact, globs)
	}
	exact, globs = matchLinks(links, "p72")
	if exact == nil || *exact != (Link{"p72", "a"}) || len(globs) != 2 {
		t.Errorf("p72: exact = %v, globs = %v, want exact p72 and the two patterns", exact, globs)
	}
	if exact, globs = matchLinks(links, "zzz"); exact != nil || len(globs) != 0 {
		t.Errorf("zzz: exact = %v, globs = %v, want nothing", exact, globs)
	}
	if exact, _ = matchLinks(links, "notes"); exact == nil || exact.Profile != "d" {
		t.Errorf("notes: exact = %v", exact)
	}
	// a pattern never matches across a "/", and a pattern is not an exact link to
	// a repo that happens to match it
	if _, globs = matchLinks(links, "p7/3"); len(globs) != 0 {
		t.Errorf("p7/3: globs = %v, want none", globs)
	}
	if exact, globs = matchLinks(links, "qq"); exact != nil || len(globs) != 1 || globs[0].Profile != "e" {
		t.Errorf("qq: exact = %v, globs = %v, want only q?", exact, globs)
	}
	// the first of two exact links wins
	if exact, _ = matchLinks([]Link{{"x", "one"}, {"x", "two"}}, "x"); exact == nil || exact.Profile != "one" {
		t.Errorf("duplicate exact: %v", exact)
	}
}

// linkStore is a store with profiles a, b and c and the links given.
func linkStore(t *testing.T, links ...Link) *ProfileStore {
	t.Helper()
	s := storeWith(t, named("a"), named("b"), named("c"))
	for _, l := range links {
		if _, err := s.AddLink(l.Repo, l.Profile); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func loadLinks(t *testing.T, s *ProfileStore) []Link {
	t.Helper()
	f, _, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	return f.Links
}

// TestAddRemoveLink (D-12, D-15): links are block-list entries in rbt.yaml, in the
// order they were made; the same key replaces its link and reports the old
// profile; a missing profile or a bad key refuses and changes nothing; removing a
// key with no link is errNoSuchLink.
func TestAddRemoveLink(t *testing.T) {
	t.Run("add keeps order, replace reports the previous profile", func(t *testing.T) {
		s := linkStore(t)
		for _, l := range []Link{{"p72", "a"}, {"p7*", "b"}, {"notes", "c"}} {
			if prev, err := s.AddLink(l.Repo, l.Profile); err != nil || prev != "" {
				t.Fatalf("AddLink(%v) = %q, %v", l, prev, err)
			}
		}
		prev, err := s.AddLink("p7*", "c")
		if err != nil || prev != "b" {
			t.Fatalf("replace = %q, %v, want b", prev, err)
		}
		want := []Link{{"p72", "a"}, {"p7*", "c"}, {"notes", "c"}}
		if got := loadLinks(t, s); !slices.Equal(got, want) {
			t.Errorf("links = %v, want %v", got, want)
		}
		before := readFile(t, s)
		if prev, err = s.AddLink("p7*", "c"); err != nil || prev != "c" {
			t.Errorf("same link again = %q, %v", prev, err)
		}
		if readFile(t, s) != before {
			t.Error("the same link again changed the file")
		}
	})
	t.Run("a glob key is written quoted-safe and read back", func(t *testing.T) {
		s := linkStore(t)
		for _, k := range []string{"*x", "?x", "[ab]*", "p7*"} {
			if _, err := s.AddLink(k, "a"); err != nil {
				t.Fatalf("AddLink(%q): %v", k, err)
			}
		}
		got := loadLinks(t, s)
		if len(got) != 4 || got[0].Repo != "*x" || got[1].Repo != "?x" || got[2].Repo != "[ab]*" {
			t.Errorf("links = %v", got)
		}
	})
	t.Run("a missing profile or a bad key refuses and writes nothing", func(t *testing.T) {
		s := linkStore(t, Link{"p72", "a"})
		before := readFile(t, s)
		if _, err := s.AddLink("p73", "nosuch"); !errors.Is(err, errNoSuchProfile) {
			t.Errorf("missing profile: %v", err)
		}
		if _, err := s.AddLink("a/b", "a"); err == nil {
			t.Error("bad key accepted")
		}
		if readFile(t, s) != before {
			t.Error("a refused link changed the file")
		}
	})
	t.Run("comments and unknown keys survive", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "# mine\nschema: 1\nflavour: mint\nprofiles:\n  - name: a\n    server: https://a.example.com\nlinks:\n  # first\n  - repo: p72\n    profile: a\n")
		if _, err := s.AddLink("p73", "a"); err != nil {
			t.Fatal(err)
		}
		got := readFile(t, s)
		for _, want := range []string{"# mine", "flavour: mint", "# first", "repo: p73"} {
			if !strings.Contains(got, want) {
				t.Errorf("file lost %q:\n%s", want, got)
			}
		}
	})
	t.Run("an empty links key and a flow list are replaced by a block list", func(t *testing.T) {
		for _, links := range []string{"links:\n", "links: []\n"} {
			s := newStore(t)
			writeFile(t, s, "schema: 1\nprofiles:\n  - name: a\n"+links)
			if _, err := s.AddLink("p72", "a"); err != nil {
				t.Fatalf("%q: %v", links, err)
			}
			if got := loadLinks(t, s); !slices.Equal(got, []Link{{"p72", "a"}}) {
				t.Errorf("%q: links = %v", links, got)
			}
			if !strings.Contains(readFile(t, s), "\nlinks:\n  - repo: p72\n    profile: a\n") {
				t.Errorf("%q: still a flow list:\n%s", links, readFile(t, s))
			}
		}
	})
	t.Run("a links value that is not a list is an error and the file stays", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n  - name: a\nlinks: nope\n")
		before := readFile(t, s)
		if _, err := s.AddLink("p72", "a"); err == nil || !strings.Contains(err.Error(), "links must be a list") {
			t.Errorf("err = %v", err)
		}
		if readFile(t, s) != before {
			t.Error("file changed")
		}
	})
	t.Run("remove takes the key out, every copy of it", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n  - name: a\n  - name: b\nlinks:\n  - repo: x\n    profile: a\n  - repo: y\n    profile: a\n  - repo: x\n    profile: b\n")
		if err := s.RemoveLink("x"); err != nil {
			t.Fatal(err)
		}
		if got := loadLinks(t, s); !slices.Equal(got, []Link{{"y", "a"}}) {
			t.Errorf("links = %v", got)
		}
		before := readFile(t, s)
		err := s.RemoveLink("x")
		if !errors.Is(err, errNoSuchLink) {
			t.Errorf("second remove = %v, want errNoSuchLink", err)
		}
		if readFile(t, s) != before {
			t.Error("a failed remove changed the file")
		}
		if err := newStore(t).RemoveLink("x"); !errors.Is(err, errNoSuchLink) {
			t.Errorf("remove with no file = %v", err)
		}
	})
	t.Run("a pattern is removed by its pattern, not by what it matches", func(t *testing.T) {
		s := linkStore(t, Link{"p72", "a"}, Link{"p7*", "b"})
		if err := s.RemoveLink("p7*"); err != nil {
			t.Fatal(err)
		}
		if got := loadLinks(t, s); !slices.Equal(got, []Link{{"p72", "a"}}) {
			t.Errorf("links = %v", got)
		}
	})
}

// TestRenameLinkKey (D-16, used by the rename handler): only the exact links of
// the old name are rewritten, patterns are not, and nothing changed writes nothing.
func TestRenameLinkKey(t *testing.T) {
	s := linkStore(t, Link{"p72", "a"}, Link{"p7*", "b"}, Link{"notes", "c"})
	n, err := s.RenameLinkKey("p72", "p72b")
	if err != nil || n != 1 {
		t.Fatalf("RenameLinkKey = %d, %v, want 1", n, err)
	}
	want := []Link{{"p72b", "a"}, {"p7*", "b"}, {"notes", "c"}}
	if got := loadLinks(t, s); !slices.Equal(got, want) {
		t.Errorf("links = %v, want %v", got, want)
	}
	before := readFile(t, s)
	for _, tc := range []struct{ from, to string }{{"p72", "p72c"}, {"p7*", "q*"}, {"notes", "notes"}} {
		if n, err := s.RenameLinkKey(tc.from, tc.to); err != nil || n != 0 {
			t.Errorf("RenameLinkKey(%q, %q) = %d, %v, want 0", tc.from, tc.to, n, err)
		}
	}
	if readFile(t, s) != before {
		t.Error("a rename that matched nothing changed the file")
	}
	if _, err := s.RenameLinkKey("notes", "a/b"); err == nil {
		t.Error("a bad new key was accepted")
	}
}

// TestLinksOf: the links that name a profile, in file order.
func TestLinksOf(t *testing.T) {
	s := linkStore(t, Link{"p72", "a"}, Link{"p7*", "b"}, Link{"notes", "a"})
	got, err := s.LinksOf("a")
	if err != nil || !slices.Equal(got, []Link{{"p72", "a"}, {"notes", "a"}}) {
		t.Errorf("LinksOf(a) = %v, %v", got, err)
	}
	if got, err = s.LinksOf("c"); err != nil || len(got) != 0 {
		t.Errorf("LinksOf(c) = %v, %v", got, err)
	}
}

// TestProfileRmLinked (D-18): `profile rm` refuses while links point at the
// profile and lists them; --force first copies rbt.yaml into the backups folder,
// prints where, then removes the profile, its links and the default if it was the
// profile. Profiles nothing links to are removed as before, without a backup.
func TestProfileRmLinked(t *testing.T) {
	setup := func(t *testing.T) (*cmdEnv, string) {
		t.Helper()
		e := newCmdEnv(t, "review", nil, named("work"), named("other"), named("free"))
		state := t.TempDir()
		e.a.StateDir, e.a.Ctx.StateDir = state, state
		for _, l := range []Link{{"p72", "work"}, {"p7*", "work"}, {"notes", "other"}} {
			if _, err := e.store.AddLink(l.Repo, l.Profile); err != nil {
				t.Fatal(err)
			}
		}
		return e, state
	}
	backups := func(t *testing.T, state string) []string {
		t.Helper()
		m, err := filepath.Glob(filepath.Join(state, "backups", "*", "rbt", "rbt.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	t.Run("refuses while linked and lists the links", func(t *testing.T) {
		e, state := setup(t)
		before := e.file(t)
		rc := runProfile(e.a, []string{"rm", "work"})
		if rc != 1 {
			t.Errorf("rc = %d, want 1", rc)
		}
		for _, want := range []string{"rbt profile work is linked from: p72, p7*", "unlink them or pass --force"} {
			if !strings.Contains(e.errb.String(), want) {
				t.Errorf("stderr lacks %q: %q", want, e.errb)
			}
		}
		if e.file(t) != before {
			t.Error("a refused rm changed rbt.yaml")
		}
		if len(backups(t, state)) != 0 {
			t.Error("a refused rm made a backup")
		}
	})
	t.Run("--force backs up, then removes the profile, its links and the default", func(t *testing.T) {
		e, state := setup(t)
		before := e.file(t)
		if rc := runProfile(e.a, []string{"rm", "work", "--force"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		got := backups(t, state)
		if len(got) != 1 {
			t.Fatalf("backups = %v, want one", got)
		}
		kept, err := os.ReadFile(got[0])
		if err != nil || string(kept) != before {
			t.Errorf("backup = %q, %v, want the old rbt.yaml bytes", kept, err)
		}
		if !strings.Contains(e.errb.String(), "backed up rbt.yaml to "+filepath.Dir(got[0])) {
			t.Errorf("stderr does not say where the backup is (%s): %q", filepath.Dir(got[0]), e.errb)
		}
		f, _, err := e.store.Load()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := f.find("work"); ok {
			t.Error("profile work is still there")
		}
		if f.Default != "" {
			t.Errorf("default = %q, want none (work was the default)", f.Default)
		}
		if !slices.Equal(f.Links, []Link{{"notes", "other"}}) {
			t.Errorf("links = %v, want only the link to other", f.Links)
		}
		for _, want := range []string{"removed rbt profile work", "removed 2 links", "was the default"} {
			if !strings.Contains(e.errb.String(), want) {
				t.Errorf("stderr lacks %q: %q", want, e.errb)
			}
		}
	})
	t.Run("a profile nothing links to goes as before, with or without --force, and no backup", func(t *testing.T) {
		for _, args := range [][]string{{"rm", "free"}, {"rm", "free", "--force"}} {
			e, state := setup(t)
			if rc := runProfile(e.a, args); rc != 0 {
				t.Fatalf("%v: rc = %d, stderr = %q", args, rc, e.errb)
			}
			f, _, _ := e.store.Load()
			if _, ok := f.find("free"); ok || len(f.Links) != 3 {
				t.Errorf("%v: free still there or links changed: %+v", args, f)
			}
			if len(backups(t, state)) != 0 {
				t.Errorf("%v: made a backup", args)
			}
		}
	})
	t.Run("a profile that does not exist is not removed even with links to its name", func(t *testing.T) {
		e, _ := setup(t)
		if _, err := e.store.Remove("other"); err != nil {
			t.Fatal(err)
		}
		before := e.file(t)
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
		if rc := runProfile(e.a, []string{"rm", "other", "--force"}); rc != 75 {
			t.Errorf("rc = %d, want 75 (no terminal to pick on); stderr = %q", rc, e.errb)
		}
		if e.file(t) != before {
			t.Error("rbt.yaml changed")
		}
	})
	t.Run("--force without a state directory stops before changing anything", func(t *testing.T) {
		e, _ := setup(t)
		e.a.StateDir, e.a.Ctx.StateDir = "", ""
		before := e.file(t)
		if rc := runProfile(e.a, []string{"rm", "work", "--force"}); rc != 1 {
			t.Errorf("rc = %d, want 1", rc)
		}
		if e.file(t) != before {
			t.Error("rbt.yaml changed without a backup")
		}
	})
}

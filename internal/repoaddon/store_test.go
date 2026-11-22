package repoaddon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// handWritten has no blank lines (they do not survive a machine edit; see the
// Store doc comment) and holds head, line and foot comments, an unquoted version
// 7.10 and an unknown key inside a profile.
const handWritten = `# my repositories
schema: 1 # the schema
profiles:
  # the production checkout
  - alias: keep # my favourite
    parent: ~/work
    dir: keep-dir
    project: prod
    version: 7.10
    remote: git@example.com:team/prod.git
    ref: main
    notes: keep me
    # end of keep
`

func newStore(t *testing.T, content string) (s *Store, file string) {
	t.Helper()
	home := t.TempDir()
	file = filepath.Join(home, ".config", "my-workspace", "repo.yaml")
	if content != "" {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &Store{Path: file, Home: home}, file
}

func fileText(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newProfile(alias, dir string) Profile {
	return Profile{Alias: alias, Parent: "~/work", Dir: dir, Project: "prod", Version: "7.2", Remote: "r", Ref: "main", RefType: "branch"}
}

// untouched lists what must survive every edit of the `keep` entry.
var untouched = []string{
	"# my repositories", "# the schema", "# the production checkout", "# my favourite", "# end of keep",
	"version: 7.10\n", "notes: keep me", "alias: keep",
}

func wantAll(t *testing.T, label, got string, wants []string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s: output lacks %q:\n%s", label, w, got)
		}
	}
}

// TestStoreAddUpdateRemove (CONF-04): Add, Update and Remove on a hand-written
// file keep the untouched entry's comments, its unquoted 7.10 and its unknown
// key; an Update with identical values leaves the file byte-identical.
func TestStoreAddUpdateRemove(t *testing.T) {
	s, file := newStore(t, handWritten)

	added, err := s.Add([]Profile{newProfile("p72", "prod-7.2")}, AddOptions{})
	if err != nil || len(added) != 1 {
		t.Fatalf("Add = %v, %v", added, err)
	}
	afterAdd := fileText(t, file)
	wantAll(t, "after Add", afterAdd, untouched)
	wantAll(t, "after Add", afterAdd, []string{"alias: p72", `version: "7.2"`})

	got, err := s.Update(func(p Profile) bool { return p.Alias == "p72" }, func(p *Profile) error {
		p.Alias = "q72"
		return nil
	})
	if err != nil || got.Alias != "q72" {
		t.Fatalf("Update = %+v, %v", got, err)
	}
	afterUpdate := fileText(t, file)
	wantAll(t, "after Update", afterUpdate, untouched)
	wantAll(t, "after Update", afterUpdate, []string{"alias: q72"})
	if strings.Contains(afterUpdate, "alias: p72") {
		t.Errorf("old alias still present:\n%s", afterUpdate)
	}

	// An edit that changes nothing writes nothing.
	if _, err := s.Update(func(p Profile) bool { return p.Alias == "q72" }, func(p *Profile) error {
		p.Alias = "q72"
		p.Version = "7.2"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if again := fileText(t, file); again != afterUpdate {
		t.Errorf("an Update with identical values changed the file:\n--- before\n%s--- after\n%s", afterUpdate, again)
	}
	// Changing the version of the new entry writes it quoted; the untouched
	// 7.10 stays as typed.
	if _, err := s.Update(func(p Profile) bool { return p.Alias == "q72" }, func(p *Profile) error {
		p.Version = "7.10"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantAll(t, "after version change", fileText(t, file), append([]string{`version: "7.10"`}, untouched...))

	removed, err := s.Remove(func(p Profile) bool { return p.Alias == "q72" })
	if err != nil || removed.Alias != "q72" {
		t.Fatalf("Remove = %+v, %v", removed, err)
	}
	afterRemove := fileText(t, file)
	wantAll(t, "after Remove", afterRemove, untouched)
	if strings.Contains(afterRemove, "q72") {
		t.Errorf("removed entry still present:\n%s", afterRemove)
	}
	ps, _, err := s.Load()
	if err != nil || len(ps) != 1 || ps[0].Alias != "keep" || ps[0].Version != "7.10" {
		t.Errorf("Load after the edits = %+v, %v", ps, err)
	}
}

func TestStoreUpdateAndRemoveErrors(t *testing.T) {
	s, file := newStore(t, handWritten)
	before := fileText(t, file)
	boom := errors.New("boom")
	if _, err := s.Update(func(p Profile) bool { return true }, func(*Profile) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("mutate error = %v, want boom", err)
	}
	if _, err := s.Update(func(Profile) bool { return false }, func(*Profile) error { return nil }); err == nil {
		t.Error("Update matching nothing succeeded")
	}
	if _, err := s.Remove(func(Profile) bool { return false }); err == nil {
		t.Error("Remove matching nothing succeeded")
	}
	// A mutate that produces an invalid alias is refused and writes nothing.
	if _, err := s.Update(func(Profile) bool { return true }, func(p *Profile) error { p.Alias = "clone"; return nil }); err == nil {
		t.Error("Update to a reserved alias succeeded")
	}
	if got := fileText(t, file); got != before {
		t.Errorf("a refused edit changed the file:\n%s", got)
	}
}

// TestStoreRefusesBrokenFile: a file that does not parse, or whose schema is
// newer than 1, is never rewritten; the error carries repo.yaml (and a line).
func TestStoreRefusesBrokenFile(t *testing.T) {
	cases := []struct {
		name, content string
		wantLine      bool
	}{
		{"unparseable", "schema: 1\nprofiles:\n  - alias: [unclosed\n    dir: x\n", true},
		{"tab indentation", "schema: 1\nprofiles:\n\t- alias: x\n", true},
		{"newer schema", "schema: 2\nprofiles: []\n", true},
		{"profiles not a list", "schema: 1\nprofiles: nope\n", true},
		{"top level not a mapping", "- a\n- b\n", true},
	}
	ops := map[string]func(*Store) error{
		"Add": func(s *Store) error {
			_, err := s.Add([]Profile{newProfile("p72", "prod-7.2")}, AddOptions{})
			return err
		},
		"Update": func(s *Store) error {
			_, err := s.Update(func(Profile) bool { return true }, func(*Profile) error { return nil })
			return err
		},
		"Remove": func(s *Store) error {
			_, err := s.Remove(func(Profile) bool { return true })
			return err
		},
	}
	for _, tc := range cases {
		for opName, op := range ops {
			t.Run(tc.name+"/"+opName, func(t *testing.T) {
				s, file := newStore(t, tc.content)
				err := op(s)
				if err == nil {
					t.Fatal("no error for a broken repo.yaml")
				}
				if !strings.Contains(err.Error(), "repo.yaml") {
					t.Errorf("error %q does not name repo.yaml", err)
				}
				if tc.wantLine && !strings.Contains(err.Error(), "line ") {
					t.Errorf("error %q carries no line", err)
				}
				if got := fileText(t, file); got != tc.content {
					t.Errorf("the broken file was rewritten:\n%s", got)
				}
			})
		}
		t.Run(tc.name+"/Load", func(t *testing.T) {
			s, _ := newStore(t, tc.content)
			if _, _, err := s.Load(); err == nil || !strings.Contains(err.Error(), "repo.yaml") {
				t.Errorf("Load error = %v", err)
			}
		})
	}
}

// TestStoreDuplicates (REPO-03, D-02): the same path (also through a symlinked
// parent) and the same alias are refused and change nothing; SkipRegistered drops
// registered paths and adds the rest; an InLock error writes nothing.
func TestStoreDuplicates(t *testing.T) {
	s, file := newStore(t, "")
	mk := func(rel string) {
		if err := os.MkdirAll(filepath.Join(s.Home, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mk("real/work/a")
	mk("real/work/b")
	mk("real/work/c")
	if err := os.Symlink(filepath.Join(s.Home, "real"), filepath.Join(s.Home, "link")); err != nil {
		t.Fatal(err)
	}
	a := Profile{Alias: "a", Parent: "~/real/work", Dir: "a", Project: "p", Remote: "r", Ref: "main"}
	if _, err := s.Add([]Profile{a}, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	base := fileText(t, file)

	viaLink := Profile{Alias: "other", Parent: "~/link/work", Dir: "a", Project: "p", Remote: "r", Ref: "main"}
	_, err := s.Add([]Profile{viaLink}, AddOptions{})
	if err == nil || !strings.Contains(err.Error(), "already registered") || !strings.Contains(err.Error(), "a") {
		t.Errorf("same path through a symlinked parent: err = %v", err)
	}
	dupAlias := Profile{Alias: "a", Parent: "~/real/work", Dir: "b", Project: "p", Remote: "r", Ref: "main"}
	if _, err := s.Add([]Profile{dupAlias}, AddOptions{}); err == nil || !strings.Contains(err.Error(), `"a"`) {
		t.Errorf("duplicate alias: err = %v, want it to name the alias", err)
	}
	// The same path twice within one call is also a duplicate.
	b := Profile{Alias: "b", Parent: "~/real/work", Dir: "b", Project: "p", Remote: "r", Ref: "main"}
	if _, err := s.Add([]Profile{b, b}, AddOptions{}); err == nil {
		t.Error("the same profile twice in one Add succeeded")
	}
	if got := fileText(t, file); got != base {
		t.Fatalf("a refused Add changed the file:\n%s", got)
	}

	// SkipRegistered: the registered path is dropped, the rest added.
	c := Profile{Alias: "c", Parent: "~/real/work", Dir: "c", Project: "p", Remote: "r", Ref: "main"}
	added, err := s.Add([]Profile{viaLink, c}, AddOptions{SkipRegistered: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || added[0].Dir != "c" {
		t.Fatalf("SkipRegistered added %+v, want only c", added)
	}
	// Nothing new to add: no write at all.
	withC := fileText(t, file)
	if added, err := s.Add([]Profile{viaLink, c}, AddOptions{SkipRegistered: true}); err != nil || len(added) != 0 {
		t.Fatalf("second SkipRegistered = %+v, %v", added, err)
	}
	if got := fileText(t, file); got != withC {
		t.Error("an all-registered SkipRegistered Add changed the file")
	}

	// InLock sees the file's profiles; its error aborts the write.
	boom := errors.New("boom")
	var seen int
	_, err = s.Add([]Profile{b}, AddOptions{InLock: func(cur []Profile) error { seen = len(cur); return boom }})
	if !errors.Is(err, boom) || seen != 2 {
		t.Errorf("InLock: err = %v, saw %d profiles, want boom and 2", err, seen)
	}
	if got := fileText(t, file); got != withC {
		t.Errorf("an InLock error changed the file:\n%s", got)
	}
}

// TestStoreExactStrings (REPO-01): alias, dir and project are compared as bytes,
// with no case folding and no Unicode normalisation.
func TestStoreExactStrings(t *testing.T) {
	s, _ := newStore(t, "")
	nfc, nfd := "caf\u00e9", "cafe\u0301"
	ps := []Profile{
		{Alias: "P72", Parent: "~/w", Dir: "Prod", Project: "p", Remote: "r", Ref: "main"},
		{Alias: "p72", Parent: "~/w", Dir: "prod", Project: "p", Remote: "r", Ref: "main"},
		{Parent: "~/w", Dir: nfc, Project: "p", Remote: "r", Ref: "main"},
		{Parent: "~/w", Dir: nfd, Project: "p", Remote: "r", Ref: "main"},
	}
	for _, p := range ps {
		if _, err := s.Add([]Profile{p}, AddOptions{}); err != nil {
			t.Fatalf("Add %+v: %v", p, err)
		}
	}
	got, _, err := s.Load()
	if err != nil || len(got) != 4 {
		t.Fatalf("Load = %d profiles, %v", len(got), err)
	}
	if got[2].Dir != nfc || got[3].Dir != nfd {
		t.Errorf("dirs round-tripped as %q and %q, want the NFC and NFD forms kept", got[2].Dir, got[3].Dir)
	}
}

// TestStoreUnicodeAndEmpty: values are stored as exact UTF-8; a profile without
// alias has no alias key; empty and comment-only files bootstrap to schema 1.
func TestStoreUnicodeAndEmpty(t *testing.T) {
	t.Run("unicode", func(t *testing.T) {
		s, file := newStore(t, "")
		p := Profile{Parent: "~/work", Dir: "prod-d", Project: "prod\u00e9", Version: "7.2", Remote: "r", Ref: "main"}
		if _, err := s.Add([]Profile{p}, AddOptions{}); err != nil {
			t.Fatal(err)
		}
		ps, _, err := s.Load()
		if err != nil || len(ps) != 1 {
			t.Fatalf("Load = %v, %v", ps, err)
		}
		if ps[0].Project != "prod\u00e9" {
			t.Errorf("project = %q (% x), want prod\\u00e9", ps[0].Project, ps[0].Project)
		}
		text := fileText(t, file)
		if strings.Contains(text, "alias") {
			t.Errorf("a profile without alias has an alias key:\n%s", text)
		}
		if !strings.Contains(text, "prod\u00e9") {
			t.Errorf("project is not stored as raw UTF-8:\n%s", text)
		}
	})
	t.Run("awkward values round-trip", func(t *testing.T) {
		s, _ := newStore(t, "")
		p := Profile{Alias: "x", Parent: "~/work", Dir: "x", Project: "a: b # c", Version: "true", Remote: "- r", Ref: "null"}
		if _, err := s.Add([]Profile{p}, AddOptions{}); err != nil {
			t.Fatal(err)
		}
		ps, _, err := s.Load()
		if err != nil || len(ps) != 1 {
			t.Fatalf("Load = %v, %v", ps, err)
		}
		if ps[0].Project != p.Project || ps[0].Version != "true" || ps[0].Remote != "- r" || ps[0].Ref != "null" {
			t.Errorf("round trip = %+v", ps[0])
		}
	})
	t.Run("empty file", func(t *testing.T) {
		s, file := newStore(t, "")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Add([]Profile{newProfile("p72", "prod-7.2")}, AddOptions{}); err != nil {
			t.Fatal(err)
		}
		text := fileText(t, file)
		wantAll(t, "empty bootstrap", text, []string{"schema: 1", "alias: p72"})
	})
	t.Run("comment-only file", func(t *testing.T) {
		s, file := newStore(t, "# my repos, hand written\n# second line\n")
		if _, err := s.Add([]Profile{newProfile("p72", "prod-7.2")}, AddOptions{}); err != nil {
			t.Fatal(err)
		}
		text := fileText(t, file)
		wantAll(t, "comment bootstrap", text, []string{"# my repos, hand written", "# second line", "schema: 1", "alias: p72"})
		if !strings.HasPrefix(text, "# my repos") {
			t.Errorf("the comment moved:\n%s", text)
		}
	})
	// WR-07: a lone document marker or a null document is "no profiles yet".
	for name, body := range map[string]string{
		"document marker only":     "---\n",
		"document marker, comment": "---\n# hand written\n",
		"null document":            "null\n",
		"tilde document":           "~\n",
	} {
		t.Run(name, func(t *testing.T) {
			s, file := newStore(t, body)
			ps, warns, err := s.Load()
			if err != nil || len(ps) != 0 || len(warns) != 0 {
				t.Fatalf("Load = %v, %v, %v, want no profiles and no error", ps, warns, err)
			}
			if _, err := s.Add([]Profile{newProfile("p72", "prod-7.2")}, AddOptions{}); err != nil {
				t.Fatal(err)
			}
			wantAll(t, name+" bootstrap", fileText(t, file), []string{"schema: 1", "alias: p72"})
		})
	}
	t.Run("missing file", func(t *testing.T) {
		s, file := newStore(t, "")
		ps, warns, err := s.Load()
		if err != nil || len(ps) != 0 || len(warns) != 0 {
			t.Errorf("Load of a missing file = %v, %v, %v", ps, warns, err)
		}
		if _, err := os.Stat(file); err == nil {
			t.Error("Load created the file")
		}
	})
}

// TestStoreLoadWarnings: recoverable problems are warnings, and entries that
// cannot be used are left out but kept in the file by an edit.
func TestStoreLoadWarnings(t *testing.T) {
	content := "schema: 1\nprofiles:\n" +
		"  - alias: ok\n    parent: ~/w\n    dir: ok\n    project: p\n    extra: 1\n" +
		"  - alias: nodir\n    parent: ~/w\n" +
		"  - just a string\n"
	s, file := newStore(t, content)
	ps, warns, err := s.Load()
	if err != nil || len(ps) != 1 || ps[0].Alias != "ok" {
		t.Fatalf("Load = %+v, %v", ps, err)
	}
	joined := strings.Join(warns, "\n")
	wantAll(t, "warnings", joined, []string{"unknown key", "needs parent and dir", "not a mapping"})
	if _, err := s.Add([]Profile{newProfile("p72", "prod-7.2")}, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	wantAll(t, "after Add", fileText(t, file), []string{"alias: nodir", "just a string", "extra: 1", "alias: p72"})
}

// WR-08: an entry with two equal keys is refused on load, so Load and the node
// editor can never disagree about which `dir` is the real one. The entry stays in
// the file untouched.
func TestStoreDuplicateKeysInEntry(t *testing.T) {
	content := "schema: 1\nprofiles:\n" +
		"  - alias: dup\n    parent: ~/w\n    dir: a\n    dir: b\n    project: p\n" +
		"  - alias: ok\n    parent: ~/w\n    dir: ok\n    project: p\n"
	s, file := newStore(t, content)
	ps, warns, err := s.Load()
	if err != nil || len(ps) != 1 || ps[0].Alias != "ok" {
		t.Fatalf("Load = %+v, %v, want only the entry without duplicate keys", ps, err)
	}
	wantAll(t, "warnings", strings.Join(warns, "\n"), []string{"profiles[0].dir: duplicate key, entry ignored"})
	if _, err := s.Update(func(p Profile) bool { return p.Alias == "dup" }, func(p *Profile) error { p.Project = "q"; return nil }); err == nil {
		t.Error("Update must not find an entry that Load ignores")
	}
	if _, err := s.Add([]Profile{newProfile("p72", "prod-7.2")}, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	wantAll(t, "after Add", fileText(t, file), []string{"alias: dup", "dir: a", "dir: b", "alias: p72"})
}

// WR-09: a parent that is not absolute after "~/" expansion would resolve against
// the current directory; such an entry is ignored with a warning, and the same
// parent is refused when a command tries to store it.
func TestStoreRelativeParent(t *testing.T) {
	content := "schema: 1\nprofiles:\n" +
		"  - alias: rel\n    parent: work\n    dir: a\n    project: p\n" +
		"  - alias: other\n    parent: ~alice/work\n    dir: b\n    project: p\n" +
		"  - alias: ok\n    parent: ~/work\n    dir: c\n    project: p\n"
	s, _ := newStore(t, content)
	ps, warns, err := s.Load()
	if err != nil || len(ps) != 1 || ps[0].Alias != "ok" {
		t.Fatalf("Load = %+v, %v, want only the absolute entry", ps, err)
	}
	if n := strings.Count(strings.Join(warns, "\n"), "parent must be an absolute path"); n != 2 {
		t.Errorf("warnings = %q, want 2 about the parent", warns)
	}
	for _, parent := range []string{"work", "~alice/work", "."} {
		_, err := s.Add([]Profile{{Parent: parent, Dir: "n", Project: "p", Ref: "main", RefType: "branch"}}, AddOptions{})
		if err == nil || !strings.Contains(err.Error(), "not an absolute path") {
			t.Errorf("Add with parent %q: err = %v, want a refusal", parent, err)
		}
	}
	if _, err := s.Add([]Profile{{Parent: "~/work", Dir: "n", Project: "p", Ref: "main", RefType: "branch"}}, AddOptions{}); err != nil {
		t.Errorf("Add with ~/work: %v", err)
	}
}

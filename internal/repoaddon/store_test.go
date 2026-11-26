package repoaddon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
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
// alias has an empty alias key; empty and comment-only files bootstrap to schema 1.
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
		if !strings.Contains(text, `alias: ""`) {
			t.Errorf("a profile without alias has no empty alias key:\n%s", text)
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
	t.Run("flow list", func(t *testing.T) {
		s, file := newStore(t, "schema: 1\nprofiles: [{alias: a, parent: ~/work, dir: d, project: p}]\n")
		if changed, err := s.Fill(); err != nil || !changed {
			t.Fatalf("Fill = %v, %v; want true, nil", changed, err)
		}
		if got, want := fileText(t, file), "schema: 1\nprofiles:\n"+commentedEntry; got != want {
			t.Errorf("Fill wrote:\n%s\nwant:\n%s", got, want)
		}
	})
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

// entryOf returns the text of the file from the line that holds marker to the end.
func entryFrom(t *testing.T, text, marker string) string {
	t.Helper()
	i := strings.Index(text, marker)
	if i < 0 {
		t.Fatalf("no %q in:\n%s", marker, text)
	}
	return text[i:]
}

// TestStoreNewEntryHasEveryKey: add/register, clone, scan and import all write a
// new entry through Add or Merge; it carries all eight keys, in the documented
// order, an unset one as an empty string, each with its comment (D-30).
func TestStoreNewEntryHasEveryKey(t *testing.T) {
	const want = `  - alias: "" # short name you jump with
    parent: ~/work # folder that holds the checkout
    dir: prod-7.2 # checkout folder name
    project: prod # project name
    version: "" # project version
    remote: "" # git remote URL
    ref: "" # branch, tag or commit to check out
    ref_type: "" # kind of ref: branch, tag or commit
`
	p := Profile{Parent: "~/work", Dir: "prod-7.2", Project: "prod"}

	s, file := newStore(t, "")
	if _, err := s.Add([]Profile{p}, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := fileText(t, file); got != "schema: 1\nprofiles:\n"+want {
		t.Errorf("Add wrote:\n%q\nwant\n%q", got, "schema: 1\nprofiles:\n"+want)
	}

	s, file = newStore(t, "")
	if _, err := s.Add([]Profile{p}, AddOptions{SkipRegistered: true, InLock: func([]Profile) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	if got := fileText(t, file); !strings.HasSuffix(got, want) {
		t.Errorf("scan/clone path wrote:\n%q", got)
	}

	s, file = newStore(t, "")
	res, err := s.Merge([]Profile{p}, MergeOptions{})
	if err != nil || len(res.Added) != 1 {
		t.Fatalf("Merge = %+v, %v", res, err)
	}
	if got := fileText(t, file); !strings.HasSuffix(got, want) {
		t.Errorf("import path wrote:\n%q", got)
	}

	// A full profile keeps its values in the same order.
	s, file = newStore(t, "")
	if _, err := s.Add([]Profile{newProfile("a", "prod-7.2")}, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	full := `  - alias: a # short name you jump with
    parent: ~/work # folder that holds the checkout
    dir: prod-7.2 # checkout folder name
    project: prod # project name
    version: "7.2" # project version
    remote: r # git remote URL
    ref: main # branch, tag or commit to check out
    ref_type: branch # kind of ref: branch, tag or commit
`
	if got := fileText(t, file); !strings.HasSuffix(got, full) {
		t.Errorf("full entry wrote:\n%q", got)
	}
}

// TestStoreUpdateFillsMissingKeys: an Update that changes an old short entry also
// adds the keys it lacks, as empty strings after the nearest preceding known key.
// Comments, an unknown key and an unquoted 7.10 survive, and an entry the tool
// does not edit is not filled.
func TestStoreUpdateFillsMissingKeys(t *testing.T) {
	const src = `# head
schema: 1
profiles:
  # the production checkout
  - parent: ~/work  # where
    dir: keep-dir
    project: prod
    version: 7.10
    notes: keep me
    # end of keep
  # the other one
  - alias: other
    parent: ~/work
    dir: other-dir
    project: o
`
	s, file := newStore(t, src)

	// Nothing changes: the file is byte-identical, nothing is filled.
	if _, err := s.Update(func(p Profile) bool { return p.Dir == "keep-dir" }, func(p *Profile) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := fileText(t, file); got != src {
		t.Fatalf("a no-op Update changed the file:\n%s", got)
	}

	if _, err := s.Update(func(p Profile) bool { return p.Dir == "keep-dir" }, func(p *Profile) error {
		p.Ref = "main"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := fileText(t, file)
	wantAll(t, "after Update", got, []string{
		"# head", "# the production checkout", "# where", "# end of keep", "# the other one",
		"version: 7.10 # project version\n", "notes: keep me",
	})
	// The first entry now has all eight keys, in order, with the unknown key kept.
	first := got[:strings.Index(got, "# the other one")]
	var keys []string
	for _, line := range strings.Split(first, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if k, _, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(line, "#") {
			keys = append(keys, k)
		}
	}
	if want := "schema profiles alias parent dir project version remote ref ref_type notes"; strings.Join(keys, " ") != want {
		t.Errorf("keys of the edited entry = %v, want %s\n%s", keys, want, first)
	}
	wantAll(t, "after Update", got, []string{"alias: \"\"", "remote: \"\"", "ref: main", "ref_type: \"\""})
	// The second entry was not written, so it was not filled.
	if rest := entryFrom(t, got, "# the other one"); strings.Contains(rest, "ref_type") || strings.Contains(rest, "version") {
		t.Errorf("an entry the tool did not edit was filled:\n%s", rest)
	}
	// The head comment stays above the entry, not between two of its keys.
	if i, j := strings.Index(got, "# the production checkout"), strings.Index(got, "alias:"); i < 0 || j < i {
		t.Errorf("the entry's head comment moved below its first key:\n%s", got)
	}
	ps, warns, err := s.Load()
	if err != nil || len(ps) != 2 || ps[0].Ref != "main" || ps[0].Version != "7.10" {
		t.Errorf("Load = %+v, %v, %v", ps, warns, err)
	}
}

// TestStoreEmptyLoadsLikeAbsent: an entry whose unset keys are written as empty
// strings (or left null) is exactly the entry without them, and raises no warning.
func TestStoreEmptyLoadsLikeAbsent(t *testing.T) {
	const bare = "schema: 1\nprofiles:\n  - parent: ~/work\n    dir: d\n    project: p\n"
	const full = "schema: 1\nprofiles:\n  - alias: \"\"\n    parent: ~/work\n    dir: d\n    project: p\n    version: \"\"\n    remote: \"\"\n    ref: \"\"\n    ref_type: \"\"\n"
	const nulls = "schema: 1\nprofiles:\n  - alias:\n    parent: ~/work\n    dir: d\n    project: p\n    version:\n    remote:\n    ref:\n    ref_type:\n"
	a, _ := newStore(t, bare)
	want, wantWarns, err := a.Load()
	if err != nil || len(want) != 1 || len(wantWarns) != 0 {
		t.Fatalf("bare: %v %v %v", want, wantWarns, err)
	}
	for name, content := range map[string]string{"empty strings": full, "nulls": nulls} {
		b, _ := newStore(t, content)
		got, warns, err := b.Load()
		if err != nil || len(warns) != 0 {
			t.Fatalf("%s: warnings %v, err %v", name, warns, err)
		}
		if len(got) != 1 || got[0] != want[0] {
			t.Errorf("%s: loaded %+v, want %+v", name, got, want[0])
		}
		if err := validateProfile(got[0], b.Home); err != nil {
			t.Errorf("%s: validateProfile: %v", name, err)
		}
	}
}

// TestStoreClearKeepsKey: clearing a field writes an empty string; the key stays.
func TestStoreClearKeepsKey(t *testing.T) {
	s, file := newStore(t, handWritten)
	if _, err := s.Update(func(p Profile) bool { return p.Alias == "keep" }, func(p *Profile) error {
		p.Alias = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := fileText(t, file)
	wantAll(t, "after clearing", got, []string{`alias: "" # my favourite`, "version: 7.10 # project version\n", "notes: keep me", `ref_type: ""`})
	if strings.Contains(got, "alias: keep") {
		t.Errorf("the alias is still there:\n%s", got)
	}
}

// eachYAML has three profiles under ~/work, comments, an unquoted 7.10 and an
// unknown key.
const eachYAML = `# head
schema: 1
profiles:
  - alias: a # line comment
    parent: ~/work
    dir: a
    project: prod
    version: 7.10
    remote: r
    ref: main
    notes: keep me
  - alias: b
    parent: ~/work/team
    dir: b
    project: prod
    remote: r
    ref: main
  - alias: c
    parent: ~/other
    dir: c
    project: prod
    remote: r
    ref: main
`

// moveUnder repoints a profile whose parent is ~/work or below it to ~/code.
func moveUnder(p Profile) (Profile, error) {
	if rest, ok := strings.CutPrefix(p.Parent, "~/work"); ok {
		p.Parent = "~/code" + rest
	}
	return p, nil
}

// TestUpdateEach: accepted changes are written in one pass, comments, unknown
// keys and the spelling of 7.10 stay, a profile fn does not change is not
// reported.
func TestUpdateEach(t *testing.T) {
	s, file := newStore(t, eachYAML)
	res, err := s.UpdateEach(moveUnder, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Old.Alias != "a" || res[1].Old.Alias != "b" {
		t.Fatalf("results = %+v, want a and b only", res)
	}
	if res[0].New.Parent != "~/code" || res[1].New.Parent != "~/code/team" || res[0].Err != nil || res[1].Err != nil {
		t.Errorf("results = %+v", res)
	}
	y := fileText(t, file)
	wantAll(t, "after UpdateEach", y, []string{"# head", "# line comment", "version: 7.10 # project version\n", "notes: keep me", "parent: ~/code # folder that holds the checkout\n", "parent: ~/code/team # folder that holds the checkout\n", "parent: ~/other\n"})
	if strings.Contains(y, "~/work") {
		t.Errorf("an old parent is left:\n%s", y)
	}
}

// TestUpdateEachReportsRefusals: fn's error, a failed validation and a path clash
// with another profile are reported with Err and written for nobody else's loss.
func TestUpdateEachReportsRefusals(t *testing.T) {
	s, file := newStore(t, eachYAML)
	boom := errors.New("boom")
	res, err := s.UpdateEach(func(p Profile) (Profile, error) {
		switch p.Alias {
		case "a":
			return p, boom
		case "b":
			p.Parent = "relative/dir" // fails validateProfile
			return p, nil
		}
		p.Parent, p.Dir = "~/work", "a" // the path of a
		return p, nil
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("results = %+v", res)
	}
	if !errors.Is(res[0].Err, boom) {
		t.Errorf("a: Err = %v", res[0].Err)
	}
	if res[1].Err == nil || !strings.Contains(res[1].Err.Error(), "not an absolute path") {
		t.Errorf("b: Err = %v", res[1].Err)
	}
	var re *registeredError
	if !errors.As(res[2].Err, &re) {
		t.Errorf("c: Err = %v, want a registered clash", res[2].Err)
	}
	if got := fileText(t, file); got != eachYAML {
		t.Errorf("nothing was accepted but the file changed:\n%s", got)
	}
}

// TestUpdateEachSeesEarlierChanges: the uniqueness check runs against the working
// set, so two profiles moved onto the same path clash on the second.
func TestUpdateEachSeesEarlierChanges(t *testing.T) {
	s, _ := newStore(t, eachYAML)
	res, err := s.UpdateEach(func(p Profile) (Profile, error) {
		if p.Alias == "a" || p.Alias == "b" {
			p.Parent, p.Dir = "~/code", "same"
		}
		return p, nil
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Err != nil {
		t.Fatalf("results = %+v", res)
	}
	var re *registeredError
	if !errors.As(res[1].Err, &re) {
		t.Errorf("second Err = %v, want a registered clash with the first", res[1].Err)
	}
}

// TestUpdateEachDryRun: the same results, and no byte written, no lock file.
func TestUpdateEachDryRun(t *testing.T) {
	s, file := newStore(t, eachYAML)
	res, err := s.UpdateEach(moveUnder, true)
	if err != nil || len(res) != 2 {
		t.Fatalf("UpdateEach = %+v, %v", res, err)
	}
	if got := fileText(t, file); got != eachYAML {
		t.Errorf("a dry run changed the file:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".lock")); err == nil {
		t.Error("a dry run left a lock file")
	}
}

// TestUpdateEachNoChange: fn changing nothing writes nothing, and a missing file
// is no profiles and stays missing.
func TestUpdateEachNoChange(t *testing.T) {
	s, file := newStore(t, eachYAML)
	res, err := s.UpdateEach(func(p Profile) (Profile, error) { return p, nil }, false)
	if err != nil || len(res) != 0 {
		t.Fatalf("UpdateEach = %+v, %v", res, err)
	}
	if got := fileText(t, file); got != eachYAML {
		t.Errorf("a no-op changed the file:\n%s", got)
	}

	s2, file2 := newStore(t, "")
	if res, err := s2.UpdateEach(moveUnder, true); err != nil || len(res) != 0 {
		t.Fatalf("missing file: %+v, %v", res, err)
	}
	if _, err := os.Stat(file2); err == nil {
		t.Error("a dry run created repo.yaml")
	}
}

// TestUpdateEachBrokenFile: a file that does not parse is the returned error and
// is left alone.
func TestUpdateEachBrokenFile(t *testing.T) {
	s, file := newStore(t, "profiles: [\n")
	if _, err := s.UpdateEach(moveUnder, false); err == nil {
		t.Fatal("want an error")
	}
	if got := fileText(t, file); got != "profiles: [\n" {
		t.Errorf("file = %q", got)
	}
}

// commentedEntry is the block a save writes for a profile with only alias,
// parent, dir and project set: every key, the unset ones blank, each with its
// comment (D-30).
const commentedEntry = `  - alias: a # short name you jump with
    parent: ~/work # folder that holds the checkout
    dir: d # checkout folder name
    project: p # project name
    version: "" # project version
    remote: "" # git remote URL
    ref: "" # branch, tag or commit to check out
    ref_type: "" # kind of ref: branch, tag or commit
`

// TestStoreKeyComments (D-30, D-31): every key the store writes carries a
// one-line comment; a key with its own line comment keeps it and gets no second
// one, and the user's head comments stay.
func TestStoreKeyComments(t *testing.T) {
	for _, key := range profileKeys {
		if strings.TrimSpace(profileKeyComments[key]) == "" {
			t.Errorf("profileKeyComments has no comment for %s", key)
		}
	}
	if len(profileKeyComments) != len(profileKeys) {
		t.Errorf("profileKeyComments has %d entries, profileKeys %d", len(profileKeyComments), len(profileKeys))
	}

	s, file := newStore(t, "")
	if _, err := s.Add([]Profile{{Alias: "a", Parent: "~/work", Dir: "d", Project: "p"}}, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, want := fileText(t, file), "schema: 1\nprofiles:\n"+commentedEntry; got != want {
		t.Errorf("Add wrote:\n%s\nwant:\n%s", got, want)
	}
	for _, line := range strings.Split(fileText(t, file), "\n") {
		if len(line) > 80 {
			t.Errorf("line longer than 80 columns: %q", line)
		}
	}
	// A save with nothing to change leaves the bytes alone (D-32).
	before := fileText(t, file)
	if _, err := s.Update(func(Profile) bool { return true }, func(*Profile) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := fileText(t, file); got != before {
		t.Errorf("a no-op Update changed the file:\n%s", got)
	}

	const own = `# my repos
schema: 1
profiles:
  # the mirror checkout
  - alias: m
    parent: ~/work
    dir: m
    project: p
    remote: git@h:m.git # mirror
    ref: # later
`
	s, file = newStore(t, own)
	if _, err := s.Update(func(p Profile) bool { return p.Alias == "m" }, func(p *Profile) error {
		p.Version = "1"
		p.Remote = "git@h:m2.git"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const wantOwn = `# my repos
schema: 1
profiles:
  # the mirror checkout
  - alias: m # short name you jump with
    parent: ~/work # folder that holds the checkout
    dir: m # checkout folder name
    project: p # project name
    version: "1" # project version
    remote: git@h:m2.git # mirror
    ref: # later
    ref_type: "" # kind of ref: branch, tag or commit
`
	if got := fileText(t, file); got != wantOwn {
		t.Errorf("Update wrote:\n%s\nwant:\n%s", got, wantOwn)
	}
	ps, warns, err := s.Load()
	if err != nil || len(warns) != 0 || len(ps) != 1 || ps[0].Remote != "git@h:m2.git" || ps[0].Ref != "" || ps[0].Version != "1" {
		t.Errorf("Load = %+v, %v, %v", ps, warns, err)
	}
}

// oldFormat is repo.yaml as an earlier version wrote it: no comments, keys
// missing, a flow entry, plus an entry Load skips, one that is not a mapping and
// an unknown key.
const oldFormat = `# my repos
schema: 1
profiles:
  - alias: keep
    parent: ~/work
    dir: keep
    project: prod
    version: 7.10
    notes: keep me
  - just a string
  - alias: nodir
    parent: ~/work
  - {alias: flow, parent: ~/work, dir: flow, project: prod, ref: main}
`

const oldFormatFilled = `# my repos
schema: 1
profiles:
  - alias: keep # short name you jump with
    parent: ~/work # folder that holds the checkout
    dir: keep # checkout folder name
    project: prod # project name
    version: 7.10 # project version
    remote: "" # git remote URL
    ref: "" # branch, tag or commit to check out
    ref_type: "" # kind of ref: branch, tag or commit
    notes: keep me
  - just a string
  - alias: nodir
    parent: ~/work
  - alias: flow # short name you jump with
    parent: ~/work # folder that holds the checkout
    dir: flow # checkout folder name
    project: prod # project name
    version: "" # project version
    remote: "" # git remote URL
    ref: main # branch, tag or commit to check out
    ref_type: "" # kind of ref: branch, tag or commit
`

// setOldMtime moves file's mtime an hour back and returns it, so a rewrite
// within the test is visible even on a coarse clock.
func setOldMtime(t *testing.T, file string) time.Time {
	t.Helper()
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	return old
}

func wantUnchanged(t *testing.T, label, file, content string, mtime time.Time) {
	t.Helper()
	if got := fileText(t, file); got != content {
		t.Errorf("%s changed the file:\n%s", label, got)
	}
	if fi, err := os.Stat(file); err != nil || !fi.ModTime().Equal(mtime) {
		t.Errorf("%s: mtime %v, want %v (err %v)", label, fi.ModTime(), mtime, err)
	}
}

// TestStoreFillIdempotent (D-32): Fill adds the missing keys and comments of
// every usable entry, once; entries Load skips and unknown keys are untouched, a
// complete file is not rewritten, and a missing or broken file is left alone.
func TestStoreFillIdempotent(t *testing.T) {
	s, file := newStore(t, oldFormat)
	wantPs, wantWarns, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	changed, err := s.Fill()
	if err != nil || !changed {
		t.Fatalf("Fill = %v, %v; want true, nil", changed, err)
	}
	if got := fileText(t, file); got != oldFormatFilled {
		t.Errorf("Fill wrote:\n%s\nwant:\n%s", got, oldFormatFilled)
	}
	ps, warns, err := s.Load()
	if err != nil || !reflect.DeepEqual(stripLines(ps), stripLines(wantPs)) || len(warns) != len(wantWarns) {
		t.Errorf("Load after Fill = %+v, %v, %v; want %+v, %v", ps, warns, err, wantPs, wantWarns)
	}

	mtime := setOldMtime(t, file)
	changed, err = s.Fill()
	if err != nil || changed {
		t.Errorf("second Fill = %v, %v; want false, nil", changed, err)
	}
	wantUnchanged(t, "second Fill", file, oldFormatFilled, mtime)

	t.Run("missing file", func(t *testing.T) {
		s, file := newStore(t, "")
		changed, err := s.Fill()
		if err != nil || changed {
			t.Errorf("Fill = %v, %v; want false, nil", changed, err)
		}
		if _, err := os.Stat(filepath.Dir(file)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Fill created %s (err %v)", filepath.Dir(file), err)
		}
	})
	for name, content := range map[string]string{
		"broken":       "schema: 1\nprofiles: [\n",
		"newer schema": "schema: 2\nprofiles:\n  - parent: ~/w\n    dir: d\n    project: p\n",
	} {
		t.Run(name, func(t *testing.T) {
			s, file := newStore(t, content)
			mtime := setOldMtime(t, file)
			if changed, err := s.Fill(); err == nil || changed {
				t.Errorf("Fill = %v, %v; want false and an error", changed, err)
			} else if !strings.Contains(err.Error(), "repo.yaml") {
				t.Errorf("error %q does not name repo.yaml", err)
			}
			wantUnchanged(t, "Fill", file, content, mtime)
		})
	}
	for name, content := range map[string]string{
		"comment only":   "# nothing yet\n",
		"no profiles":    "schema: 1\n",
		"complete":       "schema: 1\nprofiles:\n" + commentedEntry,
		"nothing usable": "schema: 1\nprofiles:\n  - alias: nodir\n    parent: ~/w\n",
	} {
		t.Run(name, func(t *testing.T) {
			s, file := newStore(t, content)
			mtime := setOldMtime(t, file)
			if changed, err := s.Fill(); err != nil || changed {
				t.Errorf("Fill = %v, %v; want false, nil", changed, err)
			}
			wantUnchanged(t, "Fill", file, content, mtime)
		})
	}
}

// stripLines drops the Line field, which moves when Fill converts a flow entry.
func stripLines(ps []Profile) []Profile {
	out := make([]Profile, len(ps))
	for i, p := range ps {
		p.Line = 0
		out[i] = p
	}
	return out
}

// TestStoreReadNeverWrites (D-32): Load, jump, ls, the repo.list query, doctor
// and validate read an old-format repo.yaml without filling it.
func TestStoreReadNeverWrites(t *testing.T) {
	ctx, _, _ := jumpEnv(t, "one", "two")
	ctx.Settings = json.RawMessage("{}")
	file := ctx.AddonConfig
	content := fileText(t, file)
	mtime := setOldMtime(t, file)
	stubFacts(t, func(context.Context, string, Profile) gitFacts { return quietFacts() })

	if _, _, err := (&Store{Path: file, Home: os.Getenv("HOME")}).Load(); err != nil {
		t.Fatal(err)
	}
	wantUnchanged(t, "Load", file, content, mtime)
	var out, errb bytes.Buffer
	if code := run(ctx, "jump", []string{"one"}, &out, &errb); code != 0 {
		t.Fatalf("jump rc = %d: %s", code, errb.String())
	}
	wantUnchanged(t, "jump", file, content, mtime)
	if code := run(ctx, "repo", []string{"ls"}, &out, &errb); code != 0 {
		t.Fatalf("ls rc = %d: %s", code, errb.String())
	}
	wantUnchanged(t, "ls", file, content, mtime)
	if _, err := Query(ctx, protocol.CapRepoList, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	wantUnchanged(t, "repo.list", file, content, mtime)
	if _, err := Doctor(ctx); err != nil {
		t.Fatal(err)
	}
	wantUnchanged(t, "doctor", file, content, mtime)
	if _, err := Validate(ctx, protocol.ValidateRequest{File: profilesFileID, Path: file}); err != nil {
		t.Fatal(err)
	}
	wantUnchanged(t, "validate", file, content, mtime)
}

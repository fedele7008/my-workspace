package rbtaddon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"my-workspace/pkg/addonsdk"
)

func newRecStore(t *testing.T) *RecordStore {
	t.Helper()
	return &RecordStore{Path: filepath.Join(t.TempDir(), recordsFile)}
}

func recWrite(t *testing.T, s *RecordStore, text string) {
	t.Helper()
	if err := os.WriteFile(s.Path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func recRead(t *testing.T, s *RecordStore) string {
	t.Helper()
	data, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// req is a request on the example server.
func req(alias string, id int, bugs ...string) Request {
	return Request{Alias: alias, Server: "https://rb.example.com", ID: id, ServerSource: sourceProfile, Bugs: bugs,
		Created: time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)}
}

func mustLoad(t *testing.T, s *RecordStore) Records {
	t.Helper()
	r, _, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return r
}

func isRefusal(err error) bool {
	var r *refusal
	return errors.As(err, &r)
}

// TestRecordStore: rbt.reviews.yaml reads and writes the way rbt.yaml does: a
// missing file is no records, an alias and a (server, id) are each recorded once
// (servers compared after normalisation), a request can sit under several bugs or
// none and survives the removal of a bug, edits keep the user's comments and
// unknown keys, and a file it cannot use is never rewritten (RBT-06, D-24, CONF-03,
// CONF-04).
func TestRecordStore(t *testing.T) {
	t.Run("a missing file is no records and is not created by reading", func(t *testing.T) {
		s := newRecStore(t)
		r, warns, err := s.Load()
		if err != nil || len(r.Bugs) != 0 || len(r.Requests) != 0 || len(warns) != 0 {
			t.Errorf("Load = %+v, %v, %v", r, warns, err)
		}
		if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
			t.Errorf("Load created the file: %v", err)
		}
	})
	t.Run("add then load keeps every field and the file order", func(t *testing.T) {
		s := newRecStore(t)
		a := req("zeta", 30, "JIRA-1")
		a.Repo, a.Note = "p72", "second try"
		for _, q := range []Request{a, req("alpha", 10), req("mid", 20, "JIRA-1", "JIRA-2")} {
			if err := s.AddRequest(q); err != nil {
				t.Fatal(err)
			}
		}
		r := mustLoad(t, s)
		var aliases []string
		for _, q := range r.Requests {
			aliases = append(aliases, q.Alias)
		}
		if !slices.Equal(aliases, []string{"zeta", "alpha", "mid"}) {
			t.Errorf("order = %v, want file order zeta alpha mid", aliases)
		}
		if got := r.Requests[0]; got.Repo != "p72" || got.Note != "second try" || got.ID != 30 || got.ServerSource != sourceProfile ||
			!got.Created.Equal(a.Created) || !slices.Equal(got.Bugs, []string{"JIRA-1"}) {
			t.Errorf("first request = %+v", got)
		}
		if ids := bugIDs(r); !slices.Equal(ids, []string{"JIRA-1", "JIRA-2"}) {
			t.Errorf("bugs created with the requests = %v, want JIRA-1 JIRA-2", ids)
		}
	})
	t.Run("an alias is refused twice, on any server, and the file stays", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddRequest(req("p72-fix", 4567)); err != nil {
			t.Fatal(err)
		}
		before := recRead(t, s)
		other := req("p72-fix", 4568)
		other.Server = "https://rb.other.example.com"
		err := s.AddRequest(other)
		if !isRefusal(err) || !strings.Contains(err.Error(), "alias p72-fix is already used") {
			t.Errorf("err = %v, want a refusal naming the alias", err)
		}
		if recRead(t, s) != before {
			t.Error("a refused add changed the file")
		}
	})
	t.Run("a server that is not an http(s) URL, or carries a credential, is refused", func(t *testing.T) {
		s := newRecStore(t)
		for _, server := range []string{"rb.example.com", "ftp://rb.example.com", "https://", "https://user:secret@rb.example.com", "https://user@rb.example.com", ""} {
			q := req("x", 1)
			q.Server = server
			if err := s.AddRequest(q); !isRefusal(err) {
				t.Errorf("server %q: err = %v, want a refusal", server, err)
			} else if strings.Contains(err.Error(), "secret") {
				t.Errorf("the refusal echoed the credential: %v", err)
			}
		}
		if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
			t.Errorf("a refused add created the file: %v", err)
		}
	})
	t.Run("a (server, id) is refused twice after normalisation", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddRequest(req("first", 4567)); err != nil {
			t.Fatal(err)
		}
		for _, server := range []string{"https://RB.example.com/", "https://rb.example.com:443", "HTTPS://rb.example.com:443/"} {
			q := req("second", 4567)
			q.Server = server
			err := s.AddRequest(q)
			if !isRefusal(err) || !strings.Contains(err.Error(), "is already recorded as alias first") {
				t.Errorf("server %q: err = %v, want a refusal naming alias first", server, err)
			}
		}
		other := req("third", 4567)
		other.Server = "https://rb.example.com:8443"
		if err := s.AddRequest(other); err != nil {
			t.Errorf("the same id on another port is another request: %v", err)
		}
		same := req("fourth", 4568)
		if err := s.AddRequest(same); err != nil {
			t.Errorf("another id on the same server: %v", err)
		}
	})
	t.Run("a request under two bugs shows under both and survives their removal", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddRequest(req("p72-fix", 4567, "A", "B")); err != nil {
			t.Fatal(err)
		}
		r := mustLoad(t, s)
		if len(r.under("A")) != 1 || len(r.under("B")) != 1 {
			t.Fatalf("under A = %v, under B = %v, want the request under both", r.under("A"), r.under("B"))
		}
		if err := s.RemoveBug("A"); err != nil {
			t.Fatal(err)
		}
		r = mustLoad(t, s)
		if len(r.under("A")) != 0 || len(r.under("B")) != 1 {
			t.Errorf("after removing A: under A = %v, under B = %v", r.under("A"), r.under("B"))
		}
		if _, ok := r.bug("A"); ok {
			t.Error("bug A is still listed")
		}
		n, err := s.removeBug("B")
		if err != nil || n != 1 {
			t.Fatalf("removeBug(B) = %d, %v, want 1 request unfiled", n, err)
		}
		r = mustLoad(t, s)
		q, ok := r.byAlias("p72-fix")
		if !ok || len(q.Bugs) != 0 || len(r.Bugs) != 0 {
			t.Errorf("after removing B: request %+v found=%v bugs=%v, want the request kept, unfiled", q, ok, r.Bugs)
		}
		if err := s.RemoveBug("B"); !isRefusal(err) {
			t.Errorf("removing a bug twice: err = %v, want a refusal", err)
		}
	})
	t.Run("a request with no bugs is unfiled and a bug with no requests is kept", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddBug(Bug{ID: "JIRA-7", Title: "later"}); err != nil {
			t.Fatal(err)
		}
		if err := s.AddRequest(req("loose", 5)); err != nil {
			t.Fatal(err)
		}
		r := mustLoad(t, s)
		if q, _ := r.byAlias("loose"); len(q.Bugs) != 0 {
			t.Errorf("loose = %+v, want unfiled", q)
		}
		if b, ok := r.bug("JIRA-7"); !ok || b.Title != "later" || len(r.under("JIRA-7")) != 0 {
			t.Errorf("bug = %+v ok=%v under=%v", b, ok, r.under("JIRA-7"))
		}
		if err := s.AddBug(Bug{ID: "JIRA-7"}); !isRefusal(err) {
			t.Errorf("a bug added twice: err = %v, want a refusal", err)
		}
	})
	t.Run("update renames, files and unfiles, keeping uniqueness", func(t *testing.T) {
		s := newRecStore(t)
		for _, q := range []Request{req("one", 1, "A"), req("two", 2)} {
			if err := s.AddRequest(q); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.UpdateRequest("one", func(q *Request) error {
			q.Alias = "uno"
			q.Bugs = append(q.Bugs, "B", "A")
			q.Note = "renamed"
			return nil
		})
		if err != nil || got.Alias != "uno" || !slices.Equal(got.Bugs, []string{"A", "B"}) {
			t.Fatalf("UpdateRequest = %+v, %v", got, err)
		}
		r := mustLoad(t, s)
		if _, ok := r.byAlias("one"); ok {
			t.Error("the old alias still resolves")
		}
		if q, ok := r.byAlias("uno"); !ok || q.ID != 1 || q.Note != "renamed" || len(r.under("B")) != 1 {
			t.Errorf("uno = %+v ok=%v", q, ok)
		}
		if _, ok := r.bug("B"); !ok {
			t.Error("the new bug B was not created in the same edit")
		}
		before := recRead(t, s)
		if _, err := s.UpdateRequest("uno", func(q *Request) error { q.Alias = "two"; return nil }); !isRefusal(err) {
			t.Errorf("renaming onto another alias: err = %v, want a refusal", err)
		}
		if _, err := s.UpdateRequest("nosuch", func(q *Request) error { return nil }); !isRefusal(err) {
			t.Errorf("updating a missing alias: err = %v, want a refusal", err)
		}
		if _, err := s.UpdateRequest("uno", func(q *Request) error { q.Alias = "4567"; return nil }); !isRefusal(err) {
			t.Errorf("renaming to a bare number: err = %v, want a refusal", err)
		}
		if recRead(t, s) != before {
			t.Error("a refused update changed the file")
		}
		if _, err := s.UpdateRequest("uno", func(q *Request) error { q.Bugs = nil; return nil }); err != nil {
			t.Fatal(err)
		}
		if q, _ := mustLoad(t, s).byAlias("uno"); len(q.Bugs) != 0 {
			t.Errorf("uno = %+v, want unfiled", q)
		}
	})
	t.Run("an update that changes nothing writes no byte", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddRequest(req("one", 1, "A")); err != nil {
			t.Fatal(err)
		}
		before := recRead(t, s)
		if _, err := s.UpdateRequest("one", func(q *Request) error { q.Bugs = []string{"A"}; return nil }); err != nil {
			t.Fatal(err)
		}
		if recRead(t, s) != before {
			t.Error("a no-op update rewrote the file")
		}
	})
	t.Run("remove forgets one request and leaves the bugs", func(t *testing.T) {
		s := newRecStore(t)
		for _, q := range []Request{req("one", 1, "A"), req("two", 2, "A")} {
			if err := s.AddRequest(q); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.RemoveRequest("one"); err != nil {
			t.Fatal(err)
		}
		r := mustLoad(t, s)
		if len(r.Requests) != 1 || r.Requests[0].Alias != "two" || len(r.under("A")) != 1 {
			t.Errorf("records = %+v", r)
		}
		if err := s.RemoveRequest("one"); !isRefusal(err) {
			t.Errorf("removing it twice: err = %v, want a refusal", err)
		}
	})
	t.Run("a bug edits in place and its id cannot change", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddBug(Bug{ID: "JIRA-1", Title: "old"}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateBug("JIRA-1", func(b *Bug) error { b.Title, b.ID, b.Note = "new", "OTHER", "n"; return nil }); err != nil {
			t.Fatal(err)
		}
		r := mustLoad(t, s)
		if b, ok := r.bug("JIRA-1"); !ok || b.Title != "new" || b.Note != "n" || len(r.Bugs) != 1 {
			t.Errorf("bugs = %+v", r.Bugs)
		}
		if err := s.UpdateBug("NOSUCH", func(b *Bug) error { return nil }); !isRefusal(err) {
			t.Errorf("editing a missing bug: err = %v, want a refusal", err)
		}
	})
	t.Run("comments and an unknown key survive an add", func(t *testing.T) {
		s := newRecStore(t)
		recWrite(t, s, "# my reviews\nschema: 1\nowner: me # keep\nrequests:\n  - alias: old\n    server: https://rb.example.com\n    id: 1\n    flavour: mint\n")
		if err := s.AddRequest(req("new", 2)); err != nil {
			t.Fatal(err)
		}
		got := recRead(t, s)
		for _, want := range []string{"# my reviews", "owner: me # keep", "flavour: mint", "alias: old", "alias: new"} {
			if !strings.Contains(got, want) {
				t.Errorf("the file lost %q:\n%s", want, got)
			}
		}
	})
	t.Run("bug profile key", func(t *testing.T) {
		s := newRecStore(t)
		s.Profile = "work"
		if err := s.AddRequest(req("one", 1, "A-1")); err != nil {
			t.Fatal(err)
		}
		if got := recRead(t, s); !strings.Contains(got, "  - id: A-1\n    profile: work\n") || !strings.Contains(got, "schema: 1") {
			t.Errorf("the created bug lacks profile: work after id (schema 1):\n%s", got)
		}
		if b, ok := mustLoad(t, s).bug("A-1"); !ok || b.Profile != "work" {
			t.Errorf("bug A-1 = %+v, want profile work", b)
		}

		// An existing bug never gets, or loses, a profile from a later request.
		s.Profile = "other"
		if err := s.AddRequest(req("two", 2, "A-1", "A-2")); err != nil {
			t.Fatal(err)
		}
		r := mustLoad(t, s)
		if a1, _ := r.bug("A-1"); a1.Profile != "work" {
			t.Errorf("A-1 profile = %q after a later request under another profile, want work", a1.Profile)
		}
		if a2, _ := r.bug("A-2"); a2.Profile != "other" {
			t.Errorf("A-2 profile = %q, want other", a2.Profile)
		}
		if _, _, err := s.updateRequest("one", func(q *Request) error { q.Bugs = append(q.Bugs, "A-3"); return nil }); err != nil {
			t.Fatal(err)
		}
		if a3, _ := mustLoad(t, s).bug("A-3"); a3.Profile != "other" {
			t.Errorf("A-3 (created by an update) profile = %q, want other", a3.Profile)
		}

		// No profile, no key.
		n := newRecStore(t)
		if err := n.AddRequest(req("one", 1, "B-1")); err != nil {
			t.Fatal(err)
		}
		if got := recRead(t, n); strings.Contains(got, "profile:") {
			t.Errorf("a store with no profile wrote a key:\n%s", got)
		}

		// A file with the key loads it without a warning; one without loads as before.
		f := newRecStore(t)
		recWrite(t, f, "schema: 1\nbugs:\n  - id: C-1\n    profile: work\n    flavour: mint\n  - id: C-2\n")
		r, warns, err := f.Load()
		if err != nil || len(warns) != 1 || !strings.Contains(warns[0], "flavour") {
			t.Fatalf("Load = %v, warns %q, want only the unknown flavour key (profile is known)", err, warns)
		}
		if c1, _ := r.bug("C-1"); c1.Profile != "work" {
			t.Errorf("C-1 = %+v", c1)
		}
		if c2, _ := r.bug("C-2"); c2.Profile != "" {
			t.Errorf("C-2 = %+v", c2)
		}
		// An unknown key next to it still survives a write.
		f.Profile = "work"
		if err := f.AddRequest(req("x", 5, "C-3")); err != nil {
			t.Fatal(err)
		}
		if got := recRead(t, f); !strings.Contains(got, "flavour: mint") || !strings.Contains(got, "profile: work") {
			t.Errorf("a write lost a key:\n%s", got)
		}

		// A profile with a control character makes that entry ignored with the usual warning.
		g := newRecStore(t)
		recWrite(t, g, "schema: 1\nbugs:\n  - id: D-1\n    profile: \"wo\\x1brk\"\n")
		r, warns, err = g.Load()
		if err != nil || len(r.Bugs) != 0 || len(warns) != 1 || !strings.Contains(warns[0], "profile") {
			t.Errorf("Load = %+v, %q, %v, want the entry ignored with one warning naming profile", r.Bugs, warns, err)
		}
	})
	t.Run("a file that does not parse, or is a newer schema, is refused and untouched", func(t *testing.T) {
		for name, text := range map[string]string{
			"unparsable":   "schema: 1\nrequests: [\n",
			"newer schema": "schema: 2\nrequests: []\n",
			"not a map":    "- just\n- a list\n",
		} {
			s := newRecStore(t)
			recWrite(t, s, text)
			if _, _, err := s.Load(); err == nil || !strings.Contains(err.Error(), recordsFile) {
				t.Errorf("%s: Load err = %v, want one naming %s", name, err, recordsFile)
			}
			if err := s.AddRequest(req("x", 1)); err == nil {
				t.Errorf("%s: AddRequest wrote into a file it cannot read", name)
			}
			if recRead(t, s) != text {
				t.Errorf("%s: the file was changed", name)
			}
		}
		s := newRecStore(t)
		recWrite(t, s, "schema: 1\nrequests: [\n")
		if _, _, err := s.Load(); err == nil || !strings.Contains(err.Error(), "line") {
			t.Errorf("an unparsable file should be reported with its line: %v", err)
		}
	})
	t.Run("a hand-edited entry that cannot be used is warned about and kept", func(t *testing.T) {
		s := newRecStore(t)
		recWrite(t, s, `schema: 1
requests:
  - alias: ok
    server: https://rb.example.com
    id: 1
  - alias: ok
    server: https://rb.example.com
    id: 2
  - alias: bad id
    server: https://rb.example.com
    id: 3
  - alias: nosrv
    id: 4
  - alias: same
    server: https://RB.example.com/
    id: 1
`)
		r, warns, err := s.Load()
		if err != nil || len(r.Requests) != 1 || r.Requests[0].Alias != "ok" {
			t.Fatalf("Load = %+v, %v", r, err)
		}
		if len(warns) != 4 {
			t.Errorf("warnings = %q, want 4", warns)
		}
		if err := s.AddRequest(req("fresh", 9)); err != nil {
			t.Fatal(err)
		}
		if got := recRead(t, s); !strings.Contains(got, "alias: bad id") || !strings.Contains(got, "alias: nosrv") {
			t.Errorf("an entry Load skipped was dropped from the file:\n%s", got)
		}
	})
	t.Run("a hand-edited request with a missing bug section still loads", func(t *testing.T) {
		s := newRecStore(t)
		recWrite(t, s, "schema: 1\nrequests:\n  - alias: a\n    server: https://rb.example.com\n    id: 1\n    bugs: [X, Y]\n")
		r := mustLoad(t, s)
		if q, _ := r.byAlias("a"); !slices.Equal(q.Bugs, []string{"X", "Y"}) {
			t.Errorf("bugs = %v", q.Bugs)
		}
		if n, err := s.removeBug("X"); err != nil || n != 0 {
			t.Errorf("removeBug of a bug that only requests name = %d, %v", n, err)
		}
		if q, _ := mustLoad(t, s).byAlias("a"); !slices.Equal(q.Bugs, []string{"Y"}) {
			t.Errorf("bugs = %v, want [Y]", q.Bugs)
		}
	})
	t.Run("eight concurrent adds all land", func(t *testing.T) {
		s := newRecStore(t)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.AddRequest(req(fmt.Sprintf("a%d", i), 100+i))
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("add %d: %v", i, err)
			}
		}
		if got := len(mustLoad(t, s).Requests); got != 8 {
			t.Errorf("requests = %d, want 8", got)
		}
	})
	t.Run("FindByAlias ignores the text after a tab, FindByID normalises the server", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddRequest(req("p72-fix", 4567)); err != nil {
			t.Fatal(err)
		}
		if q, ok := s.FindByAlias("p72-fix\thttps://rb.example.com\t4567\tfix the thing"); !ok || q.ID != 4567 {
			t.Errorf("FindByAlias(search line) = %+v, %v", q, ok)
		}
		if _, ok := s.FindByAlias("p72"); ok {
			t.Error("a prefix found a request")
		}
		if q, ok := s.FindByID("https://RB.example.com:443/", 4567); !ok || q.Alias != "p72-fix" {
			t.Errorf("FindByID = %+v, %v", q, ok)
		}
		if _, ok := s.FindByID("https://rb.other.example.com", 4567); ok {
			t.Error("the same id on another server was found")
		}
	})
}

// TestNewBugIDDash: no new bug ID may start with "-" (it could never be passed back
// on a command line), but a records file that already holds one still loads, and
// the request filed under it can be edited and dropped from it (WR-02).
func TestNewBugIDDash(t *testing.T) {
	for _, id := range []string{"-x", "--bug", "-1"} {
		if err := newBugID(id); err == nil || !isRefusal(err) || !strings.Contains(err.Error(), `must not start with "-"`) {
			t.Errorf("newBugID(%q) = %v, want the leading-dash refusal", id, err)
		}
		if err := validBugID(id); err != nil {
			t.Errorf("validBugID(%q) = %v, want nil (loading must keep working)", id, err)
		}
	}
	for _, id := range []string{"A-1", "x-", "JIRA-1234", "a\tb"} {
		if got, want := newBugID(id), validBugID(id); (got == nil) != (want == nil) {
			t.Errorf("newBugID(%q) = %v, validBugID = %v; want the same verdict", id, got, want)
		}
	}

	s := newRecStore(t)
	recWrite(t, s, `schema: 1
bugs:
  - id: -x
requests:
  - alias: old
    server: https://rb.example.com
    id: 1
    bugs:
      - -x
`)
	r, warns, err := s.Load()
	if err != nil || len(warns) != 0 {
		t.Fatalf("Load = %v, warns %q; want a clean load", err, warns)
	}
	if q, ok := r.byAlias("old"); !ok || !slices.Equal(q.Bugs, []string{"-x"}) || !slices.Equal(bugIDs(r), []string{"-x"}) {
		t.Fatalf("records = %+v, want old under -x and bug -x", r)
	}
	// editing the old request keeps its ID
	if _, err := s.UpdateRequest("old", func(q *Request) error { q.Note = "n"; return nil }); err != nil {
		t.Errorf("an edit of a request under an old -x refused: %v", err)
	}
	// filing it under a new dash ID is refused, the file stays as it was
	before := recRead(t, s)
	if _, err := s.UpdateRequest("old", func(q *Request) error { q.Bugs = append(q.Bugs, "-y"); return nil }); !isRefusal(err) {
		t.Errorf("filing under -y: err = %v, want a refusal", err)
	}
	if err := s.AddBug(Bug{ID: "-z"}); !isRefusal(err) {
		t.Errorf("AddBug(-z): err = %v, want a refusal", err)
	}
	if err := s.AddRequest(req("new", 2, "-x")); !isRefusal(err) {
		t.Errorf("AddRequest under -x: err = %v, want a refusal", err)
	}
	if got := recRead(t, s); got != before {
		t.Errorf("a refused write changed the file:\n%s\nwant\n%s", got, before)
	}
	// and the old ID can be dropped
	if _, err := s.UpdateRequest("old", func(q *Request) error { q.Bugs = nil; return nil }); err != nil {
		t.Errorf("dropping -x refused: %v", err)
	}
}

func bugIDs(r Records) []string {
	var ids []string
	for _, b := range r.Bugs {
		ids = append(ids, b.ID)
	}
	return ids
}

// TestNormServer: the forms of one server compare equal, other servers, ports and
// paths do not (RBT-06 edge: adjacency).
func TestNormServer(t *testing.T) {
	same := [][]string{
		{"https://rb.example.com", "https://RB.example.com/", "https://rb.example.com:443", "HTTPS://rb.example.com:443/", " https://rb.example.com "},
		{"http://rb.example.com", "http://rb.example.com:80/", "HTTP://RB.EXAMPLE.COM"},
		{"https://rb.example.com/rb", "https://rb.example.com/rb/", "https://RB.example.com:443/rb/"},
		{"https://[::1]", "https://[::1]:443/"},
		{"RB.example.com", "rb.example.com/"},
	}
	for _, group := range same {
		for _, s := range group[1:] {
			if a, b := normServer(group[0]), normServer(s); a != b {
				t.Errorf("normServer(%q) = %q, normServer(%q) = %q, want equal", group[0], a, s, b)
			}
		}
	}
	different := [][2]string{
		{"https://rb.example.com", "https://rb.example.org"},
		{"https://rb.example.com", "http://rb.example.com"},
		{"https://rb.example.com", "https://rb.example.com:8443"},
		{"http://rb.example.com", "http://rb.example.com:443"},
		{"https://rb.example.com:80", "https://rb.example.com"},
		{"https://rb.example.com/rb", "https://rb.example.com/RB"},
		{"https://rb.example.com/rb", "https://rb.example.com"},
	}
	for _, p := range different {
		if normServer(p[0]) == normServer(p[1]) {
			t.Errorf("normServer(%q) == normServer(%q) = %q, want different servers", p[0], p[1], normServer(p[0]))
		}
	}
	if got := normServer("https://RB.example.com:443/"); got != "https://rb.example.com" {
		t.Errorf("normServer = %q, want https://rb.example.com", got)
	}
}

// TestAliasArg: a search result line is accepted wherever an alias is, because
// everything from the first tab on is ignored (D-27).
func TestAliasArg(t *testing.T) {
	for in, want := range map[string]string{
		"p72-fix":                        "p72-fix",
		"p72-fix\thttps://rb\t4567\turl": "p72-fix",
		"p72-fix\t":                      "p72-fix",
		"\tp72-fix":                      "",
		"p72 fix":                        "p72 fix",
		"":                               "",
		"a\tb\tc":                        "a",
		"p72-fix\nhttps://rb.example.com\t4567\tx\n": "p72-fix\nhttps://rb.example.com",
	} {
		if got := aliasArg(in); got != want {
			t.Errorf("aliasArg(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestValidAlias: letters, digits, dot, underscore and hyphen, starting with a
// letter or digit, at most 64 characters, never all digits.
func TestValidAlias(t *testing.T) {
	for _, ok := range []string{"p72-fix", "a", "A1", "7a", "x.y_z-1", strings.Repeat("a", 64), "0x1"} {
		if err := validAlias(ok); err != nil {
			t.Errorf("validAlias(%q) = %v, want ok", ok, err)
		}
	}
	for _, bad := range []string{"4567", "", "-x", ".x", "_x", "a b", "a\tb", "a/b", "a\nb", strings.Repeat("a", 65), "é", "007"} {
		err := validAlias(bad)
		if err == nil || !isRefusal(err) {
			t.Errorf("validAlias(%q) = %v, want a refusal", bad, err)
		}
	}
	for _, bad := range []string{"", strings.Repeat("b", 65), "a\tb", "a\nb", "a\x00b", "a\x1bb"} {
		if err := validBugID(bad); !isRefusal(err) {
			t.Errorf("validBugID(%q) = %v, want a refusal", bad, err)
		}
	}
	for _, ok := range []string{"JIRA-1234", "12345", "bug 7", strings.Repeat("b", 64), "バグ-1"} {
		if err := validBugID(ok); err != nil {
			t.Errorf("validBugID(%q) = %v, want ok", ok, err)
		}
	}
}

// recEnv is one add-on call over a records file and an rbt profile work on the
// example server.
type recEnv struct {
	a         *App
	out, errb *bytes.Buffer
	store     *RecordStore
}

func newRecEnv(t *testing.T) *recEnv {
	t.Helper()
	dir := t.TempDir()
	ps := &ProfileStore{Path: filepath.Join(dir, "rbt.yaml")}
	if err := ps.Add(Profile{Name: "work", Server: "https://rb.example.com", Repository: "core"}); err != nil {
		t.Fatal(err)
	}
	if err := ps.SetDefault("work"); err != nil {
		t.Fatal(err)
	}
	e := &recEnv{out: &bytes.Buffer{}, errb: &bytes.Buffer{}, store: &RecordStore{Path: filepath.Join(dir, recordsFile)}}
	e.a = &App{
		Ctx:    addonsdk.Context{AddonConfig: ps.Path, ConfigDir: dir, CommandID: "review"},
		Stdout: e.out, Stderr: e.errb, Getenv: func(string) string { return "" },
	}
	return e
}

// run runs `review <args>` and returns its exit code, with stdout and stderr reset
// first so each call is read alone.
func (e *recEnv) run(args ...string) int {
	e.out.Reset()
	e.errb.Reset()
	return e.a.review(args)
}

func (e *recEnv) must(t *testing.T, args ...string) {
	t.Helper()
	if rc := e.run(args...); rc != 0 {
		t.Fatalf("review %v: rc = %d\nstderr: %s", args, rc, e.errb)
	}
}

// TestRecordCommands: alias edit and rm, and the bug verbs, over the store (D-24).
func TestRecordCommands(t *testing.T) {
	t.Run("alias edit adds, drops and clears bugs and renames", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1234")
		e.must(t, "alias", "edit", "p72-fix", "--bug", "JIRA-9")
		if !strings.Contains(e.errb.String(), "created bug JIRA-9") {
			t.Errorf("stderr = %q, want the note that JIRA-9 was created", e.errb)
		}
		e.must(t, "alias", "ls")
		if want := "alias    id     server                  bugs\np72-fix  #4567  https://rb.example.com  JIRA-1234, JIRA-9\n"; e.out.String() != want {
			t.Errorf("alias ls = %q, want %q", e.out, want)
		}
		e.must(t, "alias", "edit", "p72-fix", "--drop-bug", "JIRA-1234")
		e.must(t, "alias", "ls")
		if want := "alias    id     server                  bugs\np72-fix  #4567  https://rb.example.com  JIRA-9\n"; e.out.String() != want {
			t.Errorf("after --drop-bug: %q, want %q", e.out, want)
		}
		e.must(t, "alias", "edit", "p72-fix", "--no-bug", "--alias", "p72-second", "--note", "again")
		e.must(t, "alias", "ls")
		if want := "alias       id     server                  bugs\np72-second  #4567  https://rb.example.com  unfiled\n"; e.out.String() != want {
			t.Errorf("after --no-bug and rename: %q, want %q", e.out, want)
		}
		if q, _ := mustLoad(t, e.store).byAlias("p72-second"); q.Note != "again" {
			t.Errorf("note = %q, want again", q.Note)
		}
		if rc := e.run("alias", "edit", "p72-second", "--drop-bug", "NOSUCH"); rc != 0 {
			t.Errorf("dropping a bug the request is not under: rc = %d, want 0 (nothing to do)", rc)
		}
	})
	t.Run("alias add, alias edit and bug add refuse a new ID starting with - (WR-02)", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "alias", "add", "1", "one")
		before := recRead(t, e.store)
		for _, args := range [][]string{
			{"alias", "add", "2", "two", "--bug=-x"},
			{"alias", "add", "2", "two", "--bug", "-x"},
			{"alias", "edit", "one", "--bug=-x"},
			{"bug", "add", "--", "-x"},
		} {
			if rc := e.run(args...); rc == 0 {
				t.Errorf("review %q: rc = 0, want a refusal", args)
			}
			if !strings.Contains(e.errb.String(), `must not start with "-"`) {
				t.Errorf("review %q: stderr = %q, want the leading-dash refusal", args, e.errb)
			}
		}
		if got := recRead(t, e.store); got != before {
			t.Errorf("a refused command changed the file:\n%s\nwant\n%s", got, before)
		}
	})
	t.Run("alias edit refuses a clash, a missing alias and no flag", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "alias", "add", "1", "one")
		e.must(t, "alias", "add", "2", "two")
		before := recRead(t, e.store)
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"alias", "edit", "two", "--alias", "one"}, "review request alias one is already used"},
			{[]string{"alias", "edit", "nosuch", "--note", "x"}, "no review request alias nosuch"},
			{[]string{"alias", "edit", "two"}, "at least one"},
			{[]string{"alias", "edit", "two", "--alias", "99"}, "only digits"},
			{[]string{"alias", "edit", "two", "--no-bug", "--drop-bug", "X"}, "cannot be combined"},
			{[]string{"alias", "edit", "two", "--bug", "a\tb"}, "must not contain a tab"},
		} {
			if rc := e.run(tc.args...); rc != 2 || !strings.Contains(e.errb.String(), tc.want) {
				t.Errorf("%v: rc = %d, stderr = %q, want rc 2 naming %q", tc.args, rc, e.errb, tc.want)
			}
		}
		if recRead(t, e.store) != before {
			t.Error("a refused edit changed the file")
		}
	})
	t.Run("an alias argument may be a whole search result line", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "alias", "add", "4567", "p72-fix")
		e.must(t, "alias", "edit", "p72-fix\thttps://rb.example.com\t4567\tfix the thing", "--note", "n")
		if q, _ := mustLoad(t, e.store).byAlias("p72-fix"); q.Note != "n" {
			t.Errorf("note = %q, the search line was not read as its alias", q.Note)
		}
		e.must(t, "alias", "rm", "p72-fix\thttps://rb.example.com\t4567\tfix the thing")
		if got := len(mustLoad(t, e.store).Requests); got != 0 {
			t.Errorf("requests = %d after rm of the search line, want 0", got)
		}
	})
	t.Run("alias rm forgets the alias only", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "alias", "add", "1", "one", "--bug", "A")
		e.must(t, "alias", "rm", "one")
		if !strings.Contains(e.errb.String(), "removed review request alias one") {
			t.Errorf("stderr = %q", e.errb)
		}
		e.must(t, "alias", "ls")
		if e.out.String() != "no review request aliases\n" {
			t.Errorf("alias ls = %q", e.out)
		}
		e.must(t, "bug", "ls")
		if want := "bug  requests  title\nA    0\n"; e.out.String() != want {
			t.Errorf("bug ls = %q, want the bug kept with 0 requests: %q", e.out, want)
		}
		if rc := e.run("alias", "rm", "one"); rc != 2 || !strings.Contains(e.errb.String(), "no review request alias one") {
			t.Errorf("rm twice: rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("bug verbs list, show, edit and remove", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "bug", "ls")
		if e.out.String() != "no bugs\n" {
			t.Errorf("bug ls with none = %q", e.out)
		}
		e.must(t, "bug", "add", "JIRA-1234", "--title", "fix the thing", "--note", "urgent")
		e.must(t, "bug", "add", "JIRA-2")
		e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1234", "--bug", "JIRA-2")
		e.must(t, "alias", "add", "4568", "p72-more", "--bug", "JIRA-1234")
		e.must(t, "alias", "add", "4569", "loose")
		e.must(t, "bug", "ls")
		if want := "bug        requests  title\nJIRA-1234  2         fix the thing\nJIRA-2     1\n"; e.out.String() != want {
			t.Errorf("bug ls = %q, want %q", e.out, want)
		}
		e.must(t, "bug", "show", "JIRA-1234")
		if want := "alias     id     server                  bugs\np72-fix   #4567  https://rb.example.com  JIRA-1234, JIRA-2\np72-more  #4568  https://rb.example.com  JIRA-1234\n"; e.out.String() != want {
			t.Errorf("bug show = %q, want %q", e.out, want)
		}
		if rc := e.run("bug", "show", "NOSUCH"); rc != 2 || !strings.Contains(e.errb.String(), "no bug NOSUCH") {
			t.Errorf("bug show NOSUCH: rc = %d, stderr = %q", rc, e.errb)
		}
		e.must(t, "bug", "edit", "JIRA-2", "--title", "second")
		if b, _ := mustLoad(t, e.store).bug("JIRA-2"); b.Title != "second" {
			t.Errorf("bug = %+v", b)
		}
		if rc := e.run("bug", "edit", "JIRA-2"); rc != 2 {
			t.Errorf("bug edit with no flag: rc = %d, want 2", rc)
		}
		if rc := e.run("bug", "add", "JIRA-2"); rc != 2 || !strings.Contains(e.errb.String(), "already exists") {
			t.Errorf("bug add twice: rc = %d, stderr = %q", rc, e.errb)
		}
		e.must(t, "bug", "rm", "JIRA-2")
		if !strings.Contains(e.errb.String(), "removed bug JIRA-2") || strings.Contains(e.errb.String(), "unfiled") {
			t.Errorf("stderr = %q: p72-fix is still under JIRA-1234, nothing became unfiled", e.errb)
		}
		e.must(t, "bug", "rm", "JIRA-1234")
		if !strings.Contains(e.errb.String(), "2 review requests are now unfiled") {
			t.Errorf("stderr = %q, want how many became unfiled", e.errb)
		}
		e.must(t, "alias", "ls")
		if want := "alias     id     server                  bugs\np72-fix   #4567  https://rb.example.com  unfiled\np72-more  #4568  https://rb.example.com  unfiled\nloose     #4569  https://rb.example.com  unfiled\n"; e.out.String() != want {
			t.Errorf("alias ls = %q, want %q", e.out, want)
		}
		if rc := e.run("bug", "rm", "JIRA-1234"); rc != 2 {
			t.Errorf("bug rm twice: rc = %d, want 2", rc)
		}
	})
	t.Run("bug edit keeps the profile", func(t *testing.T) {
		e := newRecEnv(t)
		if err := e.store.AddBug(Bug{ID: "A-1", Profile: "work"}); err != nil {
			t.Fatal(err)
		}
		e.must(t, "bug", "edit", "A-1", "--title", "x")
		b, _ := mustLoad(t, e.store).bug("A-1")
		if b.Title != "x" || b.Profile != "work" {
			t.Errorf("bug = %+v, want title x and profile work", b)
		}
		if got := recRead(t, e.store); !strings.Contains(got, "profile: work") {
			t.Errorf("the edit dropped the key:\n%s", got)
		}
	})
	t.Run("a bug with no requests shows that", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "bug", "add", "JIRA-5")
		e.must(t, "bug", "show", "JIRA-5")
		if want := "no review requests under bug JIRA-5\n"; e.out.String() != want {
			t.Errorf("bug show = %q, want %q", e.out, want)
		}
	})
	t.Run("listings come in file order, the same on every run", func(t *testing.T) {
		e := newRecEnv(t)
		for _, a := range []string{"zeta", "alpha", "mid"} {
			e.must(t, "alias", "add", fmt.Sprint(10+len(a)), a, "--bug", "B-"+a)
		}
		e.must(t, "alias", "ls")
		first := e.out.String()
		e.must(t, "alias", "ls")
		if e.out.String() != first || strings.Index(first, "zeta") > strings.Index(first, "alpha") {
			t.Errorf("alias ls is not in stable file order: %q then %q", first, e.out)
		}
		e.must(t, "bug", "ls")
		if got := e.out.String(); strings.Index(got, "B-zeta") > strings.Index(got, "B-alpha") || strings.Index(got, "B-alpha") > strings.Index(got, "B-mid") {
			t.Errorf("bug ls = %q, want file order", got)
		}
	})
	t.Run("a control character in a hand-edited title is never printed", func(t *testing.T) {
		e := newRecEnv(t)
		recWrite(t, e.store, "schema: 1\nbugs:\n  - id: B-1\n    title: \"red \\e[31mtitle\"\nrequests:\n  - alias: a\n    server: https://rb.example.com\n    id: 1\n    bugs: [B-1]\n")
		e.must(t, "bug", "ls")
		if strings.ContainsRune(e.out.String(), 0x1b) {
			t.Errorf("bug ls printed a raw escape: %q", e.out)
		}
		if !strings.Contains(e.errb.String(), "entry ignored") || strings.ContainsRune(e.errb.String(), 0x1b) {
			t.Errorf("stderr = %q, want a warning that the entry was ignored, without the raw escape", e.errb)
		}
	})
}

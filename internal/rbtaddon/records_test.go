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

	"my-workspace/internal/formrun"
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
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
		e.must(t, "alias", "add", "1", "one")
		e.must(t, "alias", "add", "2", "two")
		before := recRead(t, e.store)
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"alias", "edit", "two", "--alias", "one"}, "review request alias one is already used"},
			{[]string{"alias", "edit", "two"}, "at least one"},
			{[]string{"alias", "edit", "two", "--alias", "99"}, "only digits"},
			{[]string{"alias", "edit", "two", "--no-bug", "--drop-bug", "X"}, "cannot be combined"},
			{[]string{"alias", "edit", "two", "--bug", "a\tb"}, "must not contain a tab"},
		} {
			if rc := e.run(tc.args...); rc != 2 || !strings.Contains(e.errb.String(), tc.want) {
				t.Errorf("%v: rc = %d, stderr = %q, want rc 2 naming %q", tc.args, rc, e.errb, tc.want)
			}
		}
		// An alias that does not exist opens the picker (D-04); without a
		// terminal that is exit 75 and nothing changes.
		if rc := e.run("alias", "edit", "nosuch", "--note", "x"); rc != 75 || !strings.Contains(e.errb.String(), "no review request alias nosuch") {
			t.Errorf("edit nosuch: rc = %d, stderr = %q, want 75 naming the missing alias", rc, e.errb)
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
		// With no alias left there is nothing to pick from: a hint and exit 1.
		if rc := e.run("alias", "rm", "one"); rc != 1 || !strings.Contains(e.errb.String(), "no review request alias one") ||
			!strings.Contains(e.errb.String(), "no review request aliases yet") {
			t.Errorf("rm twice: rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("bug verbs list, show, edit and remove", func(t *testing.T) {
		e := newRecEnv(t)
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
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
		if rc := e.run("bug", "show", "NOSUCH"); rc != 75 || !strings.Contains(e.errb.String(), "no bug NOSUCH") {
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
		if rc := e.run("bug", "rm", "JIRA-1234"); rc != 1 || !strings.Contains(e.errb.String(), "no bugs yet") {
			t.Errorf("bug rm twice: rc = %d, stderr %q, want 1 and the hint (no bug is left)", rc, e.errb)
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

// seedPick records p72-fix (4567, under JIRA-1 and JIRA-2), p72-more (4568, under
// JIRA-1) and loose (4569, unfiled) on the example server.
func (e *recEnv) seedPick(t *testing.T) {
	t.Helper()
	e.must(t, "bug", "add", "JIRA-1", "--title", "fix the login")
	e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1", "--bug", "JIRA-2")
	e.must(t, "alias", "add", "4568", "p72-more", "--bug", "JIRA-1")
	e.must(t, "alias", "add", "4569", "loose")
}

// TestRecordCommandsPick (D-04, D-08, D-09, D-15): alias edit/rm and bug
// show/edit/rm pick their target when it is missing or matches nothing, take
// alias:/bug: prefixes on every typed name, and ask before a removal on a
// terminal; without a terminal only an exact name runs.
func TestRecordCommandsPick(t *testing.T) {
	t.Run("alias rm with no name picks over the aliases, then asks", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "r:loose"})
		prompts := confirmSpy(t, true, nil)
		e.must(t, "alias", "rm")
		if len(*asked) != 1 {
			t.Fatalf("picker asked %d times, want 1", len(*asked))
		}
		req := (*asked)[0]
		if !slices.Equal(req.Header, []string{"alias", "id", "server", "bugs"}) || len(req.Items) != 3 || req.Query != "" {
			t.Errorf("request = %+v, want the three aliases under alias, id, server, bugs", req)
		}
		if want := "remove alias loose (review request 4569 on https://rb.example.com)? [y/N]"; len(*prompts) != 1 || (*prompts)[0] != want {
			t.Errorf("prompts = %q, want %q", *prompts, want)
		}
		if _, found := mustLoad(t, e.store).byAlias("loose"); found {
			t.Error("loose is still recorded after a yes")
		}
	})
	t.Run("alias rm of a typed name asks on a terminal, and no keeps the file", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		withTerminal(t)
		stubPicks(t)
		prompts := confirmSpy(t, false, nil)
		before := recRead(t, e.store)
		e.must(t, "alias", "rm", "p72-fix")
		if len(*prompts) != 1 || !strings.Contains(e.errb.String(), "nothing removed") {
			t.Errorf("prompts %q stderr %q, want one question and nothing removed", *prompts, e.errb)
		}
		if recRead(t, e.store) != before {
			t.Error("answering no changed the file")
		}
	})
	t.Run("alias rm of an unknown name picks with it as the query", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{err: addonsdk.ErrCancelled})
		if rc := e.run("alias", "rm", "nope"); rc != 130 {
			t.Errorf("rc = %d, want 130 after the cancel", rc)
		}
		if len(*asked) != 1 || (*asked)[0].Query != "nope" {
			t.Errorf("asked %+v, want one pick with query nope", *asked)
		}
	})
	t.Run("alias edit with no name picks, then applies the flags", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		withTerminal(t)
		stubPicks(t, pickAnswer{id: "r:p72-more"})
		e.must(t, "alias", "edit", "--note", "x")
		if q, _ := mustLoad(t, e.store).byAlias("p72-more"); q.Note != "x" {
			t.Errorf("note = %q, want x on the picked alias", q.Note)
		}
	})
	t.Run("bug show, edit and rm pick over the bugs", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "b:JIRA-1"}, pickAnswer{id: "b:JIRA-2"}, pickAnswer{id: "b:JIRA-2"})
		prompts := confirmSpy(t, true, nil)
		e.must(t, "bug", "show")
		if !strings.Contains(e.out.String(), "p72-more") {
			t.Errorf("bug show = %q, want the requests under JIRA-1", e.out)
		}
		req := (*asked)[0]
		if !slices.Equal(req.Header, []string{"bug", "requests", "title"}) || len(req.Items) != 2 {
			t.Errorf("request = %+v, want the two bugs under bug, requests, title", req)
		}
		if want := []string{"JIRA-1", "2", "fix the login"}; !slices.Equal(req.Items[0].Cells, want) {
			t.Errorf("first row = %q, want %q", req.Items[0].Cells, want)
		}
		e.must(t, "bug", "edit", "--title", "t")
		if b, _ := mustLoad(t, e.store).bug("JIRA-2"); b.Title != "t" {
			t.Errorf("JIRA-2 = %+v, want title t", b)
		}
		e.must(t, "bug", "rm")
		if want := "remove bug JIRA-2 (1 review request stays, unfiled if no bug is left)? [y/N]"; len(*prompts) != 1 || (*prompts)[0] != want {
			t.Errorf("prompts = %q, want %q", *prompts, want)
		}
		if _, found := mustLoad(t, e.store).bug("JIRA-2"); found {
			t.Error("JIRA-2 is still recorded after a yes")
		}
	})
	t.Run("bug rm of a typed ID asks on a terminal", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		withTerminal(t)
		stubPicks(t)
		prompts := confirmSpy(t, false, nil)
		before := recRead(t, e.store)
		e.must(t, "bug", "rm", "JIRA-1")
		if want := "remove bug JIRA-1 (2 review requests stay, unfiled if no bug is left)? [y/N]"; len(*prompts) != 1 || (*prompts)[0] != want {
			t.Errorf("prompts = %q, want %q", *prompts, want)
		}
		if recRead(t, e.store) != before {
			t.Error("answering no changed the file")
		}
	})
	t.Run("prefixes are stripped on every typed name", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		stubPicks(t)
		e.must(t, "bug", "show", "JIRA-1")
		plain := e.out.String()
		e.must(t, "bug", "show", "bug:JIRA-1")
		if e.out.String() != plain {
			t.Errorf("bug show bug:JIRA-1 = %q, want %q", e.out, plain)
		}
		e.must(t, "bug", "show", "bug:JIRA-1\tfix the login")
		if e.out.String() != plain {
			t.Errorf("bug show of a bug pick line = %q, want %q", e.out, plain)
		}
		e.must(t, "alias", "add", "77", "alias:rr77", "--bug", "bug:A-1")
		if q, found := mustLoad(t, e.store).byAlias("rr77"); !found || !slices.Equal(q.Bugs, []string{"A-1"}) {
			t.Errorf("rr77 = %+v (found %v), want it filed under A-1", q, found)
		}
		e.must(t, "alias", "edit", "alias:p72-fix", "--drop-bug", "bug:JIRA-1", "--alias", "alias:p72-new")
		if q, found := mustLoad(t, e.store).byAlias("p72-new"); !found || !slices.Equal(q.Bugs, []string{"JIRA-2"}) {
			t.Errorf("p72-new = %+v (found %v), want it renamed and only under JIRA-2", q, found)
		}
		e.must(t, "bug", "add", "bug:B-9")
		if _, found := mustLoad(t, e.store).bug("B-9"); !found {
			t.Error("bug add bug:B-9 did not add B-9")
		}
		e.must(t, "bug", "edit", "bug:B-9", "--title", "nine")
		e.must(t, "alias", "rm", "alias:p72-new")
		if _, found := mustLoad(t, e.store).byAlias("p72-new"); found {
			t.Error("alias rm alias:p72-new did not remove p72-new")
		}
		e.must(t, "bug", "rm", "bug:B-9")
		if _, found := mustLoad(t, e.store).bug("B-9"); found {
			t.Error("bug rm bug:B-9 did not remove B-9")
		}
	})
	t.Run("a prefix of the wrong kind is a usage error naming both", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		stubPicks(t)
		before := recRead(t, e.store)
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"bug", "show", "alias:p72-fix"}, "bug show takes a bug ID, but alias:p72-fix names an alias"},
			{[]string{"bug", "rm", "alias:p72-fix"}, "bug rm takes a bug ID, but alias:p72-fix names an alias"},
			{[]string{"bug", "edit", "alias:x", "--title", "t"}, "bug edit takes a bug ID, but alias:x names an alias"},
			{[]string{"bug", "add", "alias:x"}, "bug add takes a bug ID, but alias:x names an alias"},
			{[]string{"alias", "rm", "bug:JIRA-1"}, "alias rm takes an alias, but bug:JIRA-1 names a bug ID"},
			{[]string{"alias", "edit", "bug:JIRA-1", "--note", "n"}, "alias edit takes an alias, but bug:JIRA-1 names a bug ID"},
			{[]string{"alias", "add", "77", "bug:x"}, "alias add takes an alias, but bug:x names a bug ID"},
			{[]string{"alias", "add", "77", "rr", "--bug", "alias:x"}, "--bug takes a bug ID, but alias:x names an alias"},
			{[]string{"alias", "edit", "loose", "--drop-bug", "alias:x"}, "--drop-bug takes a bug ID, but alias:x names an alias"},
			{[]string{"alias", "edit", "loose", "--alias", "bug:x"}, "--alias takes an alias, but bug:x names a bug ID"},
		} {
			if rc := e.run(tc.args...); rc != 2 || !strings.Contains(e.errb.String(), tc.want) {
				t.Errorf("%q: rc = %d, stderr = %q, want rc 2 naming %q", tc.args, rc, e.errb, tc.want)
			}
		}
		if recRead(t, e.store) != before {
			t.Error("a refused command changed the file")
		}
	})
	t.Run("without a terminal an exact name runs and anything else exits 75", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		prompts := confirmSpy(t, true, nil)
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY}, pickAnswer{err: addonsdk.ErrNoTTY}, pickAnswer{err: addonsdk.ErrNoTTY},
			pickAnswer{err: addonsdk.ErrNoTTY}, pickAnswer{err: addonsdk.ErrNoTTY})
		before := recRead(t, e.store)
		for _, args := range [][]string{
			{"alias", "rm"}, {"alias", "rm", "nope"}, {"bug", "show"}, {"bug", "rm", "nope"}, {"alias", "edit", "--note", "x"},
		} {
			if rc := e.run(args...); rc != 75 {
				t.Errorf("%q: rc = %d, want 75", args, rc)
			}
		}
		if recRead(t, e.store) != before {
			t.Error("a command without a terminal changed the file")
		}
		e.must(t, "alias", "rm", "p72-fix")
		if _, found := mustLoad(t, e.store).byAlias("p72-fix"); found || len(*prompts) != 0 {
			t.Errorf("p72-fix found %v, %d questions; want it removed without asking", found, len(*prompts))
		}
	})
	t.Run("nothing recorded is a hint, never a picker", func(t *testing.T) {
		e := newRecEnv(t)
		stubPicks(t)
		if rc := e.run("alias", "rm"); rc != 1 || !strings.Contains(e.errb.String(), "no review request aliases yet; see review alias add") {
			t.Errorf("alias rm: rc %d stderr %q", rc, e.errb)
		}
		if rc := e.run("bug", "show", "X"); rc != 1 || !strings.Contains(e.errb.String(), "no bug X") || !strings.Contains(e.errb.String(), "no bugs yet; see review bug add") {
			t.Errorf("bug show X: rc %d stderr %q", rc, e.errb)
		}
	})
}

// warnSpy sets s.Warn to remember every warning.
func warnSpy(s *RecordStore) *[]string {
	var got []string
	s.Warn = func(msg string) { got = append(got, msg) }
	return &got
}

// TestRecordStoreClashWarn (D-16, T-04.4-15): a name that is both an alias and a
// bug ID warns once on the save that makes it so, and is saved anyway; a failed
// save warns nothing; a nil Warn is silent.
func TestRecordStoreClashWarn(t *testing.T) {
	aliasMsg := "JIRA-1 is also a bug ID; use alias:JIRA-1 to mean the alias"
	bugMsg := "p72-fix is also an alias; use bug:p72-fix to mean the bug"
	t.Run("an alias equal to a bug ID warns and is saved", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddBug(Bug{ID: "JIRA-1"}); err != nil {
			t.Fatal(err)
		}
		got := warnSpy(s)
		if _, err := s.addRequest(req("JIRA-1", 1)); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(*got, []string{aliasMsg}) {
			t.Errorf("warnings = %q, want %q", *got, aliasMsg)
		}
		if _, found := mustLoad(t, s).byAlias("JIRA-1"); !found {
			t.Error("the alias was not saved")
		}
	})
	t.Run("a bug ID equal to an alias warns, from bug add and from a request's bugs", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddRequest(req("p72-fix", 1)); err != nil {
			t.Fatal(err)
		}
		got := warnSpy(s)
		if err := s.AddBug(Bug{ID: "p72-fix"}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(*got, []string{bugMsg}) {
			t.Errorf("AddBug warnings = %q, want %q", *got, bugMsg)
		}
		*got = nil
		if _, err := s.addRequest(req("other", 2, "loose")); err != nil {
			t.Fatal(err)
		}
		if len(*got) != 0 {
			t.Errorf("no clash, warnings = %q", *got)
		}
		if _, err := s.addRequest(req("third", 3, "other")); err != nil {
			t.Fatal(err)
		}
		if want := "other is also an alias; use bug:other to mean the bug"; !slices.Equal(*got, []string{want}) {
			t.Errorf("a bug created by addRequest: warnings = %q, want %q", *got, want)
		}
		*got = nil
		if _, _, err := s.updateRequest("other", func(q *Request) error { q.Bugs = append(q.Bugs, "third"); return nil }); err != nil {
			t.Fatal(err)
		}
		if want := "third is also an alias; use bug:third to mean the bug"; !slices.Equal(*got, []string{want}) {
			t.Errorf("a bug created by updateRequest: warnings = %q, want %q", *got, want)
		}
	})
	t.Run("a rename onto a bug ID warns; other edits of that request do not", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddRequest(req("p72", 1, "JIRA-1")); err != nil {
			t.Fatal(err)
		}
		got := warnSpy(s)
		if _, _, err := s.updateRequest("p72", func(q *Request) error { q.Alias = "JIRA-1"; return nil }); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(*got, []string{aliasMsg}) {
			t.Errorf("warnings = %q, want %q", *got, aliasMsg)
		}
		*got = nil
		if _, _, err := s.updateRequest("JIRA-1", func(q *Request) error { q.Note = "n"; return nil }); err != nil {
			t.Fatal(err)
		}
		if len(*got) != 0 {
			t.Errorf("a note edit warned again: %q", *got)
		}
	})
	t.Run("an alias filed under a bug of its own name warns once", func(t *testing.T) {
		s := newRecStore(t)
		got := warnSpy(s)
		if _, err := s.addRequest(req("JIRA-1", 1, "JIRA-1")); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(*got, []string{aliasMsg}) {
			t.Errorf("warnings = %q, want one: %q", *got, aliasMsg)
		}
	})
	t.Run("a failed save warns nothing; a nil Warn is silent", func(t *testing.T) {
		s := newRecStore(t)
		if err := s.AddBug(Bug{ID: "JIRA-1"}); err != nil {
			t.Fatal(err)
		}
		if err := s.AddRequest(req("p72", 1)); err != nil {
			t.Fatal(err)
		}
		got := warnSpy(s)
		if _, err := s.addRequest(req("JIRA-1", 1)); err == nil {
			t.Fatal("a second request 1 was saved")
		}
		if err := s.AddBug(Bug{ID: "JIRA-1"}); err == nil {
			t.Fatal("JIRA-1 was added twice")
		}
		if len(*got) != 0 {
			t.Errorf("failed saves warned: %q", *got)
		}
		s.Warn = nil
		if _, err := s.addRequest(req("JIRA-1", 2)); err != nil {
			t.Fatalf("nil Warn: %v", err)
		}
	})
	t.Run("the commands print the warning on stderr", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "bug", "add", "JIRA-1")
		e.must(t, "alias", "add", "4567", "JIRA-1")
		if !strings.Contains(e.errb.String(), aliasMsg) {
			t.Errorf("alias add stderr = %q, want %q", e.errb, aliasMsg)
		}
		e.must(t, "alias", "add", "4568", "p72-fix")
		e.must(t, "bug", "add", "p72-fix")
		if !strings.Contains(e.errb.String(), bugMsg) {
			t.Errorf("bug add stderr = %q, want %q", e.errb, bugMsg)
		}
	})
}

// bugIDList is the ids of bugs in order.
func bugIDList(bugs []Bug) []string {
	out := make([]string, len(bugs))
	for i, b := range bugs {
		out[i] = b.ID
	}
	return out
}

// TestRecentBugs: the bugs most recently used first (D-19): a bug's recency is the
// newest created time among the requests filed under it; bugs without requests
// follow in reverse file order; a zero created time counts as oldest; ties keep
// reverse file order (research A5).
func TestRecentBugs(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2026, 11, n, 12, 0, 0, 0, time.UTC) }
	t.Run("newest request first, bugs without requests last in reverse file order", func(t *testing.T) {
		r := Records{
			Bugs: []Bug{{ID: "A"}, {ID: "B"}, {ID: "C"}, {ID: "D"}, {ID: "E"}},
			Requests: []Request{
				{Alias: "a1", ID: 1, Bugs: []string{"A"}, Created: day(1)},
				{Alias: "c2", ID: 2, Bugs: []string{"C"}, Created: day(2)},
				{Alias: "b3", ID: 3, Bugs: []string{"B"}, Created: day(3)},
				{Alias: "c5", ID: 5, Bugs: []string{"C", "unknown"}, Created: day(5)},
			},
		}
		if got, want := bugIDList(recentBugs(r)), []string{"C", "B", "A", "E", "D"}; !slices.Equal(got, want) {
			t.Errorf("recentBugs = %v, want %v", got, want)
		}
	})
	t.Run("a zero created time is the oldest request", func(t *testing.T) {
		r := Records{
			Bugs: []Bug{{ID: "A"}, {ID: "B"}, {ID: "C"}},
			Requests: []Request{
				{Alias: "a", ID: 1, Bugs: []string{"A"}},
				{Alias: "b", ID: 2, Bugs: []string{"B"}, Created: day(1)},
			},
		}
		if got, want := bugIDList(recentBugs(r)), []string{"B", "A", "C"}; !slices.Equal(got, want) {
			t.Errorf("recentBugs = %v, want %v", got, want)
		}
	})
	t.Run("ties keep reverse file order", func(t *testing.T) {
		r := Records{
			Bugs: []Bug{{ID: "A"}, {ID: "B"}, {ID: "C"}},
			Requests: []Request{
				{Alias: "ab", ID: 1, Bugs: []string{"A", "B"}, Created: day(2)},
				{Alias: "c", ID: 2, Bugs: []string{"C"}, Created: day(2)},
			},
		}
		if got, want := bugIDList(recentBugs(r)), []string{"C", "B", "A"}; !slices.Equal(got, want) {
			t.Errorf("recentBugs = %v, want %v", got, want)
		}
	})
	t.Run("no bugs", func(t *testing.T) {
		if got := recentBugs(Records{}); len(got) != 0 {
			t.Errorf("recentBugs = %v, want none", got)
		}
	})
}

// TestAddBugUnder (D-06, T-04.4-38): addBugUnder adds a new bug and files every
// named request under it in the same edit; an unknown alias, an existing bug or an
// ID newBugID refuses writes nothing; a bug ID that is also an alias warns (D-16).
func TestAddBugUnder(t *testing.T) {
	seed := func(t *testing.T) *RecordStore {
		t.Helper()
		s := newRecStore(t)
		if err := s.AddBug(Bug{ID: "JIRA-1"}); err != nil {
			t.Fatal(err)
		}
		for _, q := range []Request{req("p72-fix", 4567), req("p73-ui", 4570, "JIRA-1"), req("B-11", 4571)} {
			if err := s.AddRequest(q); err != nil {
				t.Fatal(err)
			}
		}
		return s
	}

	t.Run("adds the bug and files both requests under it", func(t *testing.T) {
		s := seed(t)
		got := warnSpy(s)
		if err := s.addBugUnder(Bug{ID: "B-9", Title: "login", Note: "n"}, []string{"p72-fix", "p73-ui", "p72-fix"}); err != nil {
			t.Fatalf("addBugUnder: %v", err)
		}
		recs := mustLoad(t, s)
		if b, ok := recs.bug("B-9"); !ok || b.Title != "login" || b.Note != "n" {
			t.Errorf("bug B-9 = %+v (found %v), want title login, note n", b, ok)
		}
		if q, _ := recs.byAlias("p72-fix"); !slices.Equal(q.Bugs, []string{"B-9"}) {
			t.Errorf("p72-fix bugs = %v, want [B-9]", q.Bugs)
		}
		if q, _ := recs.byAlias("p73-ui"); !slices.Equal(q.Bugs, []string{"JIRA-1", "B-9"}) {
			t.Errorf("p73-ui bugs = %v, want [JIRA-1 B-9]", q.Bugs)
		}
		if q, _ := recs.byAlias("B-11"); len(q.Bugs) != 0 {
			t.Errorf("B-11 bugs = %v, want none", q.Bugs)
		}
		if len(*got) != 0 {
			t.Errorf("warnings = %q, want none", *got)
		}
	})

	t.Run("no aliases saves the bug unfiled", func(t *testing.T) {
		s := seed(t)
		if err := s.addBugUnder(Bug{ID: "B-9"}, nil); err != nil {
			t.Fatal(err)
		}
		recs := mustLoad(t, s)
		if _, ok := recs.bug("B-9"); !ok || len(recs.under("B-9")) != 0 {
			t.Errorf("B-9 found %v under %v, want recorded and unfiled", ok, recs.under("B-9"))
		}
	})

	for _, tc := range []struct {
		name    string
		b       Bug
		aliases []string
		want    string
	}{
		{"an unknown alias", Bug{ID: "B-10"}, []string{"p72-fix", "nope"}, "no review request alias nope"},
		{"an existing bug", Bug{ID: "JIRA-1"}, []string{"p72-fix"}, "bug JIRA-1 already exists"},
		{"a leading dash", Bug{ID: "-x"}, []string{"p72-fix"}, `must not start with "-"`},
		{"a kind prefix", Bug{ID: "bug:x"}, nil, `must not start with "alias:" or "bug:"`},
		{"an empty ID", Bug{ID: ""}, nil, "must not be empty"},
		{"a control character in the title", Bug{ID: "B-12", Title: "a\x1bb"}, nil, "title must not contain"},
	} {
		t.Run(tc.name+" refuses and writes nothing", func(t *testing.T) {
			s := seed(t)
			got := warnSpy(s)
			before := recRead(t, s)
			err := s.addBugUnder(tc.b, tc.aliases)
			if !isRefusal(err) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want a refusal containing %q", err, tc.want)
			}
			if recRead(t, s) != before {
				t.Error("the file changed")
			}
			if len(*got) != 0 {
				t.Errorf("warnings = %q, want none for a failed save", *got)
			}
		})
	}

	t.Run("a bug ID that is also an alias warns and is saved", func(t *testing.T) {
		s := seed(t)
		got := warnSpy(s)
		if err := s.addBugUnder(Bug{ID: "B-11"}, []string{"p72-fix"}); err != nil {
			t.Fatal(err)
		}
		if want := []string{"B-11 is also an alias; use bug:B-11 to mean the bug"}; !slices.Equal(*got, want) {
			t.Errorf("warnings = %q, want %q", *got, want)
		}
		if q, _ := mustLoad(t, s).byAlias("p72-fix"); !slices.Equal(q.Bugs, []string{"B-11"}) {
			t.Errorf("p72-fix bugs = %v, want [B-11]", q.Bugs)
		}
	})
}

// offerEditCall is what the stubbed save/edit form was asked.
type offerEditCall struct {
	title string
	bugs  []Bug
	asked offerAnswer
}

// stubOfferEdit makes a terminal available and the save/edit form answer with
// fill (nil answers like Enter on the prefilled values), remembering each call.
func stubOfferEdit(t *testing.T, fill func(*offerAnswer) error) *[]offerEditCall {
	t.Helper()
	withTerminal(t)
	var calls []offerEditCall
	old := runOfferForm
	t.Cleanup(func() { runOfferForm = old })
	runOfferForm = func(_ *os.File, title string, bugs []Bug, a *offerAnswer) error {
		asked := *a
		asked.Bugs = slices.Clone(a.Bugs)
		calls = append(calls, offerEditCall{title: title, bugs: slices.Clone(bugs), asked: asked})
		if fill != nil {
			return fill(a)
		}
		return nil
	}
	return &calls
}

// TestAliasEditForm (D-07, D-19): `alias edit` with no change flags opens the edit
// form of `search --action` on a terminal, after the alias is typed or picked, and
// saves it the same way; its messages name alias edit. With flags no form opens;
// without a terminal and without flags it is still the usage error.
func TestAliasEditForm(t *testing.T) {
	t.Run("a typed alias opens the form prefilled and saves the answer", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		calls := stubOfferEdit(t, func(a *offerAnswer) error {
			a.Alias, a.NewBug, a.Note = "p72-login", "JIRA-9", "second try"
			return nil
		})
		wantBugs := bugIDList(recentBugs(mustLoad(t, e.store)))
		e.must(t, "alias", "edit", "p72-fix")
		if len(*calls) != 1 {
			t.Fatalf("form calls = %d, want 1", len(*calls))
		}
		c := (*calls)[0]
		if c.title != "edit p72-fix" {
			t.Errorf("title = %q, want %q", c.title, "edit p72-fix")
		}
		if c.asked.Alias != "p72-fix" || !slices.Equal(c.asked.Bugs, []string{"JIRA-1", "JIRA-2"}) || c.asked.Note != "" {
			t.Errorf("prefill = %+v, want alias p72-fix, bugs [JIRA-1 JIRA-2], no note", c.asked)
		}
		if c.asked.Taken == nil || c.asked.Taken("p72-fix") || !c.asked.Taken("p72-more") {
			t.Error("Taken must accept the request's own alias and refuse another's")
		}
		if got := bugIDList(c.bugs); !slices.Equal(got, wantBugs) {
			t.Errorf("offered bugs %v, want recentBugs order %v", got, wantBugs)
		}
		recs := mustLoad(t, e.store)
		q, ok := recs.byAlias("p72-login")
		if !ok || q.ID != 4567 || q.Note != "second try" || !slices.Equal(q.Bugs, []string{"JIRA-1", "JIRA-2", "JIRA-9"}) {
			t.Errorf("edited request = %+v (found %v)", q, ok)
		}
		if _, old := recs.byAlias("p72-fix"); old {
			t.Error("the old alias is still recorded")
		}
		if s := e.errb.String(); !strings.Contains(s, "created bug JIRA-9") || !strings.Contains(s, "updated review request alias p72-login") {
			t.Errorf("stderr = %q", s)
		}
	})

	t.Run("an alias: prefix and a whole search line name the alias", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		calls := stubOfferEdit(t, nil)
		e.must(t, "alias", "edit", "alias:loose")
		e.must(t, "alias", "edit", "p72-more\t#4568\thttps://rb.example.com")
		if len(*calls) != 2 || (*calls)[0].title != "edit loose" || (*calls)[1].title != "edit p72-more" {
			t.Errorf("calls = %+v, want edit loose then edit p72-more", *calls)
		}
	})

	t.Run("no name picks the alias, then opens the form", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		asked := stubPicks(t, pickAnswer{id: "r:loose"})
		calls := stubOfferEdit(t, nil)
		before := recRead(t, e.store)
		e.must(t, "alias", "edit")
		if len(*asked) != 1 || len(*calls) != 1 || (*calls)[0].title != "edit loose" {
			t.Fatalf("picks %d, form calls %+v; want one pick and the form for loose", len(*asked), *calls)
		}
		if recRead(t, e.store) != before || !strings.Contains(e.errb.String(), "review request alias loose is already as given") {
			t.Errorf("an unchanged answer: file changed %v, stderr %q", recRead(t, e.store) != before, e.errb)
		}
	})

	t.Run("an unknown alias picks with it as the query", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		asked := stubPicks(t, pickAnswer{err: addonsdk.ErrCancelled})
		calls := stubOfferEdit(t, nil)
		if rc := e.run("alias", "edit", "nope"); rc != 130 {
			t.Errorf("rc = %d, want 130 after the cancelled pick", rc)
		}
		if len(*asked) != 1 || (*asked)[0].Query != "nope" || len(*calls) != 0 {
			t.Errorf("asked %+v, form calls %d; want one pick with query nope and no form", *asked, len(*calls))
		}
	})

	t.Run("cancel prints nothing changed and exits 130", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		stubOfferEdit(t, func(a *offerAnswer) error { a.Note = "x"; return formrun.ErrFormCancelled })
		before := recRead(t, e.store)
		if rc := e.run("alias", "edit", "p72-fix"); rc != 130 {
			t.Errorf("rc = %d, want 130", rc)
		}
		if recRead(t, e.store) != before || !strings.Contains(e.errb.String(), "nothing changed") {
			t.Errorf("file changed %v, stderr %q", recRead(t, e.store) != before, e.errb)
		}
	})

	t.Run("messages say alias edit, not search", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		stubOfferEdit(t, func(a *offerAnswer) error { a.Alias = "p72-more"; return nil })
		before := recRead(t, e.store)
		if rc := e.run("alias", "edit", "p72-fix"); rc != 2 {
			t.Errorf("rc = %d, want 2 for a taken alias", rc)
		}
		if s := e.errb.String(); !strings.Contains(s, "review alias edit: review request alias p72-more is already used") || strings.Contains(s, "search") {
			t.Errorf("stderr = %q, want the refusal under alias edit", s)
		}
		if recRead(t, e.store) != before {
			t.Error("the file changed")
		}
		stubOfferEdit(t, func(*offerAnswer) error { return errors.New("boom") })
		if rc := e.run("alias", "edit", "p72-fix"); rc != 1 {
			t.Errorf("rc = %d, want 1 for a form error", rc)
		}
		if s := e.errb.String(); s != "review alias edit: boom\n" {
			t.Errorf("stderr = %q, want %q", s, "review alias edit: boom\n")
		}
	})

	t.Run("with flags no form opens", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		calls := stubOfferEdit(t, func(*offerAnswer) error {
			t.Error("the form opened")
			return nil
		})
		e.must(t, "alias", "edit", "p72-fix", "--note", "flagged")
		if q, _ := mustLoad(t, e.store).byAlias("p72-fix"); q.Note != "flagged" || len(*calls) != 0 {
			t.Errorf("note %q, form calls %d; want the flag applied and no form", q.Note, len(*calls))
		}
	})

	t.Run("without a terminal and without flags it is the usage error", func(t *testing.T) {
		e := newRecEnv(t)
		e.seedPick(t)
		old := runOfferForm
		t.Cleanup(func() { runOfferForm = old })
		runOfferForm = func(*os.File, string, []Bug, *offerAnswer) error {
			t.Error("the form opened without a terminal")
			return nil
		}
		for _, args := range [][]string{{"alias", "edit", "p72-fix"}, {"alias", "edit"}} {
			if rc := e.run(args...); rc != 2 {
				t.Errorf("%v: rc = %d, want 2", args, rc)
			}
			if s := e.errb.String(); !strings.Contains(s, "edit needs at least one of --alias, --bug, --drop-bug, --no-bug, --note; on a terminal it opens the edit form") {
				t.Errorf("%v: stderr = %q, want the usage error naming the form", args, s)
			}
		}
	})
}

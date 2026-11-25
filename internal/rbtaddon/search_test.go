package rbtaddon

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// searchEnv is one `review search` call with the picker replaced: it answers the
// scripted ids (or errors) in order and keeps every request it was asked.
type searchEnv struct {
	*offerEnv
	asked   []protocol.PickRequest
	answers []pickAnswer
}

type pickAnswer struct {
	id  string
	err error
}

func newSearchEnv(t *testing.T, answers ...pickAnswer) *searchEnv {
	t.Helper()
	e := &searchEnv{offerEnv: newOfferEnv(t, ""), answers: answers}
	pickStub = nil
	t.Cleanup(func() { pickStub = nil })
	pickStub = func(req protocol.PickRequest) (string, error) {
		e.asked = append(e.asked, req)
		if len(e.answers) == 0 {
			t.Errorf("the picker was asked %d times, want fewer", len(e.asked))
			return "", addonsdk.ErrCancelled
		}
		a := e.answers[0]
		e.answers = e.answers[1:]
		return a.id, a.err
	}
	return e
}

// seedSearch records the requests and bug of the plan's examples: p72-fix (#4567
// under JIRA-1), p73-ui (#4570, unfiled) and the bug JIRA-1.
func (e *searchEnv) seedSearch(t *testing.T) {
	t.Helper()
	if err := e.store().AddBug(Bug{ID: "JIRA-1", Title: "login is slow", Note: "q3"}); err != nil {
		t.Fatal(err)
	}
	e.seed(t, Request{Alias: "p72-fix", Server: "https://rb.test", ID: 4567, ServerSource: sourceProfile, Bugs: []string{"JIRA-1"}, Note: "first try"})
	e.seed(t, Request{Alias: "p73-ui", Server: "https://rb.test", ID: 4570, ServerSource: sourceProfile})
}

// TestSearchRows: requests first in file order, then bugs; every cell and search
// part is plain text (an ESC in a note never reaches a cell); bug rows show how
// many requests they hold.
func TestSearchRows(t *testing.T) {
	recs := Records{
		Bugs: []Bug{{ID: "JIRA-1", Title: "login\x1b[31m slow", Note: "n\x1b]0;x\a"}, {ID: "JIRA-2"}, {ID: "JIRA-3"}},
		Requests: []Request{
			{Alias: "p72-fix", Server: "https://rb.test:8080/", ID: 4567, Bugs: []string{"JIRA-1", "JIRA-2"}, Note: "see \x1b[2Jthis"},
			{Alias: "p73-ui", Server: "https://rb.test", ID: 4570},
			{Alias: "p74", Server: "https://rb.test", ID: 4571, Bugs: []string{"JIRA-1"}},
		},
	}
	rows := searchRows(recs)
	var ids []string
	for _, it := range rows {
		ids = append(ids, it.ID)
	}
	if want := []string{"r:p72-fix", "r:p73-ui", "r:p74", "b:JIRA-1", "b:JIRA-2", "b:JIRA-3"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("row ids = %v, want %v", ids, want)
	}
	if want := []string{"p72-fix", "#4567", "rb.test:8080", "JIRA-1, JIRA-2"}; !reflect.DeepEqual(rows[0].Cells, want) {
		t.Errorf("request cells = %q, want %q", rows[0].Cells, want)
	}
	if want := []string{"p73-ui", "#4570", "rb.test", "unfiled"}; !reflect.DeepEqual(rows[1].Cells, want) {
		t.Errorf("unfiled request cells = %q, want %q", rows[1].Cells, want)
	}
	if rows[3].Cells[0] != "bug JIRA-1" || rows[3].Cells[2] != "2 requests" || rows[4].Cells[2] != "1 request" || rows[5].Cells[2] != "0 requests" {
		t.Errorf("bug cells = %q, %q and %q, want the request counts 2, 1 and 0", rows[3].Cells, rows[4].Cells, rows[5].Cells)
	}
	for _, it := range rows {
		if len(it.Cells) != 4 {
			t.Errorf("row %s has %d cells, want 4 (one per header column)", it.ID, len(it.Cells))
		}
		for _, s := range append(append([]string{}, it.Cells...), it.Search...) {
			if strings.ContainsAny(s, "\x1b\a\r\n\t") {
				t.Errorf("row %s has a control character in %q", it.ID, s)
			}
		}
	}
	joined := strings.Join(rows[0].Search, " ")
	for _, want := range []string{"p72-fix", "4567", "rb.test", "JIRA-1", "JIRA-2", "see"} {
		if !strings.Contains(joined, want) {
			t.Errorf("request search parts %q lack %q", rows[0].Search, want)
		}
	}
	joined = strings.Join(rows[3].Search, " ")
	for _, want := range []string{"JIRA-1", "login", "slow"} {
		if !strings.Contains(joined, want) {
			t.Errorf("bug search parts %q lack %q", rows[3].Search, want)
		}
	}
}

// TestRequestLine: alias, server, id and the review URL, tab separated, server as
// recorded; the URL has exactly one slash between the server and r.
func TestRequestLine(t *testing.T) {
	cases := []struct {
		q    Request
		want string
	}{
		{Request{Alias: "alias", Server: "https://rb.test/", ID: 9}, "alias\thttps://rb.test/\t9\thttps://rb.test/r/9/"},
		{Request{Alias: "p72-fix", Server: "https://rb.test", ID: 4567}, "p72-fix\thttps://rb.test\t4567\thttps://rb.test/r/4567/"},
		{Request{Alias: "x", Server: "https://h/s/site", ID: 1}, "x\thttps://h/s/site\t1\thttps://h/s/site/r/1/"},
		{Request{Alias: "e", Server: "https://rb.test/\x1b[31m", ID: 2}, "e\thttps://rb.test/\t2\thttps://rb.test/r/2/"},
	}
	for _, tc := range cases {
		got := requestLine(tc.q)
		if tc.q.Alias == "e" {
			if strings.ContainsAny(got, "\x1b") || strings.Count(got, "\t") != 3 {
				t.Errorf("requestLine(%+v) = %q, want no escape and three tabs", tc.q, got)
			}
			continue
		}
		if got != tc.want {
			t.Errorf("requestLine(%+v) = %q, want %q", tc.q, got, tc.want)
		}
	}
	if got := reviewURL("https://rb.test///", 7); got != "https://rb.test/r/7/" {
		t.Errorf("reviewURL = %q", got)
	}
}

// TestRunSearch: the default output of `review search`: a picked request prints one
// line, a picked bug prints a line for each request under it, and every way out
// without a pick prints nothing on stdout.
func TestRunSearch(t *testing.T) {
	t.Run("a picked request prints its line", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"})
		e.seedSearch(t)
		if code := e.a.runSearch([]string{"fix"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if want := "p72-fix\thttps://rb.test\t4567\thttps://rb.test/r/4567/\n"; e.stdout.String() != want {
			t.Errorf("stdout = %q, want %q", e.stdout, want)
		}
		if len(e.asked) != 1 {
			t.Fatalf("the picker was asked %d times, want 1", len(e.asked))
		}
		req := e.asked[0]
		if req.Query != "fix" || req.Title != "rv search" || len(req.Items) != 3 || len(req.Header) != 4 {
			t.Errorf("request = query %q, title %q, %d items, header %q; want fix, rv search, 3 items, 4 columns", req.Query, req.Title, len(req.Items), req.Header)
		}
		if req.Items[0].ID != "r:p72-fix" {
			t.Errorf("first row = %s, want the first request in file order", req.Items[0].ID)
		}
	})
	t.Run("query words are joined by a space", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p73-ui"})
		e.seedSearch(t)
		if code := e.a.runSearch([]string{"p73", "ui"}); code != 0 {
			t.Fatalf("code = %d", code)
		}
		if e.asked[0].Query != "p73 ui" {
			t.Errorf("query = %q, want %q", e.asked[0].Query, "p73 ui")
		}
	})
	t.Run("a picked bug prints a line for each request under it, in file order", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"})
		e.seedSearch(t)
		e.seed(t, Request{Alias: "p74", Server: "https://rb.test", ID: 4571, ServerSource: sourceProfile, Bugs: []string{"JIRA-1"}})
		if code := e.a.runSearch(nil); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		want := "p72-fix\thttps://rb.test\t4567\thttps://rb.test/r/4567/\np74\thttps://rb.test\t4571\thttps://rb.test/r/4571/\n"
		if e.stdout.String() != want {
			t.Errorf("stdout = %q, want %q", e.stdout, want)
		}
	})
	t.Run("a bug with no requests says so and exits 1", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-2"})
		e.seedSearch(t)
		if err := e.store().AddBug(Bug{ID: "JIRA-2"}); err != nil {
			t.Fatal(err)
		}
		if code := e.a.runSearch(nil); code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if e.stdout.Len() != 0 || !strings.Contains(e.stderr.String(), "bug JIRA-2 has no review requests") {
			t.Errorf("stdout %q, stderr %q", e.stdout, e.stderr)
		}
	})
	t.Run("cancelled: 130, nothing on stdout, no file changed", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{err: addonsdk.ErrCancelled})
		e.seedSearch(t)
		before := readFileOrEmpty(e.records)
		if code := e.a.runSearch(nil); code != 130 {
			t.Fatalf("code = %d, want 130", code)
		}
		if e.stdout.Len() != 0 || readFileOrEmpty(e.records) != before {
			t.Errorf("stdout %q; records changed: %v", e.stdout, readFileOrEmpty(e.records) != before)
		}
	})
	t.Run("no terminal: 75 and nothing on stdout", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{err: addonsdk.ErrNoTTY})
		e.seedSearch(t)
		if code := e.a.runSearch(nil); code != 75 {
			t.Fatalf("code = %d, want 75", code)
		}
		if e.stdout.Len() != 0 {
			t.Errorf("stdout = %q", e.stdout)
		}
	})
	t.Run("another picker error: 1 with the sanitised error", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{err: errors.New("boom\x1b[31m")})
		e.seedSearch(t)
		if code := e.a.runSearch(nil); code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if e.stdout.Len() != 0 || !strings.Contains(e.stderr.String(), "boom") || strings.Contains(e.stderr.String(), "\x1b") {
			t.Errorf("stdout %q, stderr %q", e.stdout, e.stderr)
		}
	})
	t.Run("no records at all: the line, 1, and the picker is never asked", func(t *testing.T) {
		e := newSearchEnv(t)
		if code := e.a.runSearch(nil); code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if got := e.stderr.String(); got != "no bugs or review request aliases yet\n" {
			t.Errorf("stderr = %q", got)
		}
		if len(e.asked) != 0 || e.stdout.Len() != 0 {
			t.Errorf("asked %d times, stdout %q", len(e.asked), e.stdout)
		}
	})
	t.Run("the picked line composes with update: the alias is everything before the first tab", func(t *testing.T) {
		line := requestLine(Request{Alias: "p72-fix", Server: "https://rb.test", ID: 4567})
		if got := aliasArg(strings.TrimSuffix(line, "\n")); got != "p72-fix" {
			t.Errorf("aliasArg(line) = %q, want p72-fix", got)
		}
	})
}

func readFileOrEmpty(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

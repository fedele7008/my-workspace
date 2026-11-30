package rbtaddon

import (
	"bytes"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"my-workspace/internal/formrun"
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
	oldOpen := openURL
	t.Cleanup(func() { openURL = oldOpen })
	openURL = func(_ *App, u string) error {
		t.Errorf("openURL(%q) was called, want no opener started", u)
		return errNoOpener
	}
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
		if req.Query != "fix" || req.Title != "rv search" || len(req.Sections) != 2 || len(req.Sections[0].Items)+len(req.Sections[1].Items) != 3 {
			t.Fatalf("request = query %q, title %q, %d sections; want fix, rv search, 2 sections holding 3 items", req.Query, req.Title, len(req.Sections))
		}
		if req.Sections[0].Items[0].ID != "r:p72-fix" {
			t.Errorf("first row = %s, want the first request in file order", req.Sections[0].Items[0].ID)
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
	t.Run("a picked bug prints one line, bug:<ID> and its title (D-17)", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"})
		e.seedSearch(t)
		e.seed(t, Request{Alias: "p74", Server: "https://rb.test", ID: 4571, ServerSource: sourceProfile, Bugs: []string{"JIRA-1"}})
		if code := e.a.runSearch(nil); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if want := "bug:JIRA-1\tlogin is slow\n"; e.stdout.String() != want {
			t.Errorf("stdout = %q, want %q", e.stdout, want)
		}
		if e.stderr.Len() != 0 {
			t.Errorf("stderr = %q, want empty", e.stderr)
		}
	})
	t.Run("a bug without a title prints bug:<ID> and an empty title; no requests is fine", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-2"})
		e.seedSearch(t)
		if err := e.store().AddBug(Bug{ID: "JIRA-2"}); err != nil {
			t.Fatal(err)
		}
		if code := e.a.runSearch(nil); code != 0 {
			t.Fatalf("code = %d, want 0 (stderr %q)", code, e.stderr)
		}
		if want := "bug:JIRA-2\t\n"; e.stdout.String() != want {
			t.Errorf("stdout = %q, want %q", e.stdout, want)
		}
	})
	t.Run("the bug line composes with update: its first field is bug:<ID>", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"})
		e.seedSearch(t)
		if code := e.a.runSearch(nil); code != 0 {
			t.Fatalf("code = %d", code)
		}
		name, kind, err := e.a.nameArg("update", strings.TrimSuffix(e.stdout.String(), "\n"), kindAlias, kindBug)
		if err != nil || name != "JIRA-1" || kind != kindBug {
			t.Errorf("nameArg(line) = %q, %q, %v; want JIRA-1, bug", name, kind, err)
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

// withBugURL gives the env a default profile whose bug_url is jiraTmpl.
func (e *searchEnv) withBugURL(t *testing.T) {
	t.Helper()
	ps := &ProfileStore{Path: e.a.Ctx.AddonConfig}
	if err := ps.Add(Profile{Name: "work", Server: "https://rb.test", BugURL: jiraTmpl}); err != nil {
		t.Fatal(err)
	}
	if err := ps.SetDefault("work"); err != nil {
		t.Fatal(err)
	}
}

// TestRunSearchBugLink: a picked bug with a tracker link shows it on stderr and leaves
// stdout as the request lines; without a template stderr stays empty.
func TestRunSearchBugLink(t *testing.T) {
	t.Run("a bug pick shows its link on stderr", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"})
		e.seedSearch(t)
		e.withBugURL(t)
		if code := e.a.runSearch(nil); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if want := "bug:JIRA-1\tlogin is slow\n"; e.stdout.String() != want {
			t.Errorf("stdout = %q, want only the bug line %q", e.stdout, want)
		}
		if want := "bug JIRA-1: https://jira.example/browse/JIRA-1\n"; e.stderr.String() != want {
			t.Errorf("stderr = %q, want %q", e.stderr, want)
		}
	})
	t.Run("no template: stderr stays empty", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"})
		e.seedSearch(t)
		if code := e.a.runSearch(nil); code != 0 || e.stderr.Len() != 0 {
			t.Errorf("code = %d, stderr %q, want 0 and empty", code, e.stderr)
		}
	})
	t.Run("a request pick never looks at the templates", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"})
		e.seedSearch(t)
		e.withBugURL(t)
		if code := e.a.runSearch(nil); code != 0 || e.stderr.Len() != 0 {
			t.Errorf("code = %d, stderr %q, want 0 and empty", code, e.stderr)
		}
	})
	t.Run("a bug with a link but no requests shows the link and prints its line", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-2"})
		e.seedSearch(t)
		e.withBugURL(t)
		if err := e.store().AddBug(Bug{ID: "JIRA-2"}); err != nil {
			t.Fatal(err)
		}
		if code := e.a.runSearch(nil); code != 0 {
			t.Fatalf("code = %d, want 0", code)
		}
		if got := e.stderr.String(); got != "bug JIRA-2: https://jira.example/browse/JIRA-2\n" || e.stdout.String() != "bug:JIRA-2\t\n" {
			t.Errorf("stderr %q, stdout %q", got, e.stdout)
		}
	})
}

// TestSearchActionOpenBug: --action on a bug with a link offers open bug first.
func TestSearchActionOpenBug(t *testing.T) {
	const link = "https://jira.example/browse/JIRA-1"

	t.Run("open bug hands the link to the opener", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"}, pickAnswer{id: "open"})
		e.seedSearch(t)
		e.withBugURL(t)
		var opened []string
		openURL = func(_ *App, u string) error { opened = append(opened, u); return nil }
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if !reflect.DeepEqual(opened, []string{link}) {
			t.Errorf("opened %q, want %q", opened, link)
		}
		if want := "opened " + link + "\n"; e.stderr.String() != want || e.stdout.Len() != 0 {
			t.Errorf("stderr %q (want %q), stdout %q", e.stderr, want, e.stdout)
		}
		if len(e.asked) != 2 || !reflect.DeepEqual(idsOf(e.asked[1]), []string{"open", "requests"}) {
			t.Fatalf("asked %d times, menu rows %v, want 2 and [open requests]", len(e.asked), idsOf(e.asked[len(e.asked)-1]))
		}
		menu := e.asked[1]
		if len(menu.Header) != 2 || menu.Header[1] != "what it does" {
			t.Errorf("menu header = %q, want the shared action header", menu.Header)
		}
		for _, it := range menu.Items {
			if len(it.Cells) != len(menu.Header) {
				t.Errorf("menu row %s has %d cells for %d columns", it.ID, len(it.Cells), len(menu.Header))
			}
		}
		if menu.Items[0].Cells[0] != "open bug" {
			t.Errorf("first row = %q, want open bug", menu.Items[0].Cells[0])
		}
	})

	t.Run("no way to open: the link is printed on stdout", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"}, pickAnswer{id: "open"})
		e.seedSearch(t)
		e.withBugURL(t)
		openURL = func(*App, string) error { return errNoOpener }
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if want := link + "\n"; e.stdout.String() != want {
			t.Errorf("stdout = %q, want %q", e.stdout, want)
		}
	})

	t.Run("another opener error says why and still prints the link", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"}, pickAnswer{id: "open"})
		e.seedSearch(t)
		e.withBugURL(t)
		openURL = func(*App, string) error { return errors.New("boom\x1b[31m") }
		if code := e.a.runSearch([]string{"--action"}); code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if got := e.stderr.String(); !strings.Contains(got, "rv search: cannot open the link: boom") || strings.Contains(got, "\x1b") {
			t.Errorf("stderr = %q", got)
		}
		if e.stdout.String() != link+"\n" {
			t.Errorf("stdout = %q, want the link", e.stdout)
		}
	})

	t.Run("requests leads to the old request pick and request menu", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"}, pickAnswer{id: "requests"}, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "url"})
		e.seedSearch(t)
		e.withBugURL(t)
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if len(e.asked) != 4 || !reflect.DeepEqual(idsOf(e.asked[2]), []string{"r:p72-fix"}) || !reflect.DeepEqual(idsOf(e.asked[3]), menuIDs) {
			t.Fatalf("asked %d times; third rows %v", len(e.asked), idsOf(e.asked[len(e.asked)-2]))
		}
		if got := e.stdout.String(); got != "https://rb.test/r/4567/\n" {
			t.Errorf("stdout = %q", got)
		}
	})

	t.Run("a bug without requests offers only open bug", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-2"}, pickAnswer{id: "open"})
		e.seedSearch(t)
		e.withBugURL(t)
		if err := e.store().AddBug(Bug{ID: "JIRA-2"}); err != nil {
			t.Fatal(err)
		}
		var opened []string
		openURL = func(_ *App, u string) error { opened = append(opened, u); return nil }
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if !reflect.DeepEqual(idsOf(e.asked[1]), []string{"open"}) || !reflect.DeepEqual(opened, []string{"https://jira.example/browse/JIRA-2"}) {
			t.Errorf("menu rows %v, opened %q", idsOf(e.asked[1]), opened)
		}
	})

	t.Run("cancelling the bug menu exits 130 with nothing printed or opened", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"}, pickAnswer{err: addonsdk.ErrCancelled})
		e.seedSearch(t)
		e.withBugURL(t)
		if code := e.a.runSearch([]string{"--action"}); code != 130 || e.stdout.Len() != 0 {
			t.Errorf("code = %d, stdout %q", code, e.stdout)
		}
	})

	t.Run("no template: the bug pick goes straight to the second pick", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"}, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "url"})
		e.seedSearch(t)
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if len(e.asked) != 3 || !reflect.DeepEqual(idsOf(e.asked[1]), []string{"r:p72-fix"}) {
			t.Errorf("asked %d times, second rows %v, want the Phase 4 flow", len(e.asked), idsOf(e.asked[1]))
		}
		if e.stderr.Len() != 0 {
			t.Errorf("stderr = %q, want empty", e.stderr)
		}
	})
}

// TestOpenURL: the default opener refuses anything but http(s), and starts the
// real opener only with xdg-open on PATH and a display.
func TestOpenURL(t *testing.T) {
	oldLook, oldStart := lookPath, startOpener
	t.Cleanup(func() { lookPath, startOpener = oldLook, oldStart })
	var started []string
	startOpener = func(u string) error { started = append(started, u); return nil }
	lookPath = func(string) (string, error) { return "/usr/bin/xdg-open", nil }
	env := func(m map[string]string) *App {
		return &App{Getenv: func(k string) string { return m[k] }}
	}
	// openURL may be replaced by another test's cleanup only; use the original.
	open := defaultOpenURL

	t.Run("a scheme that is not http or https is refused and nothing runs", func(t *testing.T) {
		started = nil
		for _, u := range []string{"file:///etc/passwd", "javascript:alert(1)", "ftp://x/y", "-x", "x/y", ""} {
			err := open(env(map[string]string{"DISPLAY": ":0"}), u)
			if err == nil || errors.Is(err, errNoOpener) {
				t.Errorf("open(%q) = %v, want a refusal that is not errNoOpener", u, err)
			}
		}
		if len(started) != 0 {
			t.Errorf("started %q, want nothing", started)
		}
	})

	t.Run("no DISPLAY or WAYLAND_DISPLAY is errNoOpener", func(t *testing.T) {
		started = nil
		if err := open(env(nil), "https://x/1"); !errors.Is(err, errNoOpener) {
			t.Errorf("err = %v, want errNoOpener", err)
		}
		if len(started) != 0 {
			t.Errorf("started %q", started)
		}
	})

	t.Run("xdg-open missing is errNoOpener", func(t *testing.T) {
		started = nil
		lookPath = func(string) (string, error) { return "", errors.New("not found") }
		defer func() { lookPath = func(string) (string, error) { return "/usr/bin/xdg-open", nil } }()
		if err := open(env(map[string]string{"DISPLAY": ":0"}), "https://x/1"); !errors.Is(err, errNoOpener) {
			t.Errorf("err = %v, want errNoOpener", err)
		}
		if len(started) != 0 {
			t.Errorf("started %q", started)
		}
	})

	t.Run("with a display and xdg-open the link is the one argument", func(t *testing.T) {
		for _, k := range []string{"DISPLAY", "WAYLAND_DISPLAY"} {
			started = nil
			if err := open(env(map[string]string{k: "x"}), "HTTPS://x.example/a%20b"); err != nil {
				t.Errorf("%s: err = %v", k, err)
			}
			if !reflect.DeepEqual(started, []string{"HTTPS://x.example/a%20b"}) {
				t.Errorf("%s: started %q", k, started)
			}
		}
	})
}

func readFileOrEmpty(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// menuIDs are the ids of the action menu's rows, in order.
var menuIDs = []string{"update", "url", "edit", "remove"}

func idsOf(req protocol.PickRequest) []string {
	var ids []string
	for _, it := range req.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

// confirmSpy replaces confirmTTY with an answer and remembers what was asked.
func confirmSpy(t *testing.T, answer bool, err error) *[]string {
	t.Helper()
	var asked []string
	old := confirmTTY
	t.Cleanup(func() { confirmTTY = old })
	confirmTTY = func(prompt string) (bool, error) {
		asked = append(asked, prompt)
		return answer, err
	}
	return &asked
}

// TestSearchAction: `search --action` follows the pick with a menu: update goes
// through the update verb with the alias, url prints only the review URL, edit
// opens the save form prefilled and saves what it returns, remove asks for a y on
// the terminal first. A bug is followed by a second pick over its requests. Every
// way out without finishing leaves the records as they were.
func TestSearchAction(t *testing.T) {
	menuTitle := "p72-fix (#4567 on https://rb.test)"

	t.Run("url prints only the review URL, under a menu titled with the request", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "url"})
		e.seedSearch(t)
		if code := e.a.runSearch([]string{"--action", "fix"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if got := e.stdout.String(); got != "https://rb.test/r/4567/\n" {
			t.Errorf("stdout = %q, want only the URL", got)
		}
		if len(e.asked) != 2 {
			t.Fatalf("the picker was asked %d times, want 2", len(e.asked))
		}
		if e.asked[0].Query != "fix" {
			t.Errorf("first query = %q, want fix (the flag is not part of it)", e.asked[0].Query)
		}
		menu := e.asked[1]
		if !reflect.DeepEqual(idsOf(menu), menuIDs) || menu.Title != menuTitle {
			t.Errorf("menu = %v titled %q, want %v titled %q", idsOf(menu), menu.Title, menuIDs, menuTitle)
		}
		for _, it := range menu.Items {
			if len(it.Cells) != len(menu.Header) {
				t.Errorf("menu row %s has %d cells for %d header columns", it.ID, len(it.Cells), len(menu.Header))
			}
		}
	})

	t.Run("remove with n changes nothing", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "remove"})
		e.seedSearch(t)
		before := readFileOrEmpty(e.records)
		asked := confirmSpy(t, false, nil)
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if want := []string{"remove alias p72-fix (review request 4567 on https://rb.test)? [y/N]"}; !reflect.DeepEqual(*asked, want) {
			t.Errorf("asked %q, want %q", *asked, want)
		}
		if readFileOrEmpty(e.records) != before {
			t.Error("the records changed after an n")
		}
		if !strings.Contains(e.stderr.String(), "nothing changed") || e.stdout.Len() != 0 {
			t.Errorf("stderr %q, stdout %q", e.stderr, e.stdout)
		}
	})

	t.Run("remove with y removes the alias and keeps the bug", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "remove"})
		e.seedSearch(t)
		confirmSpy(t, true, nil)
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		recs := e.loaded(t)
		if _, still := recs.byAlias("p72-fix"); still {
			t.Error("p72-fix is still recorded after y")
		}
		if _, ok := recs.byAlias("p73-ui"); !ok {
			t.Error("another alias was removed")
		}
		if _, ok := recs.bug("JIRA-1"); !ok {
			t.Error("the bug was removed with its request")
		}
		if !strings.Contains(e.stderr.String(), "removed alias p72-fix") {
			t.Errorf("stderr = %q", e.stderr)
		}
	})

	t.Run("remove without a terminal to confirm on removes nothing", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "remove"})
		e.seedSearch(t)
		before := readFileOrEmpty(e.records)
		confirmSpy(t, false, errors.New("no terminal"))
		if code := e.a.runSearch([]string{"--action"}); code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if readFileOrEmpty(e.records) != before || !strings.Contains(e.stderr.String(), "nothing changed") {
			t.Errorf("records changed: %v; stderr %q", readFileOrEmpty(e.records) != before, e.stderr)
		}
	})

	t.Run("edit offers the bugs most recently used first", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "edit"})
		e.seedSearch(t)
		for _, id := range []string{"JIRA-2", "JIRA-3"} {
			if err := e.store().AddBug(Bug{ID: id}); err != nil {
				t.Fatal(err)
			}
		}
		e.withTTY(t, func(*offerAnswer) error { return formrun.ErrFormCancelled })
		e.a.runSearch([]string{"--action"})
		if got, want := bugIDList(e.askedBugs), []string{"JIRA-1", "JIRA-3", "JIRA-2"}; !slices.Equal(got, want) {
			t.Errorf("the form was offered bugs %v, want %v", got, want)
		}
	})

	t.Run("edit asks the save form prefilled and saves a rename, new bug and note", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "edit"})
		e.seedSearch(t)
		e.withTTY(t, func(ans *offerAnswer) error {
			ans.Alias, ans.NewBug, ans.Note = "p72-login", "JIRA-9", "second try"
			return nil
		})
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if e.formCalls != 1 || e.title != "edit p72-fix" {
			t.Fatalf("form calls = %d, title %q, want 1 and %q", e.formCalls, e.title, "edit p72-fix")
		}
		if e.offerEnv.asked.Alias != "p72-fix" || !reflect.DeepEqual(e.offerEnv.asked.Bugs, []string{"JIRA-1"}) || e.offerEnv.asked.Note != "first try" {
			t.Errorf("prefill = %+v, want alias p72-fix, bugs [JIRA-1], note %q", e.offerEnv.asked, "first try")
		}
		if len(e.askedBugs) != 1 || e.askedBugs[0].ID != "JIRA-1" {
			t.Errorf("the form was offered bugs %v, want the recorded JIRA-1", e.askedBugs)
		}
		recs := e.loaded(t)
		if _, old := recs.byAlias("p72-fix"); old {
			t.Error("the old alias is still recorded")
		}
		q, ok := recs.byAlias("p72-login")
		if !ok || q.ID != 4567 || q.Server != "https://rb.test" || q.Note != "second try" || !reflect.DeepEqual(q.Bugs, []string{"JIRA-1", "JIRA-9"}) {
			t.Errorf("edited request = %+v (found %v)", q, ok)
		}
		if _, ok := recs.bug("JIRA-9"); !ok {
			t.Error("the new bug was not created")
		}
		if !strings.Contains(e.stderr.String(), "created bug JIRA-9") || !strings.Contains(e.stderr.String(), "updated review request alias p72-login") {
			t.Errorf("stderr = %q", e.stderr)
		}
	})

	t.Run("edit takes several new bugs in one field", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "edit"})
		e.seedSearch(t)
		e.withTTY(t, func(ans *offerAnswer) error { ans.NewBug = "N-1, N-2"; return nil })
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		recs := e.loaded(t)
		q, ok := recs.byAlias("p72-fix")
		if !ok || !reflect.DeepEqual(q.Bugs, []string{"JIRA-1", "N-1", "N-2"}) {
			t.Errorf("edited request = %+v (found %v), want it under JIRA-1, N-1, N-2", q, ok)
		}
		for _, id := range []string{"N-1", "N-2"} {
			if _, known := recs.bug(id); !known {
				t.Errorf("bug %s was not created", id)
			}
		}
	})

	t.Run("edit's form refuses another request's alias but accepts its own", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "edit"})
		e.seedSearch(t)
		var own, other bool
		e.withTTY(t, func(ans *offerAnswer) error {
			own, other = ans.Taken("p72-fix"), ans.Taken("p73-ui")
			return nil
		})
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if own || !other {
			t.Errorf("Taken(own) = %v, Taken(other) = %v, want false and true", own, other)
		}
	})

	t.Run("edit cancelled saves nothing and exits 130", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "edit"})
		e.seedSearch(t)
		before := readFileOrEmpty(e.records)
		e.withTTY(t, func(*offerAnswer) error { return formrun.ErrFormCancelled })
		if code := e.a.runSearch([]string{"--action"}); code != 130 {
			t.Fatalf("code = %d, want 130", code)
		}
		if readFileOrEmpty(e.records) != before {
			t.Error("the records changed after a cancelled edit")
		}
	})

	t.Run("edit to an alias that is taken is refused by the file and changes nothing", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "edit"})
		e.seedSearch(t)
		before := readFileOrEmpty(e.records)
		e.withTTY(t, func(ans *offerAnswer) error { ans.Alias = "p73-ui"; return nil })
		if code := e.a.runSearch([]string{"--action"}); code != 2 {
			t.Fatalf("code = %d, want 2", code)
		}
		if readFileOrEmpty(e.records) != before || !strings.Contains(e.stderr.String(), "search: review request alias p73-ui is already used") {
			t.Errorf("records changed: %v; stderr %q (want the refusal under search)", readFileOrEmpty(e.records) != before, e.stderr)
		}
	})

	t.Run("edit without a terminal says so and changes nothing", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "edit"})
		e.seedSearch(t)
		before := readFileOrEmpty(e.records)
		if code := e.a.runSearch([]string{"--action"}); code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if readFileOrEmpty(e.records) != before || !strings.Contains(e.stderr.String(), "search: editing needs a terminal") {
			t.Errorf("records changed: %v; stderr %q", readFileOrEmpty(e.records) != before, e.stderr)
		}
	})

	t.Run("update goes through the update verb with the alias", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		pickStub = nil
		var asked []protocol.PickRequest
		answers := []string{"r:p72-fix", "update"}
		pickStub = func(req protocol.PickRequest) (string, error) {
			asked = append(asked, req)
			id := answers[0]
			answers = answers[1:]
			return id, nil
		}
		t.Cleanup(func() { pickStub = nil })
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d: %s", code, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.a", "--repository=core", "-r", "4567"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})

	t.Run("menu update uses the held request, not a second resolution", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.a", profileOn("work", "https://rb.a"))
		e.seedReq(t, Request{Alias: "JIRA-1", Server: "https://rb.a", ID: 4700})
		e.seedReq(t, Request{Alias: "p90", Server: "https://rb.a", ID: 4701, Bugs: []string{"JIRA-1"}})
		asked := e.pickAnswers(t, pickAnswer{id: "r:JIRA-1"}, pickAnswer{id: "update"})
		if code := e.a.runSearch([]string{"--action", "JIRA-1"}); code != 0 {
			t.Fatalf("code = %d: %s", code, e.stderr)
		}
		if len(*asked) != 2 {
			t.Fatalf("the picker was asked %d times (%v), want 2 (search, menu)", len(*asked), *asked)
		}
		argv := e.argv(t)
		if got := argv[len(argv)-2:]; !slices.Equal(got, []string{"-r", "4700"}) {
			t.Errorf("argv = %q, want the held request 4700", argv)
		}
	})

	t.Run("update's refusal is the exit status", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"}, pickAnswer{id: "update"})
		e.seedSearch(t)
		if code := e.a.runSearch([]string{"--action"}); code != 2 {
			t.Fatalf("code = %d, want update's 2 (no profile applies)", code)
		}
		if !strings.Contains(e.stderr.String(), "p72-fix") {
			t.Errorf("stderr = %q, want update's refusal naming the alias", e.stderr)
		}
	})

	t.Run("a bug is followed by a second pick over its requests, then the menu", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"}, pickAnswer{id: "r:p74"}, pickAnswer{id: "url"})
		e.seedSearch(t)
		e.seed(t, Request{Alias: "p74", Server: "https://rb.test", ID: 4571, ServerSource: sourceProfile, Bugs: []string{"JIRA-1"}})
		if code := e.a.runSearch([]string{"--action"}); code != 0 {
			t.Fatalf("code = %d, stderr %q", code, e.stderr)
		}
		if len(e.asked) != 3 {
			t.Fatalf("the picker was asked %d times, want 3", len(e.asked))
		}
		if got, want := idsOf(e.asked[1]), []string{"r:p72-fix", "r:p74"}; !reflect.DeepEqual(got, want) {
			t.Errorf("second pick rows = %v, want %v", got, want)
		}
		if got := idsOf(e.asked[2]); !reflect.DeepEqual(got, menuIDs) || e.asked[2].Title != "p74 (#4571 on https://rb.test)" {
			t.Errorf("menu = %v titled %q", got, e.asked[2].Title)
		}
		if got := e.stdout.String(); got != "https://rb.test/r/4571/\n" {
			t.Errorf("stdout = %q", got)
		}
	})

	t.Run("a bug with no requests says so under --action too", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "b:JIRA-2"})
		e.seedSearch(t)
		if err := e.store().AddBug(Bug{ID: "JIRA-2"}); err != nil {
			t.Fatal(err)
		}
		if code := e.a.runSearch([]string{"--action"}); code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if !strings.Contains(e.stderr.String(), "bug JIRA-2 has no review requests") || len(e.asked) != 1 {
			t.Errorf("stderr %q, asked %d times", e.stderr, len(e.asked))
		}
	})

	t.Run("cancelling the menu or the second pick exits 130 with nothing printed", func(t *testing.T) {
		for name, answers := range map[string][]pickAnswer{
			"menu":        {{id: "r:p72-fix"}, {err: addonsdk.ErrCancelled}},
			"second pick": {{id: "b:JIRA-1"}, {err: addonsdk.ErrCancelled}},
		} {
			e := newSearchEnv(t, answers...)
			e.seedSearch(t)
			before := readFileOrEmpty(e.records)
			if code := e.a.runSearch([]string{"--action"}); code != 130 {
				t.Errorf("%s: code = %d, want 130", name, code)
			}
			if e.stdout.Len() != 0 || readFileOrEmpty(e.records) != before {
				t.Errorf("%s: stdout %q; records changed: %v", name, e.stdout, readFileOrEmpty(e.records) != before)
			}
		}
	})

	t.Run("without --action nothing is asked after the pick", func(t *testing.T) {
		e := newSearchEnv(t, pickAnswer{id: "r:p72-fix"})
		e.seedSearch(t)
		if code := e.a.runSearch(nil); code != 0 || len(e.asked) != 1 {
			t.Fatalf("code = %d, asked %d times", code, len(e.asked))
		}
	})
}

// TestSearchSections (D-12): search sends its candidates as two sections, review
// requests and bugs, each with its own header, and no top-level header or items;
// a picked r: or b: id still prints what it printed before.
func TestSearchSections(t *testing.T) {
	seed := func(t *testing.T, e *searchEnv) {
		t.Helper()
		if err := e.store().AddBug(Bug{ID: "JIRA-1", Title: "fix the login crash"}); err != nil {
			t.Fatal(err)
		}
		e.seed(t, Request{Alias: "p72-fix", Server: "https://rb.test", ID: 4567, ServerSource: sourceProfile, Bugs: []string{"JIRA-1"}})
		e.seed(t, Request{Alias: "p74", Server: "https://rb.test:8080", ID: 4571, ServerSource: sourceProfile, Bugs: []string{"JIRA-1"}})
		e.seed(t, Request{Alias: "p73-ui", Server: "https://rb.test", ID: 4570, ServerSource: sourceProfile})
	}
	e := newSearchEnv(t, pickAnswer{id: "r:p74"})
	seed(t, e)
	if code := e.a.runSearch([]string{"p7"}); code != 0 {
		t.Fatalf("code = %d, stderr %q", code, e.stderr)
	}
	if want := "p74\thttps://rb.test:8080\t4571\thttps://rb.test:8080/r/4571/\n"; e.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", e.stdout, want)
	}
	req := e.asked[0]
	if req.Header != nil || req.Items != nil {
		t.Errorf("top-level header %q and %d items, want none (sections replace them)", req.Header, len(req.Items))
	}
	if req.Title != "rv search" || req.Query != "p7" || req.Prompt != "> " {
		t.Errorf("title %q, query %q, prompt %q", req.Title, req.Query, req.Prompt)
	}
	if len(req.Sections) != 2 {
		t.Fatalf("%d sections, want 2", len(req.Sections))
	}
	rs, bs := req.Sections[0], req.Sections[1]
	if rs.Title != "review requests" || !reflect.DeepEqual(rs.Header, []string{"alias", "id", "server", "bugs"}) {
		t.Errorf("first section %q with header %q", rs.Title, rs.Header)
	}
	if bs.Title != "bugs" || !reflect.DeepEqual(bs.Header, []string{"bug", "requests", "title"}) {
		t.Errorf("second section %q with header %q", bs.Title, bs.Header)
	}
	if got := idsOf(protocol.PickRequest{Items: rs.Items}); !reflect.DeepEqual(got, []string{"r:p72-fix", "r:p74", "r:p73-ui"}) {
		t.Errorf("request ids = %v, want file order", got)
	}
	if !reflect.DeepEqual(rs.Items[1].Cells, []string{"p74", "#4571", "rb.test:8080", "JIRA-1"}) || rs.Items[2].Cells[3] != "unfiled" {
		t.Errorf("request cells = %q and %q", rs.Items[1].Cells, rs.Items[2].Cells)
	}
	if len(bs.Items) != 1 || bs.Items[0].ID != "b:JIRA-1" || !reflect.DeepEqual(bs.Items[0].Cells, []string{"JIRA-1", "2", "fix the login crash"}) {
		t.Errorf("bug rows = %+v, want b:JIRA-1 with cells [JIRA-1 2 fix the login crash]", bs.Items)
	}

	b := newSearchEnv(t, pickAnswer{id: "b:JIRA-1"})
	seed(t, b)
	if code := b.a.runSearch(nil); code != 0 {
		t.Fatalf("bug pick code = %d, stderr %q", code, b.stderr)
	}
	want := "bug:JIRA-1\tfix the login crash\n"
	if b.stdout.String() != want {
		t.Errorf("bug pick stdout = %q, want %q", b.stdout, want)
	}

	u := newSearchEnv(t, pickAnswer{id: "x:nope"})
	seed(t, u)
	if code := u.a.runSearch(nil); code != 1 || u.stdout.Len() != 0 || !strings.Contains(u.stderr.String(), "unknown choice") {
		t.Errorf("unknown answer: code %d, stdout %q, stderr %q", code, u.stdout, u.stderr)
	}
}

// TestSearchPrefixQuery (D-15): an alias: or bug: prefix on the first query word
// keeps only that kind's section, and the rest of the word joins the query; any
// other spelling is a plain query.
func TestSearchPrefixQuery(t *testing.T) {
	titles := func(req protocol.PickRequest) []string {
		var out []string
		for _, s := range req.Sections {
			out = append(out, s.Title)
		}
		return out
	}
	for _, tc := range []struct {
		args          []string
		titles        []string
		query, answer string
	}{
		{[]string{"bug:JIRA"}, []string{"bugs"}, "JIRA", "b:JIRA-1"},
		{[]string{"alias:p7", "fix"}, []string{"review requests"}, "p7 fix", "r:p72-fix"},
		{[]string{"bug:"}, []string{"bugs"}, "", "b:JIRA-1"},
		{[]string{"Bug:X"}, []string{"review requests", "bugs"}, "Bug:X", "r:p72-fix"},
		{[]string{"login", "bug:x"}, []string{"review requests", "bugs"}, "login bug:x", "r:p72-fix"},
	} {
		e := newSearchEnv(t, pickAnswer{id: tc.answer})
		e.seedSearch(t)
		if code := e.a.runSearch(tc.args); code != 0 {
			t.Errorf("%q: code = %d, stderr %q", tc.args, code, e.stderr)
			continue
		}
		req := e.asked[0]
		if got := titles(req); !slices.Equal(got, tc.titles) || req.Query != tc.query {
			t.Errorf("%q: sections %v query %q, want %v %q", tc.args, got, req.Query, tc.titles, tc.query)
		}
	}

	t.Run("a forced kind with nothing of that kind says so and exits 1", func(t *testing.T) {
		e := newSearchEnv(t)
		e.seed(t, Request{Alias: "p73-ui", Server: "https://rb.test", ID: 4570, ServerSource: sourceProfile})
		if code := e.a.runSearch([]string{"bug:x"}); code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if got := e.stderr.String(); got != "no bugs yet\n" || len(e.asked) != 0 {
			t.Errorf("stderr = %q, asked %d times", got, len(e.asked))
		}
	})
}

// TestBugLine (T-04.4-23): a bug's pick line is bug:<ID>, one tab and the title,
// both sanitised, so a hand-edited title can neither add a field nor reach the
// terminal as a control sequence.
func TestBugLine(t *testing.T) {
	got := bugLine(Bug{ID: "JIRA-1", Title: "login\tis\x1b[31m slow\n"})
	if strings.Count(got, "\t") != 1 || strings.ContainsAny(got, "\x1b\n") || !strings.HasPrefix(got, "bug:JIRA-1\t") {
		t.Errorf("bugLine = %q, want bug:JIRA-1, one tab and a plain title", got)
	}
}

// terminalStdout makes stdoutIsTerminal report a terminal for the test.
func terminalStdout(t *testing.T) {
	t.Helper()
	old := stdoutIsTerminal
	stdoutIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { stdoutIsTerminal = old })
}

// TestSearchTerminalBlock (D-17 amended 2026-11-30 for terminal stdout): when the
// add-on's stdout is a terminal a pick prints a labelled block instead of the
// machine line: a request's alias, request, bugs, url and (when set) note, a bug's
// ID, title, requests and (with bug_url) link, folded in so stderr stays empty.
// Every value is plain text, and every line but url and link fits 80 columns.
func TestSearchTerminalBlock(t *testing.T) {
	cases := []struct {
		name, pick string
		bugURL     bool
		want       string
	}{
		{"a request with a note", "r:p72-fix", false,
			"alias    p72-fix\nrequest  #4567 on rb.test\nbugs     JIRA-1\nurl      https://rb.test/r/4567/\nnote     first try\n"},
		{"a request without bugs or note", "r:p73-ui", false,
			"alias    p73-ui\nrequest  #4570 on rb.test\nbugs     unfiled\nurl      https://rb.test/r/4570/\n"},
		{"a bug with its link", "b:JIRA-1", true,
			"bug      JIRA-1\ntitle    login is slow\nrequests 1 (p72-fix)\nlink     https://jira.example/browse/JIRA-1\n"},
		{"a bug with no title, no requests and no link", "b:JIRA-2", false,
			"bug      JIRA-2\ntitle    (none)\nrequests none\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			terminalStdout(t)
			e := newSearchEnv(t, pickAnswer{id: c.pick})
			e.seedSearch(t)
			if err := e.store().AddBug(Bug{ID: "JIRA-2"}); err != nil {
				t.Fatal(err)
			}
			if c.bugURL {
				e.withBugURL(t)
			}
			if code := e.a.runSearch(nil); code != 0 {
				t.Fatalf("runSearch(nil) = %d, stderr %q", code, e.stderr)
			}
			if got := e.stdout.String(); got != c.want {
				t.Errorf("stdout = %q, want %q", got, c.want)
			}
			if e.stderr.Len() != 0 {
				t.Errorf("stderr = %q, want nothing", e.stderr)
			}
		})
	}
	t.Run("long values are cut at 80 columns; url is never cut", func(t *testing.T) {
		terminalStdout(t)
		e := newSearchEnv(t, pickAnswer{id: "r:long"}, pickAnswer{id: "b:BAD-1"})
		server := "https://" + strings.Repeat("h", 90) + ".test"
		if err := e.store().AddBug(Bug{ID: "BAD-1", Title: "red " + strings.Repeat("t", 200)}); err != nil {
			t.Fatal(err)
		}
		e.seed(t, Request{Alias: "long", Server: server, ID: 9, ServerSource: sourceFlag, Bugs: []string{"BAD-1"}, Note: strings.Repeat("n", 200)})
		for range 2 {
			if code := e.a.runSearch(nil); code != 0 {
				t.Fatalf("runSearch = %d, stderr %q", code, e.stderr)
			}
		}
		out := e.stdout.String()
		checkBlock(t, out, 3)
		if want := "url      " + server + "/r/9/\n"; !strings.Contains(out, want) {
			t.Errorf("stdout lacks the whole url line %q:\n%s", want, out)
		}
	})
	t.Run("escape sequences never reach the block", func(t *testing.T) {
		// Loading refuses control characters in records; the block sanitises anyway.
		esc := "\x1b[31m"
		q := Request{Alias: "a" + esc, Server: "https://rb.test", ID: 1, Bugs: []string{"B" + esc}, Note: esc + strings.Repeat("n", 200)}
		b := Bug{ID: "B-1", Title: esc + "red " + strings.Repeat("t", 200)}
		out := requestBlock(q) + bugBlock(b, []Request{q}, "https://jira.example/browse/B-1"+esc)
		if strings.ContainsRune(out, 0x1b) {
			t.Errorf("the block holds an ESC byte: %q", out)
		}
		checkBlock(t, out, 2)
	})
}

// checkBlock fails when a line of out other than url and link is wider than 80
// columns, or fewer than cuts lines end in "…".
func checkBlock(t *testing.T, out string, cuts int) {
	t.Helper()
	cut := 0
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if strings.HasPrefix(line, "url ") || strings.HasPrefix(line, "link ") {
			continue
		}
		if w := ansi.StringWidth(line); w > 80 {
			t.Errorf("line is %d columns, want at most 80: %q", w, line)
		}
		if strings.HasSuffix(line, "…") {
			cut++
		}
	}
	if cut < cuts {
		t.Errorf("%d lines end in …, want at least %d:\n%s", cut, cuts, out)
	}
}

// TestStdoutIsTerminal: the default check reports a terminal only for an *os.File
// that is one; a buffer and a pipe are not, so the machine line is the fail-safe.
func TestStdoutIsTerminal(t *testing.T) {
	if writerIsTerminal(&bytes.Buffer{}) {
		t.Error("a bytes.Buffer is reported as a terminal")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if writerIsTerminal(w) {
		t.Error("the write end of a pipe is reported as a terminal")
	}
}

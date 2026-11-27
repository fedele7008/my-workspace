package rbtaddon

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
)

// TestBugLinks: bug show and bug ls print the tracker link only when a template
// applies; with none there is no link column.
func TestBugLinks(t *testing.T) {
	seed := func(t *testing.T, e *recEnv) {
		t.Helper()
		e.must(t, "bug", "add", "JIRA-1", "--title", "login is slow")
		e.must(t, "bug", "add", "JIRA-22")
		e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1")
	}

	t.Run("no template: no link column, nothing on stderr", func(t *testing.T) {
		e := newRecEnv(t)
		seed(t, e)
		e.must(t, "bug", "ls")
		if want := "bug      requests  title\nJIRA-1   1         login is slow\nJIRA-22  0\n"; e.out.String() != want || e.errb.Len() != 0 {
			t.Errorf("bug ls = %q (stderr %q), want %q", e.out, e.errb, want)
		}
		e.must(t, "bug", "show", "JIRA-1")
		if want := "alias    id     server                  bugs\np72-fix  #4567  https://rb.example.com  JIRA-1\n"; e.out.String() != want || e.errb.Len() != 0 {
			t.Errorf("bug show = %q (stderr %q), want %q", e.out, e.errb, want)
		}
		e.must(t, "bug", "show", "JIRA-22")
		if want := "no review requests under bug JIRA-22\n"; e.out.String() != want {
			t.Errorf("bug show of an empty bug = %q, want %q", e.out, want)
		}
	})

	t.Run("with a template: show ends with the link, ls lines end with it", func(t *testing.T) {
		e := newRecEnv(t)
		seed(t, e)
		e.must(t, "profile", "edit", "work", "--bug-url", jiraTmpl)
		e.must(t, "bug", "show", "JIRA-1")
		lines := strings.Split(strings.TrimRight(e.out.String(), "\n"), "\n")
		if got, want := lines[len(lines)-1], "link: https://jira.example/browse/JIRA-1"; got != want {
			t.Errorf("last line of bug show = %q, want %q (full %q)", got, want, e.out)
		}
		e.must(t, "bug", "show", "JIRA-22")
		if want := "no review requests under bug JIRA-22\nlink: https://jira.example/browse/JIRA-22\n"; e.out.String() != want {
			t.Errorf("empty bug show = %q, want %q", e.out, want)
		}
		e.must(t, "bug", "ls")
		want := "bug      requests  title          link\n" +
			"JIRA-1   1         login is slow  https://jira.example/browse/JIRA-1\n" +
			"JIRA-22  0                        https://jira.example/browse/JIRA-22\n"
		if e.out.String() != want {
			t.Errorf("bug ls = %q, want %q", e.out, want)
		}
		if e.errb.Len() != 0 {
			t.Errorf("stderr = %q, want empty", e.errb)
		}
	})

	t.Run("a bug whose stored profile has no template gets an empty link cell", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "profile", "add", "plain", "--server", "https://rb2.example.com")
		e.must(t, "profile", "edit", "work", "--bug-url", jiraTmpl)
		if err := e.store.AddBug(Bug{ID: "N-1", Profile: "plain"}); err != nil {
			t.Fatal(err)
		}
		if err := e.store.AddBug(Bug{ID: "N-2"}); err != nil {
			t.Fatal(err)
		}
		e.must(t, "bug", "ls")
		if want := "bug  requests  title  link\nN-1  0\nN-2  0                https://jira.example/browse/N-2\n"; e.out.String() != want {
			t.Errorf("bug ls = %q, want %q (N-1 has an empty link cell, N-2 uses the active profile)", e.out, want)
		}
		e.must(t, "bug", "show", "N-1")
		if want := "no review requests under bug N-1\n"; e.out.String() != want {
			t.Errorf("bug show N-1 = %q, want %q", e.out, want)
		}
	})
}

// bugFormCall is what the stubbed bug add form was asked.
type bugFormCall struct {
	title string
	reqs  []Request
	asked bugAddAnswer
}

// stubBugAddForm makes a terminal available and the bug add form answer with fill
// (nil answers like Enter on what was asked), remembering each call.
func stubBugAddForm(t *testing.T, fill func(*bugAddAnswer) error) *[]bugFormCall {
	t.Helper()
	withTerminal(t)
	var calls []bugFormCall
	old := runBugAddForm
	t.Cleanup(func() { runBugAddForm = old })
	runBugAddForm = func(_ *os.File, title string, reqs []Request, a *bugAddAnswer) error {
		calls = append(calls, bugFormCall{title: title, reqs: slices.Clone(reqs), asked: *a})
		if fill != nil {
			return fill(a)
		}
		return nil
	}
	return &calls
}

// seedBugAdd records p72-fix (4567 under JIRA-1) and p73-ui (4570, unfiled).
func seedBugAdd(t *testing.T, e *recEnv) {
	t.Helper()
	e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1")
	e.must(t, "alias", "add", "4570", "p73-ui")
}

// TestBugAddForm (D-06, D-09, D-02, D-03): `bug add` with no ID on a terminal asks
// for the ID, title and note and offers the saved requests to file the bug under
// (several picks allowed); the answer is saved in one edit. Flags given skip their
// fields, an ID typed keeps today's path, and without a terminal a missing ID is
// still the usage error.
func TestBugAddForm(t *testing.T) {
	aliases := func(reqs []Request) []string {
		out := make([]string, len(reqs))
		for i, q := range reqs {
			out[i] = q.Alias
		}
		return out
	}

	t.Run("asks the bug, offers the requests and files it under the ticked one", func(t *testing.T) {
		e := newRecEnv(t)
		seedBugAdd(t, e)
		calls := stubBugAddForm(t, func(a *bugAddAnswer) error {
			a.ID, a.Title, a.Note, a.Under = "B-9", "login is slow", "q3", []string{"p72-fix"}
			return nil
		})
		e.must(t, "bug", "add")
		if len(*calls) != 1 {
			t.Fatalf("form calls = %d, want 1", len(*calls))
		}
		c := (*calls)[0]
		if !c.asked.AskID || !c.asked.AskTitle || !c.asked.AskNote {
			t.Errorf("asked %+v, want the ID, title and note asked", c.asked)
		}
		if got := aliases(c.reqs); !slices.Equal(got, []string{"p72-fix", "p73-ui"}) {
			t.Errorf("offered requests %v, want [p72-fix p73-ui] in file order", got)
		}
		if want := "added bug B-9 (filed: p72-fix)\n"; e.errb.String() != want {
			t.Errorf("stderr = %q, want %q", e.errb, want)
		}
		recs := mustLoad(t, e.store)
		if b, ok := recs.bug("B-9"); !ok || b.Title != "login is slow" || b.Note != "q3" {
			t.Errorf("bug B-9 = %+v (found %v)", b, ok)
		}
		if q, _ := recs.byAlias("p72-fix"); !slices.Equal(q.Bugs, []string{"JIRA-1", "B-9"}) {
			t.Errorf("p72-fix bugs = %v, want [JIRA-1 B-9]", q.Bugs)
		}
		if q, _ := recs.byAlias("p73-ui"); len(q.Bugs) != 0 {
			t.Errorf("p73-ui bugs = %v, want none", q.Bugs)
		}
	})

	t.Run("several ticks file the bug under each, with a bug: prefix stripped", func(t *testing.T) {
		e := newRecEnv(t)
		seedBugAdd(t, e)
		stubBugAddForm(t, func(a *bugAddAnswer) error {
			a.ID, a.Under = " bug:B-9 ", []string{"p72-fix", "p73-ui"}
			return nil
		})
		e.must(t, "bug", "add")
		if want := "added bug B-9 (filed: p72-fix, p73-ui)\n"; e.errb.String() != want {
			t.Errorf("stderr = %q, want %q", e.errb, want)
		}
		if got := mustLoad(t, e.store).under("B-9"); len(got) != 2 {
			t.Errorf("requests under B-9 = %v, want both", got)
		}
	})

	t.Run("zero ticks saves the bug unfiled", func(t *testing.T) {
		e := newRecEnv(t)
		seedBugAdd(t, e)
		stubBugAddForm(t, func(a *bugAddAnswer) error { a.ID = "B-9"; return nil })
		e.must(t, "bug", "add")
		if want := "added bug B-9\n"; e.errb.String() != want {
			t.Errorf("stderr = %q, want %q", e.errb, want)
		}
		recs := mustLoad(t, e.store)
		if _, ok := recs.bug("B-9"); !ok || len(recs.under("B-9")) != 0 {
			t.Errorf("B-9 found %v, under %v; want recorded and unfiled", ok, recs.under("B-9"))
		}
	})

	t.Run("with no saved requests nothing is offered", func(t *testing.T) {
		e := newRecEnv(t)
		calls := stubBugAddForm(t, func(a *bugAddAnswer) error { a.ID = "B-9"; return nil })
		e.must(t, "bug", "add")
		if len(*calls) != 1 || len((*calls)[0].reqs) != 0 {
			t.Errorf("calls %+v, want one with no requests", *calls)
		}
	})

	t.Run("a flag given skips its field", func(t *testing.T) {
		e := newRecEnv(t)
		seedBugAdd(t, e)
		calls := stubBugAddForm(t, func(a *bugAddAnswer) error {
			if a.Title != "T" {
				t.Errorf("the form got title %q, want the flag's T", a.Title)
			}
			a.ID, a.Note = "B-9", "typed note"
			return nil
		})
		e.must(t, "bug", "add", "--title", "T")
		if c := (*calls)[0].asked; !c.AskID || c.AskTitle || !c.AskNote {
			t.Errorf("asked %+v, want the title not asked", c)
		}
		if b, _ := mustLoad(t, e.store).bug("B-9"); b.Title != "T" || b.Note != "typed note" {
			t.Errorf("bug = %+v, want title T and the typed note", b)
		}
		calls = stubBugAddForm(t, func(a *bugAddAnswer) error { a.ID = "B-10"; return nil })
		e.must(t, "bug", "add", "--note", "", "--title", "U")
		if c := (*calls)[0].asked; c.AskTitle || c.AskNote {
			t.Errorf("asked %+v, want neither title nor note asked", c)
		}
	})

	t.Run("an ID the form should have refused is refused and nothing is written", func(t *testing.T) {
		e := newRecEnv(t)
		seedBugAdd(t, e)
		stubBugAddForm(t, func(a *bugAddAnswer) error { a.ID = "-x"; return nil })
		before := recRead(t, e.store)
		if rc := e.run("bug", "add"); rc != 2 {
			t.Errorf("rc = %d, want 2", rc)
		}
		if recRead(t, e.store) != before {
			t.Error("the file changed")
		}
	})

	t.Run("cancel exits 130 and writes nothing", func(t *testing.T) {
		e := newRecEnv(t)
		seedBugAdd(t, e)
		stubBugAddForm(t, func(a *bugAddAnswer) error { a.ID = "B-9"; return formrun.ErrFormCancelled })
		before := recRead(t, e.store)
		if rc := e.run("bug", "add"); rc != 130 {
			t.Errorf("rc = %d, want 130", rc)
		}
		if recRead(t, e.store) != before || !strings.Contains(e.errb.String(), "nothing saved") {
			t.Errorf("file changed %v, stderr %q; want nothing saved", recRead(t, e.store) != before, e.errb)
		}
	})

	t.Run("a bug ID equal to an alias warns", func(t *testing.T) {
		e := newRecEnv(t)
		seedBugAdd(t, e)
		stubBugAddForm(t, func(a *bugAddAnswer) error { a.ID = "p73-ui"; return nil })
		e.must(t, "bug", "add")
		if !strings.Contains(e.errb.String(), "p73-ui is also an alias; use bug:p73-ui to mean the bug") {
			t.Errorf("stderr = %q, want the clash warning", e.errb)
		}
	})

	t.Run("bug add with an ID never opens the form", func(t *testing.T) {
		e := newRecEnv(t)
		calls := stubBugAddForm(t, nil)
		e.must(t, "bug", "add", "B-1", "--title", "x")
		if len(*calls) != 0 {
			t.Errorf("the form opened %d times", len(*calls))
		}
		if want := "added bug B-1\n"; e.errb.String() != want {
			t.Errorf("stderr = %q, want %q", e.errb, want)
		}
	})

	t.Run("without a terminal a missing ID is the usage error", func(t *testing.T) {
		e := newRecEnv(t)
		old := runBugAddForm
		t.Cleanup(func() { runBugAddForm = old })
		runBugAddForm = func(*os.File, string, []Request, *bugAddAnswer) error {
			t.Error("the form opened without a terminal")
			return nil
		}
		if rc := e.run("bug", "add"); rc != 2 {
			t.Errorf("rc = %d, want 2", rc)
		}
		if !strings.Contains(e.errb.String(), "missing <id>") || !strings.Contains(e.errb.String(), "usage: review bug add [<id>]") {
			t.Errorf("stderr = %q, want the missing-argument usage error", e.errb)
		}
	})

	t.Run("the ID field refuses what newBugID refuses; title and note keep their checks", func(t *testing.T) {
		a := &bugAddAnswer{AskID: true, AskTitle: true, AskNote: true}
		set := bugAddFields(nil, a)
		if len(set.fields) != 3 || set.reqList != nil {
			t.Fatalf("fields = %d (list %v), want ID, title, note and no list", len(set.fields), set.reqList != nil)
		}
		for _, bad := range []string{"", " ", "bug:", "-x", "alias:x", "bug:bug:x", "a\tb"} {
			a.ID = bad
			if err := set.checks[0](); err == nil {
				t.Errorf("ID %q passed the check", bad)
			}
		}
		for _, good := range []string{"B-9", "bug:B-9", " JIRA-1 "} {
			a.ID = good
			if err := set.checks[0](); err != nil {
				t.Errorf("ID %q refused: %v", good, err)
			}
		}
		a.Title, a.Note = "a\x1bb", "c\nd"
		if set.checks[1]() == nil || set.checks[2]() == nil {
			t.Error("a control character in the title or note passed")
		}
	})

	t.Run("only the asked fields are drawn", func(t *testing.T) {
		set := bugAddFields(nil, &bugAddAnswer{AskID: true})
		if len(set.fields) != 1 {
			t.Errorf("fields = %d, want only the ID", len(set.fields))
		}
	})

	t.Run("the request list has the shared list hint, no filter and several picks", func(t *testing.T) {
		a := &bugAddAnswer{AskID: true, AskTitle: true, AskNote: true}
		reqs := []Request{
			{Alias: "p72-fix", ID: 4567, Bugs: []string{"JIRA-1"}},
			{Alias: "p73-ui", ID: 4570},
		}
		set := bugAddFields(reqs, a)
		if set.reqList == nil || !slices.Equal(set.list, []bool{false, false, false, true}) {
			t.Fatalf("list flags %v (list %v), want the request list last", set.list, set.reqList != nil)
		}
		// C-WR-03: the list is the last field, so its hint has no next field.
		if got, want := helpTexts(set.reqList.KeyBinds()), helpTexts(formrun.ListKeys(4, 3)); !slices.Equal(got, want) || slices.Contains(got, "tab/ctrl+j next field") {
			t.Errorf("KeyBinds = %q, want %q", got, want)
		}
		if want := []string{"p72-fix  #4567  JIRA-1", "p73-ui   #4570  unfiled"}; !slices.Equal(set.labels, want) {
			t.Errorf("labels = %q, want %q", set.labels, want)
		}
		huh.NewForm(huh.NewGroup(set.fields...)).Init()
		set.reqList.Focus()
		set.reqList.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		set.reqList.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		set.reqList.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		set.reqList.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		if !slices.Equal(a.Under, []string{"p72-fix", "p73-ui"}) {
			t.Errorf("ticks = %v, want both requests (several picks, no / filter)", a.Under)
		}
	})
}

package rbtaddon

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// stubPicks makes the picker answer in turn and returns the requests it was
// asked; asking more often than there are answers is a test failure.
func stubPicks(t *testing.T, answers ...pickAnswer) *[]protocol.PickRequest {
	t.Helper()
	var asked []protocol.PickRequest
	old := pickStub
	t.Cleanup(func() { pickStub = old })
	pickStub = func(req protocol.PickRequest) (string, error) {
		asked = append(asked, req)
		if len(answers) == 0 {
			t.Errorf("the picker was asked %d times, want fewer (%q)", len(asked), req.Title)
			return "", addonsdk.ErrCancelled
		}
		a := answers[0]
		answers = answers[1:]
		return a.id, a.err
	}
	return &asked
}

// withTerminal makes openTTY succeed (on /dev/null), so the code under test sees a
// terminal; the real one is never opened.
func withTerminal(t *testing.T) {
	t.Helper()
	old := openTTY
	t.Cleanup(func() { openTTY = old })
	openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
}

// TestParseKindPrefix (D-15, Pitfall 12): exactly one leading lower-case alias: or
// bug: is a kind; anything else is part of the name.
func TestParseKindPrefix(t *testing.T) {
	for _, tc := range []struct{ in, rest, kind string }{
		{"alias:p72", "p72", kindAlias},
		{"bug:JIRA-1", "JIRA-1", kindBug},
		{"bug:bug:X", "bug:X", kindBug},
		{"alias:", "", kindAlias},
		{"JIRA:1", "JIRA:1", ""},
		{"Bug:X", "Bug:X", ""},
		{"ALIAS:x", "ALIAS:x", ""},
		{"bugX", "bugX", ""},
		{"p72-fix", "p72-fix", ""},
	} {
		rest, kind := parseKindPrefix(tc.in)
		if rest != tc.rest || kind != tc.kind {
			t.Errorf("parseKindPrefix(%q) = (%q, %q), want (%q, %q)", tc.in, rest, kind, tc.rest, tc.kind)
		}
	}
	if aliasPrefix != kindAlias+":" || bugPrefix != kindBug+":" {
		t.Errorf("completion prefixes %q/%q differ from the kinds %q/%q", aliasPrefix, bugPrefix, kindAlias, kindBug)
	}
}

// TestNameArg: a typed name is reduced to its alias (a whole search line) and then
// to its kind; a prefix of a kind the command does not take is an error naming
// both.
func TestNameArg(t *testing.T) {
	a := newRecEnv(t).a
	_, _, err := a.nameArg("bug show", "alias:x", kindBug)
	if err == nil || !strings.Contains(err.Error(), "takes a bug ID") || !strings.Contains(err.Error(), "alias:x names an alias") {
		t.Errorf("bug show alias:x: err = %v, want the wrong-kind error naming both", err)
	}
	_, _, err = a.nameArg("alias rm", "bug:JIRA-1", kindAlias)
	if err == nil || !strings.Contains(err.Error(), "takes an alias") || !strings.Contains(err.Error(), "bug:JIRA-1 names a bug") {
		t.Errorf("alias rm bug:JIRA-1: err = %v, want the wrong-kind error naming both", err)
	}
	for _, tc := range []struct {
		arg, name, kind string
		accept          []string
	}{
		{"p72-fix\thttps://rb.test\t4567\thttps://rb.test/r/4567/", "p72-fix", "", []string{kindAlias}},
		{"bug:JIRA-1\tfix it", "JIRA-1", kindBug, []string{kindBug}},
		{"alias:p72-fix", "p72-fix", kindAlias, []string{kindAlias}},
		{"JIRA-1", "JIRA-1", "", []string{kindBug}},
		{"bug:bug:X", "bug:X", kindBug, []string{kindBug}},
		{"alias:x", "x", kindAlias, []string{kindAlias, kindBug}},
	} {
		name, kind, err := a.nameArg("v", tc.arg, tc.accept...)
		if err != nil || name != tc.name || kind != tc.kind {
			t.Errorf("nameArg(%q) = (%q, %q, %v), want (%q, %q, nil)", tc.arg, name, kind, err, tc.name, tc.kind)
		}
	}
}

// threeCands is a flat spec over three aliases.
func threeCands() pickSpec {
	var cs []candidate
	for _, q := range []Request{
		{Alias: "p72-fix", ID: 4567, Server: "https://rb.test"},
		{Alias: "p72-more", ID: 4568, Server: "https://rb.test"},
		{Alias: "loose", ID: 4569, Server: "https://rb.test"},
	} {
		cs = append(cs, candidate{ID: "r:" + q.Alias, Key: q.Alias, Kind: kindAlias, Row: requestRow(q)})
	}
	return pickSpec{
		Verb: "alias rm", Title: "review alias rm: which alias?", Noun: "review request alias",
		Header: requestSectionHeader, Cands: cs, Empty: "no review request aliases yet; see review alias add",
	}
}

func exactIn(sp pickSpec) func(string) (candidate, bool) {
	return func(s string) (candidate, bool) {
		for _, c := range sp.Cands {
			if c.Key == s {
				return c, true
			}
		}
		return candidate{}, false
	}
}

// TestResolveName (D-04, T-04.4-14): an exact name runs without a picker; a missing
// or unmatched one opens it, pre-filtered with what was typed; the answer is mapped
// back through the candidates and anything else is refused.
func TestResolveName(t *testing.T) {
	t.Run("exact runs without a picker", func(t *testing.T) {
		e := newRecEnv(t)
		asked := stubPicks(t)
		sp := threeCands()
		c, picked, code, ok := e.a.resolveName(sp, "p72-more", exactIn(sp))
		if !ok || picked || code != 0 || c.Key != "p72-more" || len(*asked) != 0 {
			t.Errorf("got (%+v, %v, %d, %v), %d picks; want p72-more, typed, no picker", c, picked, code, ok, len(*asked))
		}
	})
	t.Run("missing opens the picker over everything", func(t *testing.T) {
		e := newRecEnv(t)
		asked := stubPicks(t, pickAnswer{id: "r:loose"})
		sp := threeCands()
		c, picked, code, ok := e.a.resolveName(sp, "", exactIn(sp))
		if !ok || !picked || code != 0 || c.Key != "loose" || c.Kind != kindAlias {
			t.Fatalf("got (%+v, %v, %d, %v), want loose picked", c, picked, code, ok)
		}
		if len(*asked) != 1 {
			t.Fatalf("picker asked %d times, want 1", len(*asked))
		}
		req := (*asked)[0]
		if req.Query != "" || len(req.Items) != 3 || !slices.Equal(req.Header, requestSectionHeader) || len(req.Sections) != 0 {
			t.Errorf("request = %+v, want a flat request over all three with no query", req)
		}
		if req.Title != sp.Title || req.Prompt != "> " {
			t.Errorf("title %q prompt %q, want %q and \"> \"", req.Title, req.Prompt, sp.Title)
		}
	})
	t.Run("an unmatched name pre-filters the picker", func(t *testing.T) {
		e := newRecEnv(t)
		asked := stubPicks(t, pickAnswer{id: "r:p72-fix"})
		sp := threeCands()
		c, picked, _, ok := e.a.resolveName(sp, "p72", exactIn(sp))
		if !ok || !picked || c.Key != "p72-fix" {
			t.Fatalf("got (%+v, %v, %v), want p72-fix picked", c, picked, ok)
		}
		if (*asked)[0].Query != "p72" {
			t.Errorf("query = %q, want p72", (*asked)[0].Query)
		}
		if !strings.Contains(e.errb.String(), "no review request alias p72") {
			t.Errorf("stderr = %q, want the line that p72 is no alias", e.errb)
		}
	})
	t.Run("an answer outside the candidates is refused", func(t *testing.T) {
		e := newRecEnv(t)
		stubPicks(t, pickAnswer{id: "r:../evil"})
		sp := threeCands()
		_, _, code, ok := e.a.resolveName(sp, "", exactIn(sp))
		if ok || code != 1 || !strings.Contains(e.errb.String(), "the picker returned an unknown choice") {
			t.Errorf("code %d ok %v stderr %q, want exit 1 and the unknown-choice line", code, ok, e.errb)
		}
	})
	t.Run("no terminal is 75, a cancel 130", func(t *testing.T) {
		for _, tc := range []struct {
			err  error
			code int
		}{{addonsdk.ErrNoTTY, 75}, {addonsdk.ErrCancelled, 130}, {errors.New("boom"), 1}} {
			e := newRecEnv(t)
			stubPicks(t, pickAnswer{err: tc.err})
			sp := threeCands()
			if _, _, code, ok := e.a.resolveName(sp, "nope", exactIn(sp)); ok || code != tc.code {
				t.Errorf("%v: code %d ok %v, want %d", tc.err, code, ok, tc.code)
			}
		}
	})
	t.Run("no candidates prints the hint and exits 1", func(t *testing.T) {
		e := newRecEnv(t)
		asked := stubPicks(t)
		sp := threeCands()
		sp.Cands = nil
		if _, _, code, ok := e.a.resolveName(sp, "", exactIn(sp)); ok || code != 1 {
			t.Errorf("code %d ok %v, want 1", code, ok)
		}
		if !strings.Contains(e.errb.String(), "no review request aliases yet; see review alias add") || len(*asked) != 0 {
			t.Errorf("stderr %q, %d picks; want the hint and no picker", e.errb, len(*asked))
		}
	})
	t.Run("a sectioned spec sends its sections", func(t *testing.T) {
		e := newRecEnv(t)
		asked := stubPicks(t, pickAnswer{id: "b:JIRA-1"})
		sp := threeCands()
		bug := candidate{ID: "b:JIRA-1", Key: "JIRA-1", Kind: kindBug, Row: protocol.PickItem{ID: "b:JIRA-1", Cells: []string{"JIRA-1", "0", ""}, Search: []string{"JIRA-1"}}}
		var reqRows []protocol.PickItem
		for _, c := range sp.Cands {
			reqRows = append(reqRows, c.Row)
		}
		sp.Cands = append(sp.Cands, bug)
		sp.Header = nil
		sp.Sections = []protocol.PickSection{
			{Title: "review requests", Header: requestSectionHeader, Items: reqRows},
			{Title: "bugs", Header: bugSectionHeader, Items: []protocol.PickItem{bug.Row}},
		}
		c, _, _, ok := e.a.resolveName(sp, "", exactIn(sp))
		if !ok || c.Kind != kindBug || c.Key != "JIRA-1" {
			t.Fatalf("got (%+v, %v), want bug JIRA-1", c, ok)
		}
		req := (*asked)[0]
		if len(req.Sections) != 2 || len(req.Items) != 0 || len(req.Header) != 0 {
			t.Errorf("request = %+v, want two sections and no flat rows", req)
		}
	})
}

// TestConfirmRemove (D-08, T-04.4-13): on a terminal only a yes removes, and an
// error asking is a no; without a terminal a typed name removes as before, a
// picked one never.
func TestConfirmRemove(t *testing.T) {
	t.Run("terminal and yes proceeds", func(t *testing.T) {
		e := newRecEnv(t)
		withTerminal(t)
		asked := confirmSpy(t, true, nil)
		ok, code := e.a.confirmRemove("remove alias x? [y/N]", false)
		if !ok || code != 0 || len(*asked) != 1 || (*asked)[0] != "remove alias x? [y/N]" {
			t.Errorf("got (%v, %d), asked %q; want proceed after one question", ok, code, *asked)
		}
	})
	t.Run("terminal and no keeps everything", func(t *testing.T) {
		e := newRecEnv(t)
		withTerminal(t)
		confirmSpy(t, false, nil)
		ok, code := e.a.confirmRemove("remove alias x? [y/N]", true)
		if ok || code != 0 || !strings.Contains(e.errb.String(), "nothing removed") {
			t.Errorf("got (%v, %d), stderr %q; want (false, 0) and nothing removed", ok, code, e.errb)
		}
	})
	t.Run("an error asking is a no", func(t *testing.T) {
		e := newRecEnv(t)
		withTerminal(t)
		confirmSpy(t, true, errors.New("read /dev/tty: input/output error"))
		ok, code := e.a.confirmRemove("remove alias x? [y/N]", false)
		if ok || code != 0 || !strings.Contains(e.errb.String(), "nothing removed") {
			t.Errorf("got (%v, %d), stderr %q; want (false, 0) and nothing removed", ok, code, e.errb)
		}
	})
	t.Run("no terminal and a typed name removes without asking", func(t *testing.T) {
		e := newRecEnv(t)
		asked := confirmSpy(t, false, nil)
		ok, code := e.a.confirmRemove("remove alias x? [y/N]", false)
		if !ok || code != 0 || len(*asked) != 0 {
			t.Errorf("got (%v, %d), asked %q; want proceed without a question", ok, code, *asked)
		}
	})
	t.Run("no terminal and a picked name is 75", func(t *testing.T) {
		e := newRecEnv(t)
		asked := confirmSpy(t, true, nil)
		ok, code := e.a.confirmRemove("remove alias x? [y/N]", true)
		if ok || code != 75 || len(*asked) != 0 {
			t.Errorf("got (%v, %d), asked %q; want (false, 75) without a question", ok, code, *asked)
		}
	})
}

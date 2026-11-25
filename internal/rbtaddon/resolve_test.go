package rbtaddon

import (
	"errors"
	"strings"
	"testing"
)

// repoAnswer is what a stub core says repo.resolve found: the repo p72 (alias),
// p73, or none.
const (
	inP72    = `{"found":true,"profile":{"alias":"p72","dir":"prod-7.2"}}`
	inP73    = `{"found":true,"profile":{"alias":"p73","dir":"prod-7.3"}}`
	inNoRepo = `{"found":false}`
)

// linkEnv is an rbt call made in the repo the stub core names: profiles a (the
// default), b, c and d, and the links given.
func linkEnv(t *testing.T, env map[string]string, core string, links ...Link) *cmdEnv {
	t.Helper()
	e := newCmdEnv(t, "rbt", env, named("a"), named("b"), named("c"), named("d"))
	e.a.Ctx.Core = core
	for _, l := range links {
		if _, err := e.store.AddLink(l.Repo, l.Profile); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// TestSelectProfileLinks (D-11, D-12, D-13, D-14): the repo-link level sits between
// this terminal and the default; an exact link beats a pattern; two patterns with
// no exact link refuse (exit 2); a link to a profile that is gone refuses; a repo
// that cannot be determined skips the level with one note and never fails the
// call.
func TestSelectProfileLinks(t *testing.T) {
	pick := func(sel Selection) string {
		if sel.Profile == nil {
			return ""
		}
		return sel.Profile.Name
	}
	t.Run("an exact link applies and says which", func(t *testing.T) {
		e := linkEnv(t, nil, fakeCore(t, 0, inP72), Link{"p72", "b"})
		sel, err := e.a.selectProfile(ownFlags{})
		if err != nil || pick(sel) != "b" || sel.Why != "linked to p72" {
			t.Errorf("sel = %+v (%s), err = %v, want b (linked to p72)", sel, pick(sel), err)
		}
	})
	t.Run("a pattern link says which pattern", func(t *testing.T) {
		e := linkEnv(t, nil, fakeCore(t, 0, inP73), Link{"p7*", "c"})
		sel, err := e.a.selectProfile(ownFlags{})
		if err != nil || pick(sel) != "c" || sel.Why != "linked to p73 by p7*" {
			t.Errorf("sel = %+v (%s), err = %v, want c (linked to p73 by p7*)", sel, pick(sel), err)
		}
	})
	t.Run("an exact link beats a pattern, whatever the file order", func(t *testing.T) {
		e := linkEnv(t, nil, fakeCore(t, 0, inP72), Link{"p7*", "c"}, Link{"p*", "d"}, Link{"p72", "b"})
		sel, err := e.a.selectProfile(ownFlags{})
		if err != nil || pick(sel) != "b" || sel.Why != "linked to p72" {
			t.Errorf("sel = %+v (%s), err = %v, want b (linked to p72)", sel, pick(sel), err)
		}
	})
	t.Run("two patterns and no exact link refuse, naming both and the way out", func(t *testing.T) {
		e := linkEnv(t, nil, fakeCore(t, 0, inP73), Link{"p7*", "b"}, Link{"p*", "c"}, Link{"p72", "d"})
		sel, err := e.a.selectProfile(ownFlags{})
		if err == nil || sel.Profile != nil {
			t.Fatalf("sel = %+v, err = %v, want a refusal", sel, err)
		}
		if selectExit(err) != 2 {
			t.Errorf("exit = %d, want 2", selectExit(err))
		}
		for _, want := range []string{"repo p73 matches two rbt profile links", "p7* -> b", "p* -> c", "add an exact link (review link p73 <profile>)", "--profile"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error lacks %q: %v", want, err)
			}
		}
	})
	t.Run("the refusal does not stop a call that named its profile", func(t *testing.T) {
		e := linkEnv(t, nil, fakeCore(t, 0, inP73), Link{"p7*", "b"}, Link{"p*", "c"})
		sel, err := e.a.selectProfile(ownFlags{Profile: "d"})
		if err != nil || pick(sel) != "d" || sel.Why != whyFlag {
			t.Errorf("sel = %+v, err = %v, want d (--profile)", sel, err)
		}
	})
	t.Run("precedence: --profile, MW_RBT_PROFILE and this terminal beat a link; a link beats the default", func(t *testing.T) {
		links := []Link{{"p72", "b"}}
		for _, tc := range []struct {
			name    string
			own     ownFlags
			env     map[string]string
			want    string
			wantWhy string
		}{
			{"flag", ownFlags{Profile: "d"}, map[string]string{envProfile: "c", envTerminal: "c"}, "d", whyFlag},
			{"env", ownFlags{}, map[string]string{envProfile: "c", envTerminal: "d"}, "c", whyEnv},
			{"terminal", ownFlags{}, map[string]string{envTerminal: "d"}, "d", whyTerminal},
			{"link beats default", ownFlags{}, nil, "b", "linked to p72"},
			{"no-profile beats a link", ownFlags{NoProfile: true}, nil, "", whyNoProfile},
		} {
			e := linkEnv(t, tc.env, fakeCore(t, 0, inP72), links...)
			sel, err := e.a.selectProfile(tc.own)
			if err != nil || pick(sel) != tc.want || sel.Why != tc.wantWhy {
				t.Errorf("%s: sel = %+v (%s), err = %v, want %q (%s)", tc.name, sel, pick(sel), err, tc.want, tc.wantWhy)
			}
		}
	})
	t.Run("a repo with no link, or no repo at all, falls to the default with no note", func(t *testing.T) {
		for _, answer := range []string{inP73, inNoRepo} {
			e := linkEnv(t, nil, fakeCore(t, 0, answer), Link{"p72", "b"})
			sel, err := e.a.selectProfile(ownFlags{})
			if err != nil || pick(sel) != "a" || sel.Why != whyDefault || e.errb.Len() != 0 {
				t.Errorf("%s: sel = %+v, err = %v, stderr = %q, want a (default) and silence", answer, sel, err, e.errb)
			}
		}
	})
	t.Run("a repo that cannot be asked: one note, the default, no failure", func(t *testing.T) {
		for _, tc := range []struct {
			name, core, note string
		}{
			{"the repo add-on is off", fakeCore(t, 127, ``), "rbt profile links not checked: the repo add-on is not enabled"},
			{"no core to ask", "", "rbt profile links not checked: the repo add-on is not enabled"},
			{"the provider failed", fakeCore(t, 69, ``), "rbt profile links not checked: repo.resolve failed"},
			{"a garbled answer", fakeCore(t, 0, `nope`), "rbt profile links not checked: repo.resolve failed"},
		} {
			e := linkEnv(t, nil, tc.core, Link{"p72", "b"})
			sel, err := e.a.selectProfile(ownFlags{})
			if err != nil || pick(sel) != "a" || sel.Why != whyDefault {
				t.Errorf("%s: sel = %+v, err = %v, want a (default)", tc.name, sel, err)
			}
			if got := strings.Count(e.errb.String(), "links not checked"); got != 1 || !strings.Contains(e.errb.String(), tc.note) {
				t.Errorf("%s: stderr = %q, want the note %q exactly once", tc.name, e.errb, tc.note)
			}
		}
	})
	t.Run("without links the repo is not asked and nothing is said", func(t *testing.T) {
		e := linkEnv(t, nil, fakeCore(t, 69, ``))
		sel, err := e.a.selectProfile(ownFlags{})
		if err != nil || pick(sel) != "a" || sel.Why != whyDefault || e.errb.Len() != 0 {
			t.Errorf("sel = %+v, err = %v, stderr = %q", sel, err, e.errb)
		}
	})
	t.Run("a link to a profile that is gone is exit 2 naming the link", func(t *testing.T) {
		e := linkEnv(t, nil, fakeCore(t, 0, inP72), Link{"p72", "b"})
		if _, err := e.store.Remove("b"); err != nil {
			t.Fatal(err)
		}
		sel, err := e.a.selectProfile(ownFlags{})
		if !errors.Is(err, errNoSuchProfile) || sel.Profile != nil || selectExit(err) != 2 {
			t.Fatalf("sel = %+v, err = %v, want errNoSuchProfile", sel, err)
		}
		if want := "rbt profile link p72 names profile b, which does not exist"; !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want %q", err, want)
		}
	})
	t.Run("a link naming a missing profile is not reached when another level decided", func(t *testing.T) {
		e := linkEnv(t, map[string]string{envTerminal: "c"}, fakeCore(t, 0, inP72), Link{"p72", "b"})
		if _, err := e.store.Remove("b"); err != nil {
			t.Fatal(err)
		}
		sel, err := e.a.selectProfile(ownFlags{})
		if err != nil || pick(sel) != "c" {
			t.Errorf("sel = %+v, err = %v, want c (this terminal)", sel, err)
		}
	})
}

package rbtaddon

import (
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
)

// pickLinkEnv is a `link`/`unlink` call with the profiles work (the default) and
// other, the links given, and a core whose repo.list answers repoListBody (p72,
// p73 and notes) and whose repo.resolve answers resolve.
func pickLinkEnv(t *testing.T, resolve string, links ...Link) *cmdEnv {
	t.Helper()
	e := newCmdEnv(t, "review", nil, named("work"), named("other"))
	for _, l := range links {
		if _, err := e.store.AddLink(l.Repo, l.Profile); err != nil {
			t.Fatal(err)
		}
	}
	e.a.Ctx.Core = queryCore(t, repoListBody, 0, resolve, 0)
	return e
}

// linkMap is the links of e as repo -> profile.
func linkMap(t *testing.T, e *cmdEnv) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, l := range loadLinks(t, e.store) {
		m[l.Repo] = l.Profile
	}
	return m
}

// TestLinkPick (D-10, research C11): `link` alone picks the repo and then the
// profile on a terminal and exits 75 with a hint without one; `link <profile>`
// links the repo here, or picks the repo outside one; a profile that is not an
// exact name opens the profile picker pre-filtered with it; every answer is
// mapped back through its candidates.
func TestLinkPick(t *testing.T) {
	t.Run("link alone on a terminal picks the repo, then the profile", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "repo:p73"}, pickAnswer{id: "p:other"})
		if rc := runLink(e.a, nil); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := linkMap(t, e); len(got) != 1 || got["p73"] != "other" {
			t.Errorf("links = %v, want p73 -> other", got)
		}
		if len(*asked) != 2 {
			t.Fatalf("picker asked %d times, want 2", len(*asked))
		}
		repos, profs := (*asked)[0], (*asked)[1]
		if repos.Title != "review link: which repo?" || !slices.Equal(repos.Header, []string{"repo", "project", "version"}) || len(repos.Items) != 3 {
			t.Errorf("repo request = %+v, want the three repos under repo, project, version", repos)
		} else if want := []string{"p72", "prod", "7.2"}; repos.Items[0].ID != "repo:p72" || !slices.Equal(repos.Items[0].Cells, want) {
			t.Errorf("first repo row = %+v, want repo:p72 %q", repos.Items[0], want)
		}
		if profs.Title != "review link: which profile?" || !slices.Equal(profs.Header, []string{"profile", "server", "default"}) || len(profs.Items) != 2 {
			t.Errorf("profile request = %+v, want the two profiles", profs)
		}
		if !strings.Contains(e.errb.String(), "linked p73 -> other") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	t.Run("link alone without a terminal exits 75 with the hint and writes nothing", func(t *testing.T) {
		e := pickLinkEnv(t, inP72)
		before := e.file(t)
		stubPicks(t)
		if rc := runLink(e.a, nil); rc != 75 {
			t.Errorf("rc = %d, want 75", rc)
		}
		if want := "review link: name the repo and profile, or list the links with review link ls\n"; e.errb.String() != want {
			t.Errorf("stderr = %q, want %q", e.errb, want)
		}
		if e.out.Len() != 0 || e.file(t) != before {
			t.Errorf("stdout %q, rbt.yaml changed = %v", e.out, e.file(t) != before)
		}
	})
	t.Run("link work inside p72 links it without a picker", func(t *testing.T) {
		e := pickLinkEnv(t, inP72)
		stubPicks(t)
		if rc := runLink(e.a, []string{"work"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := linkMap(t, e); got["p72"] != "work" {
			t.Errorf("links = %v, want p72 -> work", got)
		}
	})
	t.Run("link work outside any repo picks the repo on a terminal", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "repo:notes"})
		if rc := runLink(e.a, []string{"work"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := linkMap(t, e); len(got) != 1 || got["notes"] != "work" {
			t.Errorf("links = %v, want notes -> work", got)
		}
		if len(*asked) != 1 || (*asked)[0].Title != "review link: which repo?" {
			t.Errorf("asked %+v, want one repo pick", *asked)
		}
		if !strings.Contains(e.errb.String(), "not inside a registered repo") {
			t.Errorf("stderr = %q, want why the repo is asked", e.errb)
		}
	})
	t.Run("link work outside any repo without a terminal is exit 75", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		before := e.file(t)
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
		if rc := runLink(e.a, []string{"work"}); rc != 75 || e.file(t) != before {
			t.Errorf("rc = %d, rbt.yaml changed = %v; stderr %q", rc, e.file(t) != before, e.errb)
		}
	})
	t.Run("link wrk picks the profile with it as the query", func(t *testing.T) {
		e := pickLinkEnv(t, inP72)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "p:work"})
		if rc := runLink(e.a, []string{"wrk"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if len(*asked) != 1 || (*asked)[0].Query != "wrk" || (*asked)[0].Title != "review link: which profile?" {
			t.Errorf("asked %+v, want one profile pick with query wrk", *asked)
		}
		if !strings.Contains(e.errb.String(), "no rbt profile wrk") {
			t.Errorf("stderr = %q, want the miss named", e.errb)
		}
		if got := linkMap(t, e); got["p72"] != "work" {
			t.Errorf("links = %v, want p72 -> work", got)
		}
	})
	t.Run("link p72 work is exact: no picker", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		stubPicks(t)
		if rc := runLink(e.a, []string{"p72", "work"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := linkMap(t, e); got["p72"] != "work" {
			t.Errorf("links = %v", got)
		}
	})
	t.Run("link p72 wrk opens the profile picker", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "p:other"})
		if rc := runLink(e.a, []string{"p72", "wrk"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if len(*asked) != 1 || (*asked)[0].Query != "wrk" {
			t.Errorf("asked %+v, want one pick with query wrk", *asked)
		}
		if got := linkMap(t, e); got["p72"] != "other" {
			t.Errorf("links = %v, want p72 -> other", got)
		}
	})
	t.Run("link p72 wrk without a terminal is exit 75 and writes nothing", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		before := e.file(t)
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
		if rc := runLink(e.a, []string{"p72", "wrk"}); rc != 75 || e.file(t) != before {
			t.Errorf("rc = %d, rbt.yaml changed = %v", rc, e.file(t) != before)
		}
	})
	t.Run("a bad key is refused before any picker", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		withTerminal(t)
		stubPicks(t)
		if rc := runLink(e.a, []string{"[", "wrk"}); rc != 2 || !strings.Contains(e.errb.String(), "is not a valid pattern") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("an answer outside the repos is exit 1 and writes nothing", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		before := e.file(t)
		withTerminal(t)
		stubPicks(t, pickAnswer{id: "repo:ghost"})
		if rc := runLink(e.a, nil); rc != 1 || e.file(t) != before {
			t.Errorf("rc = %d, rbt.yaml changed = %v", rc, e.file(t) != before)
		}
	})
	t.Run("a repo list that cannot be had on a terminal is exit 2 with the way out", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		e.a.Ctx.Core = queryCore(t, ``, 127, ``, 127)
		withTerminal(t)
		stubPicks(t)
		if rc := runLink(e.a, nil); rc != 2 {
			t.Errorf("rc = %d, want 2", rc)
		}
		got := e.errb.String()
		if !strings.Contains(got, noteRepoOff) || !strings.Contains(got, "name one: review link <repo> <profile>") {
			t.Errorf("stderr = %q", got)
		}
		for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
			if len(line) > 80 {
				t.Errorf("line wider than 80 columns: %q", line)
			}
		}
	})
	t.Run("no repos registered: a hint, exit 1", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo)
		e.a.Ctx.Core = queryCore(t, `{"profiles":[],"truncated":false}`, 0, inNoRepo, 0)
		withTerminal(t)
		stubPicks(t)
		if rc := runLink(e.a, nil); rc != 1 || !strings.Contains(e.errb.String(), "no repos are registered") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("link ls still lists", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo, Link{"p72", "work"})
		stubPicks(t)
		if rc := runLink(e.a, []string{"ls"}); rc != 0 || e.out.String() != "repo  profile\np72   work\n" {
			t.Errorf("rc = %d, stdout = %q", rc, e.out)
		}
	})
}

// TestUnlinkPick (D-04, D-10): `unlink` removes the exact link of the repo here,
// else picks over the links; `unlink X` removes an exact key, else picks with X as
// the query; nothing to pick from is a hint with exit 1; without a terminal a
// missing or unmatched key is exit 75.
func TestUnlinkPick(t *testing.T) {
	t.Run("inside p72 with its exact link it is removed without a picker", func(t *testing.T) {
		e := pickLinkEnv(t, inP72, Link{"p72", "work"}, Link{"p7*", "other"})
		stubPicks(t)
		if rc := runUnlink(e.a, nil); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := linkMap(t, e); len(got) != 1 || got["p7*"] != "other" {
			t.Errorf("links = %v, want only p7*", got)
		}
		if !strings.Contains(e.errb.String(), "unlinked p72") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	t.Run("inside a repo with no exact link it picks over the links", func(t *testing.T) {
		e := pickLinkEnv(t, inP73, Link{"p72", "work"}, Link{"p7*", "other"})
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "l:p7*"})
		if rc := runUnlink(e.a, nil); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if len(*asked) != 1 {
			t.Fatalf("picker asked %d times, want 1", len(*asked))
		}
		req := (*asked)[0]
		if req.Title != "review unlink: which link?" || !slices.Equal(req.Header, []string{"repo", "profile"}) || len(req.Items) != 2 || req.Query != "" {
			t.Errorf("request = %+v, want the two links under repo, profile", req)
		} else if want := []string{"p72", "work"}; req.Items[0].ID != "l:p72" || !slices.Equal(req.Items[0].Cells, want) {
			t.Errorf("first row = %+v, want l:p72 %q", req.Items[0], want)
		}
		if got := linkMap(t, e); len(got) != 1 || got["p72"] != "work" {
			t.Errorf("links = %v, want only p72", got)
		}
	})
	t.Run("outside any repo it picks over the links", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo, Link{"p72", "work"}, Link{"notes", "other"})
		withTerminal(t)
		stubPicks(t, pickAnswer{id: "l:notes"})
		if rc := runUnlink(e.a, nil); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := linkMap(t, e); len(got) != 1 || got["p72"] != "work" {
			t.Errorf("links = %v, want only p72", got)
		}
	})
	t.Run("an exact pattern key is removed without a picker", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo, Link{"p72", "work"}, Link{"p7*", "other"})
		stubPicks(t)
		if rc := runUnlink(e.a, []string{"p7*"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := linkMap(t, e); len(got) != 1 || got["p72"] != "work" {
			t.Errorf("links = %v, want only p72", got)
		}
	})
	t.Run("an unmatched key picks with it as the query", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo, Link{"p72", "work"}, Link{"p7*", "other"})
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "l:p72"})
		if rc := runUnlink(e.a, []string{"p7"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if len(*asked) != 1 || (*asked)[0].Query != "p7" {
			t.Errorf("asked %+v, want one pick with query p7", *asked)
		}
		if !strings.Contains(e.errb.String(), "no rbt profile link for p7") {
			t.Errorf("stderr = %q, want the miss named", e.errb)
		}
		if got := linkMap(t, e); len(got) != 1 || got["p7*"] != "other" {
			t.Errorf("links = %v, want only p7*", got)
		}
	})
	t.Run("no links: a hint, exit 1, no picker", func(t *testing.T) {
		for _, args := range [][]string{nil, {"p72"}} {
			e := pickLinkEnv(t, inNoRepo)
			withTerminal(t)
			stubPicks(t)
			if rc := runUnlink(e.a, args); rc != 1 || !strings.Contains(e.errb.String(), "no rbt profile links; see review link") {
				t.Errorf("%v: rc = %d, stderr = %q", args, rc, e.errb)
			}
		}
	})
	t.Run("without a terminal a missing or unmatched key is exit 75", func(t *testing.T) {
		for _, tc := range []struct {
			resolve string
			args    []string
		}{{inNoRepo, nil}, {inP73, nil}, {inNoRepo, []string{"nope"}}} {
			e := pickLinkEnv(t, tc.resolve, Link{"p72", "work"})
			before := e.file(t)
			stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
			if rc := runUnlink(e.a, tc.args); rc != 75 || e.file(t) != before {
				t.Errorf("%v: rc = %d, rbt.yaml changed = %v", tc.args, rc, e.file(t) != before)
			}
		}
	})
	t.Run("an answer outside the links is exit 1", func(t *testing.T) {
		e := pickLinkEnv(t, inNoRepo, Link{"p72", "work"})
		before := e.file(t)
		withTerminal(t)
		stubPicks(t, pickAnswer{id: "l:ghost"})
		if rc := runUnlink(e.a, nil); rc != 1 || e.file(t) != before {
			t.Errorf("rc = %d, rbt.yaml changed = %v", rc, e.file(t) != before)
		}
	})
}

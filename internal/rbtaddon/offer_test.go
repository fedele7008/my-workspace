package rbtaddon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
	"my-workspace/pkg/addonsdk"
)

// TestSuggestAlias: the alias offered for a new review request is the repo and the
// branch joined by "-", cleaned to what an alias may hold, at most 64 bytes, and
// numbered -2, -3 ... while it is taken; `rr<id>` when nothing usable is left.
func TestSuggestAlias(t *testing.T) {
	none := func(string) bool { return false }
	takenSet := func(names ...string) func(string) bool {
		return func(s string) bool {
			for _, n := range names {
				if n == s {
					return true
				}
			}
			return false
		}
	}
	cases := []struct {
		name         string
		repo, branch string
		id           int
		taken        func(string) bool
		want         string
	}{
		{"repo and branch", "p72", "fix-login", 4567, none, "p72-fix-login"},
		{"a branch with a slash", "p72", "feature/login-fix", 4567, none, "p72-feature-login-fix"},
		{"characters outside the alias set become a hyphen and repeats collapse", "p72", "fix: login  (wip)!!", 1, none, "p72-fix-login-wip"},
		{"dot and underscore are kept", "p72", "v1.2_rc", 1, none, "p72-v1.2_rc"},
		{"taken: -2, then -3", "p72", "x", 4567, takenSet("p72-x", "p72-x-2"), "p72-x-3"},
		{"taken once: -2", "p72", "x", 4567, takenSet("p72-x"), "p72-x-2"},
		{"no repo", "", "fix-login", 4567, none, "fix-login"},
		{"no branch (detached HEAD)", "p72", "", 4567, none, "p72"},
		{"nothing at all", "", "", 4567, none, "rr4567"},
		{"nothing usable is left", "", "///", 4567, none, "rr4567"},
		{"all digits would read as a review request id", "", "123", 4567, none, "rr4567"},
		{"rr<id> taken too", "", "", 4567, takenSet("rr4567"), "rr4567-2"},
		{"a nil taken func means nothing is taken", "p72", "x", 1, nil, "p72-x"},
		{"a leading punctuation is dropped so the alias starts with a letter or digit", "", "-.x", 1, none, "x"},
		{"a hundred bytes are cut to 64", "", strings.Repeat("a", 100), 1, none, strings.Repeat("a", 64)},
		{"the number fits inside 64 bytes", "", strings.Repeat("a", 100), 1, takenSet(strings.Repeat("a", 64)), strings.Repeat("a", 62) + "-2"},
		{"non-ASCII becomes a hyphen", "p72", "修正", 1, none, "p72"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := suggestAlias(tc.repo, tc.branch, tc.id, tc.taken)
			if got != tc.want {
				t.Fatalf("suggestAlias(%q, %q, %d) = %q, want %q", tc.repo, tc.branch, tc.id, got, tc.want)
			}
			if err := validAlias(got); err != nil {
				t.Errorf("the suggestion %q is not a valid alias: %v", got, err)
			}
			if len(got) > 64 {
				t.Errorf("the suggestion is %d bytes, want at most 64", len(got))
			}
		})
	}
}

// offerEnv is one afterPost call with its seams replaced: no terminal, no form and
// no git unless the test provides them.
type offerEnv struct {
	a              *App
	stdout, stderr *bytes.Buffer
	dir            string
	records        string
	ttyOpened      int
	formCalls      int
	title          string
	askedBugs      []Bug
	asked          offerAnswer
	takenSeen      bool
	promptCalls    int
	promptTitle    string
	promptChoices  []bugChoice
}

// newOfferEnv builds the App over a temporary config dir. core, when not empty, is
// the stand-in `my-workspace` that answers repo.resolve.
func newOfferEnv(t *testing.T, core string) *offerEnv {
	t.Helper()
	t.Setenv("MW_COMMAND_NAMES", `{"review":"rv","rbt":"rbt"}`)
	dir := t.TempDir()
	ctx := addonsdk.FromEnv()
	ctx.ConfigDir, ctx.AddonConfig, ctx.Core, ctx.CommandID = dir, filepath.Join(dir, "rbt.yaml"), core, "rbt"
	e := &offerEnv{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, dir: dir, records: filepath.Join(dir, recordsFile)}
	e.a = &App{Ctx: ctx, Stdout: e.stdout, Stderr: e.stderr, Getenv: func(string) string { return "" }}
	oldTTY, oldForm, oldBranch, oldPrompt := openTTY, runOfferForm, gitBranch, runBugPrompt
	t.Cleanup(func() { openTTY, runOfferForm, gitBranch, runBugPrompt = oldTTY, oldForm, oldBranch, oldPrompt })
	runBugPrompt = func(*os.File, string, []bugChoice) (string, error) {
		t.Error("the bug prompt opened, want it not to")
		return "skip", nil
	}
	openTTY = func() (*os.File, error) { e.ttyOpened++; return nil, errors.New("no controlling terminal") }
	runOfferForm = func(*os.File, string, []Bug, *offerAnswer) error {
		t.Error("the form opened, want it not to")
		return formrun.ErrFormCancelled
	}
	gitBranch = func() string { return "" }
	return e
}

// withTTY makes a terminal available and the form answer with fill (nil answers
// like Enter on the prefilled values).
func (e *offerEnv) withTTY(t *testing.T, fill func(*offerAnswer) error) {
	t.Helper()
	openTTY = func() (*os.File, error) { e.ttyOpened++; return os.Open(os.DevNull) }
	runOfferForm = func(_ *os.File, title string, bugs []Bug, ans *offerAnswer) error {
		e.formCalls++
		e.title, e.askedBugs, e.asked = title, bugs, *ans
		if ans.Taken != nil {
			e.takenSeen = ans.Taken("taken-alias")
		}
		if fill != nil {
			return fill(ans)
		}
		return nil
	}
}

// withPrompt makes a terminal available and the bug prompt answer value (or fail
// with err), remembering what it was asked.
func (e *offerEnv) withPrompt(t *testing.T, value string, err error) {
	t.Helper()
	openTTY = func() (*os.File, error) { e.ttyOpened++; return os.Open(os.DevNull) }
	runBugPrompt = func(_ *os.File, title string, choices []bugChoice) (string, error) {
		e.promptCalls++
		e.promptTitle, e.promptChoices = title, slices.Clone(choices)
		return value, err
	}
}

func (e *offerEnv) store() *RecordStore { return &RecordStore{Path: e.records} }

func (e *offerEnv) seed(t *testing.T, q Request) {
	t.Helper()
	if err := e.store().AddRequest(q); err != nil {
		t.Fatal(err)
	}
}

func (e *offerEnv) loaded(t *testing.T) Records {
	t.Helper()
	recs, _, err := e.store().Load()
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// post is what rbt printed after a post of review request id on server.
func post(id, server string) []byte {
	return []byte("Review request #" + id + " posted.\n\n" + server + "/r/" + id + "/\n" + server + "/r/" + id + "/diff/\n")
}

// planOf is a post call: argv is what real rbt got, injected how many leading
// tokens after the verb the wrapper added.
func planOf(profileServer string, injected int, argv ...string) Plan {
	p := Plan{Argv: append([]string{"rbt", "post"}, argv...), Verb: "post"}
	for _, tok := range argv[:injected] {
		p.Injected = append(p.Injected, Injection{Token: tok, Source: "profile work"})
	}
	if profileServer != "" {
		p.Sel = Selection{Profile: &Profile{Name: "work", Server: profileServer}, Why: "default"}
	}
	return p
}

// TestAfterPost: after a successful post the new review request is offered for
// saving on a terminal; without one, or when the output cannot be read, it is
// only a hint; a request that is already recorded is silent; a cancelled form
// saves nothing (RBT-09, D-21..D-23).
func TestAfterPost(t *testing.T) {
	t.Run("a request that is already recorded: no form, no hint, the file is untouched", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.seed(t, Request{Alias: "x", Server: "https://rb.test", ID: 4567, ServerSource: sourceProfile})
		before, _ := os.ReadFile(e.records)
		e.a.afterPost(planOf("https://rb.test", 0), post("4567", "https://rb.test"))
		if e.stderr.Len() != 0 || e.stdout.Len() != 0 {
			t.Errorf("printed stdout %q, stderr %q, want nothing", e.stdout, e.stderr)
		}
		if e.ttyOpened != 0 {
			t.Errorf("the terminal was opened %d times, want not at all", e.ttyOpened)
		}
		if after, _ := os.ReadFile(e.records); !bytes.Equal(before, after) {
			t.Errorf("rbt.reviews.yaml changed:\n%s\nwas:\n%s", after, before)
		}
	})
	t.Run("recorded under a differently spelled server is still recorded", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.seed(t, Request{Alias: "x", Server: "https://RB.test:443/", ID: 4567, ServerSource: sourceFlag})
		e.a.afterPost(planOf("", 0), post("4567", "https://rb.test"))
		if e.stderr.Len() != 0 || e.ttyOpened != 0 {
			t.Errorf("stderr %q, tty opened %d, want silence", e.stderr, e.ttyOpened)
		}
	})
	t.Run("the same id on another server is a different request", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.seed(t, Request{Alias: "x", Server: "https://rb.other", ID: 4567, ServerSource: sourceFlag})
		e.a.afterPost(planOf("https://rb.test", 0), post("4567", "https://rb.test"))
		if !strings.Contains(e.stderr.String(), "review request 4567 created") {
			t.Errorf("stderr = %q, want the hint for the new request", e.stderr)
		}
	})
	t.Run("no terminal: only the hint, in the user's name for review, and nothing saved", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.a.afterPost(planOf("https://rb.test", 0), post("4567", "https://rb.test"))
		want := "review request 4567 created — save with: rv alias add 4567 <alias> --bug …\n"
		if got := e.stderr.String(); got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if e.stdout.Len() != 0 {
			t.Errorf("stdout = %q, want nothing (stdout is rbt's)", e.stdout)
		}
		if _, err := os.Stat(e.records); !os.IsNotExist(err) {
			t.Errorf("rbt.reviews.yaml exists after a hint (stat err %v)", err)
		}
	})
	t.Run("output with no readable id says so and saves nothing", func(t *testing.T) {
		for _, out := range []string{"ok\n", "", "Review request #5 posted.\n"} {
			e := newOfferEnv(t, "")
			e.withTTY(t, nil)
			e.formCalls = 0
			e.a.afterPost(planOf("https://rb.test", 0), []byte(out))
			if got := e.stderr.String(); got != "could not read the new review request id\n" {
				t.Errorf("output %q: stderr = %q", out, got)
			}
			if e.formCalls != 0 || e.ttyOpened != 0 {
				t.Errorf("output %q: the form ran %d times, terminal opened %d times", out, e.formCalls, e.ttyOpened)
			}
		}
	})
	t.Run("post --help is not a post: nothing is said", func(t *testing.T) {
		for _, flag := range []string{"--help", "-h"} {
			e := newOfferEnv(t, "")
			e.a.afterPost(planOf("", 0, flag), []byte("usage: rbt post [options]\n"))
			if e.stderr.Len() != 0 {
				t.Errorf("%s: stderr = %q, want nothing", flag, e.stderr)
			}
		}
	})
	t.Run("a terminal: the form is asked prefilled with repo and branch, Enter saves the record", func(t *testing.T) {
		core := fakeCore(t, 0, `{"found":true,"profile":{"alias":"p72","dir":"prod-7.2"}}`)
		e := newOfferEnv(t, core)
		gitBranch = func() string { return "fix-login" }
		e.withTTY(t, nil)
		before := e.ttyOpened
		e.a.afterPost(planOf("https://rb.test", 0), post("4567", "https://rb.test"))
		if e.formCalls != 1 || e.ttyOpened != before+1 {
			t.Fatalf("form calls = %d, terminal opens = %d", e.formCalls, e.ttyOpened-before)
		}
		if e.asked.Alias != "p72-fix-login" {
			t.Errorf("the form was prefilled with alias %q, want p72-fix-login", e.asked.Alias)
		}
		if !strings.Contains(e.title, "4567") {
			t.Errorf("title = %q, want it to name the review request", e.title)
		}
		recs := e.loaded(t)
		if len(recs.Requests) != 1 {
			t.Fatalf("records = %+v, want one request", recs.Requests)
		}
		q := recs.Requests[0]
		if q.Alias != "p72-fix-login" || q.ID != 4567 || q.Server != "https://rb.test" || q.ServerSource != sourceProfile || q.Repo != "p72" || q.Created.IsZero() {
			t.Errorf("record = %+v", q)
		}
		if got := e.stderr.String(); got != "saved review request 4567 as p72-fix-login\n" {
			t.Errorf("stderr = %q", got)
		}
		if e.stdout.Len() != 0 {
			t.Errorf("stdout = %q, want nothing", e.stdout)
		}
	})
	t.Run("the form's answers: existing bugs, a new bug and a note are filed with the request", func(t *testing.T) {
		e := newOfferEnv(t, "")
		if err := e.store().AddBug(Bug{ID: "JIRA-1", Title: "login is slow"}); err != nil {
			t.Fatal(err)
		}
		e.withTTY(t, func(a *offerAnswer) error {
			a.Bugs, a.NewBug, a.Alias, a.Note = []string{"JIRA-1"}, "JIRA-9", "login-fix", "second try"
			return nil
		})
		e.a.afterPost(planOf("https://rb.test", 0), post("77", "https://rb.test"))
		if len(e.askedBugs) != 1 || e.askedBugs[0].ID != "JIRA-1" {
			t.Errorf("the form was offered bugs %+v, want the recorded JIRA-1", e.askedBugs)
		}
		recs := e.loaded(t)
		if len(recs.Requests) != 1 {
			t.Fatalf("records = %+v", recs.Requests)
		}
		q := recs.Requests[0]
		if q.Alias != "login-fix" || q.Note != "second try" || strings.Join(q.Bugs, ",") != "JIRA-1,JIRA-9" {
			t.Errorf("record = %+v", q)
		}
		if _, ok := recs.bug("JIRA-9"); !ok {
			t.Errorf("the new bug JIRA-9 was not created: %+v", recs.Bugs)
		}
		if !strings.Contains(e.stderr.String(), "saved review request 77 as login-fix") {
			t.Errorf("stderr = %q", e.stderr)
		}
	})
	t.Run("the form offers the bugs most recently used first", func(t *testing.T) {
		e := newOfferEnv(t, "")
		for _, id := range []string{"JIRA-1", "JIRA-2", "JIRA-3"} {
			if err := e.store().AddBug(Bug{ID: id}); err != nil {
				t.Fatal(err)
			}
		}
		e.seed(t, Request{Alias: "old", Server: "https://rb.test", ID: 5, ServerSource: sourceProfile, Bugs: []string{"JIRA-2"}, Created: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)})
		e.withTTY(t, nil)
		e.a.afterPost(planOf("https://rb.test", 0, "--bug", "JIRA-3"), post("77", "https://rb.test"))
		if got, want := bugIDList(e.askedBugs), []string{"JIRA-2", "JIRA-3", "JIRA-1"}; !slices.Equal(got, want) {
			t.Errorf("the form was offered bugs %v, want %v", got, want)
		}
		if !slices.Equal(e.asked.Bugs, []string{"JIRA-3"}) || e.asked.NewBug != "" {
			t.Errorf("prefill = ticked %v, new bug %q, want [JIRA-3] and none", e.asked.Bugs, e.asked.NewBug)
		}
	})
	t.Run("a new bug that already exists is just filed under", func(t *testing.T) {
		e := newOfferEnv(t, "")
		if err := e.store().AddBug(Bug{ID: "JIRA-1"}); err != nil {
			t.Fatal(err)
		}
		e.withTTY(t, func(a *offerAnswer) error { a.NewBug = "JIRA-1"; return nil })
		e.a.afterPost(planOf("https://rb.test", 0), post("77", "https://rb.test"))
		recs := e.loaded(t)
		if len(recs.Requests) != 1 || len(recs.Bugs) != 1 || len(recs.Requests[0].Bugs) != 1 {
			t.Errorf("records = %+v", recs)
		}
	})
	t.Run("the alias suggestion skips the aliases already taken, and the form can ask", func(t *testing.T) {
		core := fakeCore(t, 0, `{"found":true,"profile":{"alias":"p72"}}`)
		e := newOfferEnv(t, core)
		gitBranch = func() string { return "fix-login" }
		e.seed(t, Request{Alias: "p72-fix-login", Server: "https://rb.test", ID: 1, ServerSource: sourceProfile})
		e.seed(t, Request{Alias: "taken-alias", Server: "https://rb.test", ID: 2, ServerSource: sourceProfile})
		e.withTTY(t, nil)
		e.a.afterPost(planOf("https://rb.test", 0), post("4567", "https://rb.test"))
		if e.asked.Alias != "p72-fix-login-2" {
			t.Errorf("prefilled alias = %q, want p72-fix-login-2", e.asked.Alias)
		}
		if !e.takenSeen {
			t.Errorf("the form's Taken func did not report an existing alias as taken")
		}
	})
	t.Run("Esc or Ctrl-C saves nothing and says so without an error", func(t *testing.T) {
		for _, formErr := range []error{formrun.ErrFormCancelled, &formrun.InterruptedError{Signal: syscall.SIGTERM}} {
			e := newOfferEnv(t, "")
			e.withTTY(t, func(a *offerAnswer) error { a.Alias = "x"; return formErr })
			e.a.afterPost(planOf("https://rb.test", 0), post("4567", "https://rb.test"))
			if _, err := os.Stat(e.records); !os.IsNotExist(err) {
				t.Errorf("%v: a record file exists (stat err %v)", formErr, err)
			}
			if strings.Contains(e.stderr.String(), "saved review request") || strings.Contains(strings.ToLower(e.stderr.String()), "error") {
				t.Errorf("%v: stderr = %q", formErr, e.stderr)
			}
		}
	})
	t.Run("an alias that became taken while the form was open is reported, nothing is lost or overwritten", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.seed(t, Request{Alias: "dup", Server: "https://rb.test", ID: 1, ServerSource: sourceProfile})
		e.withTTY(t, func(a *offerAnswer) error { a.Alias = "dup"; return nil })
		e.a.afterPost(planOf("https://rb.test", 0), post("4567", "https://rb.test"))
		if !strings.Contains(e.stderr.String(), "already used") {
			t.Errorf("stderr = %q, want the refusal", e.stderr)
		}
		if recs := e.loaded(t); len(recs.Requests) != 1 || recs.Requests[0].ID != 1 {
			t.Errorf("records = %+v, want only the first request", recs.Requests)
		}
	})
	t.Run("bug IDs pre-fill the form: recorded ones ticked, the others typed in", func(t *testing.T) {
		e := newOfferEnv(t, "")
		if err := e.store().AddBug(Bug{ID: "A-1", Title: "known"}); err != nil {
			t.Fatal(err)
		}
		e.withTTY(t, nil)
		e.a.afterPost(planOf("https://rb.test", 0, "--bugs-closed=A-1,A-2,A-3"), post("77", "https://rb.test"))
		if !slices.Equal(e.asked.Bugs, []string{"A-1"}) || e.asked.NewBug != "A-2, A-3" {
			t.Errorf("the form was prefilled with bugs %q and new bug %q, want [A-1] and %q", e.asked.Bugs, e.asked.NewBug, "A-2, A-3")
		}
		if e.asked.Alias != "rr77" || !strings.Contains(e.title, "77") {
			t.Errorf("alias %q, title %q: the rest of the form must be as before", e.asked.Alias, e.title)
		}
		q, ok := e.loaded(t).byID("https://rb.test", 77)
		if !ok || !slices.Equal(q.Bugs, []string{"A-1", "A-2", "A-3"}) {
			t.Fatalf("record = %+v (found %v), want it under A-1, A-2, A-3\nstderr: %s", q, ok, e.stderr)
		}
		for _, line := range []string{"created bug A-2 (see rbt bug edit)\n", "created bug A-3 (see rbt bug edit)\n", "saved review request 77 as rr77\n"} {
			if !strings.Contains(e.stderr.String(), line) {
				t.Errorf("stderr %q lacks %q", e.stderr, line)
			}
		}
		if strings.Contains(e.stderr.String(), "created bug A-1") {
			t.Errorf("stderr %q says A-1 was created, it existed", e.stderr)
		}
	})
	t.Run("created bugs remember the profile", func(t *testing.T) {
		bugOf := func(t *testing.T, e *offerEnv, id string) (Bug, bool) {
			t.Helper()
			return e.loaded(t).bug(id)
		}
		t.Run("the save form", func(t *testing.T) {
			e := newOfferEnv(t, "")
			e.withTTY(t, nil)
			e.a.afterPost(planOf("https://rb.test", 0, "--bugs-closed=A-1"), post("77", "https://rb.test"))
			if b, ok := bugOf(t, e, "A-1"); !ok || b.Profile != "work" {
				t.Errorf("bug A-1 = %+v (found %v), want profile work\nstderr: %s", b, ok, e.stderr)
			}
		})
		t.Run("the no-terminal auto-save", func(t *testing.T) {
			e := newOfferEnv(t, "")
			e.a.afterPost(planOf("https://rb.test", 0, "--bugs-closed=A-1"), post("77", "https://rb.test"))
			if b, ok := bugOf(t, e, "A-1"); !ok || b.Profile != "work" {
				t.Errorf("bug A-1 = %+v (found %v), want profile work\nstderr: %s", b, ok, e.stderr)
			}
		})
		t.Run("a no-terminal append to a saved request: only the new bug gets it", func(t *testing.T) {
			e := newOfferEnv(t, "")
			e.seed(t, Request{Alias: "x", Server: "https://rb.test", ID: 9, ServerSource: sourceProfile, Bugs: []string{"A-1"}})
			e.a.afterPost(planOf("https://rb.test", 0, "-r", "9", "--bugs-closed=A-1,A-2"), post("9", "https://rb.test"))
			if b, ok := bugOf(t, e, "A-2"); !ok || b.Profile != "work" {
				t.Errorf("bug A-2 = %+v (found %v), want profile work\nstderr: %s", b, ok, e.stderr)
			}
			if b, _ := bugOf(t, e, "A-1"); b.Profile != "" {
				t.Errorf("bug A-1 = %+v, want it untouched", b)
			}
		})
		t.Run("no selected profile: no key", func(t *testing.T) {
			e := newOfferEnv(t, "")
			e.a.afterPost(planOf("", 0, "--bugs-closed=A-1"), post("77", "https://rb.test"))
			b, ok := bugOf(t, e, "A-1")
			if !ok || b.Profile != "" {
				t.Errorf("bug A-1 = %+v (found %v), want it saved with no profile\nstderr: %s", b, ok, e.stderr)
			}
			if got, _ := os.ReadFile(e.records); strings.Contains(string(got), "profile:") {
				t.Errorf("a profile key was written:\n%s", got)
			}
		})
	})
	t.Run("Esc with prefilled bug IDs creates nothing", func(t *testing.T) {
		e := newOfferEnv(t, "")
		if err := e.store().AddBug(Bug{ID: "A-1"}); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(e.records)
		e.withTTY(t, func(*offerAnswer) error { return formrun.ErrFormCancelled })
		e.a.afterPost(planOf("https://rb.test", 0, "--bugs-closed=A-1,A-2"), post("77", "https://rb.test"))
		if after, _ := os.ReadFile(e.records); !bytes.Equal(before, after) {
			t.Errorf("rbt.reviews.yaml changed:\n%s\nwas:\n%s", after, before)
		}
		if strings.Contains(e.stderr.String(), "created bug") || strings.Contains(e.stderr.String(), "saved review request") {
			t.Errorf("stderr = %q, want nothing created or saved", e.stderr)
		}
	})
	t.Run("post -r of an unsaved id: only the IDs on the line are pre-selected", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.withTTY(t, nil)
		e.a.afterPost(planOf("https://rb.test", 0, "-r", "9", "--bugs-closed=B-1"), post("9", "https://rb.test"))
		if len(e.asked.Bugs) != 0 || e.asked.NewBug != "B-1" {
			t.Errorf("prefill = bugs %q, new bug %q, want none and B-1", e.asked.Bugs, e.asked.NewBug)
		}
		if q, ok := e.loaded(t).byID("https://rb.test", 9); !ok || !slices.Equal(q.Bugs, []string{"B-1"}) {
			t.Errorf("record = %+v (found %v)", q, ok)
		}
	})
	t.Run("no bug IDs: the form is exactly Phase 4's", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.withTTY(t, nil)
		e.a.afterPost(planOf("https://rb.test", 0), post("77", "https://rb.test"))
		if e.asked.Bugs != nil || e.asked.NewBug != "" {
			t.Errorf("prefill = bugs %q, new bug %q, want nothing", e.asked.Bugs, e.asked.NewBug)
		}
		if e.title != "save review request #77 (https://rb.test)" {
			t.Errorf("title = %q", e.title)
		}
	})
	t.Run("several new bugs typed in the field are all filed and created", func(t *testing.T) {
		for _, typed := range []string{"X-1 X-2", "X-1,X-2", "X-1, X-2", " X-1 ,, X-2 "} {
			e := newOfferEnv(t, "")
			e.withTTY(t, func(a *offerAnswer) error { a.NewBug = typed; return nil })
			e.a.afterPost(planOf("https://rb.test", 0), post("77", "https://rb.test"))
			recs := e.loaded(t)
			q, ok := recs.byID("https://rb.test", 77)
			if !ok || !slices.Equal(q.Bugs, []string{"X-1", "X-2"}) {
				t.Errorf("%q: record = %+v (found %v), want X-1, X-2\nstderr: %s", typed, q, ok, e.stderr)
			}
			for _, id := range []string{"X-1", "X-2"} {
				if _, known := recs.bug(id); !known {
					t.Errorf("%q: bug %s was not created", typed, id)
				}
			}
		}
	})
	t.Run("an unusable records file is reported and rbt's result is untouched", func(t *testing.T) {
		e := newOfferEnv(t, "")
		if err := os.WriteFile(e.records, []byte("schema: 9\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.withTTY(t, nil)
		e.a.afterPost(planOf("https://rb.test", 0), post("4567", "https://rb.test"))
		if !strings.Contains(e.stderr.String(), "rbt.reviews.yaml") {
			t.Errorf("stderr = %q, want the file named", e.stderr)
		}
		if b, _ := os.ReadFile(e.records); string(b) != "schema: 9\n" {
			t.Errorf("the file was rewritten: %q", b)
		}
	})
}

// TestAfterPostSaved: a post of a request that is already saved (post -r <id>, or
// the plan `review update` builds) changes its record only when the IDs listed
// include ones the record lacks: on a terminal the user picks Append, Replace or
// Skip, without one the new IDs are appended and one line says so; when nothing is
// new nothing is asked, printed or written; the record is never shortened except by
// an explicit Replace (D-06, D-07, D-08).
func TestAfterPostSaved(t *testing.T) {
	const server = "https://rb.test"
	seedFix := func(t *testing.T, e *offerEnv, bugs ...string) {
		t.Helper()
		e.seed(t, Request{Alias: "p72-fix", Server: server, ID: 4567, ServerSource: sourceProfile, Bugs: bugs})
	}
	listed := func(ids string) Plan { return planOf(server, 0, "-r", "4567", "--bugs-closed="+ids) }
	bugsOf := func(t *testing.T, e *offerEnv) []string {
		t.Helper()
		q, ok := e.loaded(t).byAlias("p72-fix")
		if !ok {
			t.Fatal("p72-fix is gone")
		}
		return q.Bugs
	}

	t.Run("nothing new: no prompt, no output, the file is byte-identical", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1")
		before, _ := os.ReadFile(e.records)
		e.a.afterPost(listed("A-1"), post("4567", server))
		if e.stderr.Len() != 0 || e.stdout.Len() != 0 || e.ttyOpened != 0 {
			t.Errorf("stderr %q, stdout %q, terminal opened %d times, want silence", e.stderr, e.stdout, e.ttyOpened)
		}
		if after, _ := os.ReadFile(e.records); !bytes.Equal(before, after) {
			t.Errorf("rbt.reviews.yaml changed:\n%s\nwas:\n%s", after, before)
		}
	})
	t.Run("a saved request and no IDs at all stays silent", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1")
		e.a.afterPost(planOf(server, 0, "-r", "4567"), post("4567", server))
		if e.stderr.Len() != 0 || e.ttyOpened != 0 {
			t.Errorf("stderr %q, terminal opened %d times, want silence", e.stderr, e.ttyOpened)
		}
	})
	t.Run("no terminal: the new IDs are appended and one line says so", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1")
		e.a.afterPost(listed("A-1,A-2"), post("4567", server))
		if got := bugsOf(t, e); !slices.Equal(got, []string{"A-1", "A-2"}) {
			t.Errorf("bugs = %q, want [A-1 A-2]", got)
		}
		if _, ok := e.loaded(t).bug("A-2"); !ok {
			t.Error("bug A-2 was not created")
		}
		if want := "created bug A-2 (see rbt bug edit)\np72-fix: filed under A-2\n"; e.stderr.String() != want {
			t.Errorf("stderr = %q, want %q", e.stderr, want)
		}
	})
	t.Run("terminal, Append: the prompt names the request and the new IDs, in the order append, replace, skip", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1")
		e.withPrompt(t, "append", nil)
		e.a.afterPost(listed("A-1,A-2"), post("4567", server))
		if e.promptCalls != 1 {
			t.Fatalf("the prompt ran %d times, want once", e.promptCalls)
		}
		for _, want := range []string{"4567", "p72-fix", "A-2"} {
			if !strings.Contains(e.promptTitle, want) {
				t.Errorf("title %q lacks %q", e.promptTitle, want)
			}
		}
		if strings.Contains(e.promptTitle, "A-1") {
			t.Errorf("title %q names A-1, which the record already has", e.promptTitle)
		}
		var values []string
		for _, c := range e.promptChoices {
			values = append(values, c.Value)
		}
		if !slices.Equal(values, []string{"append", "replace", "skip"}) {
			t.Fatalf("choices = %+v, want append, replace, skip", e.promptChoices)
		}
		if !strings.Contains(e.promptChoices[1].Label, "Review Board still lists") {
			t.Errorf("the replace label %q does not say Review Board keeps the old bugs", e.promptChoices[1].Label)
		}
		if got := bugsOf(t, e); !slices.Equal(got, []string{"A-1", "A-2"}) {
			t.Errorf("bugs = %q, want [A-1 A-2]", got)
		}
		if !strings.Contains(e.stderr.String(), "p72-fix: filed under A-2\n") {
			t.Errorf("stderr = %q", e.stderr)
		}
	})
	t.Run("Replace sets exactly the listed IDs, says Review Board still lists the old ones, and keeps the bug entries", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1", "OLD-9")
		e.withPrompt(t, "replace", nil)
		e.a.afterPost(listed("A-1,A-2"), post("4567", server))
		if got := bugsOf(t, e); !slices.Equal(got, []string{"A-1", "A-2"}) {
			t.Errorf("bugs = %q, want exactly [A-1 A-2]", got)
		}
		if _, ok := e.loaded(t).bug("OLD-9"); !ok {
			t.Error("the bug entry OLD-9 was removed; only the request's list may change")
		}
		if want := "p72-fix: filed under A-1, A-2 only (Review Board still lists the old bugs)\n"; !strings.Contains(e.stderr.String(), want) {
			t.Errorf("stderr = %q, want it to hold %q", e.stderr, want)
		}
	})
	t.Run("Skip and a cancel leave the record and the output alone", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1", "OLD-9")
		before, _ := os.ReadFile(e.records)
		e.withPrompt(t, "skip", nil)
		e.a.afterPost(listed("A-2"), post("4567", server))
		if after, _ := os.ReadFile(e.records); !bytes.Equal(before, after) {
			t.Errorf("rbt.reviews.yaml changed:\n%s", after)
		}
		if e.promptCalls != 1 || e.stderr.Len() != 0 {
			t.Errorf("prompt calls %d, stderr %q, want one call and no line", e.promptCalls, e.stderr)
		}
	})
	t.Run("a prompt that fails changes nothing and says why", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1")
		before, _ := os.ReadFile(e.records)
		e.withPrompt(t, "", errors.New("boom"))
		e.a.afterPost(listed("A-1,A-2"), post("4567", server))
		if after, _ := os.ReadFile(e.records); !bytes.Equal(before, after) {
			t.Errorf("rbt.reviews.yaml changed:\n%s", after)
		}
		if !strings.Contains(e.stderr.String(), "boom") {
			t.Errorf("stderr = %q, want the reason", e.stderr)
		}
	})
	t.Run("an update never drops a bug: the record's own IDs never prompt, and no terminal only appends", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1", "OLD-9")
		e.a.afterPost(listed("A-1"), post("4567", server))
		if e.stderr.Len() != 0 {
			t.Errorf("stderr = %q, want silence for IDs the record has", e.stderr)
		}
		e.a.afterPost(listed("A-1,A-2"), post("4567", server))
		if got := bugsOf(t, e); !slices.Equal(got, []string{"A-1", "OLD-9", "A-2"}) {
			t.Errorf("bugs = %q, want OLD-9 kept: [A-1 OLD-9 A-2]", got)
		}
	})
	t.Run("an update-shaped plan with a new ID asks once, naming only the new ID", func(t *testing.T) {
		plan := planOf(server, 2, "--server="+server, "--bugs-closed=A-1,A-2", "-r", "4567")
		plan.Verb = "post"
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1")
		e.withPrompt(t, "append", nil)
		e.a.afterPost(plan, post("4567", server))
		if e.promptCalls != 1 || strings.Contains(e.promptTitle, "A-1") || !strings.Contains(e.promptTitle, "A-2") {
			t.Fatalf("prompt calls %d, title %q, want one call naming A-2 only", e.promptCalls, e.promptTitle)
		}
		if got := bugsOf(t, e); !slices.Equal(got, []string{"A-1", "A-2"}) {
			t.Errorf("bugs = %q, want [A-1 A-2]", got)
		}
		e2 := newOfferEnv(t, "")
		seedFix(t, e2, "A-1")
		e2.a.afterPost(plan, post("4567", server))
		if got := bugsOf(t, e2); !slices.Equal(got, []string{"A-1", "A-2"}) || !strings.Contains(e2.stderr.String(), "p72-fix: filed under A-2\n") {
			t.Errorf("without a terminal: bugs = %q, stderr %q", got, e2.stderr)
		}
	})
	t.Run("an invalid ID is reported and never recorded", func(t *testing.T) {
		e := newOfferEnv(t, "")
		seedFix(t, e, "A-1")
		e.a.afterPost(listed("A-1,B\tC"), post("4567", server))
		if !strings.Contains(e.stderr.String(), "not recording bug ID: ") {
			t.Errorf("stderr = %q, want the not-recording line", e.stderr)
		}
		if got := bugsOf(t, e); !slices.Equal(got, []string{"A-1"}) {
			t.Errorf("bugs = %q, want [A-1]", got)
		}
	})
}

// TestAfterPostAutoSave: the no-terminal save of a post that carried bug IDs copes
// with another terminal writing meanwhile (the suggested alias is taken: retry on a
// fresh read, at most 3 attempts; the request was saved: silence) and, when it
// cannot save, prints a hint that carries the IDs; without IDs the hint is Phase 4's
// text byte for byte (D-04, D-16).
func TestAfterPostAutoSave(t *testing.T) {
	const server = "https://rb.test"
	plan := planOf(server, 0, "--bugs-closed=A-1,A-2")
	// raceOn makes gitBranch, which the save calls after it read the records and
	// before it writes, seed the record clash(n) returns, like another terminal
	// saving at that moment; it counts the attempts.
	raceOn := func(e *offerEnv, t *testing.T, clash func(n int) *Request) *int {
		calls := new(int)
		gitBranch = func() string {
			*calls++
			if q := clash(*calls); q != nil {
				e.seed(t, *q)
			}
			return ""
		}
		return calls
	}

	t.Run("the suggested alias was taken meanwhile: the retry saves under the next free one, once", func(t *testing.T) {
		e := newOfferEnv(t, "")
		raceOn(e, t, func(n int) *Request {
			if n == 1 {
				return &Request{Alias: "rr77", Server: server, ID: 1, ServerSource: sourceProfile}
			}
			return nil
		})
		e.a.afterPost(plan, post("77", server))
		q, ok := e.loaded(t).byID(server, 77)
		if !ok || q.Alias != "rr77-2" || !slices.Equal(q.Bugs, []string{"A-1", "A-2"}) {
			t.Fatalf("record = %+v (found %v), want rr77-2 under A-1, A-2\nstderr: %s", q, ok, e.stderr)
		}
		if n := strings.Count(e.stderr.String(), "saved review request 77 as rr77-2 (bugs A-1, A-2)\n"); n != 1 {
			t.Errorf("the saved line appears %d times, want once; stderr %q", n, e.stderr)
		}
		if strings.Contains(e.stderr.String(), "not saved") || strings.Contains(e.stderr.String(), "save with") {
			t.Errorf("stderr = %q, want no failure text", e.stderr)
		}
	})
	t.Run("saved meanwhile by another terminal: silence, nothing of ours is written", func(t *testing.T) {
		for name, other := range map[string]string{"another alias": "other", "the suggested alias": "rr77"} {
			e := newOfferEnv(t, "")
			raceOn(e, t, func(n int) *Request {
				if n == 1 {
					return &Request{Alias: other, Server: server, ID: 77, ServerSource: sourceProfile}
				}
				return nil
			})
			e.a.afterPost(plan, post("77", server))
			if e.stderr.Len() != 0 {
				t.Errorf("%s: stderr = %q, want silence", name, e.stderr)
			}
			if recs := e.loaded(t); len(recs.Requests) != 1 || recs.Requests[0].Alias != other || len(recs.Bugs) != 0 {
				t.Errorf("%s: records = %+v, want only the other terminal's request and no bugs", name, recs)
			}
		}
	})
	t.Run("three clashes in a row: not saved, the reason and a hint with the IDs, after exactly three attempts", func(t *testing.T) {
		e := newOfferEnv(t, "")
		calls := raceOn(e, t, func(n int) *Request {
			return &Request{Alias: []string{"", "rr77", "rr77-2", "rr77-3", "rr77-4"}[n], Server: server, ID: n, ServerSource: sourceProfile}
		})
		e.a.afterPost(plan, post("77", server))
		if *calls != 3 {
			t.Errorf("the save was attempted %d times, want 3", *calls)
		}
		want := "review request 77 created — save with: rv alias add 77 <alias> --bug A-1 --bug A-2\n"
		if out := e.stderr.String(); !strings.Contains(out, "review request 77 created, not saved: ") || !strings.Contains(out, "already used") || !strings.HasSuffix(out, want) {
			t.Errorf("stderr = %q, want the reason and %q", out, want)
		}
		if _, ok := e.loaded(t).byID(server, 77); ok {
			t.Error("review request 77 was saved")
		}
	})
	t.Run("the hint carries the IDs when no server can be recorded, each one quoted for a shell", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.a.afterPost(planOf("", 0, "--bugs-closed=A-1,A$(x);y"), post("77", "https://u:p@rb.test"))
		want := "review request 77 created — save with: rv alias add 77 <alias> --bug A-1 --bug 'A$(x);y'\n"
		if got := e.stderr.String(); !strings.HasSuffix(got, want) {
			t.Errorf("stderr = %q, want it to end with %q", got, want)
		}
	})
	t.Run("a refused save from the form carries the IDs, and without IDs is Phase 4's text", func(t *testing.T) {
		for _, tc := range []struct {
			plan Plan
			want string
		}{
			{planOf(server, 0, "--bugs-closed=A-1"), "review request 4567 created — save with: rv alias add 4567 <alias> --bug A-1\n"},
			{planOf(server, 0), "review request 4567 created — save with: rv alias add 4567 <alias> --bug …\n"},
		} {
			e := newOfferEnv(t, "")
			e.seed(t, Request{Alias: "dup", Server: server, ID: 1, ServerSource: sourceProfile})
			e.withTTY(t, func(a *offerAnswer) error { a.Alias = "dup"; return nil })
			e.a.afterPost(tc.plan, post("4567", server))
			if !strings.HasSuffix(e.stderr.String(), tc.want) {
				t.Errorf("stderr = %q, want it to end with %q", e.stderr, tc.want)
			}
		}
	})
}

// TestAfterPostDetected: every ID detection found for the post, ticked in the
// checklist or not, pre-fills the save form after the IDs rbt was sent: a recorded
// bug is ticked in the existing-bugs list, any other goes to the new-bug field,
// each once. Without a terminal only the IDs rbt was sent are filed; a detected-only
// ID is never recorded (D-19, D-24, T-04.4-39).
func TestAfterPostDetected(t *testing.T) {
	const server = "https://rb.test"
	detectedPlan := func(argv ...string) Plan {
		p := planOf(server, 0, argv...)
		p.Detected = []detected{
			{ID: "JIRA-12", Source: "branch JIRA-12-fix", FromBranch: true},
			{ID: "JIRA-15", Source: "commit 3f2a1c: fix null deref"},
			{ID: "OLD-1", Source: "commit 9b8c7d: follow up"},
		}
		return p
	}
	t.Run("a terminal: sent IDs first, then every detected one; a recorded bug is ticked", func(t *testing.T) {
		e := newOfferEnv(t, "")
		if err := e.store().AddBug(Bug{ID: "OLD-1"}); err != nil {
			t.Fatal(err)
		}
		e.withTTY(t, nil)
		e.a.afterPost(detectedPlan("--bugs-closed=JIRA-12"), post("77", server))
		if e.formCalls != 1 {
			t.Fatalf("the form ran %d times, want once\nstderr: %s", e.formCalls, e.stderr)
		}
		if e.asked.NewBug != "JIRA-12, JIRA-15" {
			t.Errorf("the new-bug field was pre-filled with %q, want %q", e.asked.NewBug, "JIRA-12, JIRA-15")
		}
		if !slices.Equal(e.asked.Bugs, []string{"OLD-1"}) {
			t.Errorf("the ticked bugs were %q, want [OLD-1]", e.asked.Bugs)
		}
		q, ok := e.loaded(t).byID(server, 77)
		if !ok || !slices.Equal(q.Bugs, []string{"OLD-1", "JIRA-12", "JIRA-15"}) {
			t.Errorf("record = %+v (found %v), want it filed under OLD-1, JIRA-12, JIRA-15", q, ok)
		}
	})
	t.Run("a sent ID that is recorded comes before a detected recorded one", func(t *testing.T) {
		e := newOfferEnv(t, "")
		for _, id := range []string{"OLD-1", "SENT-1"} {
			if err := e.store().AddBug(Bug{ID: id}); err != nil {
				t.Fatal(err)
			}
		}
		e.withTTY(t, nil)
		e.a.afterPost(detectedPlan("--bugs-closed=SENT-1,JIRA-12"), post("77", server))
		if !slices.Equal(e.asked.Bugs, []string{"SENT-1", "OLD-1"}) {
			t.Errorf("the ticked bugs were %q, want [SENT-1 OLD-1]", e.asked.Bugs)
		}
		if e.asked.NewBug != "JIRA-12, JIRA-15" {
			t.Errorf("the new-bug field was pre-filled with %q, want %q", e.asked.NewBug, "JIRA-12, JIRA-15")
		}
	})
	t.Run("nothing sent: the detected IDs alone pre-fill the form", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.withTTY(t, nil)
		e.a.afterPost(detectedPlan(), post("77", server))
		if e.asked.NewBug != "JIRA-12, JIRA-15, OLD-1" || len(e.asked.Bugs) != 0 {
			t.Errorf("the form was pre-filled with new %q, ticked %q, want new %q and none ticked", e.asked.NewBug, e.asked.Bugs, "JIRA-12, JIRA-15, OLD-1")
		}
	})
	t.Run("no detection: the pre-fill is the sent IDs only, as before", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.withTTY(t, nil)
		e.a.afterPost(planOf(server, 0, "--bugs-closed=JIRA-12"), post("77", server))
		if e.asked.NewBug != "JIRA-12" || len(e.asked.Bugs) != 0 {
			t.Errorf("the form was pre-filled with new %q, ticked %q, want new JIRA-12 and none ticked", e.asked.NewBug, e.asked.Bugs)
		}
	})
	t.Run("no terminal: only the sent ID is filed; detected-only IDs are not recorded", func(t *testing.T) {
		e := newOfferEnv(t, "")
		if err := e.store().AddBug(Bug{ID: "OLD-1"}); err != nil {
			t.Fatal(err)
		}
		e.a.afterPost(detectedPlan("--bugs-closed=JIRA-12"), post("77", server))
		recs := e.loaded(t)
		q, ok := recs.byID(server, 77)
		if !ok || !slices.Equal(q.Bugs, []string{"JIRA-12"}) {
			t.Fatalf("record = %+v (found %v), want it filed under JIRA-12 only\nstderr: %s", q, ok, e.stderr)
		}
		if _, made := recs.bug("JIRA-15"); made {
			t.Error("the detected-only JIRA-15 was recorded")
		}
		if got := e.stderr.String(); !strings.HasSuffix(got, "saved review request 77 as rr77 (bug JIRA-12)\n") {
			t.Errorf("stderr = %q, want the save line naming JIRA-12 only", got)
		}
	})
	t.Run("no terminal and nothing sent: only the hint, nothing filed", func(t *testing.T) {
		e := newOfferEnv(t, "")
		e.a.afterPost(detectedPlan(), post("77", server))
		want := "review request 77 created — save with: rv alias add 77 <alias> --bug …\n"
		if got := e.stderr.String(); got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if _, err := os.Stat(e.records); !os.IsNotExist(err) {
			t.Errorf("rbt.reviews.yaml exists (stat err %v)", err)
		}
	})
}

// TestValidNewBugs: the new-bug field is empty, or a list split like rbt splits it
// (comma and space) whose every element is a valid bug ID; a tab and a leading "-"
// are refused.
func TestValidNewBugs(t *testing.T) {
	for _, ok := range []string{"", "  ", "A-1", "A-1, A-2", "A-1 A-2", "A-1,A-2", ",", " A-1 ,, A-2 "} {
		if err := validNewBugs(ok); err != nil {
			t.Errorf("validNewBugs(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"A-1,\tB", "A\tB", "A-1 \x1b[31m", strings.Repeat("x", 65), "A-1, " + strings.Repeat("y", 65), "-x", "A-1, -x", "--bug"} {
		if err := validNewBugs(bad); err == nil {
			t.Errorf("validNewBugs(%q) = nil, want a refusal", bad)
		}
	}
}

// TestAfterPostServer: the server a saved request gets is the one rbt was told (a
// --server the user typed, else the profile's), and only when neither exists the
// URL prefix of the review rbt printed, marked derived (RESEARCH Pattern 4, T-04-28).
func TestAfterPostServer(t *testing.T) {
	cases := []struct {
		name   string
		plan   Plan
		out    []byte
		server string
		source string
	}{
		{"the profile's server (injected into the line)", planOf("https://rb.test", 1, "--server=https://rb.test"),
			post("4567", "https://evil.example"), "https://rb.test", sourceProfile},
		{"the profile's server although rbt did not get it", planOf("https://rb.test", 0),
			post("4567", "https://evil.example"), "https://rb.test", sourceProfile},
		{"a --server the user typed beats the profile", planOf("https://rb.test", 0, "--server", "https://rb.user"),
			post("4567", "https://rb.test"), "https://rb.user", sourceFlag},
		{"a --server=URL the user typed", planOf("https://rb.test", 0, "--server=https://rb.user"),
			post("4567", "https://rb.test"), "https://rb.user", sourceFlag},
		{"neither: the URL prefix, derived", planOf("", 0),
			post("4567", "https://rb.test/s/site"), "https://rb.test/s/site", sourceDerived},
		{"a profile server that is not a URL falls back to the derived one", planOf("rb.test", 0),
			post("4567", "https://rb.real"), "https://rb.real", sourceDerived},
		{"a --server rbt would not read as the server falls back to the derived one", planOf("", 0, "HEAD", "--server", "https://rb.late"),
			post("4567", "https://rb.real"), "https://rb.real", sourceDerived},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newOfferEnv(t, "")
			e.withTTY(t, func(a *offerAnswer) error { a.Alias = "saved"; return nil })
			e.a.afterPost(tc.plan, tc.out)
			recs := e.loaded(t)
			if len(recs.Requests) != 1 {
				t.Fatalf("records = %+v\nstderr: %s", recs.Requests, e.stderr)
			}
			if q := recs.Requests[0]; q.Server != tc.server || q.ServerSource != tc.source {
				t.Errorf("server = %q (%s), want %q (%s)", q.Server, q.ServerSource, tc.server, tc.source)
			}
		})
	}
}

// postWrapEnv is an offerEnv whose App also runs a.wrap: real rbt is a seam that
// records the argv it is called with and prints rbt's post output, and no terminal
// is open. The core is not asked unless a test gives one.
type postWrapEnv struct {
	*offerEnv
	argv [][]string
}

func newPostWrapEnv(t *testing.T, id, server string) *postWrapEnv {
	t.Helper()
	e := &postWrapEnv{offerEnv: newOfferEnv(t, "")}
	oldLook, oldChild := lookRbt, runChildFn
	t.Cleanup(func() { lookRbt, runChildFn = oldLook, oldChild })
	lookRbt = func() (string, error) { return "/fake/bin/rbt", nil }
	runChildFn = func(path string, argv, envv []string, tee bool) (int, []byte, error) {
		e.argv = append(e.argv, slices.Clone(argv))
		return 0, post(id, server), nil
	}
	return e
}

// TestPostBugsNoTTY: without a terminal, a post that carried bug IDs is saved by
// itself under the suggested alias, filed under those bugs, with one stderr line per
// created bug and one for the save; a post without IDs only gets the Phase 4 hint
// and no new query to the core (D-03, D-04, D-09, D-16, RBT-11, RBT-13).
func TestPostBugsNoTTY(t *testing.T) {
	const hint = "review request 77 created — save with: rv alias add 77 <alias> --bug …\n"
	t.Run("--bug twice: one --bugs-closed to rbt and the request is saved under both bugs", func(t *testing.T) {
		e := newPostWrapEnv(t, "77", "https://rb.test")
		rc := e.a.wrap([]string{"post", "--bug", "A-1", "--bug", "A-2"})
		if rc != 0 {
			t.Fatalf("rc = %d, want 0\nstderr: %s", rc, e.stderr)
		}
		if want := [][]string{{"rbt", "post", "--bugs-closed=A-1,A-2"}}; !slices.EqualFunc(e.argv, want, slices.Equal[[]string]) {
			t.Fatalf("rbt was called with %q, want %q", e.argv, want)
		}
		recs := e.loaded(t)
		q, ok := recs.byID("https://rb.test", 77)
		if !ok {
			t.Fatalf("review request 77 was not saved; records %+v\nstderr: %s", recs.Requests, e.stderr)
		}
		if q.Alias != "rr77" || !slices.Equal(q.Bugs, []string{"A-1", "A-2"}) {
			t.Errorf("record = %+v, want alias rr77 under A-1, A-2", q)
		}
		for _, id := range []string{"A-1", "A-2"} {
			if _, ok := recs.bug(id); !ok {
				t.Errorf("bug %s was not created: %+v", id, recs.Bugs)
			}
		}
		out := e.stderr.String()
		order := []string{
			"created bug A-1 (see rbt bug edit)\n",
			"created bug A-2 (see rbt bug edit)\n",
			"saved review request 77 as rr77 (bugs A-1, A-2)\n",
		}
		at := 0
		for _, line := range order {
			i := strings.Index(out[at:], line)
			if i < 0 {
				t.Fatalf("stderr %q lacks %q (in order)", out, line)
			}
			at += i + len(line)
		}
		if strings.Contains(out, "save with:") {
			t.Errorf("stderr %q still carries the hint", out)
		}
		if e.stdout.Len() != 0 {
			t.Errorf("stdout = %q, want nothing", e.stdout)
		}
	})
	t.Run("no IDs: nothing is saved, the Phase 4 hint, and the core is not asked", func(t *testing.T) {
		e := newPostWrapEnv(t, "77", "https://rb.test")
		if rc := e.a.wrap([]string{"post"}); rc != 0 {
			t.Fatalf("rc = %d, want 0", rc)
		}
		if _, err := os.Stat(e.records); !os.IsNotExist(err) {
			t.Errorf("a records file exists (stat err %v)", err)
		}
		if !strings.HasSuffix(e.stderr.String(), hint) {
			t.Errorf("stderr = %q, want it to end with the hint %q", e.stderr, hint)
		}
		if strings.Count(e.stderr.String(), "\n") != 2 {
			t.Errorf("stderr = %q, want the profile line and the hint only", e.stderr)
		}
		if e.a.repoAsked {
			t.Error("the core was asked for the repo on a post without bug IDs")
		}
	})
	t.Run("--bugs-closed twice: merged into one token and the record gets every ID (WR-01)", func(t *testing.T) {
		e := newPostWrapEnv(t, "77", "https://rb.test")
		if rc := e.a.wrap([]string{"post", "--bugs-closed", "A-1", "--bugs=A-2"}); rc != 0 {
			t.Fatalf("rc = %d, want 0\nstderr: %s", rc, e.stderr)
		}
		if want := [][]string{{"rbt", "post", "--bugs-closed=A-1,A-2"}}; !slices.EqualFunc(e.argv, want, slices.Equal[[]string]) {
			t.Fatalf("rbt was called with %q, want %q", e.argv, want)
		}
		q, ok := e.loaded(t).byID("https://rb.test", 77)
		if !ok || !slices.Equal(q.Bugs, []string{"A-1", "A-2"}) {
			t.Errorf("record = %+v (found %v), want it under A-1, A-2\nstderr: %s", q, ok, e.stderr)
		}
		if !strings.Contains(e.stderr.String(), "saved review request 77 as rr77 (bugs A-1, A-2)\n") {
			t.Errorf("stderr = %q, want the save line naming both bugs", e.stderr)
		}
	})
	t.Run("an ID starting with - is reported and not recorded, rbt's argv is untouched by it (WR-02)", func(t *testing.T) {
		e := newPostWrapEnv(t, "77", "https://rb.test")
		if rc := e.a.wrap([]string{"post", "--bugs-closed=-x,A-1"}); rc != 0 {
			t.Fatalf("rc = %d, want 0", rc)
		}
		if want := [][]string{{"rbt", "post", "--bugs-closed=-x,A-1"}}; !slices.EqualFunc(e.argv, want, slices.Equal[[]string]) {
			t.Fatalf("rbt was called with %q, want %q", e.argv, want)
		}
		if !strings.Contains(e.stderr.String(), `not recording bug ID: bug id "-x" must not start with "-"`) {
			t.Errorf("stderr = %q, want the leading-dash not-recording line", e.stderr)
		}
		q, ok := e.loaded(t).byID("https://rb.test", 77)
		if !ok || !slices.Equal(q.Bugs, []string{"A-1"}) {
			t.Errorf("record = %+v (found %v), want it under A-1 only", q, ok)
		}
		if _, ok := e.loaded(t).bug("-x"); ok {
			t.Error("bug -x was created")
		}
	})
	t.Run("--bug=-x is refused before rbt runs (WR-02)", func(t *testing.T) {
		e := newPostWrapEnv(t, "77", "https://rb.test")
		if rc := e.a.wrap([]string{"post", "--bug=-x"}); rc != 2 {
			t.Fatalf("rc = %d, want 2\nstderr: %s", rc, e.stderr)
		}
		if len(e.argv) != 0 {
			t.Errorf("rbt was called with %q, want no call", e.argv)
		}
		if !strings.Contains(e.stderr.String(), `--bug: bug id "-x" must not start with "-"`) {
			t.Errorf("stderr = %q, want the leading-dash refusal", e.stderr)
		}
	})
	t.Run("an invalid ID is reported and not recorded, rbt's argv is untouched by it", func(t *testing.T) {
		e := newPostWrapEnv(t, "77", "https://rb.test")
		if rc := e.a.wrap([]string{"post", "--bugs-closed=A\tB,C"}); rc != 0 {
			t.Fatalf("rc = %d, want 0", rc)
		}
		if want := [][]string{{"rbt", "post", "--bugs-closed=A\tB,C"}}; !slices.EqualFunc(e.argv, want, slices.Equal[[]string]) {
			t.Fatalf("rbt was called with %q, want %q", e.argv, want)
		}
		if !strings.Contains(e.stderr.String(), "not recording bug ID: ") {
			t.Errorf("stderr = %q, want the not-recording line", e.stderr)
		}
		q, ok := e.loaded(t).byID("https://rb.test", 77)
		if !ok || !slices.Equal(q.Bugs, []string{"C"}) {
			t.Errorf("record = %+v (found %v), want it under C only", q, ok)
		}
	})
}

// TestOrderBugOptions: the ticked bugs come first in the order the post line gave
// them, then every other bug in the given (most recently used) order; a ticked ID
// that is no option is left out, since it belongs in the new-bug field (D-19).
func TestOrderBugOptions(t *testing.T) {
	opts := []Bug{{ID: "C"}, {ID: "B"}, {ID: "A"}, {ID: "E"}, {ID: "D"}}
	cases := []struct {
		name   string
		ticked []string
		want   []string
	}{
		{"ticked first, unknown ticks dropped", []string{"A", "X"}, []string{"A", "C", "B", "E", "D"}},
		{"ticks in the post line's order", []string{"D", "B"}, []string{"D", "B", "C", "A", "E"}},
		{"a repeated tick counts once", []string{"E", "E"}, []string{"E", "C", "B", "A", "D"}},
		{"no ticks: unchanged", nil, []string{"C", "B", "A", "E", "D"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := slices.Clone(opts)
			if got := bugIDList(orderBugOptions(opts, c.ticked)); !slices.Equal(got, c.want) {
				t.Errorf("orderBugOptions(%v) = %v, want %v", c.ticked, got, c.want)
			}
			if !slices.Equal(opts, before) {
				t.Errorf("orderBugOptions changed its input: %v", opts)
			}
		})
	}
}

// fieldTitles is the titles a field set reports, in field order.
func (s offerFieldSet) fieldTitles() []string { return slices.Clone(s.titles) }

// TestOfferFormOrder (D-19): the save and edit forms ask for the new bug first,
// then the existing bugs (ticked first, then in the order given: most recently
// used first), then the alias and the note; without recorded bugs there is no
// list; the new-bug field is focused when the form starts.
func TestOfferFormOrder(t *testing.T) {
	bugs := []Bug{{ID: "C", Title: "third"}, {ID: "B"}, {ID: "A", Title: "first"}}
	t.Run("with bugs: new bug, existing bugs, alias, note", func(t *testing.T) {
		a := &offerAnswer{Bugs: []string{"A"}, NewBug: "X-1", Alias: "p72-fix"}
		set := offerFields(bugs, a)
		want := []string{"new bug (optional)", "existing bugs (space picks)", "alias", "note (optional)"}
		if got := set.fieldTitles(); !slices.Equal(got, want) {
			t.Fatalf("titles = %q, want %q", got, want)
		}
		if len(set.fields) != 4 || len(set.checks) != 4 || len(set.list) != 4 {
			t.Fatalf("fields %d, checks %d, list flags %d, want 4 each", len(set.fields), len(set.checks), len(set.list))
		}
		if want := []bool{false, true, false, false}; !slices.Equal(set.list, want) {
			t.Errorf("list flags = %v, want %v", set.list, want)
		}
		if set.bugList == nil || set.fields[1] != huh.Field(set.bugList) {
			t.Fatalf("the second field is %T, want the wrapped bug list", set.fields[1])
		}
		if got, want := bugIDList(set.options), bugIDList(orderBugOptions(bugs, a.Bugs)); !slices.Equal(got, want) {
			t.Errorf("options = %v, want %v", got, want)
		}
		view := set.bugList.View()
		ia, ic, ib := strings.Index(view, "A first"), strings.Index(view, "C third"), strings.Index(view, "B")
		if ia < 0 || ic < 0 || ib < 0 || ia > ic || ic > ib {
			t.Errorf("the list does not draw A, C, B in that order:\n%s", view)
		}
		form := huh.NewForm(huh.NewGroup(set.fields...))
		form.Init()
		if form.GetFocusedField() != set.fields[0] {
			t.Errorf("the focused field is %T, want the new-bug input first", form.GetFocusedField())
		}
	})
	t.Run("without bugs: new bug, alias, note", func(t *testing.T) {
		set := offerFields(nil, &offerAnswer{Alias: "p72-fix"})
		if got, want := set.fieldTitles(), []string{"new bug (optional)", "alias", "note (optional)"}; !slices.Equal(got, want) {
			t.Errorf("titles = %q, want %q", got, want)
		}
		if set.bugList != nil || len(set.fields) != 3 || slices.Contains(set.list, true) {
			t.Errorf("a form without bugs has a list: %d fields, list flags %v", len(set.fields), set.list)
		}
	})
	t.Run("every check still holds", func(t *testing.T) {
		a := &offerAnswer{NewBug: "-x", Alias: "taken", Taken: func(s string) bool { return s == "taken" }}
		set := offerFields(bugs, a)
		if len(set.checks) != 4 {
			t.Fatalf("%d checks, want 4", len(set.checks))
		}
		if err := set.checks[0](); err == nil {
			t.Error("the new-bug check accepts -x")
		}
		if set.checks[1] != nil {
			t.Error("the bug list has a check, want none")
		}
		if err := set.checks[2](); err == nil || !strings.Contains(err.Error(), "already used") {
			t.Errorf("the alias check: %v, want already used", err)
		}
		a.NewBug, a.Alias, a.Note = "A-1, A-2", "free", "bad\x1b"
		if err := set.checks[0](); err != nil {
			t.Errorf("the new-bug check refuses A-1, A-2: %v", err)
		}
		if err := set.checks[2](); err != nil {
			t.Errorf("the alias check refuses free: %v", err)
		}
		if err := set.checks[3](); err == nil {
			t.Error("the note check accepts an escape character")
		}
	})
}

// TestOfferFormHint (D-02, D-03): the existing-bugs list has the shared list
// footer for a four-field form and no hidden / filter.
func TestOfferFormHint(t *testing.T) {
	a := &offerAnswer{Alias: "p72-fix"}
	set := offerFields([]Bug{{ID: "A-1"}, {ID: "A-2"}}, a)
	if set.bugList == nil {
		t.Fatal("no bug list")
	}
	if got, want := helpTexts(set.bugList.KeyBinds()), helpTexts(formrun.ListKeys(4, 1)); !slices.Equal(got, want) {
		t.Errorf("KeyBinds = %q, want %q", got, want)
	}
	huh.NewForm(huh.NewGroup(set.fields...)).Init()
	set.bugList.Focus()
	set.bugList.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if len(a.Bugs) != 0 {
		t.Errorf("/ changed the ticks to %v", a.Bugs)
	}
	set.bugList.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if !slices.Equal(a.Bugs, []string{"A-1"}) {
		t.Errorf("space after / left the ticks %v, want [A-1]: the / filter opened", a.Bugs)
	}
}

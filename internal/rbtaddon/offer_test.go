package rbtaddon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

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
	oldTTY, oldForm, oldBranch := openTTY, runOfferForm, gitBranch
	t.Cleanup(func() { openTTY, runOfferForm, gitBranch = oldTTY, oldForm, oldBranch })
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

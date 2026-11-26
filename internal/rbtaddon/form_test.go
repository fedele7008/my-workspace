package rbtaddon

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"my-workspace/internal/formrun"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// TestMain makes every test start without a controlling terminal, so no host test
// can open the form (or the link question) on a developer's real terminal. A test
// that wants a terminal sets openTTY itself and restores it.
func TestMain(m *testing.M) {
	openTTY = func() (*os.File, error) { return nil, errors.New("no controlling terminal in tests") }
	os.Exit(m.Run())
}

// repoListBody is a repo.list answer with p72 and p73 (and a repo without an
// alias, named by its directory).
const repoListBody = `{"profiles":[` +
	`{"alias":"p72","dir":"prod-7.2","project":"prod","version":"7.2","path":"/w/prod-7.2"},` +
	`{"alias":"p73","dir":"prod-7.3","project":"prod","version":"7.3","path":"/w/prod-7.3"},` +
	`{"dir":"notes","project":"notes","path":"/w/notes"}],"truncated":false}`

// formCall is what the stubbed form was asked.
type formCall struct {
	title  string
	p      Profile
	repos  []protocol.RepoListEntry
	linked map[string]bool
}

// stubForm gives the profile verbs a terminal and a form that answers with fill:
// fill edits the profile and returns the ticked repos, as the real form does when
// it is saved. It returns the calls the form saw.
func stubForm(t *testing.T, fill func(p *Profile) (map[string]bool, error)) *[]formCall {
	t.Helper()
	oldTTY, oldForm := openTTY, runProfileForm
	t.Cleanup(func() { openTTY, runProfileForm = oldTTY, oldForm })
	openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	var calls []formCall
	runProfileForm = func(_ *os.File, title string, p *Profile, repos []protocol.RepoListEntry, linked map[string]bool) (map[string]bool, error) {
		c := formCall{title: title, p: *p, repos: repos, linked: map[string]bool{}}
		for k, v := range linked {
			c.linked[k] = v
		}
		c.p.Extra = slices.Clone(p.Extra)
		calls = append(calls, c)
		return fill(p)
	}
	return &calls
}

func linksOf(t *testing.T, e *cmdEnv) []Link {
	t.Helper()
	return loadLinks(t, e.store)
}

// TestProfileForm (D-19, D-15): on a terminal `profile add` and `profile edit` with no
// field flag ask the form instead of failing or creating an empty profile; the
// answers become the same Profile as the equivalent flags, and the repos ticked in
// the linked-repos field become exact links of the profile.
func TestProfileForm(t *testing.T) {
	t.Run("add: the answers equal the flags, and the ticked repos are linked", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		e.a.Ctx.Core = fakeCore(t, 0, repoListBody)
		calls := stubForm(t, func(p *Profile) (map[string]bool, error) {
			p.Server, p.Repository, p.TargetGroups = "https://rb.test", "core", "core,infra"
			p.Publish, p.Markdown = true, true
			p.Extra = []string{"--depends-on=12"}
			return map[string]bool{"p72": true, "notes": true}, nil
		})
		if rc := runProfile(e.a, []string{"add", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		if len(*calls) != 1 || (*calls)[0].title != "add rbt profile work" {
			t.Fatalf("form calls = %+v", *calls)
		}
		if got := len((*calls)[0].repos); got != 3 {
			t.Errorf("the form was offered %d repos, want 3", got)
		}
		want := Profile{Name: "work", Server: "https://rb.test", Repository: "core", TargetGroups: "core,infra",
			Publish: true, Markdown: true, Extra: []string{"--depends-on=12"}}
		// The same profile through the flags.
		viaFlags := newCmdEnv(t, "review", nil)
		if rc := runProfile(viaFlags.a, []string{"add", "work", "--server", "https://rb.test", "--repository", "core",
			"--target-groups", "core,infra", "--publish", "--markdown", "--extra", "--depends-on=12"}); rc != 0 {
			t.Fatalf("flags rc = %d: %s", rc, viaFlags.errb)
		}
		got, _, err := e.store.Load()
		if err != nil {
			t.Fatal(err)
		}
		flagged, _, _ := viaFlags.store.Load()
		if len(got.Profiles) != 1 || !sameProfile(got.Profiles[0], want) || !sameProfile(got.Profiles[0], flagged.Profiles[0]) {
			t.Errorf("profile = %+v, want %+v (flags: %+v)", got.Profiles, want, flagged.Profiles)
		}
		if links := linksOf(t, e); !slices.Equal(links, []Link{{"p72", "work"}, {"notes", "work"}}) {
			t.Errorf("links = %v, want p72 and notes -> work in the order the repos are listed", links)
		}
		for _, w := range []string{"saved rbt profile work", "linked p72 -> work", "linked notes -> work"} {
			if !strings.Contains(e.errb.String(), w) {
				t.Errorf("stderr lacks %q: %q", w, e.errb)
			}
		}
	})

	t.Run("add: Esc writes nothing and exits 130", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		e.a.Ctx.Core = fakeCore(t, 0, repoListBody)
		stubForm(t, func(p *Profile) (map[string]bool, error) {
			p.Server = "https://never.test"
			return map[string]bool{"p72": true}, formrun.ErrFormCancelled
		})
		if rc := runProfile(e.a, []string{"add", "tmp"}); rc != 130 {
			t.Errorf("rc = %d, want 130; stderr = %q", rc, e.errb)
		}
		if _, err := os.Stat(e.store.Path); !os.IsNotExist(err) {
			t.Errorf("rbt.yaml exists after a cancelled form (err %v):\n%s", err, e.file(t))
		}
	})

	t.Run("add: a taken name is refused before the form opens", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"))
		calls := stubForm(t, func(*Profile) (map[string]bool, error) { return nil, nil })
		if rc := runProfile(e.a, []string{"add", "work"}); rc != 2 || !strings.Contains(e.errb.String(), "rbt profile work already exists") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
		if len(*calls) != 0 {
			t.Error("the form opened for a name that is taken")
		}
		if rc := runProfile(e.a, []string{"add", "Bad Name"}); rc != 2 {
			t.Errorf("bad name rc = %d, want 2", rc)
		}
		if len(*calls) != 0 {
			t.Error("the form opened for an invalid name")
		}
	})

	t.Run("add with a flag never opens the form", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		calls := stubForm(t, func(*Profile) (map[string]bool, error) { return nil, nil })
		if rc := runProfile(e.a, []string{"add", "work", "--server", "https://rb.test"}); rc != 0 || len(*calls) != 0 {
			t.Errorf("rc = %d, form calls = %d, stderr = %q", rc, len(*calls), e.errb)
		}
	})

	t.Run("add: the repo add-on is off, so no links are offered and the profile is still saved", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		e.a.Ctx.Core = fakeCore(t, 127, ``)
		calls := stubForm(t, func(p *Profile) (map[string]bool, error) {
			p.Server = "https://rb.test"
			return nil, nil
		})
		if rc := runProfile(e.a, []string{"add", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		if len((*calls)[0].repos) != 0 {
			t.Errorf("repos offered = %v, want none", (*calls)[0].repos)
		}
		if !strings.Contains(e.errb.String(), "links not offered: "+noteRepoOff) {
			t.Errorf("stderr lacks the reason: %q", e.errb)
		}
		if f, _, _ := e.store.Load(); len(f.Profiles) != 1 || f.Profiles[0].Server != "https://rb.test" {
			t.Errorf("profiles = %+v", f.Profiles)
		}
	})

	t.Run("edit: prefilled, exact links ticked, glob links never shown or changed", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"), named("other"))
		e.a.Ctx.Core = fakeCore(t, 0, repoListBody)
		for _, l := range []Link{{"p72", "work"}, {"p7*", "work"}, {"p73", "other"}} {
			if _, err := e.store.AddLink(l.Repo, l.Profile); err != nil {
				t.Fatal(err)
			}
		}
		calls := stubForm(t, func(p *Profile) (map[string]bool, error) {
			p.Server = "https://rb2.test"
			// p72 unticked, p73 (linked to other) ticked, notes ticked.
			return map[string]bool{"p73": true, "notes": true}, nil
		})
		if rc := runProfile(e.a, []string{"edit", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		c := (*calls)[0]
		if c.title != "edit rbt profile work" || c.p.Server != "https://work.example.com" {
			t.Errorf("the form was not prefilled: %+v", c)
		}
		if !c.linked["p72"] || c.linked["p7*"] || c.linked["p73"] || len(c.linked) != 1 {
			t.Errorf("linked = %v, want only the exact link p72", c.linked)
		}
		f, _, _ := e.store.Load()
		if p, _ := f.find("work"); p.Server != "https://rb2.test" {
			t.Errorf("server = %q after the edit", p.Server)
		}
		want := []Link{{"p7*", "work"}, {"p73", "work"}, {"notes", "work"}}
		if !slices.Equal(f.Links, want) {
			t.Errorf("links = %v, want %v", f.Links, want)
		}
		for _, w := range []string{"unlinked p72", "p73 was linked to other; now work", "linked notes -> work", "saved rbt profile work"} {
			if !strings.Contains(e.errb.String(), w) {
				t.Errorf("stderr lacks %q: %q", w, e.errb)
			}
		}
	})

	t.Run("edit: nothing changed writes nothing", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"))
		e.a.Ctx.Core = fakeCore(t, 0, repoListBody)
		if _, err := e.store.AddLink("p72", "work"); err != nil {
			t.Fatal(err)
		}
		before := e.file(t)
		stubForm(t, func(*Profile) (map[string]bool, error) { return map[string]bool{"p72": true}, nil })
		if rc := runProfile(e.a, []string{"edit", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		if e.file(t) != before {
			t.Errorf("rbt.yaml changed:\n%s\nwas:\n%s", e.file(t), before)
		}
		if !strings.Contains(e.errb.String(), "rbt profile work is already as given") {
			t.Errorf("stderr = %q", e.errb)
		}
	})

	t.Run("edit: Esc writes nothing and exits 130", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"))
		e.a.Ctx.Core = fakeCore(t, 0, repoListBody)
		before := e.file(t)
		stubForm(t, func(p *Profile) (map[string]bool, error) {
			p.Server = "https://never.test"
			return map[string]bool{"p72": true}, formrun.ErrFormCancelled
		})
		if rc := runProfile(e.a, []string{"edit", "work"}); rc != 130 {
			t.Errorf("rc = %d, want 130", rc)
		}
		if e.file(t) != before || len(linksOf(t, e)) != 0 {
			t.Error("a cancelled edit changed rbt.yaml")
		}
	})

	t.Run("edit: a missing profile is picked before the form opens", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"))
		calls := stubForm(t, func(*Profile) (map[string]bool, error) { return nil, nil })
		asked := stubPicks(t, pickAnswer{err: addonsdk.ErrCancelled})
		if rc := runProfile(e.a, []string{"edit", "nosuch"}); rc != 130 || len(*calls) != 0 {
			t.Errorf("rc = %d, form calls = %d, stderr = %q", rc, len(*calls), e.errb)
		}
		if len(*asked) != 1 || (*asked)[0].Query != "nosuch" {
			t.Errorf("asked %+v, want one pick with query nosuch", *asked)
		}
	})

	t.Run("edit with no terminal is still the usage error", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"))
		if rc := runProfile(e.a, []string{"edit", "work"}); rc != 2 || !strings.Contains(e.errb.String(), "on a terminal it opens the form") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
}

// TestProfileFormPieces: the small rules the form is built from.
func TestProfileFormPieces(t *testing.T) {
	t.Run("extra options are one per line, blanks dropped", func(t *testing.T) {
		got := extraLines("--depends-on=12\n\n  --summary=x  \r\n")
		if want := []string{"--depends-on=12", "--summary=x"}; !slices.Equal(got, want) {
			t.Errorf("extraLines = %q, want %q", got, want)
		}
	})
	t.Run("an extra line is checked like --extra", func(t *testing.T) {
		if err := checkExtraLines("--depends-on=12\n--nosuch=1"); err == nil || !strings.Contains(err.Error(), "--nosuch is not an rbt 0.6 option") {
			t.Errorf("err = %v", err)
		}
		if err := checkExtraLines(""); err != nil {
			t.Errorf("empty text: %v", err)
		}
	})
	t.Run("every text field has a title, and the bug lines come after parent", func(t *testing.T) {
		var keys []string
		for _, f := range profileFields {
			if !formText(f) {
				continue
			}
			keys = append(keys, f.key)
			if fieldTitles[f.key] == "" {
				t.Errorf("field %s has no form title", f.key)
			}
		}
		if len(keys) != 12 {
			t.Errorf("the form has %d text fields (%v), want 12", len(keys), keys)
		}
		if n := len(keys); n >= 2 && (keys[n-2] != "bug_from_branch" || keys[n-1] != "bug_url" || keys[n-3] != "parent") {
			t.Errorf("text field order = %v, want the bug lines last, after parent", keys)
		}
		if !strings.Contains(fieldTitles["bug_from_branch"], "optional") || !strings.Contains(fieldTitles["bug_url"], "optional") {
			t.Errorf("the bug lines must say they are optional: %q, %q", fieldTitles["bug_from_branch"], fieldTitles["bug_url"])
		}
	})
	t.Run("the bug lines are checked by their own rules, Enter on empty skips them", func(t *testing.T) {
		if err := profileFieldRule("bug_from_branch")("("); err == nil || !strings.Contains(err.Error(), "bug-from-branch") {
			t.Errorf("an invalid regex: err = %v", err)
		}
		if err := profileFieldRule("bug_url")("https://x/"); err == nil || !strings.Contains(err.Error(), "bug-url") {
			t.Errorf("a link without {id}: err = %v", err)
		}
		for _, key := range []string{"bug_from_branch", "bug_url", "server"} {
			if err := profileFieldRule(key)(""); err != nil {
				t.Errorf("%s: an empty line is refused: %v", key, err)
			}
		}
		if err := profileFieldRule("server")("a\x01b"); err == nil {
			t.Error("a control character in server is accepted")
		}
	})
	t.Run("add: the form's bug answers equal the flags", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		stubForm(t, func(p *Profile) (map[string]bool, error) {
			p.Server, p.BugURL, p.BugFromBranch = "https://rb.test", "https://jira.example/browse/{id}", "[A-Z]+-[0-9]+"
			return nil, nil
		})
		if rc := runProfile(e.a, []string{"add", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		viaFlags := newCmdEnv(t, "review", nil)
		if rc := runProfile(viaFlags.a, []string{"add", "work", "--server", "https://rb.test", "--bug-url", "https://jira.example/browse/{id}", "--bug-from-branch", "[A-Z]+-[0-9]+"}); rc != 0 {
			t.Fatalf("flags rc = %d: %s", rc, viaFlags.errb)
		}
		got, _, _ := e.store.Load()
		flagged, _, _ := viaFlags.store.Load()
		if len(got.Profiles) != 1 || !sameProfile(got.Profiles[0], flagged.Profiles[0]) || got.Profiles[0].BugURL == "" {
			t.Errorf("form %+v, flags %+v", got.Profiles, flagged.Profiles)
		}
	})
	t.Run("the repo options are named by alias, else directory, once each", func(t *testing.T) {
		opts := repoOptions([]protocol.RepoListEntry{
			{Alias: "p72", Dir: "prod-7.2", Project: "prod", Version: "7.2"},
			{Dir: "notes"},
			{Dir: "notes", Project: "dup"},
			{Alias: "p73", Dir: "prod-7.3", Project: "prod", Version: "7.3"},
		})
		var keys []string
		for _, o := range opts {
			keys = append(keys, o.key)
		}
		if want := []string{"p72", "notes", "p73"}; !slices.Equal(keys, want) {
			t.Errorf("keys = %v, want %v", keys, want)
		}
		if opts[0].label != "p72  prod 7.2" {
			t.Errorf("label = %q", opts[0].label)
		}
	})
	t.Run("exactLinksOf skips patterns and repos the list does not show", func(t *testing.T) {
		got := exactLinksOf([]Link{{"p72", "w"}, {"p7*", "w"}, {"gone", "w"}, {"p73", "x"}}, "w", []protocol.RepoListEntry{{Alias: "p72", Dir: "d"}, {Alias: "p73", Dir: "e"}})
		if len(got) != 1 || !got["p72"] {
			t.Errorf("exactLinksOf = %v", got)
		}
	})
}

package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// TestMain makes every test start without a controlling terminal, so no host test
// can open the form (or the link question) on a developer's real terminal. A test
// that wants a terminal sets openTTY itself and restores it.
func TestMain(m *testing.M) {
	openTTY = func() (*os.File, error) { return nil, errors.New("no controlling terminal in tests") }
	// No host test runs git for bug detection against the directory it runs in (the
	// developer's checkout): a test that wants a scan stubs scanForPost itself.
	scanForPost = func(string, bool) gitScan { return gitScan{} }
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
		if len(keys) != 11 {
			t.Errorf("the form has %d text fields (%v), want 11", len(keys), keys)
		}
		if n := len(keys); n >= 2 && (keys[n-1] != "bug_url" || keys[n-2] != "parent") {
			t.Errorf("text field order = %v, want the bug link last, after parent", keys)
		}
		if !strings.Contains(fieldTitles["bug_url"], "optional") {
			t.Errorf("the bug link must say it is optional: %q", fieldTitles["bug_url"])
		}
	})
	t.Run("the bug link is checked by its own rule, Enter on empty skips it", func(t *testing.T) {
		if err := profileFieldRule("bug_url")("https://x/"); err == nil || !strings.Contains(err.Error(), "bug-url") {
			t.Errorf("a link without {id}: err = %v", err)
		}
		for _, key := range []string{"bug_url", "server"} {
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
	t.Run("both lists use the shared list hint and ignore /", func(t *testing.T) {
		st, _ := builtForm(t, named("work"), []protocol.RepoListEntry{{Alias: "p72", Dir: "d"}, {Alias: "p73", Dir: "e"}})
		var lists []*formrun.HintedList
		for i, f := range st.fields {
			if hl, ok := f.(*formrun.HintedList); ok {
				lists = append(lists, hl)
				if !st.list[i] {
					t.Errorf("field %d is a list but not marked as one for FieldsFilter", i)
				}
			}
		}
		if len(lists) != 2 {
			t.Fatalf("the form has %d wrapped lists, want 2 (options, linked repos)", len(lists))
		}
		for _, hl := range lists {
			pos := slices.Index(st.fields, huh.Field(hl))
			// C-WR-03: linked repos is the last field, so its hint has no next field.
			want := helpTexts(formrun.ListKeys(len(st.fields), pos))
			if got := helpTexts(hl.KeyBinds()); !slices.Equal(got, want) {
				t.Errorf("list hint at field %d = %v, want %v", pos, got, want)
			}
			if hasNext := slices.Contains(helpTexts(hl.KeyBinds()), "tab/ctrl+j next field"); hasNext == (pos == len(st.fields)-1) {
				t.Errorf("field %d of %d: hint %v, want next field on every list but the last field", pos, len(st.fields), helpTexts(hl.KeyBinds()))
			}
			for _, b := range hl.MultiSelect.KeyBinds() {
				if b.Enabled() && slices.Contains(b.Keys(), "/") {
					t.Errorf("the list keeps %v enabled: the hidden filter", b.Keys())
				}
			}
		}
	})
	t.Run("exactLinksOf skips patterns and repos the list does not show", func(t *testing.T) {
		got := exactLinksOf([]Link{{"p72", "w"}, {"p7*", "w"}, {"gone", "w"}, {"p73", "x"}}, "w", []protocol.RepoListEntry{{Alias: "p72", Dir: "d"}, {Alias: "p73", Dir: "e"}})
		if len(got) != 1 || !got["p72"] {
			t.Errorf("exactLinksOf = %v", got)
		}
	})
}

// stubSamples makes the form's sample check read branch and subject instead of
// asking git.
func stubSamples(t *testing.T, branch, subject string) {
	t.Helper()
	old := sampleSources
	t.Cleanup(func() { sampleSources = old })
	sampleSources = func() (string, string) { return branch, subject }
}

// builtForm builds the profile form for p without running it; out collects what
// the form writes to the terminal before it opens.
func builtForm(t *testing.T, p Profile, repos []protocol.RepoListEntry) (*profileFormState, *strings.Builder) {
	t.Helper()
	stubSamples(t, "bug-123456-fix", "JIRA-15 fix null deref")
	var out strings.Builder
	return buildProfileForm(&out, "edit rbt profile "+p.Name, &p, repos, nil), &out
}

// TestPatternLines (D-22, D-23): the bug patterns text is one pattern per line,
// `REGEX` or `REGEX => TEMPLATE`, split on the last ` => `.
func TestPatternLines(t *testing.T) {
	cases := []struct {
		line string
		want BugPattern
	}{
		{`[Bb]ug[ _-]?([0-9]+)`, BugPattern{Match: `[Bb]ug[ _-]?([0-9]+)`}},
		{`(JIRA)-?([0-9]+) => {1}-{2}`, BugPattern{Match: `(JIRA)-?([0-9]+)`, ID: `{1}-{2}`}},
		{`a => b => {1}`, BugPattern{Match: `a => b`, ID: `{1}`}},
		{`  x([0-9]+)  `, BugPattern{Match: `x([0-9]+)`}},
	}
	for _, c := range cases {
		got, err := parsePatternLine(c.line)
		if err != nil || got != c.want {
			t.Errorf("parsePatternLine(%q) = %+v, %v; want %+v", c.line, got, err, c.want)
		}
	}
	if _, err := parsePatternLine("   "); err == nil {
		t.Error("an empty line is accepted as a pattern")
	}

	text := "\n[Bb]ug[ _-]?([0-9]+)\n\n  \n(JIRA)-?([0-9]+) => {1}-{2}\n"
	ps, err := parsePatternLines(text)
	want := []BugPattern{{Match: `[Bb]ug[ _-]?([0-9]+)`}, {Match: `(JIRA)-?([0-9]+)`, ID: `{1}-{2}`}}
	if err != nil || !slices.Equal(ps, want) {
		t.Fatalf("parsePatternLines = %+v, %v; want %+v", ps, err, want)
	}
	if got := formatPatternLines(ps); got != "[Bb]ug[ _-]?([0-9]+)\n(JIRA)-?([0-9]+) => {1}-{2}" {
		t.Errorf("formatPatternLines = %q", got)
	}
	if back, err := parsePatternLines(formatPatternLines(ps)); err != nil || !slices.Equal(back, ps) {
		t.Errorf("round trip = %+v, %v", back, err)
	}
	if ps, err := parsePatternLines(" \n\n"); err != nil || len(ps) != 0 {
		t.Errorf("blank text = %+v, %v; want no patterns", ps, err)
	}
	if _, err := parsePatternLines("ok([0-9]+)\n(unclosed"); err == nil || !strings.Contains(err.Error(), "bug pattern 2") {
		t.Errorf("an invalid regex: err = %v, want it to name bug pattern 2", err)
	}
	if _, err := parsePatternLines("x([0-9]+) => {3}"); err == nil || !strings.Contains(err.Error(), "{3}") {
		t.Errorf("a template group the match lacks: err = %v", err)
	}
}

// TestProfileFormPatterns (D-26): the patterns field shows what each pattern
// finds in the current branch and the last commit subject.
func TestProfileFormPatterns(t *testing.T) {
	const branch, subject = "bug-123456-fix", "JIRA-15 fix null deref"
	got := patternSample(`[Bb]ug[ _-]?([0-9]+)`, branch, subject)
	for _, w := range []string{"branch bug-123456-fix → 123456", `commit "JIRA-15 fix null deref" → nothing`} {
		if !strings.Contains(got, w) {
			t.Errorf("sample lacks %q:\n%s", w, got)
		}
	}
	if strings.Contains(got, "built-in") {
		t.Errorf("a profile pattern is labelled built-in:\n%s", got)
	}
	got = patternSample("", branch, subject)
	for _, w := range []string{"built-in", "branch bug-123456-fix → BUG-123456", `commit "JIRA-15 fix null deref" → JIRA-15`} {
		if !strings.Contains(got, w) {
			t.Errorf("built-in sample lacks %q:\n%s", w, got)
		}
	}
	if got := patternSample(`x([0-9]+) => {2}`, branch, subject); !strings.Contains(got, "{2}") || strings.Contains(got, "→") {
		t.Errorf("a bad template: sample = %q, want its error", got)
	}
	if got := patternSample(`([0-9]+)`, "fix-\x1b[31m-77", "x\x1b]0;t\x07 9"); strings.ContainsAny(got, "\x1b\x07") {
		t.Errorf("the sample draws a control character: %q", got)
	}
	if got := patternSample(`([0-9]+)`, "", ""); got == "" || strings.Contains(got, "→") {
		t.Errorf("no branch and no commit: sample = %q, want a note", got)
	}
}

// TestProfileFormFields: the built form's fields, prefills and how its answers are
// stored (D-26, D-22).
func TestProfileFormFields(t *testing.T) {
	t.Run("the generic text lines leave out the gated and own non-text keys", func(t *testing.T) {
		st, _ := builtForm(t, named("work"), nil)
		var keys []string
		for _, f := range profileFields {
			if _, ok := st.values[f.key]; ok {
				keys = append(keys, f.key)
			}
		}
		want := []string{"server", "repository", "repository_type", "repository_url", "target_groups", "target_people",
			"submit_as", "branch", "tracking_branch", "parent", "bug_url"}
		if !slices.Equal(keys, want) {
			t.Errorf("text lines = %v, want %v", keys, want)
		}
	})
	t.Run("bug_from_branch opens as the first pattern line and is saved as bug_patterns", func(t *testing.T) {
		p := named("work")
		p.BugFromBranch = "[A-Z]+-[0-9]+"
		st, _ := builtForm(t, p, nil)
		if st.patterns != "[A-Z]+-[0-9]+" {
			t.Fatalf("patterns field = %q, want the old bug_from_branch", st.patterns)
		}
		if _, err := st.apply(&p); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.BugPatterns, []BugPattern{{Match: "[A-Z]+-[0-9]+"}}) || p.BugFromBranch != "" {
			t.Errorf("saved BugPatterns = %+v, BugFromBranch = %q", p.BugPatterns, p.BugFromBranch)
		}
	})
	t.Run("bug_patterns open as lines and are saved back", func(t *testing.T) {
		p := named("work")
		p.BugPatterns = []BugPattern{{Match: "(JIRA)-?([0-9]+)", ID: "{1}-{2}"}}
		st, _ := builtForm(t, p, nil)
		if st.patterns != "(JIRA)-?([0-9]+) => {1}-{2}" {
			t.Fatalf("patterns field = %q", st.patterns)
		}
		st.patterns += "\nbug([0-9]+)"
		if _, err := st.apply(&p); err != nil {
			t.Fatal(err)
		}
		if want := []BugPattern{{Match: "(JIRA)-?([0-9]+)", ID: "{1}-{2}"}, {Match: "bug([0-9]+)"}}; !slices.Equal(p.BugPatterns, want) {
			t.Errorf("saved %+v, want %+v", p.BugPatterns, want)
		}
	})
	t.Run("the bug_detect option: ticked when on, unticking saves off, ticking saves on", func(t *testing.T) {
		p := named("work")
		st, _ := builtForm(t, p, nil)
		if !slices.Contains(st.onOff, "bug_detect") {
			t.Fatalf("options %v: bug_detect is not ticked for a profile with detection on", st.onOff)
		}
		st.onOff = slices.DeleteFunc(st.onOff, func(k string) bool { return k == "bug_detect" })
		if _, err := st.apply(&p); err != nil {
			t.Fatal(err)
		}
		if p.BugDetect != "off" {
			t.Fatalf("unticked: BugDetect = %q, want off", p.BugDetect)
		}
		st, _ = builtForm(t, p, nil)
		if slices.Contains(st.onOff, "bug_detect") {
			t.Fatalf("options %v: bug_detect ticked for a profile with detection off", st.onOff)
		}
		st.onOff = append(st.onOff, "bug_detect")
		if _, err := st.apply(&p); err != nil {
			t.Fatal(err)
		}
		if !p.detectOn() {
			t.Errorf("ticked again: BugDetect = %q, want detection on", p.BugDetect)
		}
	})
	t.Run("an unchanged form changes nothing", func(t *testing.T) {
		p := named("work")
		p.BugDetect, p.Publish, p.Extra = "on", true, []string{"--depends-on=12"}
		p.BugPatterns = []BugPattern{{Match: "bug([0-9]+)"}}
		before := p
		st, _ := builtForm(t, p, nil)
		if _, err := st.apply(&p); err != nil {
			t.Fatal(err)
		}
		if !sameProfile(p, before) || p.BugDetect != "on" {
			t.Errorf("after an unchanged form %+v, was %+v", p, before)
		}
	})
	t.Run("the patterns field refuses what does not compile", func(t *testing.T) {
		st, _ := builtForm(t, named("work"), nil)
		st.patterns = "(unclosed"
		var bad bool
		for _, c := range st.checks {
			if c != nil && c() != nil {
				bad = true
			}
		}
		if !bad {
			t.Error("no field check refuses an invalid pattern")
		}
	})
}

// helpTexts is each binding's help as "key desc".
func helpTexts(bs []key.Binding) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.Help().Key + " " + b.Help().Desc
	}
	return out
}

// TestProfileFormToken (D-29, D-28): the api token input is hidden, never
// prefilled, blank keeps the stored token, `-` clears it; the typed text is never
// drawn or quoted.
func TestProfileFormToken(t *testing.T) {
	for _, c := range []struct{ stored, typed, want string }{
		{"old", "", "old"}, {"old", "-", ""}, {"old", "new", "new"}, {"", "", ""}, {"", "-", ""},
	} {
		if got := applyTokenInput(c.stored, c.typed); got != c.want {
			t.Errorf("applyTokenInput(%q, %q) = %q, want %q", c.stored, c.typed, got, c.want)
		}
	}

	const secret = "s3cret-value"
	p := named("work")
	p.APIToken = secret
	st, _ := builtForm(t, p, nil)
	if st.tokenField == nil {
		t.Fatal("the form has no api token field")
	}
	if st.token != "" {
		t.Fatalf("the token input starts as %q, want it empty", st.token)
	}
	if i := slices.IndexFunc(st.fields, func(f huh.Field) bool { return f == huh.Field(st.tokenField) }); i != 1 {
		t.Errorf("the token field is field %d, want 1 (right after the server)", i)
	}
	st.form.Init()
	if v := st.form.View(); strings.Contains(v, secret) {
		t.Errorf("the form draws the stored token:\n%s", v)
	}
	got := p
	if _, err := st.apply(&got); err != nil || got.APIToken != secret {
		t.Errorf("blank input: token = %q (err %v), want it kept", got.APIToken, err)
	}

	// Typed text is masked on screen and stored on save.
	st.tokenField.Focus()
	for _, r := range "s3cret" {
		st.tokenField.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if st.token != "s3cret" {
		t.Fatalf("typed token = %q, want s3cret", st.token)
	}
	if v := st.tokenField.View(); strings.Contains(v, "s3cret") {
		t.Errorf("the token field draws what was typed:\n%s", v)
	}
	if v := st.form.View(); strings.Contains(v, "s3cret") {
		t.Errorf("the form draws what was typed:\n%s", v)
	}
	got = p
	if _, err := st.apply(&got); err != nil || got.APIToken != "s3cret" {
		t.Errorf("typed s3cret: token = %q (err %v)", got.APIToken, err)
	}
	st.token = " - "
	got = p
	if _, err := st.apply(&got); err != nil || got.APIToken != "" {
		t.Errorf("typed -: token = %q (err %v), want it cleared", got.APIToken, err)
	}

	// No check quotes what was typed.
	for _, bad := range []string{"s3cret\x01x", "s3cret" + strings.Repeat("x", 5000)} {
		st.token = bad
		var refused bool
		for _, c := range st.checks {
			if c == nil {
				continue
			}
			if err := c(); err != nil {
				refused = true
				if strings.Contains(err.Error(), "s3cret") {
					t.Errorf("a check quotes the token: %v", err)
				}
			}
		}
		if !refused {
			t.Errorf("token %q is accepted", bad[:8])
		}
	}
	if strings.Contains(fmt.Sprint(st.tokenField.Input.GetKey(), st.tokenField.KeyBinds()), "s3cret") {
		t.Error("the token shows in the field's key or hint")
	}
}

// TestProfileFormAccessibleToken (research C8): huh's line mode cannot ask for a
// hidden value without a terminal file, so with TERM=dumb the token field is left
// out and one line says how to set the token; the rest of the form still saves.
func TestProfileFormAccessibleToken(t *testing.T) {
	t.Setenv("TERM", "dumb")
	p := named("work")
	p.APIToken = "keep-me"
	st, out := builtForm(t, p, nil)
	if st.tokenField != nil {
		t.Error("accessible mode has a token field")
	}
	if want := "api token: set it with review profile edit work --api-token=..."; !strings.Contains(out.String(), want) {
		t.Errorf("tty output %q lacks %q", out, want)
	}
	if strings.Contains(out.String(), "keep-me") {
		t.Errorf("the tty output shows the token: %q", out)
	}
	if n := len(st.fields); n != 14 {
		t.Errorf("accessible form has %d fields, want 14 (11 text lines, patterns, options, extra)", n)
	}
	*st.values["server"] = "https://rb2.test"
	got := p
	if _, err := st.apply(&got); err != nil || got.Server != "https://rb2.test" || got.APIToken != "keep-me" {
		t.Errorf("saved %+v (err %v), want the new server and the token kept", got, err)
	}
}

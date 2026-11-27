package rbtaddon

import (
	"slices"
	"strings"
	"testing"
)

// realFormFill is a stubForm answer that runs what the real form does with its
// answers: it builds the profile form for p, lets change edit the built state
// (nil saves it unchanged), and stores the answers through apply. A test that
// goes through `profile edit` with it sees what editByForm actually writes.
func realFormFill(t *testing.T, change func(st *profileFormState)) func(p *Profile) (map[string]bool, error) {
	t.Helper()
	stubSamples(t, "bug-123456-fix", "JIRA-15 fix null deref")
	return func(p *Profile) (map[string]bool, error) {
		var out strings.Builder
		st := buildProfileForm(&out, "edit rbt profile "+p.Name, p, nil, nil)
		if change != nil {
			change(st)
		}
		return st.apply(p)
	}
}

// TestProfileEditFormKeepsEveryField (B-CR-01): `profile edit NAME` through the
// form writes back every field the form edits, bug_patterns included, and an
// unchanged save loses nothing (an old bug_from_branch moves into bug_patterns,
// D-22, and is not erased).
func TestProfileEditFormKeepsEveryField(t *testing.T) {
	full := func() Profile {
		p := named("work")
		p.Repository, p.TargetGroups, p.BugURL = "core", "core,infra", "https://jira.test/{id}"
		p.Publish, p.Markdown = true, true
		p.APIToken = "tok-1234567890"
		p.BugDetect = "off"
		p.BugPatterns = []BugPattern{{Match: "(JIRA)-?([0-9]+)", ID: "{1}-{2}"}, {Match: "[Bb]ug[ _-]?([0-9]+)"}}
		p.Extra = []string{"--depends-on=12"}
		return p
	}

	t.Run("an unchanged save of bug_from_branch keeps the pattern", func(t *testing.T) {
		p := named("work")
		p.BugFromBranch = "[A-Z]+-[0-9]+"
		e := newCmdEnv(t, "review", nil, p)
		stubForm(t, realFormFill(t, nil))
		if rc := runProfile(e.a, []string{"edit", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		f, _, err := e.store.Load()
		if err != nil {
			t.Fatal(err)
		}
		got, _ := f.find("work")
		if want := []BugPattern{{Match: "[A-Z]+-[0-9]+"}}; !slices.Equal(got.effectivePatterns(), want) {
			t.Errorf("patterns after an unchanged save = %+v (bug_from_branch %q), want %+v\n%s",
				got.BugPatterns, got.BugFromBranch, want, e.file(t))
		}
	})

	t.Run("an unchanged save of a full profile changes nothing", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, full())
		before := e.file(t)
		stubForm(t, realFormFill(t, nil))
		if rc := runProfile(e.a, []string{"edit", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		f, _, _ := e.store.Load()
		if got, _ := f.find("work"); !sameProfile(got, full()) {
			t.Errorf("profile = %+v, want %+v", got, full())
		}
		if e.file(t) != before {
			t.Errorf("rbt.yaml changed on an unchanged save:\n%s\nwas:\n%s", e.file(t), before)
		}
		if !strings.Contains(e.errb.String(), "rbt profile work is already as given") {
			t.Errorf("stderr = %q", e.errb)
		}
	})

	t.Run("patterns typed in the form are saved", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"))
		stubForm(t, realFormFill(t, func(st *profileFormState) {
			st.patterns = "[Bb]ug[ _-]?([0-9]+)\n(JIRA)-?([0-9]+) => {1}-{2}"
		}))
		if rc := runProfile(e.a, []string{"edit", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		f, _, _ := e.store.Load()
		got, _ := f.find("work")
		want := []BugPattern{{Match: "[Bb]ug[ _-]?([0-9]+)"}, {Match: "(JIRA)-?([0-9]+)", ID: "{1}-{2}"}}
		if !slices.Equal(got.BugPatterns, want) {
			t.Errorf("BugPatterns = %+v, want %+v\n%s", got.BugPatterns, want, e.file(t))
		}
	})

	t.Run("every field edited in the form is saved", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"))
		stubForm(t, func(p *Profile) (map[string]bool, error) {
			name := p.Name
			*p = full()
			p.Name = name
			return nil, nil
		})
		if rc := runProfile(e.a, []string{"edit", "work"}); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, e.errb)
		}
		f, _, _ := e.store.Load()
		if got, _ := f.find("work"); !sameProfile(got, full()) {
			t.Errorf("profile = %+v, want %+v\n%s", got, full(), e.file(t))
		}
	})
}

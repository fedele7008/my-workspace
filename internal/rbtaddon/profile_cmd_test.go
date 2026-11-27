package rbtaddon

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// switchVar is the per-terminal switch (D-05).
const switchVar = "MW_RBT_PROFILE_TERMINAL"

// cmdEnv is one add-on call with a store, a directive file and a fake process
// environment.
type cmdEnv struct {
	a         *App
	out, errb *bytes.Buffer
	store     *ProfileStore
	dfile     string
}

// newCmdEnv builds an App that runs as the command id cmdID over a store holding
// ps (the first one is the default), with env as the process environment.
func newCmdEnv(t *testing.T, cmdID string, env map[string]string, ps ...Profile) *cmdEnv {
	t.Helper()
	dir := t.TempDir()
	store := &ProfileStore{Path: filepath.Join(dir, "rbt.yaml")}
	for _, p := range ps {
		if err := store.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(ps) > 0 {
		if err := store.SetDefault(ps[0].Name); err != nil {
			t.Fatal(err)
		}
	}
	e := &cmdEnv{out: &bytes.Buffer{}, errb: &bytes.Buffer{}, store: store, dfile: filepath.Join(dir, "directives")}
	e.a = &App{
		Ctx:    addonsdk.Context{AddonConfig: store.Path, CommandID: cmdID, Directives: e.dfile},
		Stdout: e.out, Stderr: e.errb,
		Getenv: func(k string) string { return env[k] },
	}
	return e
}

// directives is what the call asked the core to do to the live shell.
func (e *cmdEnv) directives(t *testing.T) []protocol.Directive {
	t.Helper()
	data, err := os.ReadFile(e.dfile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var ds []protocol.Directive
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var d protocol.Directive
		if err := json.Unmarshal([]byte(line), &d); err != nil {
			t.Fatalf("directive line %q: %v", line, err)
		}
		ds = append(ds, d)
	}
	return ds
}

func (e *cmdEnv) file(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(e.store.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func named(name string) Profile {
	return Profile{Name: name, Server: "https://" + name + ".example.com"}
}

// TestProfileUseTerminal (D-05, D-06, RBT-03): `profile use NAME` switches this
// terminal through an export directive and never touches rbt.yaml; --auto unsets
// the switch; --auto --global removes the default; NAME --global sets it and says
// when this terminal still follows another profile.
func TestProfileUseTerminal(t *testing.T) {
	t.Run("a name exports the switch and writes nothing", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"), named("b"))
		before := e.file(t)
		if rc := runProfile(e.a, []string{"use", "a"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		ds := e.directives(t)
		if len(ds) != 1 || ds[0].Op != protocol.OpExport || ds[0].Name != switchVar || ds[0].Value == nil || *ds[0].Value != "a" {
			t.Errorf("directives = %+v, want one export of %s=a", ds, switchVar)
		}
		if !strings.Contains(e.errb.String(), "this terminal now uses rbt profile a") {
			t.Errorf("stderr = %q", e.errb)
		}
		if e.file(t) != before {
			t.Error("the per-terminal switch wrote rbt.yaml")
		}
	})
	t.Run("a missing name without a terminal is exit 75 and no directive", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"))
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
		if rc := runProfile(e.a, []string{"use", "nosuch"}); rc != 75 {
			t.Errorf("rc = %d, want 75", rc)
		}
		if !strings.Contains(e.errb.String(), "no rbt profile nosuch") {
			t.Errorf("stderr = %q", e.errb)
		}
		if ds := e.directives(t); len(ds) != 0 {
			t.Errorf("directives = %+v, want none", ds)
		}
	})
	t.Run("auto unsets the switch", func(t *testing.T) {
		e := newCmdEnv(t, "review", map[string]string{switchVar: "a"}, named("a"), named("b"))
		if rc := runProfile(e.a, []string{"use", "--auto"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		ds := e.directives(t)
		if len(ds) != 1 || ds[0].Op != protocol.OpUnset || ds[0].Name != switchVar {
			t.Errorf("directives = %+v, want one unset of %s", ds, switchVar)
		}
		if !strings.Contains(e.errb.String(), "this terminal follows links and the default again") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	t.Run("auto --global removes the default and leaves the terminal alone", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"), named("b"))
		if rc := runProfile(e.a, []string{"use", "--auto", "--global"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		f, _, err := e.store.Load()
		if err != nil || f.Default != "" {
			t.Errorf("default = %q, err = %v, want none", f.Default, err)
		}
		if !strings.Contains(e.errb.String(), "no default rbt profile") {
			t.Errorf("stderr = %q", e.errb)
		}
		if ds := e.directives(t); len(ds) != 0 {
			t.Errorf("directives = %+v, want none", ds)
		}
	})
	t.Run("a name with --global says when this terminal still uses another", func(t *testing.T) {
		for _, tc := range []struct {
			name, switched string
			want           bool
		}{{"another", "b", true}, {"the same", "a", false}, {"none", "", false}} {
			t.Run(tc.name, func(t *testing.T) {
				e := newCmdEnv(t, "review", map[string]string{switchVar: tc.switched}, named("b"), named("a"))
				if rc := runProfile(e.a, []string{"use", "a", "--global"}); rc != 0 {
					t.Fatalf("rc = %d: %s", rc, e.errb)
				}
				got := strings.Contains(e.errb.String(), "this terminal still uses rbt profile b (review profile use --auto)")
				if got != tc.want {
					t.Errorf("stderr = %q, want the note: %v", e.errb, tc.want)
				}
			})
		}
	})
	t.Run("a name with --auto is a usage error", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"))
		stubPicks(t)
		if rc := runProfile(e.a, []string{"use", "a", "--auto"}); rc != 2 {
			t.Errorf("rc = %d, want 2", rc)
		}
		if ds := e.directives(t); len(ds) != 0 {
			t.Errorf("directives = %+v, want none", ds)
		}
	})
	t.Run("neither a name nor --auto without a terminal is exit 75", func(t *testing.T) {
		for _, args := range [][]string{{"use"}, {"use", "--global"}} {
			e := newCmdEnv(t, "review", nil, named("a"))
			before := e.file(t)
			stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
			if rc := runProfile(e.a, args); rc != 75 {
				t.Errorf("%v: rc = %d, want 75", args, rc)
			}
			if ds := e.directives(t); len(ds) != 0 {
				t.Errorf("%v: directives = %+v, want none", args, ds)
			}
			if e.file(t) != before {
				t.Errorf("%v changed rbt.yaml", args)
			}
		}
	})
}

// TestProfileShow (D-11): `review profile` prints the active profile and why.
func TestProfileShow(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"default", nil, "b (default)\n"},
		{"terminal", map[string]string{switchVar: "a"}, "a (this terminal)\n"},
		{"override variable", map[string]string{"MW_RBT_PROFILE": "a", switchVar: "b"}, "a (MW_RBT_PROFILE)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newCmdEnv(t, "review", tc.env, named("b"), named("a"))
			if rc := runProfile(e.a, nil); rc != 0 || e.out.String() != tc.want {
				t.Errorf("rc = %d, stdout = %q, want %q (stderr %q)", rc, e.out, tc.want, e.errb)
			}
		})
	}
	t.Run("none", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, nil); rc != 0 || e.out.String() != "none\n" {
			t.Errorf("rc = %d, stdout = %q, want none", rc, e.out)
		}
	})
	t.Run("a stale switch is exit 2 naming the fix", func(t *testing.T) {
		e := newCmdEnv(t, "review", map[string]string{switchVar: "gone"}, named("b"))
		rc := runProfile(e.a, nil)
		if rc != 2 || e.out.Len() != 0 {
			t.Errorf("rc = %d, stdout = %q, want 2 and nothing", rc, e.out)
		}
		for _, want := range []string{"this terminal's rbt profile gone no longer exists", "review profile use --auto", "review profile use <other>"} {
			if !strings.Contains(e.errb.String(), want) {
				t.Errorf("stderr lacks %q: %q", want, e.errb)
			}
		}
	})
}

// TestSelectProfilePrecedence (D-06, D-11, T-04-21): --no-profile beats all; then
// --profile, MW_RBT_PROFILE, this terminal's switch, the default, none. A name
// that is chosen at an explicit level and does not exist is exit 2 and never the
// default.
func TestSelectProfilePrecedence(t *testing.T) {
	profiles := func() []Profile { return []Profile{named("d"), named("a"), named("b"), named("c")} }
	for _, tc := range []struct {
		name    string
		own     ownFlags
		env     map[string]string
		want    string
		wantWhy string
	}{
		{"flag beats all", ownFlags{Profile: "a"}, map[string]string{"MW_RBT_PROFILE": "b", switchVar: "c"}, "a", "--profile"},
		{"env beats terminal", ownFlags{}, map[string]string{"MW_RBT_PROFILE": "b", switchVar: "c"}, "b", "MW_RBT_PROFILE"},
		{"terminal beats default", ownFlags{}, map[string]string{switchVar: "c"}, "c", "this terminal"},
		{"default", ownFlags{}, nil, "d", "default"},
		{"no-profile beats all", ownFlags{NoProfile: true, Profile: "a"}, map[string]string{"MW_RBT_PROFILE": "b", switchVar: "c"}, "", "--no-profile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newCmdEnv(t, "rbt", tc.env, profiles()...)
			sel, err := e.a.selectProfile(tc.own)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if sel.Profile != nil {
				got = sel.Profile.Name
			}
			if got != tc.want || sel.Why != tc.wantWhy {
				t.Errorf("selected %q (%s), want %q (%s)", got, sel.Why, tc.want, tc.wantWhy)
			}
		})
	}
	t.Run("nothing at all is none", func(t *testing.T) {
		e := newCmdEnv(t, "rbt", nil)
		sel, err := e.a.selectProfile(ownFlags{})
		if err != nil || sel.Profile != nil || sel.Why != "" {
			t.Errorf("sel = %+v, err = %v, want none", sel, err)
		}
	})
	t.Run("a missing name at an explicit level never falls to the default", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			own  ownFlags
			env  map[string]string
			want string
		}{
			{"flag", ownFlags{Profile: "gone"}, map[string]string{switchVar: "c"}, "rbt profile gone does not exist (from --profile)"},
			{"MW_RBT_PROFILE", ownFlags{}, map[string]string{"MW_RBT_PROFILE": "gone", switchVar: "c"}, "rbt profile gone does not exist (from MW_RBT_PROFILE)"},
			{"terminal", ownFlags{}, nil, "this terminal's rbt profile gone no longer exists"},
		} {
			env := tc.env
			if tc.name == "terminal" {
				env = map[string]string{switchVar: "gone"}
			}
			e := newCmdEnv(t, "rbt", env, profiles()...)
			sel, err := e.a.selectProfile(tc.own)
			if !errors.Is(err, errNoSuchProfile) || sel.Profile != nil {
				t.Errorf("%s: sel = %+v, err = %v, want errNoSuchProfile and no profile", tc.name, sel, err)
				continue
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: error = %q, want it to contain %q", tc.name, err, tc.want)
			}
		}
	})
}

// TestProfileEdit (RBT-01): only the flags given change; --extra replaces the
// list, --no-extra clears it, --publish=false clears publish; a missing profile or
// no flag is exit 2.
func TestProfileEdit(t *testing.T) {
	base := func() Profile {
		return Profile{Name: "work", Server: "https://old.example.com", Repository: "core", Publish: true, Extra: []string{"--depends-on=12"}}
	}
	load := func(t *testing.T, e *cmdEnv) Profile {
		t.Helper()
		f, _, err := e.store.Load()
		if err != nil {
			t.Fatal(err)
		}
		p, ok := f.find("work")
		if !ok {
			t.Fatal("work is gone")
		}
		return p
	}
	t.Run("server only leaves the rest", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base(), named("other"))
		if rc := runProfile(e.a, []string{"edit", "work", "--server", "https://new.example.com"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		p := load(t, e)
		if p.Server != "https://new.example.com" || p.Repository != "core" || !p.Publish || len(p.Extra) != 1 || p.Extra[0] != "--depends-on=12" {
			t.Errorf("profile = %+v", p)
		}
		if !strings.Contains(e.errb.String(), "updated rbt profile work") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	t.Run("extra replaces the list", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		if rc := runProfile(e.a, []string{"edit", "work", "--extra", "--bugs-closed=1", "--extra", "--summary=x"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := strings.Join(load(t, e).Extra, " "); got != "--bugs-closed=1 --summary=x" {
			t.Errorf("extra = %q", got)
		}
	})
	t.Run("no-extra clears it", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		if rc := runProfile(e.a, []string{"edit", "work", "--no-extra"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if p := load(t, e); len(p.Extra) != 0 || p.Server != "https://old.example.com" {
			t.Errorf("profile = %+v", p)
		}
	})
	t.Run("publish=false clears publish", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		if rc := runProfile(e.a, []string{"edit", "work", "--publish=false"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if p := load(t, e); p.Publish || p.Repository != "core" {
			t.Errorf("profile = %+v", p)
		}
	})
	t.Run("an empty value clears a string field", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		if rc := runProfile(e.a, []string{"edit", "work", "--repository", ""}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if p := load(t, e); p.Repository != "" || p.Server != "https://old.example.com" {
			t.Errorf("profile = %+v", p)
		}
	})
	t.Run("the bug fields are set and cleared by their flags, the rest stays", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		if rc := runProfile(e.a, []string{"edit", "work", "--bug-url", "https://jira.example/browse/{id}", "--bug-from-branch", "[A-Z]+-[0-9]+"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		p := load(t, e)
		if p.BugURL != "https://jira.example/browse/{id}" || p.BugFromBranch != "[A-Z]+-[0-9]+" || p.Server != "https://old.example.com" || !p.Publish {
			t.Errorf("profile = %+v", p)
		}
		if rc := runProfile(e.a, []string{"edit", "work", "--bug-url", ""}); rc != 0 {
			t.Fatalf("clear rc = %d: %s", rc, e.errb)
		}
		if p := load(t, e); p.BugURL != "" || p.BugFromBranch != "[A-Z]+-[0-9]+" || !strings.Contains(e.file(t), "\n    bug_url: \"\" # tracker link, {id} = bug ID\n") {
			t.Errorf("after clearing bug-url: %+v\n%s", p, e.file(t))
		}
	})
	t.Run("a bad bug flag is exit 2 naming the field and the file stays", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		before := e.file(t)
		for flag, field := range map[string]string{"--bug-url": "bug-url", "--bug-from-branch": "bug-from-branch"} {
			val := "https://x/"
			if flag == "--bug-from-branch" {
				val = "("
			}
			e.errb.Reset()
			if rc := runProfile(e.a, []string{"edit", "work", flag, val}); rc != 2 || !strings.Contains(e.errb.String(), field) {
				t.Errorf("%s %q: rc = %d, stderr = %q", flag, val, rc, e.errb)
			}
		}
		if e.file(t) != before {
			t.Error("a refused edit changed rbt.yaml")
		}
	})
	t.Run("a bad extra is refused and the file stays", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		before := e.file(t)
		if rc := runProfile(e.a, []string{"edit", "work", "--extra", "--nosuch=1"}); rc != 2 || !strings.Contains(e.errb.String(), "extra option --nosuch is not an rbt 0.6 option") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
		if e.file(t) != before {
			t.Error("a refused edit changed rbt.yaml")
		}
	})
	t.Run("a secret-looking extra warns", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		if rc := runProfile(e.a, []string{"edit", "work", "--extra", "--password=hunter2"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := e.errb.String(); !strings.Contains(got, "stored in rbt.yaml") || strings.Contains(got, "hunter2") {
			t.Errorf("stderr = %q", got)
		}
	})
	t.Run("a missing profile without a terminal is exit 75", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
		if rc := runProfile(e.a, []string{"edit", "nosuch", "--server", "https://x.example.com"}); rc != 75 || !strings.Contains(e.errb.String(), "no rbt profile nosuch") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("no flag is exit 2 naming the flags", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		before := e.file(t)
		rc := runProfile(e.a, []string{"edit", "work"})
		if rc != 2 || !strings.Contains(e.errb.String(), "edit needs at least one field flag; on a terminal it opens the form") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
		if e.file(t) != before {
			t.Error("edit with no flag changed rbt.yaml")
		}
	})
	t.Run("comments and other profiles survive", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		const text = "schema: 1\n# my profiles\ndefault: work\nprofiles:\n  # the main one\n  - name: work\n    server: https://old.example.com # keep\n  - name: other\n    server: https://other.example.com\n"
		if err := os.WriteFile(e.store.Path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if rc := runProfile(e.a, []string{"edit", "work", "--server", "https://new.example.com"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		got := e.file(t)
		for _, want := range []string{"# my profiles", "# the main one", "name: other", "server: https://other.example.com", "default: work", "https://new.example.com"} {
			if !strings.Contains(got, want) {
				t.Errorf("rbt.yaml lacks %q:\n%s", want, got)
			}
		}
	})
}

// TestProfileRm (RBT-01): rm removes a profile, clears the default when it was the
// default and says so; a missing name is exit 2; comments survive.
func TestProfileRm(t *testing.T) {
	t.Run("removes it and keeps the rest", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"), named("b"))
		if rc := runProfile(e.a, []string{"rm", "b"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		f, _, _ := e.store.Load()
		if _, ok := f.find("b"); ok || len(f.Profiles) != 1 || f.Default != "a" {
			t.Errorf("file = %+v", f)
		}
		if !strings.Contains(e.errb.String(), "removed rbt profile b") || strings.Contains(e.errb.String(), "default") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	t.Run("removing the default clears it and says so", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"), named("b"))
		if rc := runProfile(e.a, []string{"rm", "a"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		f, _, _ := e.store.Load()
		if f.Default != "" {
			t.Errorf("default = %q, want none", f.Default)
		}
		if !strings.Contains(e.errb.String(), "rbt profile a was the default; there is no default now") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	t.Run("a missing name without a terminal is exit 75 and the file stays", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"))
		before := e.file(t)
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
		if rc := runProfile(e.a, []string{"rm", "nosuch"}); rc != 75 || !strings.Contains(e.errb.String(), "no rbt profile nosuch") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
		if e.file(t) != before {
			t.Error("a refused rm changed rbt.yaml")
		}
	})
	t.Run("comments survive", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		const text = "schema: 1\n# my profiles\ndefault: work\nprofiles:\n  # the main one\n  - name: work\n    server: https://w.example.com\n  # staging\n  - name: stage\n    server: https://s.example.com\n"
		if err := os.WriteFile(e.store.Path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if rc := runProfile(e.a, []string{"rm", "stage"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		got := e.file(t)
		for _, want := range []string{"# my profiles", "# the main one", "name: work", "default: work"} {
			if !strings.Contains(got, want) {
				t.Errorf("rbt.yaml lacks %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "name: stage") {
			t.Errorf("stage is still there:\n%s", got)
		}
	})
}

// TestProfileBothNames (D-01): every profile verb works under the review function
// and under the rbt wrapper, with the same output.
func TestProfileBothNames(t *testing.T) {
	ls := func(id string) string {
		e := newCmdEnv(t, id, nil, named("a"), named("b"))
		if rc := runProfile(e.a, []string{"ls"}); rc != 0 {
			t.Fatalf("%s profile ls rc = %d: %s", id, rc, e.errb)
		}
		return e.out.String()
	}
	if r, w := ls("review"), ls("rbt"); r != w || r == "" {
		t.Errorf("review profile ls = %q, rbt profile ls = %q", r, w)
	}
	e := newCmdEnv(t, "rbt", nil, named("a"), named("b"))
	if rc := runProfile(e.a, []string{"use", "b"}); rc != 0 {
		t.Fatalf("rbt profile use b rc = %d: %s", rc, e.errb)
	}
	if ds := e.directives(t); len(ds) != 1 || ds[0].Name != switchVar || *ds[0].Value != "b" {
		t.Errorf("directives = %+v", ds)
	}
	if rc := runProfile(e.a, []string{"rm", "b"}); rc != 0 {
		t.Fatalf("rbt profile rm b rc = %d: %s", rc, e.errb)
	}
}

// TestProfileAddBugFlags (D-14, D-15, D-16): profile add takes the two wrapper-only
// bug fields; a bad one is refused, and a profile holding only them still injects
// nothing.
func TestProfileAddBugFlags(t *testing.T) {
	t.Run("both flags are saved", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "w", "--server", "https://rb.test", "--bug-url", "https://jira.example/browse/{id}", "--bug-from-branch", "[A-Z]+-[0-9]+"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		got := e.file(t)
		for _, want := range []string{"bug_url: https://jira.example/browse/{id}", "bug_from_branch:"} {
			if !strings.Contains(got, want) {
				t.Errorf("rbt.yaml lacks %q:\n%s", want, got)
			}
		}
	})
	t.Run("a refused value writes nothing and names the field", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "v", "--bug-url", "ftp://x/{id}"}); rc != 2 || !strings.Contains(e.errb.String(), "bug-url") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
		if _, err := os.Stat(e.store.Path); !os.IsNotExist(err) {
			t.Errorf("rbt.yaml exists after a refused add (err %v):\n%s", err, e.file(t))
		}
		e.errb.Reset()
		if rc := runProfile(e.a, []string{"add", "v", "--bug-from-branch", "("}); rc != 2 || !strings.Contains(e.errb.String(), "bug-from-branch") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("a profile of only bug fields still injects nothing yet", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "only", "--bug-url", "https://j/{id}"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if !strings.Contains(e.errb.String(), "rbt profile only injects nothing yet") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	// B-IN-04: the token is sent only with the profile's own --server and only to
	// an rbt that accepts it (never on RBTools 0.6), so a token-only profile
	// injects nothing either.
	t.Run("a profile of only an api_token still injects nothing yet", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "tok", "--api-token=s3cret-1234"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if !strings.Contains(e.errb.String(), "rbt profile tok injects nothing yet") {
			t.Errorf("stderr = %q", e.errb)
		}
		if strings.Contains(e.errb.String(), "s3cret-1234") {
			t.Errorf("stderr shows the token: %q", e.errb)
		}
	})
	t.Run("the help lists both flags", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "-h"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		for _, want := range []string{"--bug-from-branch", "--bug-url", "{id}", "--bug-pattern", "--bug-detect", "--api-token", "{1}"} {
			if !strings.Contains(e.out.String(), want) {
				t.Errorf("help lacks %q:\n%s", want, e.out)
			}
		}
	})

	loadW := func(t *testing.T, e *cmdEnv) Profile {
		t.Helper()
		f, _, err := e.store.Load()
		if err != nil {
			t.Fatal(err)
		}
		p, ok := f.find("w")
		if !ok {
			t.Fatalf("profile w is missing:\n%s", e.file(t))
		}
		return p
	}
	t.Run("add stores both bug patterns and bug_detect off", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		rc := runProfile(e.a, []string{"add", "w", "--bug-pattern", "[Bb]ug[ _-]?([0-9]+)", "--bug-pattern", "(JIRA)-?([0-9]+) => {1}-{2}", "--bug-detect", "off"})
		if rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		p := loadW(t, e)
		want := []BugPattern{{Match: "[Bb]ug[ _-]?([0-9]+)"}, {Match: "(JIRA)-?([0-9]+)", ID: "{1}-{2}"}}
		if !slices.Equal(p.BugPatterns, want) || p.BugDetect != "off" {
			t.Errorf("patterns = %+v, bug_detect = %q", p.BugPatterns, p.BugDetect)
		}
	})
	t.Run("a pattern that does not compile is refused naming entry 1", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "w", "--bug-pattern", "("}); rc != 2 || !strings.Contains(e.errb.String(), "bug pattern 1") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
		if _, err := os.Stat(e.store.Path); !os.IsNotExist(err) {
			t.Errorf("rbt.yaml exists after a refused add (err %v)", err)
		}
		e.errb.Reset()
		if rc := runProfile(e.a, []string{"add", "w", "--bug-pattern", "x", "--bug-pattern", "  "}); rc != 2 || !strings.Contains(e.errb.String(), "bug pattern 2") {
			t.Errorf("an empty regex: rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("bug_detect must be on or off", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "w", "--bug-detect", "maybe"}); rc != 2 || !strings.Contains(e.errb.String(), "bug_detect must be on or off") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("edit replaces the patterns, --no-bug-patterns clears them and bug_from_branch", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, Profile{Name: "w", Server: "https://rb.test", BugFromBranch: "[A-Z]+-[0-9]+",
			BugPatterns: []BugPattern{{Match: "a([0-9]+)"}, {Match: "b([0-9]+)"}}})
		if rc := runProfile(e.a, []string{"edit", "w", "--bug-pattern", "X-([0-9]+)"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		// like the form, saving patterns moves the profile off the old bug_from_branch (D-22)
		if p := loadW(t, e); !slices.Equal(p.BugPatterns, []BugPattern{{Match: "X-([0-9]+)"}}) || p.BugFromBranch != "" || p.Server != "https://rb.test" {
			t.Errorf("after --bug-pattern: %+v", p)
		}
		if rc := runProfile(e.a, []string{"edit", "w", "--bug-from-branch", "[A-Z]+-[0-9]+"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if rc := runProfile(e.a, []string{"edit", "w", "--no-bug-patterns"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		got := e.file(t)
		if p := loadW(t, e); len(p.BugPatterns) != 0 || p.BugFromBranch != "" || p.Server != "https://rb.test" {
			t.Errorf("after --no-bug-patterns: %+v\n%s", p, got)
		}
	})
	t.Run("--no-bug-patterns with --bug-pattern is a usage error", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, Profile{Name: "w", Server: "https://rb.test"})
		before := e.file(t)
		if rc := runProfile(e.a, []string{"edit", "w", "--no-bug-patterns", "--bug-pattern", "x"}); rc != 2 || !strings.Contains(e.errb.String(), "cannot be combined") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
		if e.file(t) != before {
			t.Error("a refused edit changed rbt.yaml")
		}
	})
	t.Run("--no-bug-patterns is not a flag of add", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "w", "--no-bug-patterns"}); rc != 2 {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("edit sets bug_detect, an empty value unsets it", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, Profile{Name: "w", Server: "https://rb.test"})
		if rc := runProfile(e.a, []string{"edit", "w", "--bug-detect", "off"}); rc != 0 || loadW(t, e).BugDetect != "off" {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if rc := runProfile(e.a, []string{"edit", "w", "--bug-detect", ""}); rc != 0 || loadW(t, e).BugDetect != "" {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
	})
}

// TestProfileTokenFlag (D-28, D-29, RBT-25): --api-token sets the token from a
// script, - clears it on edit, one stderr note says a value on the command line
// is visible to other processes, the value is never printed, and profile ls shows
// a token column of **** only when some profile has a token.
func TestProfileTokenFlag(t *testing.T) {
	const secret = "s3cret"
	note := "visible to other processes"
	e := newCmdEnv(t, "review", nil, named("other"))
	var all strings.Builder
	run := func(args ...string) int {
		t.Helper()
		e.out.Reset()
		e.errb.Reset()
		rc := runProfile(e.a, args)
		all.WriteString(e.out.String() + e.errb.String())
		return rc
	}
	token := func() string {
		t.Helper()
		f, _, err := e.store.Load()
		if err != nil {
			t.Fatal(err)
		}
		p, _ := f.find("w")
		return p.APIToken
	}

	if rc := run("ls"); rc != 0 || strings.Contains(e.out.String(), "token") {
		t.Errorf("ls without any token: rc = %d, stdout = %q", rc, e.out)
	}
	if rc := run("add", "w", "--server", "https://rb.test", "--api-token="+secret); rc != 0 {
		t.Fatalf("add rc = %d: %s", rc, e.errb)
	}
	if got := token(); got != secret {
		t.Errorf("stored token = %q", maskToken(got))
	}
	if n := strings.Count(e.errb.String(), note); n != 1 {
		t.Errorf("the visibility note appears %d times, want 1: %q", n, e.errb)
	}
	if !strings.Contains(e.errb.String(), "review profile edit w") {
		t.Errorf("the note does not point to the hidden form field: %q", e.errb)
	}
	if strings.Contains(e.errb.String(), "injects nothing yet") {
		t.Errorf("a profile with a token injects something: %q", e.errb)
	}

	if rc := run("ls"); rc != 0 {
		t.Fatalf("ls rc = %d: %s", rc, e.errb)
	}
	lines := strings.Split(strings.TrimRight(e.out.String(), "\n"), "\n")
	if len(lines) != 3 || !strings.HasSuffix(strings.TrimSpace(lines[0]), "token") {
		t.Fatalf("ls = %q, want a header ending in token and two rows", e.out)
	}
	for _, l := range lines[1:] {
		switch f := strings.Fields(l); f[0] {
		case "w":
			if f[len(f)-1] != "****" {
				t.Errorf("w row = %q, want **** at the end", l)
			}
		case "other":
			if strings.Contains(l, "****") {
				t.Errorf("other row = %q, has a token mark", l)
			}
		}
	}

	if rc := run("edit", "w", "--api-token", "n3w"+secret); rc != 0 || token() != "n3w"+secret {
		t.Fatalf("edit rc = %d: %s", rc, e.errb)
	}
	if rc := run("edit", "w", "--api-token=-"); rc != 0 {
		t.Fatalf("clear rc = %d: %s", rc, e.errb)
	}
	if token() != "" || strings.Contains(e.errb.String(), note) || strings.Contains(e.file(t), "n3w") {
		t.Errorf("after --api-token=-: token set %v, stderr %q\n%s", token() != "", e.errb, e.file(t))
	}
	if rc := run("ls"); rc != 0 || strings.Contains(e.out.String(), "token") {
		t.Errorf("ls after clearing: rc = %d, stdout = %q", rc, e.out)
	}
	if rc := run("add", "v", "--api-token=bad\x01"+secret); rc != 2 {
		t.Errorf("a token with a control character: rc = %d", rc)
	}
	if strings.Contains(all.String(), secret) {
		t.Errorf("some output contains the token:\n%s", all.String())
	}
}

// TestWarnSecretExtras (D-28): a secret-looking extra warns and points to the
// api_token field; an extra --api-token is refused as not an rbt 0.6 option with
// the same pointer. No value is ever printed.
func TestWarnSecretExtras(t *testing.T) {
	const pointer = "put an API token in api_token instead"
	t.Run("a secret-looking extra warns and points to --api-token", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "w", "--extra", "--password=hunter2"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		got := e.errb.String()
		if !strings.Contains(got, pointer+": review profile edit w --api-token=...") || strings.Contains(got, "hunter2") {
			t.Errorf("stderr = %q", got)
		}
		e.errb.Reset()
		if rc := runProfile(e.a, []string{"edit", "w", "--extra", "--password=hunter3"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := e.errb.String(); !strings.Contains(got, pointer) || strings.Contains(got, "hunter3") {
			t.Errorf("edit stderr = %q", got)
		}
	})
	t.Run("an extra --api-token is refused with the same pointer", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, Profile{Name: "w", Server: "https://rb.test"})
		before := e.file(t)
		rc := runProfile(e.a, []string{"edit", "w", "--extra", "--api-token=s3cret"})
		got := e.errb.String()
		if rc != 2 || !strings.Contains(got, "extra option --api-token is not an rbt 0.6 option") ||
			!strings.Contains(got, pointer+": review profile edit w --api-token=...") || strings.Contains(got, "s3cret") {
			t.Errorf("rc = %d, stderr = %q", rc, got)
		}
		if e.file(t) != before {
			t.Error("a refused edit changed rbt.yaml")
		}
		e.errb.Reset()
		rc = runProfile(e.a, []string{"add", "v", "--extra", "--api-token=s3cret"})
		if got := e.errb.String(); rc != 2 || !strings.Contains(got, pointer+": review profile add v --api-token=...") || strings.Contains(got, "s3cret") {
			t.Errorf("add: rc = %d, stderr = %q", rc, got)
		}
	})
	t.Run("an ordinary refused extra has no pointer", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "w", "--extra", "--nosuch=1"}); rc != 2 || strings.Contains(e.errb.String(), pointer) {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
}

// TestProfilePick (D-04, UX-03): profile use, edit and rm open the core picker over
// the profiles when the name is missing or matches nothing; an exact name runs at
// once; the answer is mapped back through the profiles; without a terminal a
// missing or unknown name is exit 75 and nothing changes.
func TestProfilePick(t *testing.T) {
	two := func(t *testing.T) *cmdEnv {
		t.Helper()
		other := named("other")
		other.Server = ""
		return newCmdEnv(t, "review", nil, named("work"), other)
	}
	exportOf := func(t *testing.T, e *cmdEnv) string {
		t.Helper()
		ds := e.directives(t)
		if len(ds) != 1 || ds[0].Op != protocol.OpExport || ds[0].Name != switchVar || ds[0].Value == nil {
			t.Fatalf("directives = %+v, want one export of %s", ds, switchVar)
		}
		return *ds[0].Value
	}
	t.Run("use with no name picks over the profiles and exports the switch", func(t *testing.T) {
		e := two(t)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "p:other"})
		if rc := runProfile(e.a, []string{"use"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := exportOf(t, e); got != "other" {
			t.Errorf("exported %q, want other", got)
		}
		if len(*asked) != 1 {
			t.Fatalf("picker asked %d times, want 1", len(*asked))
		}
		req := (*asked)[0]
		if req.Title != "review profile use: which profile?" || req.Query != "" {
			t.Errorf("title %q query %q", req.Title, req.Query)
		}
		if !slices.Equal(req.Header, []string{"profile", "server", "default"}) || len(req.Items) != 2 {
			t.Fatalf("request = %+v, want the two profiles under profile, server, default", req)
		}
		if want := []string{"work", "https://work.example.com", "yes"}; req.Items[0].ID != "p:work" || !slices.Equal(req.Items[0].Cells, want) {
			t.Errorf("first row = %+v, want p:work %q", req.Items[0], want)
		}
		if want := []string{"other", "-", ""}; req.Items[1].ID != "p:other" || !slices.Equal(req.Items[1].Cells, want) {
			t.Errorf("second row = %+v, want p:other %q", req.Items[1], want)
		}
		if !strings.Contains(e.errb.String(), "this terminal now uses rbt profile other") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	t.Run("use with an unknown name picks with it as the query", func(t *testing.T) {
		e := two(t)
		withTerminal(t)
		asked := stubPicks(t, pickAnswer{id: "p:work"})
		if rc := runProfile(e.a, []string{"use", "wrk"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if len(*asked) != 1 || (*asked)[0].Query != "wrk" {
			t.Errorf("asked %+v, want one pick with query wrk", *asked)
		}
		if !strings.Contains(e.errb.String(), "no rbt profile wrk") {
			t.Errorf("stderr = %q, want the miss named", e.errb)
		}
		if got := exportOf(t, e); got != "work" {
			t.Errorf("exported %q, want work", got)
		}
	})
	t.Run("an exact name never asks", func(t *testing.T) {
		e := two(t)
		withTerminal(t)
		stubPicks(t)
		if rc := runProfile(e.a, []string{"use", "other"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if got := exportOf(t, e); got != "other" {
			t.Errorf("exported %q, want other", got)
		}
	})
	t.Run("use --auto never asks", func(t *testing.T) {
		e := two(t)
		withTerminal(t)
		stubPicks(t)
		if rc := runProfile(e.a, []string{"use", "--auto"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
	})
	t.Run("use --global with no name picks and sets the default", func(t *testing.T) {
		e := two(t)
		withTerminal(t)
		stubPicks(t, pickAnswer{id: "p:other"})
		if rc := runProfile(e.a, []string{"use", "--global"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if f, _, err := e.store.Load(); err != nil || f.Default != "other" {
			t.Errorf("default = %q, err = %v, want other", f.Default, err)
		}
		if ds := e.directives(t); len(ds) != 0 {
			t.Errorf("directives = %+v, want none", ds)
		}
	})
	t.Run("edit with no name and a flag picks, then updates", func(t *testing.T) {
		e := two(t)
		withTerminal(t)
		stubPicks(t, pickAnswer{id: "p:other"})
		if rc := runProfile(e.a, []string{"edit", "--server", "https://x.example.com"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		f, _, _ := e.store.Load()
		if p, _ := f.find("other"); p.Server != "https://x.example.com" {
			t.Errorf("other = %+v, want the new server", p)
		}
		if p, _ := f.find("work"); p.Server != "https://work.example.com" {
			t.Errorf("work changed: %+v", p)
		}
	})
	t.Run("edit with no name and no flag on a terminal picks, then opens the form", func(t *testing.T) {
		e := two(t)
		calls := stubForm(t, func(p *Profile) (map[string]bool, error) {
			p.Repository = "core"
			return nil, nil
		})
		stubPicks(t, pickAnswer{id: "p:work"})
		if rc := runProfile(e.a, []string{"edit"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if len(*calls) != 1 || (*calls)[0].title != "edit rbt profile work" {
			t.Fatalf("form calls = %+v, want one for work", *calls)
		}
		f, _, _ := e.store.Load()
		if p, _ := f.find("work"); p.Repository != "core" {
			t.Errorf("work = %+v, want the form's repository", p)
		}
	})
	t.Run("edit with no name and no flag without a terminal stays a usage error", func(t *testing.T) {
		e := two(t)
		stubPicks(t)
		if rc := runProfile(e.a, []string{"edit"}); rc != 2 || !strings.Contains(e.errb.String(), "edit needs at least one field flag") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
	})
	t.Run("rm with no name picks, asks, then removes", func(t *testing.T) {
		e := two(t)
		withTerminal(t)
		stubPicks(t, pickAnswer{id: "p:other"})
		prompts := confirmSpy(t, true, nil)
		if rc := runProfile(e.a, []string{"rm"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if want := []string{"remove rbt profile other? [y/N]"}; !slices.Equal(*prompts, want) {
			t.Errorf("prompts = %q, want %q", *prompts, want)
		}
		f, _, _ := e.store.Load()
		if _, ok := f.find("other"); ok {
			t.Error("other is still there")
		}
	})
	t.Run("an answer outside the profiles is exit 1 and changes nothing", func(t *testing.T) {
		e := two(t)
		withTerminal(t)
		stubPicks(t, pickAnswer{id: "p:ghost"})
		if rc := runProfile(e.a, []string{"use"}); rc != 1 {
			t.Errorf("rc = %d, want 1", rc)
		}
		if ds := e.directives(t); len(ds) != 0 {
			t.Errorf("directives = %+v, want none", ds)
		}
	})
	t.Run("no profiles: a hint, exit 1, no picker", func(t *testing.T) {
		for _, args := range [][]string{{"use"}, {"edit", "--server", "https://x.example.com"}, {"rm"}, {"use", "nope"}} {
			e := newCmdEnv(t, "review", nil)
			withTerminal(t)
			stubPicks(t)
			if rc := runProfile(e.a, args); rc != 1 || !strings.Contains(e.errb.String(), "no rbt profiles yet; see review profile add") {
				t.Errorf("%v: rc = %d, stderr = %q", args, rc, e.errb)
			}
		}
	})
	t.Run("without a terminal a missing or unknown name is exit 75 and nothing changes", func(t *testing.T) {
		for _, args := range [][]string{{"use"}, {"use", "nope"}, {"use", "--global"}, {"edit", "--server", "https://x.example.com"}, {"edit", "nope", "--server", "https://x.example.com"}, {"rm"}, {"rm", "nope"}} {
			e := two(t)
			before := e.file(t)
			stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
			if rc := runProfile(e.a, args); rc != 75 {
				t.Errorf("%v: rc = %d, want 75 (%s)", args, rc, e.errb)
			}
			if e.file(t) != before {
				t.Errorf("%v changed rbt.yaml", args)
			}
			if ds := e.directives(t); len(ds) != 0 {
				t.Errorf("%v: directives = %+v, want none", args, ds)
			}
		}
	})
}

// TestProfileRmConfirm (D-08, T-04.4-21): profile rm asks on a terminal, typed or
// picked; no keeps rbt.yaml byte-identical; without a terminal a typed name is
// removed without asking; a linked profile still needs --force after the yes.
func TestProfileRmConfirm(t *testing.T) {
	t.Run("no on a terminal removes nothing", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"), named("other"))
		before := e.file(t)
		withTerminal(t)
		stubPicks(t)
		prompts := confirmSpy(t, false, nil)
		if rc := runProfile(e.a, []string{"rm", "work"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if want := []string{"remove rbt profile work? [y/N]"}; !slices.Equal(*prompts, want) {
			t.Errorf("prompts = %q, want %q", *prompts, want)
		}
		if !strings.Contains(e.errb.String(), "nothing removed") || strings.Contains(e.errb.String(), "removed rbt profile") {
			t.Errorf("stderr = %q", e.errb)
		}
		if e.file(t) != before {
			t.Error("answering no changed rbt.yaml")
		}
	})
	t.Run("an error asking is a no", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"))
		before := e.file(t)
		withTerminal(t)
		confirmSpy(t, true, errors.New("read /dev/tty: EOF"))
		if rc := runProfile(e.a, []string{"rm", "work"}); rc != 0 || e.file(t) != before {
			t.Errorf("rc = %d, file changed = %v", rc, e.file(t) != before)
		}
	})
	t.Run("yes removes as before", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"), named("other"))
		withTerminal(t)
		confirmSpy(t, true, nil)
		if rc := runProfile(e.a, []string{"rm", "work"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		got := e.errb.String()
		if !strings.Contains(got, "removed rbt profile work") || !strings.Contains(got, "rbt profile work was the default; there is no default now") {
			t.Errorf("stderr = %q", got)
		}
	})
	t.Run("without a terminal a typed name is removed without asking", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"), named("other"))
		prompts := confirmSpy(t, false, nil)
		if rc := runProfile(e.a, []string{"rm", "other"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		if len(*prompts) != 0 {
			t.Errorf("prompts = %q, want none", *prompts)
		}
		if !strings.Contains(e.errb.String(), "removed rbt profile other") {
			t.Errorf("stderr = %q", e.errb)
		}
	})
	t.Run("a linked profile still needs --force after the yes", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("work"), named("other"))
		if _, err := e.store.AddLink("p72", "work"); err != nil {
			t.Fatal(err)
		}
		before := e.file(t)
		withTerminal(t)
		prompts := confirmSpy(t, true, nil)
		if rc := runProfile(e.a, []string{"rm", "work"}); rc != 1 || !strings.Contains(e.errb.String(), "is linked from: p72; unlink them or pass --force") {
			t.Errorf("rc = %d, stderr = %q", rc, e.errb)
		}
		if len(*prompts) != 1 {
			t.Errorf("prompts = %q, want one", *prompts)
		}
		if e.file(t) != before {
			t.Error("a refused rm changed rbt.yaml")
		}
	})
}

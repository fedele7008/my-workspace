package rbtaddon

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	t.Run("a missing name is refused with exit 2 and no directive", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"))
		if rc := runProfile(e.a, []string{"use", "nosuch"}); rc != 2 {
			t.Errorf("rc = %d, want 2", rc)
		}
		if !strings.Contains(e.errb.String(), "rbt profile nosuch does not exist") {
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
	t.Run("neither a name nor --auto is a usage error", func(t *testing.T) {
		for _, args := range [][]string{{"use"}, {"use", "--global"}, {"use", "a", "--auto"}} {
			e := newCmdEnv(t, "review", nil, named("a"))
			if rc := runProfile(e.a, args); rc != 2 {
				t.Errorf("%v: rc = %d, want 2", args, rc)
			}
			if ds := e.directives(t); len(ds) != 0 {
				t.Errorf("%v: directives = %+v, want none", args, ds)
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
		if p := load(t, e); p.BugURL != "" || p.BugFromBranch != "[A-Z]+-[0-9]+" || strings.Contains(e.file(t), "bug_url") {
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
	t.Run("a missing profile is exit 2", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, base())
		if rc := runProfile(e.a, []string{"edit", "nosuch", "--server", "https://x.example.com"}); rc != 2 || !strings.Contains(e.errb.String(), "rbt profile nosuch does not exist") {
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
	t.Run("a missing name is exit 2 and the file stays", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil, named("a"))
		before := e.file(t)
		if rc := runProfile(e.a, []string{"rm", "nosuch"}); rc != 2 || !strings.Contains(e.errb.String(), "rbt profile nosuch does not exist") {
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
	t.Run("the help lists both flags", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"add", "-h"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.errb)
		}
		for _, want := range []string{"--bug-from-branch", "--bug-url", "{id}"} {
			if !strings.Contains(e.out.String(), want) {
				t.Errorf("help lacks %q:\n%s", want, e.out)
			}
		}
	})
}

package rbtaddon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"my-workspace/pkg/addonsdk"
)

func newStore(t *testing.T) *ProfileStore {
	t.Helper()
	return &ProfileStore{Path: filepath.Join(t.TempDir(), "rbt.yaml")}
}

func writeFile(t *testing.T, s *ProfileStore, text string) {
	t.Helper()
	if err := os.WriteFile(s.Path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, s *ProfileStore) string {
	t.Helper()
	data, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestProfileStore: rbt.yaml reads and writes the way repo.yaml does: a missing
// file is no profiles, edits keep the user's comments and unknown keys, a file it
// cannot use is never rewritten, and a repeated edit changes no byte (CONF-03,
// CONF-04, RBT-01).
func TestProfileStore(t *testing.T) {
	t.Run("a missing file is no profiles", func(t *testing.T) {
		f, warns, err := newStore(t).Load()
		if err != nil || len(f.Profiles) != 0 || f.Default != "" || len(warns) != 0 {
			t.Errorf("Load = %+v, %v, %v", f, warns, err)
		}
	})
	t.Run("add then load keeps every field and the file order", func(t *testing.T) {
		s := newStore(t)
		want := Profile{Name: "work", Server: "https://rb.example.com", Repository: "core", TargetGroups: "core",
			Publish: true, Extra: []string{"--depends-on=12"}}
		for _, name := range []string{"zeta", "alpha", "mid"} {
			if err := s.Add(Profile{Name: name}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Add(want); err != nil {
			t.Fatal(err)
		}
		f, _, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, p := range f.Profiles {
			names = append(names, p.Name)
		}
		if strings.Join(names, " ") != "zeta alpha mid work" {
			t.Errorf("order = %v, want the order they were added", names)
		}
		got, _ := f.find("work")
		if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
			t.Errorf("round trip = %+v, want %+v", got, want)
		}
		for i := 0; i < 3; i++ {
			again, _, _ := s.Load()
			if fmt.Sprintf("%+v", again) != fmt.Sprintf("%+v", f) {
				t.Fatalf("load %d differs: %+v", i, again)
			}
		}
	})
	t.Run("an empty profile is allowed", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "work"}); err != nil {
			t.Fatal(err)
		}
		f, _, _ := s.Load()
		if p, ok := f.find("work"); !ok || p.hasOptions() {
			t.Errorf("work = %+v, ok = %v", p, ok)
		}
	})
	t.Run("adding a name that exists is refused and changes nothing", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "work", Server: "https://a.example.com"}); err != nil {
			t.Fatal(err)
		}
		before := readFile(t, s)
		err := s.Add(Profile{Name: "work", Server: "https://b.example.com"})
		var r *refusal
		if !errors.As(err, &r) || !strings.Contains(err.Error(), "rbt profile work already exists") {
			t.Fatalf("err = %v, want a refusal naming the profile", err)
		}
		if readFile(t, s) != before {
			t.Error("rbt.yaml changed")
		}
	})
	t.Run("use --global twice leaves the file byte-identical", func(t *testing.T) {
		s := newStore(t)
		for _, n := range []string{"work", "other"} {
			if err := s.Add(Profile{Name: n}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.SetDefault("work"); err != nil {
			t.Fatal(err)
		}
		once := readFile(t, s)
		if err := s.SetDefault("work"); err != nil {
			t.Fatal(err)
		}
		if readFile(t, s) != once {
			t.Error("the second SetDefault changed rbt.yaml")
		}
		if !strings.HasPrefix(once, "schema: 1\ndefault: work\nprofiles:\n") {
			t.Errorf("the default is not written right after the schema:\n%s", once)
		}
		if err := s.SetDefault("nosuch"); !errors.Is(err, errNoSuchProfile) {
			t.Errorf("SetDefault(nosuch) = %v, want errNoSuchProfile", err)
		}
		if err := s.ClearDefault(); err != nil {
			t.Fatal(err)
		}
		if f, _, _ := s.Load(); f.Default != "" {
			t.Errorf("default = %q after ClearDefault", f.Default)
		}
	})
	t.Run("comments, an unknown key and hand spelling survive an add", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, `# my review profiles
schema: 1
default: work
profiles:
  # the main server
  - name: work
    server: "https://rb.example.com"   # staging soon
    mystery: keep me
links:
  - repo: p72
    profile: work
`)
		if err := s.Add(Profile{Name: "extra", Server: "https://x.example.com"}); err != nil {
			t.Fatal(err)
		}
		got := readFile(t, s)
		for _, want := range []string{"# my review profiles", "# the main server", "mystery: keep me", "# staging soon", "default: work", "repo: p72", "name: extra"} {
			if !strings.Contains(got, want) {
				t.Errorf("rbt.yaml lost %q:\n%s", want, got)
			}
		}
		f, warns, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Profiles) != 2 || len(f.Links) != 1 || f.Links[0] != (Link{Repo: "p72", Profile: "work"}) {
			t.Errorf("File = %+v", f)
		}
		if len(warns) != 1 || !strings.Contains(warns[0], "mystery") || !strings.Contains(warns[0], "unknown key") {
			t.Errorf("warnings = %q, want one about the unknown key", warns)
		}
	})
	t.Run("a newer schema is refused and not written", func(t *testing.T) {
		s := newStore(t)
		const text = "schema: 2\nprofiles: []\n"
		writeFile(t, s, text)
		err := s.Add(Profile{Name: "work"})
		if err == nil || !strings.Contains(err.Error(), "rbt.yaml line 1") || !strings.Contains(err.Error(), "newer") {
			t.Errorf("err = %v", err)
		}
		if _, _, lerr := s.Load(); lerr == nil {
			t.Error("Load accepted a newer schema")
		}
		if readFile(t, s) != text {
			t.Error("rbt.yaml changed")
		}
	})
	t.Run("an unparsable file is refused with its line and not written", func(t *testing.T) {
		s := newStore(t)
		const text = "schema: 1\nprofiles:\n  - name: work\n   server: x\n"
		writeFile(t, s, text)
		err := s.Add(Profile{Name: "other"})
		if err == nil || !strings.HasPrefix(err.Error(), "rbt.yaml line ") {
			t.Errorf("err = %v, want rbt.yaml line N: ...", err)
		}
		if readFile(t, s) != text {
			t.Error("rbt.yaml changed")
		}
	})
	t.Run("entries that cannot be used are warned about and kept", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, `schema: 1
profiles:
  - name: Work
  - name: ok
    publish: maybe
  - name: dup
  - name: dup
  - name: good
    server: https://g.example.com
`)
		f, warns, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, p := range f.Profiles {
			names = append(names, p.Name)
		}
		if strings.Join(names, " ") != "dup good" {
			t.Errorf("usable profiles = %v, want dup good", names)
		}
		if len(warns) != 3 {
			t.Errorf("warnings = %q, want 3", warns)
		}
		if err := s.Add(Profile{Name: "fresh"}); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, s); !strings.Contains(got, "name: Work") || !strings.Contains(got, "publish: maybe") {
			t.Errorf("an unusable entry was dropped on write:\n%s", got)
		}
	})
	t.Run("names", func(t *testing.T) {
		for name, want := range map[string]bool{
			"work": true, "a": true, "p7.2-x_y": true, "0": true, strings.Repeat("a", 32): true,
			"Work": false, "-x": false, "": false, strings.Repeat("a", 33): false, "a b": false, "a/b": false, "é": false,
		} {
			if got := validProfileName(name); got != want {
				t.Errorf("validProfileName(%q) = %v, want %v", name, got, want)
			}
		}
		s := newStore(t)
		for _, name := range []string{"Work", "-x", strings.Repeat("a", 33)} {
			err := s.Add(Profile{Name: name})
			var r *refusal
			if !errors.As(err, &r) {
				t.Errorf("Add(%q) = %v, want a refusal", name, err)
			}
		}
		if _, err := os.Stat(s.Path); err == nil {
			t.Error("a refused add created rbt.yaml")
		}
	})
	t.Run("extras must be rbt 0.6 options", func(t *testing.T) {
		s := newStore(t)
		for _, x := range []string{"--nosuch=1", "depends-on=1", "--", "--depends-on", "--post-process", "--all=yes", "--depends-on=a\nb"} {
			err := s.Add(Profile{Name: "work", Extra: []string{x}})
			var r *refusal
			if !errors.As(err, &r) {
				t.Errorf("Add with extra %q = %v, want a refusal", x, err)
			}
		}
		err := s.Add(Profile{Name: "work", Extra: []string{"--nosuch=1"}})
		if err == nil || !strings.Contains(err.Error(), "extra option --nosuch is not an rbt 0.6 option") {
			t.Errorf("err = %v, want the option named", err)
		}
		for _, x := range []string{"--depends-on=12", "--debug", "--guess-fields", "--guess-fields=auto", "--p4-port=host:1666"} {
			if err := checkExtra(x); err != nil {
				t.Errorf("checkExtra(%q) = %v", x, err)
			}
		}
	})
	t.Run("values with control characters are refused", func(t *testing.T) {
		s := newStore(t)
		for _, v := range []string{"a\nb", "a\x00b", "a\tb", "a\x1b[31m", string([]byte{0xff})} {
			if err := s.Add(Profile{Name: "work", TargetGroups: v}); err == nil {
				t.Errorf("Add accepted target groups %q", v)
			}
		}
		if err := s.Add(Profile{Name: "work", TargetGroups: "core --publish", Branch: "-x"}); err != nil {
			t.Errorf("a space or a leading dash is allowed in a value: %v", err)
		}
	})
	t.Run("update writes only what changed and remove drops the entry", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n  - name: work\n    server: 'https://a.example.com'   # keep\n    branch: x\n")
		got, err := s.Update("work", func(p *Profile) error {
			p.Branch = ""
			p.Publish = true
			return nil
		})
		if err != nil || got.Publish != true || got.Branch != "" {
			t.Fatalf("Update = %+v, %v", got, err)
		}
		text := readFile(t, s)
		if !strings.Contains(text, "'https://a.example.com'") || !strings.Contains(text, "# keep") || strings.Contains(text, "branch") || !strings.Contains(text, "publish: true") {
			t.Errorf("rbt.yaml after update:\n%s", text)
		}
		before := readFile(t, s)
		if _, err := s.Update("work", func(p *Profile) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if readFile(t, s) != before {
			t.Error("an update that changes nothing wrote the file")
		}
		if _, err := s.Update("nosuch", func(*Profile) error { return nil }); !errors.Is(err, errNoSuchProfile) {
			t.Errorf("Update(nosuch) = %v", err)
		}
		if _, err := s.Remove("work"); err != nil {
			t.Fatal(err)
		}
		if f, _, _ := s.Load(); len(f.Profiles) != 0 {
			t.Errorf("profiles after remove: %+v", f.Profiles)
		}
	})
	t.Run("eight adds at once all land", func(t *testing.T) {
		s := newStore(t)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = (&ProfileStore{Path: s.Path}).Add(Profile{Name: fmt.Sprintf("p%d", i), Server: fmt.Sprintf("https://rb%d.test", i)})
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("add %d: %v", i, err)
			}
		}
		f, _, err := s.Load()
		if err != nil || len(f.Profiles) != 8 {
			t.Errorf("profiles = %d, err = %v, want 8", len(f.Profiles), err)
		}
	})
	t.Run("bug fields: written when valid, refused when invalid, kept when hand-edited", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "bad", BugURL: "ftp://x/{id}"}); err == nil || !strings.Contains(err.Error(), "bug-url") {
			t.Errorf("Add with ftp bug_url: err = %v, want a refusal naming bug-url", err)
		}
		if _, err := os.Stat(s.Path); err == nil && strings.Contains(readFile(t, s), "bad") {
			t.Error("a refused Add wrote the profile")
		}
		if err := s.Add(Profile{Name: "bad", BugFromBranch: "("}); err == nil || !strings.Contains(err.Error(), "bug-from-branch") {
			t.Errorf("Add with bad regex: err = %v", err)
		}
		good := Profile{Name: "w", Server: "https://rb.test", BugFromBranch: `[A-Z]+-[0-9]+`, BugURL: "https://jira.example/browse/{id}"}
		if err := s.Add(good); err != nil {
			t.Fatal(err)
		}
		text := readFile(t, s)
		if !strings.Contains(text, "bug_from_branch:") || !strings.Contains(text, "bug_url:") {
			t.Errorf("rbt.yaml lacks the bug keys:\n%s", text)
		}
		f, warns, err := s.Load()
		if err != nil || len(warns) != 0 || len(f.Profiles) != 1 || f.Profiles[0].BugURL != good.BugURL || f.Profiles[0].BugFromBranch != good.BugFromBranch {
			t.Errorf("Load = %+v, %v, %v", f, warns, err)
		}
		// Update that sets a new invalid bug_url is refused and the file is untouched.
		before := readFile(t, s)
		if _, err := s.Update("w", func(p *Profile) error { p.BugURL = "https://x/"; return nil }); err == nil || !strings.Contains(err.Error(), "bug-url") {
			t.Errorf("Update with a bug_url lacking {id}: err = %v", err)
		}
		if readFile(t, s) != before {
			t.Error("a refused Update changed the file")
		}
		// Clearing works.
		if _, err := s.Update("w", func(p *Profile) error { p.BugURL = ""; return nil }); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(readFile(t, s), "bug_url:") {
			t.Error("clearing bug_url left the key")
		}
	})
	t.Run("a hand-edited invalid bug value keeps the profile", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n  - name: w\n    server: https://rb.test\n    bug_from_branch: \"(\"\n    bug_url: \"ftp://x\"\n")
		f, warns, err := s.Load()
		if err != nil || len(f.Profiles) != 1 {
			t.Fatalf("Load = %+v, %v, %v; the profile must survive", f, warns, err)
		}
		for _, w := range warns {
			if strings.Contains(w, "ignored") {
				t.Errorf("warning %q: the profile was dropped", w)
			}
		}
		if f.Profiles[0].BugFromBranch != "(" || f.Profiles[0].BugURL != "ftp://x" {
			t.Errorf("profile = %+v", f.Profiles[0])
		}
		// An update that does not touch the bug fields succeeds although they are invalid.
		if _, err := s.Update("w", func(p *Profile) error { p.Server = "https://rb2.test"; return nil }); err != nil {
			t.Errorf("Update of server over invalid stored bug fields: %v", err)
		}
		if !strings.Contains(readFile(t, s), "bug_from_branch") {
			t.Error("the hand-edited key was lost")
		}
	})
	t.Run("bug fields are wrapper-only: no options, nothing injected", func(t *testing.T) {
		p := Profile{Name: "b", BugFromBranch: "x", BugURL: "https://x/{id}"}
		if p.hasOptions() {
			t.Error("hasOptions is true for a profile with only bug fields")
		}
		for _, verb := range []string{"post", "status", "diff"} {
			if got := buildPlan(verb, nil, selected(p)).Argv; len(got) != 2 {
				t.Errorf("buildPlan(%s) = %q, want nothing injected", verb, got)
			}
		}
		withServer := Profile{Name: "b", Server: "https://rb.test", BugURL: "https://x/{id}"}
		if got := buildPlan("post", nil, selected(withServer)).Argv; strings.Join(got, " ") != "rbt post --server=https://rb.test" {
			t.Errorf("argv = %q", got)
		}
	})
	t.Run("no credential field exists", func(t *testing.T) {
		for _, f := range profileFields {
			if strings.Contains(f.key, "user") || strings.Contains(f.key, "pass") {
				t.Errorf("profile field %q names a credential", f.key)
			}
		}
		if !secretLooking("--password=x") || !secretLooking("--Auth-Token=x") || secretLooking("--depends-on=12") {
			t.Error("secretLooking is wrong")
		}
	})
}

// TestProfileCommands drives the verbs the way review and rbt run them.
func TestProfileCommands(t *testing.T) {
	newApp := func(t *testing.T) (*App, *bytes.Buffer, *bytes.Buffer) {
		out, errb := &bytes.Buffer{}, &bytes.Buffer{}
		return &App{
			Ctx:    addonsdk.Context{AddonConfig: filepath.Join(t.TempDir(), "rbt.yaml"), CommandID: "review"},
			Stdout: out, Stderr: errb, Getenv: func(string) string { return "" },
		}, out, errb
	}
	t.Run("ls with none", func(t *testing.T) {
		a, out, _ := newApp(t)
		if rc := runProfile(a, []string{"ls"}); rc != 0 || out.String() != "no rbt profiles\n" {
			t.Errorf("rc = %d, stdout = %q", rc, out)
		}
	})
	t.Run("add with no options says it injects nothing", func(t *testing.T) {
		a, _, errb := newApp(t)
		if rc := runProfile(a, []string{"add", "work"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, errb)
		}
		if !strings.Contains(errb.String(), "rbt profile work injects nothing yet") {
			t.Errorf("stderr = %q", errb)
		}
	})
	t.Run("add twice refuses with exit 2", func(t *testing.T) {
		a, _, errb := newApp(t)
		runProfile(a, []string{"add", "work", "--server", "https://a.example.com"})
		errb.Reset()
		if rc := runProfile(a, []string{"add", "work"}); rc != 2 || !strings.Contains(errb.String(), "rbt profile work already exists") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
	})
	t.Run("add with a bad extra exits 2 naming it", func(t *testing.T) {
		a, _, errb := newApp(t)
		if rc := runProfile(a, []string{"add", "work", "--extra", "--nosuch=1"}); rc != 2 || !strings.Contains(errb.String(), "extra option --nosuch is not an rbt 0.6 option") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if _, err := os.Stat(a.Ctx.AddonConfig); err == nil {
			t.Error("a refused add created rbt.yaml")
		}
	})
	t.Run("a secret-looking extra warns that it is stored and printed", func(t *testing.T) {
		a, _, errb := newApp(t)
		if rc := runProfile(a, []string{"add", "work", "--extra", "--password=hunter2"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, errb)
		}
		got := errb.String()
		if !strings.Contains(got, "stored in rbt.yaml") || !strings.Contains(got, "printed by --dry-run") {
			t.Errorf("stderr = %q", got)
		}
		if strings.Contains(got, "hunter2") {
			t.Errorf("the warning echoes the secret: %q", got)
		}
	})
	t.Run("use needs an existing name", func(t *testing.T) {
		a, _, errb := newApp(t)
		runProfile(a, []string{"add", "work"})
		errb.Reset()
		if rc := runProfile(a, []string{"use", "nosuch", "--global"}); rc != 2 || !strings.Contains(errb.String(), "rbt profile nosuch does not exist") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if rc := runProfile(a, []string{"use", "work", "--global"}); rc != 0 {
			t.Errorf("use work --global: rc = %d", rc)
		}
	})
	t.Run("ls marks the default and keeps file order", func(t *testing.T) {
		a, out, _ := newApp(t)
		runProfile(a, []string{"add", "zeta", "--server", "https://z.example.com"})
		runProfile(a, []string{"add", "alpha"})
		runProfile(a, []string{"use", "alpha", "--global"})
		out.Reset()
		runProfile(a, []string{"ls"})
		if want := "profile  server                 default\n" +
			"zeta     https://z.example.com\n" +
			"alpha    -                      yes\n"; out.String() != want {
			t.Errorf("ls = %q, want %q", out, want)
		}
		first := out.String()
		out.Reset()
		runProfile(a, []string{"ls"})
		if out.String() != first {
			t.Errorf("ls differs between runs: %q then %q", first, out)
		}
	})
	t.Run("a broken file is exit 1 and untouched", func(t *testing.T) {
		a, _, errb := newApp(t)
		const text = "schema: 9\n"
		if err := os.WriteFile(a.Ctx.AddonConfig, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if rc := runProfile(a, []string{"add", "work"}); rc != 1 || !strings.Contains(errb.String(), "rbt.yaml line 1") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if data, _ := os.ReadFile(a.Ctx.AddonConfig); string(data) != text {
			t.Errorf("rbt.yaml changed: %q", data)
		}
	})
}

package rbtaddon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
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
		if !strings.HasPrefix(once, "schema: 1\ndefault: work # profile used when no link applies\nprofiles:\n") {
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
		if !strings.Contains(text, "'https://a.example.com' # keep") || !strings.Contains(text, "\n    branch: \"\" # branch the change lands on\n") || !strings.Contains(text, "publish: true # publish") {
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
		if !strings.Contains(readFile(t, s), "\n    bug_url: \"\" # tracker link, {id} = bug ID\n") {
			t.Errorf("clearing bug_url must leave the key blank:\n%s", readFile(t, s))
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

// TestProfileStoreNewFields: api_token, bug_detect and bug_patterns go to rbt.yaml
// and come back; bug_detect is read from the node text, so a bare YAML on/off
// loads as the word it is; a bad hand-written value is a warning and never makes
// the profile vanish (D-22, D-28, research Pitfall 10).
func TestProfileStoreNewFields(t *testing.T) {
	plain := BugPattern{Match: `[Bb]ug[ _-]?([0-9]+)`}
	tmpl := BugPattern{Match: `(JIRA)-?([0-9]+)`, ID: `{1}-{2}`}
	t.Run("add writes the three keys and load reads them back", func(t *testing.T) {
		s := newStore(t)
		want := Profile{Name: "w", APIToken: "s3cret", BugDetect: "off", BugPatterns: []BugPattern{plain, tmpl}}
		if err := s.Add(want); err != nil {
			t.Fatal(err)
		}
		// The written form is pinned: bug_detect is a plain `off` (a string node;
		// the loader reads the text, never a YAML 1.1 boolean).
		text := "schema: 1\n" + filledDefault + "profiles:\n" + filledEntry("w",
			"    api_token: s3cret # sent only if rbt accepts --api-token",
			"    bug_detect: off # find bug IDs on new posts: on/off",
			"    bug_patterns: # regexes; first group = bug ID\n"+
				"      - '[Bb]ug[ _-]?([0-9]+)'\n"+
				"      - match: (JIRA)-?([0-9]+)\n"+
				"        id: '{1}-{2}'")
		if got := readFile(t, s); got != text {
			t.Errorf("rbt.yaml =\n%s\nwant\n%s", got, text)
		}
		f, warns, err := s.Load()
		if err != nil || len(warns) != 0 {
			t.Fatalf("Load: %v, %q", err, warns)
		}
		got, ok := f.find("w")
		if !ok || fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
			t.Errorf("round trip = %+v, want %+v", got, want)
		}
		if got.detectOn() {
			t.Error("bug_detect off loads as on")
		}
	})
	t.Run("a profile without the new keys writes them blank", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "work", Server: "https://rb.test", BugURL: "https://x/{id}", Extra: []string{"--debug"}}); err != nil {
			t.Fatal(err)
		}
		text := "schema: 1\n" + filledDefault + "profiles:\n" + filledEntry("work",
			"    server: https://rb.test # Review Board server URL",
			"    bug_url: https://x/{id} # tracker link, {id} = bug ID",
			"    extra: # more rbt options, e.g. --depends-on=12\n      - --debug")
		if got := readFile(t, s); got != text {
			t.Errorf("rbt.yaml =\n%s\nwant\n%s", got, text)
		}
		f, _, _ := s.Load()
		if p, _ := f.find("work"); p.APIToken != "" || p.BugDetect != "" || p.BugPatterns != nil || !p.detectOn() {
			t.Errorf("profile = %+v, want the new fields unset and detection on", p)
		}
	})
	t.Run("bug_detect spellings load as on or off", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n"+
			"  - name: a\n    bug_detect: on\n"+
			"  - name: b\n    bug_detect: true\n"+
			"  - name: c\n    bug_detect: NO\n"+
			"  - name: d\n    bug_detect: maybe\n"+
			"  - name: e\n    bug_detect: Off\n"+
			"  - name: f\n    bug_detect:\n")
		f, warns, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Profiles) != 6 {
			t.Fatalf("usable profiles = %d (%q), want all 6", len(f.Profiles), warns)
		}
		for name, want := range map[string]struct {
			stored string
			on     bool
		}{"a": {"", true}, "b": {"", true}, "c": {"off", false}, "d": {"", true}, "e": {"off", false}, "f": {"", true}} {
			p, _ := f.find(name)
			if p.BugDetect != want.stored || p.detectOn() != want.on {
				t.Errorf("%s: BugDetect = %q, detectOn = %v; want %q, %v", name, p.BugDetect, p.detectOn(), want.stored, want.on)
			}
		}
		if len(warns) != 1 || !strings.Contains(warns[0], "profiles[3].bug_detect") || !strings.Contains(warns[0], "read as on") {
			t.Errorf("warnings = %q, want one about d's bug_detect", warns)
		}
	})
	t.Run("a bad bug_patterns entry is skipped with a warning, the rest kept", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n"+
			"  - name: e\n    bug_patterns:\n"+
			"      - '[0-9]+'\n"+ // kept
			"      - regex: 'x'\n"+ // unknown key
			"      - ['a']\n"+ // a list
			"      - match: '(A)-([0-9]+)'\n        id: '{1}-{2}'\n"+ // kept
			"      - match: 12\n"+ // not text
			"      - match: \"a\\tb\"\n"+ // control character
			"      - id: '{0}'\n"+ // no match
			"      - match: 'x'\n        match: 'y'\n"+ // duplicate key
			"  - name: g\n    bug_patterns: oops\n")
		f, warns, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Profiles) != 2 {
			t.Fatalf("usable profiles = %+v (%q), want both", f.Profiles, warns)
		}
		e, _ := f.find("e")
		if want := []BugPattern{{Match: `[0-9]+`}, {Match: `(A)-([0-9]+)`, ID: `{1}-{2}`}}; fmt.Sprint(e.BugPatterns) != fmt.Sprint(want) {
			t.Errorf("patterns = %q, want %q", e.BugPatterns, want)
		}
		if g, _ := f.find("g"); g.BugPatterns != nil {
			t.Errorf("g patterns = %q, want none", g.BugPatterns)
		}
		if len(warns) != 7 {
			t.Errorf("warnings = %d, want 7:\n%s", len(warns), strings.Join(warns, "\n"))
		}
		for _, want := range []string{"bug_patterns[1]", "regex", "bug_patterns[2]", "bug_patterns[4]", "bug_patterns[5]", "bug_patterns[6]", "bug_patterns[7]", "profiles[1].bug_patterns"} {
			if !strings.Contains(strings.Join(warns, "\n"), want) {
				t.Errorf("no warning names %q:\n%s", want, strings.Join(warns, "\n"))
			}
		}
		for _, w := range warns {
			if strings.Contains(w, "ignored") {
				t.Errorf("warning %q: a profile was dropped", w)
			}
		}
	})
	t.Run("a bad hand-written api_token is left out and never quoted", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n  - name: w\n    server: https://rb.test\n    api_token: \"tok\\x1bSECRET\"\n")
		f, warns, err := s.Load()
		if err != nil || len(f.Profiles) != 1 {
			t.Fatalf("Load = %+v, %q, %v; the profile must survive", f, warns, err)
		}
		if f.Profiles[0].APIToken != "" {
			t.Errorf("APIToken = %q, want it left out", f.Profiles[0].APIToken)
		}
		if len(warns) != 1 || !strings.Contains(warns[0], "api_token") || strings.Contains(warns[0], "SECRET") {
			t.Errorf("warnings = %q, want one naming api_token without its value", warns)
		}
	})
	t.Run("an unrelated update keeps hand-written spellings and left-out values", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n  - name: w\n    server: https://a.test\n    bug_detect: true\n    api_token: \"a\\nb\"\n")
		if _, err := s.Update("w", func(p *Profile) error { p.Server = "https://b.test"; return nil }); err != nil {
			t.Fatal(err)
		}
		got := readFile(t, s)
		if !strings.Contains(got, "bug_detect: true") || !strings.Contains(got, `api_token: "a\nb"`) || !strings.Contains(got, "https://b.test") {
			t.Errorf("rbt.yaml after update:\n%s", got)
		}
		if _, err := s.Update("w", func(p *Profile) error { p.BugDetect = "off"; p.APIToken = "new"; return nil }); err != nil {
			t.Fatal(err)
		}
		got = readFile(t, s)
		if !strings.Contains(got, "bug_detect: off") || !strings.Contains(got, `api_token: "new"`) {
			t.Errorf("rbt.yaml after setting both:\n%s", got)
		}
	})
	t.Run("update writes and clears bug_patterns", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "w", Server: "https://rb.test"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Update("w", func(p *Profile) error { p.BugPatterns = []BugPattern{tmpl}; return nil }); err != nil {
			t.Fatal(err)
		}
		f, _, _ := s.Load()
		if p, _ := f.find("w"); fmt.Sprint(p.BugPatterns) != fmt.Sprint([]BugPattern{tmpl}) {
			t.Errorf("patterns = %q", p.BugPatterns)
		}
		before := readFile(t, s)
		if _, err := s.Update("w", func(p *Profile) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if readFile(t, s) != before {
			t.Error("an update that changes nothing wrote the file")
		}
		if _, err := s.Update("w", func(p *Profile) error { p.BugPatterns = nil; return nil }); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(readFile(t, s), "\n    bug_patterns: [] # regexes; first group = bug ID\n") {
			t.Errorf("clearing bug_patterns must leave an empty list:\n%s", readFile(t, s))
		}
	})
	t.Run("api_token is gated, the bug keys are wrapper-only", func(t *testing.T) {
		var token, detect fieldFlag
		for _, f := range profileFields {
			switch f.key {
			case "api_token":
				token = f
			case "bug_detect":
				detect = f
			}
		}
		if !token.gated || token.own || token.flag != "--api-token" {
			t.Errorf("api_token field = %+v, want gated and not own", token)
		}
		if !detect.own || detect.gated {
			t.Errorf("bug_detect field = %+v, want own", detect)
		}
		// B-IN-04: the token goes only with the profile's own --server and only to an
		// rbt that accepts it, so it does not count by itself.
		if (Profile{Name: "t", APIToken: "x"}).hasOptions() {
			t.Error("a token-only profile injects nothing; hasOptions must not count the token")
		}
		if (Profile{Name: "t", BugDetect: "off", BugPatterns: []BugPattern{plain}}).hasOptions() {
			t.Error("bug_detect and bug_patterns are not rbt options")
		}
		p := Profile{Name: "t", Server: "https://rb.test", APIToken: "s3cret", BugDetect: "on", BugPatterns: []BugPattern{plain}}
		for _, verb := range []string{"post", "status", "diff"} {
			argv := strings.Join(buildPlan(verb, nil, selected(p)).Argv, " ")
			if strings.Contains(argv, "s3cret") || strings.Contains(argv, "bug") {
				t.Errorf("buildPlan(%s) = %q, want no token and no bug option", verb, argv)
			}
		}
	})
}

// TestProfileBugPatternsLegacy: the old bug_from_branch key is one plain pattern
// while bug_patterns is empty; bug_patterns wins when both are set (D-22).
func TestProfileBugPatternsLegacy(t *testing.T) {
	s := newStore(t)
	writeFile(t, s, "schema: 1\nprofiles:\n"+
		"  - name: old\n    bug_from_branch: '[A-Z]+-[0-9]+'\n"+
		"  - name: both\n    bug_from_branch: '[A-Z]+-[0-9]+'\n    bug_patterns:\n      - 'Bug ([0-9]+)'\n"+
		"  - name: none\n")
	f, warns, err := s.Load()
	if err != nil || len(warns) != 0 {
		t.Fatalf("Load: %v, %q", err, warns)
	}
	for name, want := range map[string][]BugPattern{
		"old":  {{Match: `[A-Z]+-[0-9]+`}},
		"both": {{Match: `Bug ([0-9]+)`}},
		"none": nil,
	} {
		p, _ := f.find(name)
		if got := p.effectivePatterns(); fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", want) {
			t.Errorf("%s: effectivePatterns = %#v, want %#v", name, got, want)
		}
	}
}

// TestMaskToken: one helper hides a token the same way wherever it is shown (D-28).
func TestMaskToken(t *testing.T) {
	for in, want := range map[string]string{"": "", "x": "****", strings.Repeat("t", 200): "****"} {
		if got := maskToken(in); got != want {
			t.Errorf("maskToken(%d bytes) = %q, want %q", len(in), got, want)
		}
	}
}

// TestProfileTokenFileMode: rbt.yaml is private after a save that sets a token,
// also when a hand-made file was readable by others (T-04.4-16).
func TestProfileTokenFileMode(t *testing.T) {
	mode := func(t *testing.T, s *ProfileStore) os.FileMode {
		t.Helper()
		fi, err := os.Stat(s.Path)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	t.Run("a file the store made", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "w"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Update("w", func(p *Profile) error { p.APIToken = "s3cret"; return nil }); err != nil {
			t.Fatal(err)
		}
		if m := mode(t, s); m != 0o600 {
			t.Errorf("mode = %o, want 600", m)
		}
	})
	// B-WR-01: every write of rbt.yaml is 0600 from the first byte (the store
	// writes a 0600 temp file and renames it), not chmodded after the token is
	// published; so a hand-made 0644 file is private after any save, Fill and the
	// default and link writes included.
	writes := []struct {
		name string
		do   func(s *ProfileStore) error
	}{
		{"Update without a token", func(s *ProfileStore) error {
			_, err := s.Update("w", func(p *Profile) error { p.Server = "https://rb.test"; return nil })
			return err
		}},
		{"Update setting a token", func(s *ProfileStore) error {
			_, err := s.Update("w", func(p *Profile) error { p.APIToken = "n3w-s3cret"; return nil })
			return err
		}},
		{"Add of a token profile", func(s *ProfileStore) error { return s.Add(Profile{Name: "x", APIToken: "t"}) }},
		{"Fill", func(s *ProfileStore) error {
			if changed, err := s.Fill(); err != nil || !changed {
				return fmt.Errorf("Fill = %v, %v; want a change", changed, err)
			}
			return nil
		}},
		{"SetDefault", func(s *ProfileStore) error { return s.SetDefault("w") }},
		{"ClearDefault", func(s *ProfileStore) error { return s.ClearDefault() }},
		{"AddLink", func(s *ProfileStore) error { _, err := s.AddLink("p72", "w"); return err }},
		{"RemoveLink", func(s *ProfileStore) error { return s.RemoveLink("old") }},
		{"Remove", func(s *ProfileStore) error { _, err := s.Remove("v"); return err }},
	}
	const handMade = "schema: 1\ndefault: v\nprofiles:\n  - name: w\n    api_token: s3cret\n  - name: v\nlinks:\n  - repo: old\n    profile: w\n"
	for _, w := range writes {
		t.Run("a hand-made file readable by others: "+w.name, func(t *testing.T) {
			s := newStore(t)
			writeFile(t, s, handMade)
			if err := os.Chmod(s.Path, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := w.do(s); err != nil {
				t.Fatal(err)
			}
			if m := mode(t, s); m != 0o600 {
				t.Errorf("mode = %o after %s, want 600", m, w.name)
			}
		})
	}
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
		stubPicks(t, pickAnswer{err: addonsdk.ErrNoTTY})
		if rc := runProfile(a, []string{"use", "nosuch", "--global"}); rc != 75 || !strings.Contains(errb.String(), "no rbt profile nosuch") {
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

// filledBody is every key of a profile entry after `name`, blank, each with its
// comment, in the order the tool writes them (D-30, D-31).
const filledBody = `    server: "" # Review Board server URL
    repository: "" # repository name on the server
    repository_type: "" # repository type, e.g. git
    repository_url: "" # repository URL for diffs outside a checkout
    target_groups: "" # default reviewer groups
    target_people: "" # default reviewers
    submit_as: "" # user name to post as
    branch: "" # branch the change lands on
    tracking_branch: "" # remote branch to diff against
    parent: "" # parent branch to diff against
    markdown: false # text fields are Markdown: true/false
    publish: false # publish right away: true/false
    open: false # open the review in a browser: true/false
    disable_proxy: false # bypass the HTTP proxy: true/false
    api_token: "" # sent only if rbt accepts --api-token
    bug_from_branch: "" # old bug regex; bug_patterns wins
    bug_url: "" # tracker link, {id} = bug ID
    bug_detect: on # find bug IDs on new posts: on/off
    bug_patterns: [] # regexes; first group = bug ID
    extra: [] # more rbt options, e.g. --depends-on=12
`

// filledDefault is the top-level default line of a file with no default.
const filledDefault = `default: "" # profile used when no link applies` + "\n"

// filledEntry is the filled entry called name with the lines in set replacing
// the blank ones of the same key.
func filledEntry(name string, set ...string) string {
	body := filledBody
	for _, line := range set {
		key, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		var out []string
		for _, l := range strings.SplitAfter(body, "\n") {
			if strings.HasPrefix(l, "    "+key+":") {
				l = line + "\n"
			}
			out = append(out, l)
		}
		body = strings.Join(out, "")
	}
	return "  - name: " + name + "\n" + body
}

// TestProfileStoreFillsKeys: every save writes every key of every usable entry,
// blank when unset, each with a comment, plus a blank default; the user's values,
// comments, unknown keys and the entries Load skips stay as they are (D-30, D-31).
func TestProfileStoreFillsKeys(t *testing.T) {
	t.Run("add writes every key with its comment", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "w", Server: "https://rb.test"}); err != nil {
			t.Fatal(err)
		}
		want := "schema: 1\n" + filledDefault + "profiles:\n" +
			filledEntry("w", "    server: https://rb.test # Review Board server URL")
		if got := readFile(t, s); got != want {
			t.Errorf("rbt.yaml =\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("a save fills older entries and keeps what it does not own", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n"+
			"  - name: old\n    server: https://old.test # the work one\n    publish: true\n    foo: 1\n"+
			"  - name: Bad Name\n    server: x\n"+
			"  - just a string\n")
		if err := s.Add(Profile{Name: "w", Server: "https://rb.test"}); err != nil {
			t.Fatal(err)
		}
		want := "schema: 1\n" + filledDefault + "profiles:\n" +
			strings.Replace(filledEntry("old",
				"    server: https://old.test # the work one",
				"    publish: true # publish right away: true/false"),
				"    extra: [] # more rbt options, e.g. --depends-on=12\n",
				"    extra: [] # more rbt options, e.g. --depends-on=12\n    foo: 1\n", 1) +
			"  - name: Bad Name\n    server: x\n" +
			"  - just a string\n" +
			filledEntry("w", "    server: https://rb.test # Review Board server URL")
		if got := readFile(t, s); got != want {
			t.Errorf("rbt.yaml =\n%s\nwant\n%s", got, want)
		}
		if strings.Count(readFile(t, s), "# the work one") != 1 || strings.Contains(readFile(t, s), "old.test # Review") {
			t.Error("the user's comment on server must stay and get no second comment")
		}
	})
	t.Run("values set and cleared through Update", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "w", Server: "https://rb.test", Publish: true, Extra: []string{"--debug"},
			BugDetect: "off", BugPatterns: []BugPattern{{Match: `Bug ([0-9]+)`}}}); err != nil {
			t.Fatal(err)
		}
		want := "schema: 1\n" + filledDefault + "profiles:\n" + filledEntry("w",
			"    server: https://rb.test # Review Board server URL",
			"    publish: true # publish right away: true/false",
			"    bug_detect: off # find bug IDs on new posts: on/off",
			"    bug_patterns: # regexes; first group = bug ID\n      - Bug ([0-9]+)",
			"    extra: # more rbt options, e.g. --depends-on=12\n      - --debug")
		if got := readFile(t, s); got != want {
			t.Errorf("rbt.yaml =\n%s\nwant\n%s", got, want)
		}
		if _, err := s.Update("w", func(p *Profile) error {
			p.Server, p.Publish, p.Extra, p.BugDetect, p.BugPatterns = "", false, nil, "", nil
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		want = "schema: 1\n" + filledDefault + "profiles:\n" + filledEntry("w")
		if got := readFile(t, s); got != want {
			t.Errorf("after clearing, rbt.yaml =\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("default set and cleared keeps the key", func(t *testing.T) {
		s := newStore(t)
		if err := s.Add(Profile{Name: "w"}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetDefault("w"); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, s); !strings.HasPrefix(got, "schema: 1\ndefault: w # profile used when no link applies\nprofiles:\n") {
			t.Errorf("rbt.yaml =\n%s", got)
		}
		if err := s.ClearDefault(); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, s); got != "schema: 1\n"+filledDefault+"profiles:\n"+filledEntry("w") {
			t.Errorf("after clearing the default, rbt.yaml =\n%s", got)
		}
		f, _, _ := s.Load()
		if f.Default != "" {
			t.Errorf("Default = %q, want none", f.Default)
		}
	})
	t.Run("a comment on a null key moves with the value", func(t *testing.T) {
		s := newStore(t)
		writeFile(t, s, "schema: 1\nprofiles:\n  - name: w\n    server: # mine\n")
		if _, err := s.Update("w", func(p *Profile) error { p.Server = "https://rb.test"; return nil }); err != nil {
			t.Fatal(err)
		}
		want := "schema: 1\n" + filledDefault + "profiles:\n" + filledEntry("w", "    server: https://rb.test # mine")
		if got := readFile(t, s); got != want {
			t.Errorf("rbt.yaml =\n%s\nwant\n%s", got, want)
		}
	})
}

// TestProfileStoreBlankIsUnset: a blank key loads exactly like an absent one, so a
// filled file means what the same file without the blanks means, and the wrapper
// injects exactly the same options (D-30).
func TestProfileStoreBlankIsUnset(t *testing.T) {
	filled, bare := newStore(t), newStore(t)
	writeFile(t, filled, "schema: 1\n"+filledDefault+"profiles:\n"+
		filledEntry("w", "    server: https://rb.test # Review Board server URL", "    publish: true # publish right away: true/false")+
		filledEntry("t", "    api_token: s3cret # sent only if rbt accepts --api-token"))
	writeFile(t, bare, "schema: 1\nprofiles:\n"+
		"  - name: w\n    server: https://rb.test\n    publish: true\n"+
		"  - name: t\n    api_token: s3cret\n")
	ff, fw, ferr := filled.Load()
	bf, bw, berr := bare.Load()
	if ferr != nil || berr != nil || len(fw) != 0 || len(bw) != 0 {
		t.Fatalf("Load: %v %q / %v %q", ferr, fw, berr, bw)
	}
	if !reflect.DeepEqual(ff, bf) {
		t.Errorf("filled loads as %+v\nbare loads as %+v", ff, bf)
	}
	for _, name := range []string{"w", "t"} {
		fp, _ := ff.find(name)
		bp, _ := bf.find(name)
		for _, verb := range []string{"post", "status", "diff", "patch"} {
			if got, want := buildPlan(verb, nil, selected(fp)).Argv, buildPlan(verb, nil, selected(bp)).Argv; !slices.Equal(got, want) {
				t.Errorf("%s %s: filled injects %q, bare %q", name, verb, got, want)
			}
		}
	}
}

// TestProfileStoreFillIdempotent: a save with nothing to change, and a second
// Fill, leave the bytes alone (D-32).
func TestProfileStoreFillIdempotent(t *testing.T) {
	s := newStore(t)
	writeFile(t, s, "schema: 1\nprofiles:\n  - name: w\n    server: https://rb.test\n")
	changed, err := s.Fill()
	if err != nil || !changed {
		t.Fatalf("Fill = %v, %v; want a change", changed, err)
	}
	want := "schema: 1\n" + filledDefault + "profiles:\n" + filledEntry("w", "    server: https://rb.test # Review Board server URL")
	if got := readFile(t, s); got != want {
		t.Errorf("rbt.yaml =\n%s\nwant\n%s", got, want)
	}
	if changed, err := s.Fill(); err != nil || changed {
		t.Errorf("second Fill = %v, %v; want no change", changed, err)
	}
	if _, err := s.Update("w", func(*Profile) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, s); got != want {
		t.Errorf("a no-op Update changed rbt.yaml:\n%s", got)
	}
	a := &App{Ctx: addonsdk.Context{AddonConfig: s.Path, CommandID: "review"},
		Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Getenv: func(string) string { return "" }}
	if rc := runProfile(a, []string{"edit", "w", "--server", "https://rb.test"}); rc != 0 ||
		!strings.Contains(a.Stderr.(*bytes.Buffer).String(), "already as given") {
		t.Errorf("edit with the same value: rc = %d, stderr = %q", rc, a.Stderr)
	}
	if got := readFile(t, s); got != want {
		t.Errorf("an edit that changes nothing changed rbt.yaml:\n%s", got)
	}
	t.Run("a missing or empty file is no change", func(t *testing.T) {
		missing := newStore(t)
		if changed, err := missing.Fill(); err != nil || changed {
			t.Errorf("Fill on a missing file = %v, %v", changed, err)
		}
		if _, err := os.Stat(missing.Path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Fill created rbt.yaml: %v", err)
		}
		empty := newStore(t)
		writeFile(t, empty, "# nothing yet\n")
		if changed, err := empty.Fill(); err != nil || changed || readFile(t, empty) != "# nothing yet\n" {
			t.Errorf("Fill on a comment-only file = %v, %v, %q", changed, err, readFile(t, empty))
		}
	})
	t.Run("a broken file is the error and stays", func(t *testing.T) {
		b := newStore(t)
		writeFile(t, b, "schema: 9\n")
		if _, err := b.Fill(); err == nil || readFile(t, b) != "schema: 9\n" {
			t.Errorf("Fill on a newer schema = %v, %q", err, readFile(t, b))
		}
	})
}

// TestProfileStoreReadNeverWrites: reading rbt.yaml (Load, __validate, doctor, a
// dry-run wrapped call) never writes it, however old its format (D-32).
func TestProfileStoreReadNeverWrites(t *testing.T) {
	const old = "schema: 1\ndefault: w\nprofiles:\n  - name: w\n    server: https://rb.example.com\n    repository: core\n"
	e := newDoctorEnv(t, old)
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(e.ctx.AddonConfig, past, past); err != nil {
		t.Fatal(err)
	}
	same := func(what string) {
		t.Helper()
		data, err := os.ReadFile(e.ctx.AddonConfig)
		fi, serr := os.Stat(e.ctx.AddonConfig)
		if err != nil || serr != nil || string(data) != old || !fi.ModTime().Equal(past) {
			t.Errorf("%s wrote rbt.yaml (%v %v): %q", what, err, serr, data)
		}
	}
	s := &ProfileStore{Path: e.ctx.AddonConfig}
	if _, _, err := s.Load(); err != nil {
		t.Fatal(err)
	}
	same("Load")
	if _, err := Validate(e.ctx, protocol.ValidateRequest{File: profilesFileID, Path: e.ctx.AddonConfig}); err != nil {
		t.Fatal(err)
	}
	same("__validate")
	e.checks(t)
	same("doctor")
	w := newWrapEnv(t, nil, errors.New("rbt is not installed"), nil)
	w.a.Ctx.AddonConfig = e.ctx.AddonConfig
	if rc := w.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
		t.Fatalf("dry run: rc = %d\n%s", rc, w.stderr)
	}
	same("a dry-run wrapped call")
	a := &App{Ctx: addonsdk.Context{AddonConfig: e.ctx.AddonConfig, CommandID: "review"},
		Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Getenv: func(string) string { return "" }}
	if rc := runProfile(a, []string{"ls"}); rc != 0 {
		t.Fatalf("profile ls: rc = %d", rc)
	}
	same("profile ls")
}

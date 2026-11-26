package rbtaddon

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
)

func TestBranchBug(t *testing.T) {
	tests := []struct {
		name, pattern, branch string
		id                    string
		ok                    bool
		err                   bool
	}{
		{name: "whole match", pattern: `JIRA-[0-9]+`, branch: "JIRA-1234-fix-login", id: "JIRA-1234", ok: true},
		{name: "first capture group", pattern: `feature/(ABC-[0-9]+)`, branch: "feature/ABC-7-x", id: "ABC-7", ok: true},
		{name: "group that does not take part", pattern: `(x)?JIRA-[0-9]+`, branch: "JIRA-5"},
		{name: "empty group", pattern: `a()b`, branch: "ab"},
		{name: "a space in the match is no ID", pattern: `[a-z ]+`, branch: "fix login"},
		{name: "a comma in the match is no ID", pattern: `[a-z,]+`, branch: "a,b"},
		{name: "no match", pattern: `JIRA-[0-9]+`, branch: "main"},
		{name: "empty pattern", pattern: ``, branch: "main"},
		{name: "bad pattern", pattern: `(`, branch: "main", err: true},
		{name: "control character in the match", pattern: `a.b`, branch: "a\x01b"},
		{name: "a leading dash is no ID", pattern: `-[a-z]+`, branch: "fix-login"},
		{name: "a leading dash in the group is no ID", pattern: `fix(-[a-z]+)`, branch: "fix-login"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, ok, err := branchBug(tc.pattern, tc.branch)
			if (err != nil) != tc.err || ok != tc.ok || id != tc.id {
				t.Errorf("branchBug(%q, %q) = %q, %v, %v; want %q, %v, err=%v", tc.pattern, tc.branch, id, ok, err, tc.id, tc.ok, tc.err)
			}
		})
	}
}

func TestExpandBugURL(t *testing.T) {
	const tmpl = "https://jira.example/browse/{id}"
	for _, tc := range []struct{ id, want string }{
		{"A-1", "https://jira.example/browse/A-1"},
		{"a&b=c", "https://jira.example/browse/a%26b%3Dc"},
		{"a+b", "https://jira.example/browse/a%2Bb"},
		{"A B", "https://jira.example/browse/A%20B"},
		{"a/b", "https://jira.example/browse/a%2Fb"},
		{"a#b?c", "https://jira.example/browse/a%23b%3Fc"},
	} {
		if got := expandBugURL(tmpl, tc.id); got != tc.want {
			t.Errorf("expandBugURL(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
	if got, want := expandBugURL("https://x/{id}/y?b={id}", "7"), "https://x/7/y?b=7"; got != want {
		t.Errorf("two placeholders: %q, want %q", got, want)
	}
}

func TestCheckBugURL(t *testing.T) {
	for _, ok := range []string{"", "https://x/{id}", "HTTP://x/{id}", "http://x.example:8080/b?id={id}"} {
		if err := checkBugURL(ok); err != nil {
			t.Errorf("checkBugURL(%q) = %v, want ok", ok, err)
		}
	}
	for _, bad := range []string{"ftp://x/{id}", "file:///{id}", "javascript:{id}", "https://x/", "https:///{id}", "x/{id}", "https://x/{id}\n", "https://x/\x00{id}"} {
		err := checkBugURL(bad)
		if err == nil {
			t.Errorf("checkBugURL(%q) = nil, want a refusal", bad)
			continue
		}
		if _, isRefusal := err.(*refusal); !isRefusal {
			t.Errorf("checkBugURL(%q) = %T, want *refusal", bad, err)
		}
		if !strings.Contains(err.Error(), "bug-url") {
			t.Errorf("checkBugURL(%q) = %q, want it to name bug-url", bad, err)
		}
	}
}

func TestCheckBugFromBranch(t *testing.T) {
	for _, ok := range []string{"", `[A-Z]+-[0-9]+`, `feature/(ABC-[0-9]+)`, strings.Repeat("a", maxBugPattern)} {
		if err := checkBugFromBranch(ok); err != nil {
			t.Errorf("checkBugFromBranch(%q) = %v, want ok", ok, err)
		}
	}
	for _, bad := range []string{"(", strings.Repeat("a", maxBugPattern+1), "a\x01b", "a\nb", `[`} {
		err := checkBugFromBranch(bad)
		if err == nil {
			t.Errorf("checkBugFromBranch(%q) = nil, want a refusal", bad)
			continue
		}
		if _, isRefusal := err.(*refusal); !isRefusal {
			t.Errorf("checkBugFromBranch(%q) = %T, want *refusal", bad, err)
		}
		if !strings.Contains(err.Error(), "bug-from-branch") {
			t.Errorf("checkBugFromBranch(%q) = %q, want it to name bug-from-branch", bad, err)
		}
	}
}

func TestCheckBugFields(t *testing.T) {
	good := Profile{BugFromBranch: `[A-Z]+-[0-9]+`, BugURL: "https://x/{id}"}
	if err := checkBugFields(good, Profile{}); err != nil {
		t.Errorf("good fields: %v", err)
	}
	bad := Profile{BugFromBranch: "(", BugURL: "ftp://x/{id}"}
	if err := checkBugFields(bad, Profile{}); err == nil {
		t.Error("bad fields accepted for a new profile")
	}
	// A stored bad value that is not being changed is not this save's business.
	if err := checkBugFields(bad, bad); err != nil {
		t.Errorf("an unchanged stored value was refused: %v", err)
	}
	if err := checkBugFields(Profile{BugFromBranch: "(", BugURL: "https://y/{id}"}, Profile{BugFromBranch: "(", BugURL: "https://x/{id}"}); err != nil {
		t.Errorf("changing only the good field: %v", err)
	}
	if err := checkBugFields(Profile{BugURL: "ftp://y/{id}"}, Profile{BugURL: "https://x/{id}"}); err == nil {
		t.Error("changing to a bad bug_url was accepted")
	}
	// A new --bugs-closed extra may not carry an ID that starts with "-" (WR-02);
	// one already stored is left alone.
	dash := Profile{Extra: []string{"--bugs-closed=A-1,-x"}}
	if err := checkBugFields(dash, Profile{}); err == nil || !isRefusal(err) || !strings.Contains(err.Error(), `"-x" must not start with "-"`) {
		t.Errorf("a new --bugs-closed=-x extra: err = %v, want the leading-dash refusal", err)
	}
	if err := checkBugFields(dash, dash); err != nil {
		t.Errorf("an unchanged stored --bugs-closed=-x extra was refused: %v", err)
	}
	if err := checkBugFields(Profile{Extra: []string{"--bugs-closed=A-1,x-2", "--publish"}}, Profile{}); err != nil {
		t.Errorf("a good --bugs-closed extra: %v", err)
	}
	ps := &ProfileStore{Path: filepath.Join(t.TempDir(), "rbt.yaml")}
	if err := ps.Add(Profile{Name: "w", Server: "https://rb.test", Extra: []string{"--bugs-closed=-x"}}); !isRefusal(err) {
		t.Errorf("profile add with --bugs-closed=-x: err = %v, want a refusal", err)
	}
}

// TestCheckBugPatterns: a list that cannot be saved is refused with the entry
// named, counting from 1 (D-23).
func TestCheckBugPatterns(t *testing.T) {
	plain := BugPattern{Match: `[Bb]ug[ _-]?([0-9]+)`}
	tmpl := BugPattern{Match: `(JIRA)-?([0-9]+)`, ID: `{1}-{2}`}
	for _, ok := range [][]BugPattern{nil, {}, {plain}, {tmpl}, {plain, tmpl}, make16(plain)} {
		if err := checkBugPatterns(ok); err != nil {
			t.Errorf("checkBugPatterns(%q) = %v, want ok", ok, err)
		}
	}
	for _, tc := range []struct {
		name string
		ps   []BugPattern
		want string
	}{
		{"a newline in the match", []BugPattern{plain, {Match: "a\nb"}}, "bug pattern 2"},
		{"a control character in the match", []BugPattern{{Match: "a\x1bb"}}, "bug pattern 1"},
		{"a control character in the id", []BugPattern{plain, plain, {Match: "(a)", ID: "{1}\t"}}, "bug pattern 3"},
		{"17 entries", append(make16(plain), plain), "bug pattern 17"},
		{"a 257-byte match", []BugPattern{plain, {Match: strings.Repeat("a", maxBugPattern+1)}}, "bug pattern 2"},
		{"a match that does not compile", []BugPattern{{Match: "("}}, "bug pattern 1"},
		{"a template group the match lacks", []BugPattern{plain, {Match: "(a)", ID: "{2}"}}, "bug pattern 2"},
		{"an empty match", []BugPattern{{Match: ""}}, "bug pattern 1"},
	} {
		err := checkBugPatterns(tc.ps)
		if err == nil || !isRefusal(err) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want a refusal naming %q", tc.name, err, tc.want)
		}
	}
}

func make16(p BugPattern) []BugPattern {
	ps := make([]BugPattern, maxBugPatterns)
	for i := range ps {
		ps[i] = p
	}
	return ps
}

// TestCheckBugDetect: bug_detect is on or off in any spelling parseOnOff knows.
func TestCheckBugDetect(t *testing.T) {
	for _, ok := range []string{"", "on", "off", "ON", "true", "no", "Yes", "FALSE"} {
		if err := checkBugDetect(ok); err != nil {
			t.Errorf("checkBugDetect(%q) = %v, want ok", ok, err)
		}
	}
	for _, bad := range []string{"maybe", "1", "o n", "onn"} {
		err := checkBugDetect(bad)
		if err == nil || !isRefusal(err) || !strings.Contains(err.Error(), "bug_detect must be on or off") {
			t.Errorf("checkBugDetect(%q) = %v, want the on/off refusal", bad, err)
		}
	}
}

// TestCheckBugFieldsNew: a save checks bug_patterns and bug_detect only when they
// changed, like the other bug fields; Add and Update refuse a bad new value and
// leave the file alone.
func TestCheckBugFieldsNew(t *testing.T) {
	bad := Profile{BugPatterns: []BugPattern{{Match: "("}}, BugDetect: "maybe"}
	if err := checkBugFields(bad, Profile{}); err == nil {
		t.Error("bad patterns and bug_detect accepted for a new profile")
	}
	if err := checkBugFields(bad, bad); err != nil {
		t.Errorf("unchanged stored values were refused: %v", err)
	}
	if err := checkBugFields(Profile{BugPatterns: []BugPattern{{Match: "("}}}, Profile{}); err == nil || !strings.Contains(err.Error(), "bug pattern 1") {
		t.Errorf("a new bad pattern: err = %v", err)
	}
	if err := checkBugFields(Profile{BugDetect: "maybe"}, Profile{}); err == nil || !strings.Contains(err.Error(), "bug_detect") {
		t.Errorf("a new bad bug_detect: err = %v", err)
	}
	if err := checkBugFields(Profile{BugDetect: "off", BugPatterns: []BugPattern{{Match: `x([0-9]+)`}}}, Profile{}); err != nil {
		t.Errorf("good values: %v", err)
	}

	ps := &ProfileStore{Path: filepath.Join(t.TempDir(), "rbt.yaml")}
	if err := ps.Add(Profile{Name: "w", BugPatterns: []BugPattern{{Match: "(a)", ID: "{2}"}}}); !isRefusal(err) || !strings.Contains(err.Error(), "bug pattern 1") {
		t.Errorf("Add with a bad template: err = %v, want a refusal naming the entry", err)
	}
	if err := ps.Add(Profile{Name: "w", BugDetect: "maybe"}); !isRefusal(err) {
		t.Errorf("Add with bug_detect maybe: err = %v, want a refusal", err)
	}
	if _, err := os.Stat(ps.Path); err == nil {
		t.Error("a refused Add created rbt.yaml")
	}
	// A hand-edited pattern that does not compile keeps the profile, and an
	// unrelated update succeeds over it; changing the patterns to a bad list fails.
	if err := os.WriteFile(ps.Path, []byte("schema: 1\nprofiles:\n  - name: w\n    bug_patterns:\n      - '('\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, warns, err := ps.Load()
	if err != nil || len(f.Profiles) != 1 || len(warns) != 0 {
		t.Fatalf("Load = %+v, %q, %v; loading never compiles", f, warns, err)
	}
	if _, err := ps.Update("w", func(p *Profile) error { p.Server = "https://rb.test"; return nil }); err != nil {
		t.Errorf("an unrelated update over a stored bad pattern: %v", err)
	}
	before, _ := os.ReadFile(ps.Path)
	if _, err := ps.Update("w", func(p *Profile) error { p.BugPatterns = append(p.BugPatterns, BugPattern{Match: "ok"}); return nil }); err == nil {
		t.Error("an update that keeps a bad pattern in a changed list was accepted")
	}
	if after, _ := os.ReadFile(ps.Path); !bytes.Equal(after, before) {
		t.Error("a refused Update changed the file")
	}
}

const jiraTmpl = "https://jira.example/browse/{id}"

// linkApp is an App over an rbt.yaml holding the given profiles (default is the
// default profile's name). resolved counts how many times the active profile was
// looked up (one read of MW_RBT_PROFILE per lookup).
func linkApp(t *testing.T, def string, profiles ...Profile) (a *App, resolved *int) {
	t.Helper()
	dir := t.TempDir()
	ps := &ProfileStore{Path: filepath.Join(dir, "rbt.yaml")}
	for _, p := range profiles {
		if err := ps.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	if def != "" {
		if err := ps.SetDefault(def); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	a = &App{
		Ctx:    addonsdk.Context{AddonConfig: ps.Path, ConfigDir: dir, CommandID: "review"},
		Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		Getenv: func(k string) string {
			if k == envProfile {
				n++
			}
			return ""
		},
	}
	return a, &n
}

// mustLinker is a.bugLinker() that fails the test instead of returning nil.
func mustLinker(t *testing.T, a *App) func(Bug) string {
	t.Helper()
	link := a.bugLinker()
	if link == nil {
		t.Fatal("bugLinker() = nil, want a linker")
	}
	return link
}

func TestBugLinker(t *testing.T) {
	work := Profile{Name: "work", Server: "https://rb.example.com", BugURL: jiraTmpl}
	plain := Profile{Name: "plain", Server: "https://rb.example.com"}

	t.Run("no rbt.yaml or no bug_url anywhere is nil and never resolves a profile", func(t *testing.T) {
		a, n := linkApp(t, "")
		if a.bugLinker() != nil {
			t.Error("no profiles: want nil")
		}
		a, n = linkApp(t, "plain", plain)
		if a.bugLinker() != nil || *n != 0 {
			t.Errorf("no bug_url: linker nil = %v, resolved %d times, want nil and 0", a.bugLinker() == nil, *n)
		}
		if (&App{}).bugLinker() != nil {
			t.Error("no config path: want nil")
		}
	})

	t.Run("a bug takes the template of the profile stored on it", func(t *testing.T) {
		a, n := linkApp(t, "plain", work, plain)
		link := mustLinker(t, a)
		if got := link(Bug{ID: "JIRA-1", Profile: "work"}); got != "https://jira.example/browse/JIRA-1" {
			t.Errorf("link = %q", got)
		}
		if *n != 0 {
			t.Errorf("the active profile was resolved %d times for a bug with its own profile, want 0", *n)
		}
	})

	t.Run("a stored profile without bug_url gives no link and does not fall through", func(t *testing.T) {
		a, n := linkApp(t, "work", work, plain)
		if got := mustLinker(t, a)(Bug{ID: "JIRA-1", Profile: "plain"}); got != "" {
			t.Errorf("link = %q, want none", got)
		}
		if *n != 0 {
			t.Errorf("resolved %d times, want 0", *n)
		}
	})

	t.Run("no profile on the bug, or a profile that is gone, uses the active profile", func(t *testing.T) {
		a, _ := linkApp(t, "work", work, plain)
		link := mustLinker(t, a)
		for _, b := range []Bug{{ID: "JIRA-1"}, {ID: "JIRA-1", Profile: "gone"}} {
			if got := link(b); got != "https://jira.example/browse/JIRA-1" {
				t.Errorf("link(%+v) = %q, want the active template", b, got)
			}
		}
	})

	t.Run("an active profile with no bug_url gives no fallback link", func(t *testing.T) {
		a, _ := linkApp(t, "plain", work, plain)
		if got := mustLinker(t, a)(Bug{ID: "JIRA-1"}); got != "" {
			t.Errorf("link = %q, want none", got)
		}
	})

	t.Run("no active profile at all gives no fallback link", func(t *testing.T) {
		a, _ := linkApp(t, "", work)
		if got := mustLinker(t, a)(Bug{ID: "JIRA-1"}); got != "" {
			t.Errorf("link = %q, want none", got)
		}
	})

	t.Run("the ID is escaped strictly", func(t *testing.T) {
		a, _ := linkApp(t, "work", work)
		if got := mustLinker(t, a)(Bug{ID: "A B", Profile: "work"}); got != "https://jira.example/browse/A%20B" {
			t.Errorf("link = %q", got)
		}
	})

	t.Run("a hand-edited template that fails the check gives no link", func(t *testing.T) {
		a, _ := linkApp(t, "work", work)
		yml := "schema: 1\ndefault: work\nprofiles:\n  - name: work\n    server: https://rb.example.com\n    bug_url: ftp://x/{id}\n"
		if err := os.WriteFile(a.Ctx.AddonConfig, []byte(yml), 0o600); err != nil {
			t.Fatal(err)
		}
		link := mustLinker(t, a)
		if got := link(Bug{ID: "X-1", Profile: "work"}); got != "" {
			t.Errorf("link = %q, want none for an ftp template", got)
		}
	})

	t.Run("the active profile is resolved at most once for many bugs", func(t *testing.T) {
		a, n := linkApp(t, "work", work)
		link := mustLinker(t, a)
		for _, id := range []string{"A-1", "A-2", "A-3"} {
			if link(Bug{ID: id}) == "" {
				t.Errorf("no link for %s", id)
			}
		}
		if *n != 1 {
			t.Errorf("the active profile was resolved %d times, want 1", *n)
		}
	})

	t.Run("resolving the active profile prints nothing", func(t *testing.T) {
		a, _ := linkApp(t, "work", work)
		mustLinker(t, a)(Bug{ID: "A-1"})
		if got := a.Stderr.(*bytes.Buffer).String(); got != "" {
			t.Errorf("stderr = %q, want empty", got)
		}
	})
}

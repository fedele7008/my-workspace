package rbtaddon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"my-workspace/internal/formrun"
	"my-workspace/pkg/addonsdk"
)

// workProfile is the profile of the D-10 example.
func workProfile() Profile {
	return Profile{Name: "work", Server: "https://rb.example.com", Repository: "core", TargetGroups: "core"}
}

func selected(p Profile) Selection { return Selection{Profile: &p, Why: whyDefault} }

// TestBuildPlan: every profile option goes in right after the verb, only for a verb
// whose rbt 0.6 table has it, and never when the user already passed it in any
// spelling (RBT-04, D-20, F10, F11). A stored value stays one token (T-04-16).
func TestBuildPlan(t *testing.T) {
	work := workProfile()
	t.Run("inserted between the verb and the user's words", func(t *testing.T) {
		got := buildPlan("post", []string{"HEAD"}, selected(work)).Argv
		want := []string{"rbt", "post", "--server=https://rb.example.com", "--repository=core", "--target-groups=core", "HEAD"}
		if !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	t.Run("target groups are post only", func(t *testing.T) {
		got := buildPlan("status", nil, selected(work)).Argv
		want := []string{"rbt", "status", "--server=https://rb.example.com", "--repository=core"}
		if !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	t.Run("verbs without the option get nothing for it", func(t *testing.T) {
		if got := buildPlan("api-get", []string{"/info/"}, selected(work)).Argv; slices.Contains(got, "--repository=core") {
			t.Errorf("api-get has no --repository in 0.6, got %q", got)
		}
		if got, want := buildPlan("list-repo-types", nil, selected(work)).Argv, []string{"rbt", "list-repo-types"}; !slices.Equal(got, want) {
			t.Errorf("list-repo-types argv = %q, want %q", got, want)
		}
	})
	t.Run("no profile, or a word rbt does not know, changes nothing", func(t *testing.T) {
		if got, want := buildPlan("post", []string{"HEAD"}, Selection{}).Argv, []string{"rbt", "post", "HEAD"}; !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		if got, want := buildPlan("frobnicate", []string{"x"}, selected(work)).Argv, []string{"rbt", "frobnicate", "x"}; !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
	})
	for _, tc := range []struct {
		name string
		rest []string
	}{
		{"two words", []string{"--target-groups", "x"}},
		{"equals form", []string{"--target-groups=x"}},
		{"unique prefix", []string{"--target-gr=x"}},
		{"after a free argument", []string{"HEAD", "--target-groups", "x"}},
	} {
		t.Run("user passed target groups: "+tc.name, func(t *testing.T) {
			got := buildPlan("post", tc.rest, selected(work)).Argv
			for _, tok := range got {
				if tok == "--target-groups=core" {
					t.Errorf("injected --target-groups=core over the user's option: %q", got)
				}
			}
			if !slices.Equal(got[len(got)-len(tc.rest):], tc.rest) {
				t.Errorf("the user's words changed: %q", got)
			}
		})
	}
	t.Run("a bare -- ends the user's options", func(t *testing.T) {
		got := buildPlan("post", []string{"--", "--target-groups=x"}, selected(work)).Argv
		if !slices.Contains(got, "--target-groups=core") {
			t.Errorf("--target-groups=x after -- is a file name, the profile's option must still go in: %q", got)
		}
	})
	t.Run("publish and open only when the profile sets them", func(t *testing.T) {
		got := buildPlan("post", nil, selected(work)).Argv
		for _, tok := range got {
			if tok == "--publish" || tok == "--open" {
				t.Errorf("injected %s although the profile does not set it: %q", tok, got)
			}
		}
		p := work
		p.Publish, p.Open = true, true
		got = buildPlan("post", nil, selected(p)).Argv
		if !slices.Contains(got, "--publish") || !slices.Contains(got, "--open") {
			t.Errorf("publish and open are set but not injected: %q", got)
		}
		if got := buildPlan("status", nil, selected(p)).Argv; slices.Contains(got, "--publish") {
			t.Errorf("--publish is post only, got %q", got)
		}
	})
	for _, flag := range [][]string{{"-p"}, {"--publish"}, {"--pub"}, {"-pr", "5"}, {"-po"}} {
		t.Run("user passed publish as "+strings.Join(flag, " "), func(t *testing.T) {
			p := work
			p.Publish = true
			count := func(argv []string) (n int) {
				for _, tok := range argv {
					if tok == "--publish" {
						n++
					}
				}
				return n
			}
			// The user's own words may spell it --publish; what is counted is only
			// what the wrapper added on top.
			if got, user := count(buildPlan("post", flag, selected(p)).Argv), count(flag); got != user {
				t.Errorf("--publish injected next to the user's %q", flag)
			}
		})
	}
	t.Run("-r5 is not publish", func(t *testing.T) {
		p := work
		p.Publish = true
		if got := buildPlan("post", []string{"-r5"}, selected(p)).Argv; !slices.Contains(got, "--publish") {
			t.Errorf("-r5 must not count as the user's publish: %q", got)
		}
	})
	t.Run("a bug token goes after the profile fields and before the extras and is recorded", func(t *testing.T) {
		p := work
		p.Extra = []string{"--depends-on=12", "--bugs-closed=P-9"}
		bug := &Injection{Token: "--bugs-closed=A-1,A-2", Source: "--bug"}
		pl := buildPlanWith("post", []string{"HEAD"}, selected(p), bug)
		want := []string{"rbt", "post", "--server=https://rb.example.com", "--repository=core", "--target-groups=core",
			"--bugs-closed=A-1,A-2", "--depends-on=12", "HEAD"}
		if !slices.Equal(pl.Argv, want) {
			t.Errorf("argv = %q, want %q (a profile --bugs-closed extra must not double up)", pl.Argv, want)
		}
		if i := slices.Index(pl.Injected, *bug); i != 3 {
			t.Errorf("the bug injection is at %d in %+v, want 3 (after the three profile fields)", i, pl.Injected)
		}
		if got := pl.Argv[2+len(pl.Injected):]; !slices.Equal(got, []string{"HEAD"}) {
			t.Errorf("the user's part of the argv = %q, want [HEAD]", got)
		}
	})
	t.Run("a bug token goes in without a profile too", func(t *testing.T) {
		bug := &Injection{Token: "--bugs-closed=A-1", Source: "--bug"}
		pl := buildPlanWith("post", []string{"HEAD"}, Selection{}, bug)
		if want := []string{"rbt", "post", "--bugs-closed=A-1", "HEAD"}; !slices.Equal(pl.Argv, want) {
			t.Errorf("argv = %q, want %q", pl.Argv, want)
		}
		if len(pl.Injected) != 1 || pl.Injected[0] != *bug {
			t.Errorf("injected = %+v, want the bug token", pl.Injected)
		}
	})
	t.Run("a profile --bugs-closed extra is a default: injected alone, never next to another source", func(t *testing.T) {
		p := work
		p.Extra = []string{"--bugs-closed=P-1"}
		sel := selected(p)
		pl := buildPlan("post", []string{"HEAD"}, sel)
		if ids, _ := listedBugs(pl.Argv); !slices.Equal(ids, []string{"P-1"}) {
			t.Errorf("alone: listedBugs = %q in %q, want [P-1]", ids, pl.Argv)
		}
		if last := pl.Injected[len(pl.Injected)-1]; last != (Injection{"--bugs-closed=P-1", "profile work"}) {
			t.Errorf("alone: last injection = %+v", last)
		}
		words, bug := planBugs([]string{"HEAD"}, bugSources{Own: []string{"A-1"}})
		pl = buildPlanWith("post", words, sel, bug)
		n := 0
		for _, tok := range pl.Argv {
			if strings.HasPrefix(tok, "--bugs-closed") {
				n++
			}
		}
		if ids, _ := listedBugs(pl.Argv); n != 1 || !slices.Equal(ids, []string{"A-1"}) {
			t.Errorf("with --bug: %d bug options, ids %q in %q, want one option with A-1", n, ids, pl.Argv)
		}
		pl = buildPlan("post", []string{"--bugs-closed=X", "HEAD"}, sel)
		if ids, _ := listedBugs(pl.Argv); !slices.Equal(ids, []string{"X"}) || slices.Contains(pl.Argv, "--bugs-closed=P-1") {
			t.Errorf("with the user's --bugs-closed: ids %q in %q, want the user's only", ids, pl.Argv)
		}
	})
	t.Run("a nil bug injection is exactly buildPlan", func(t *testing.T) {
		for _, rest := range [][]string{nil, {"HEAD"}, {"--target-groups=x"}} {
			a, b := buildPlan("post", rest, selected(work)), buildPlanWith("post", rest, selected(work), nil)
			if !slices.Equal(a.Argv, b.Argv) || !slices.Equal(a.Injected, b.Injected) {
				t.Errorf("buildPlan %+v differs from buildPlanWith(nil) %+v", a, b)
			}
		}
	})
	t.Run("an extra goes only to verbs that have the option", func(t *testing.T) {
		p := work
		p.Extra = []string{"--depends-on=12"}
		if got := buildPlan("post", nil, selected(p)).Argv; !slices.Contains(got, "--depends-on=12") {
			t.Errorf("extra not injected for post: %q", got)
		}
		if got := buildPlan("status", nil, selected(p)).Argv; slices.Contains(got, "--depends-on=12") {
			t.Errorf("--depends-on is a post option, injected for status: %q", got)
		}
	})
	t.Run("an extra the user passed, or a profile field already gave, is not repeated", func(t *testing.T) {
		p := work
		p.Extra = []string{"--depends-on=12", "--server=https://other.example.com"}
		got := buildPlan("post", []string{"--depends-on", "7"}, selected(p)).Argv
		if slices.Contains(got, "--depends-on=12") {
			t.Errorf("extra injected over the user's --depends-on: %q", got)
		}
		if slices.Contains(got, "--server=https://other.example.com") {
			t.Errorf("an extra repeated the --server the profile field already injected: %q", got)
		}
	})
	t.Run("a value stays one token", func(t *testing.T) {
		p := work
		p.TargetGroups = "a b"
		p.SubmitAs = "-x"
		p.Branch = "core --publish"
		got := buildPlan("post", nil, selected(p)).Argv
		for _, want := range []string{"--target-groups=a b", "--submit-as=-x", "--branch=core --publish"} {
			if !slices.Contains(got, want) {
				t.Errorf("missing the single token %q in %q", want, got)
			}
		}
		for _, tok := range got {
			if tok == "--publish" {
				t.Errorf("a stored value became its own option: %q", got)
			}
		}
	})
	t.Run("injections are listed with their source", func(t *testing.T) {
		pl := buildPlan("post", []string{"HEAD"}, selected(work))
		if len(pl.Injected) != 3 || pl.Injected[0] != (Injection{"--server=https://rb.example.com", "profile work"}) {
			t.Errorf("Injected = %+v", pl.Injected)
		}
	})
}

// TestSplitOwnFlags: the wrapper's flags are taken before the verb and in the
// option region after an rbt verb, and nowhere else (D-04, F10).
func TestSplitOwnFlags(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    []string
		dry, no bool
		profile string
		tokens  []string
		bugs    []string
		noBugs  bool
	}{
		{name: "dry run before the verb", args: []string{"--dry-run", "post"}, want: []string{"post"}, dry: true, tokens: []string{"--dry-run"}},
		{name: "dry run after the verb", args: []string{"post", "--dry-run"}, want: []string{"post"}, dry: true, tokens: []string{"--dry-run"}},
		{name: "short profile with its name", args: []string{"-P", "work", "post"}, want: []string{"post"}, profile: "work", tokens: []string{"-P", "work"}},
		{name: "short profile attached after the verb", args: []string{"post", "-Pwork", "HEAD"}, want: []string{"post", "HEAD"}, profile: "work", tokens: []string{"-Pwork"}},
		{name: "profile equals form", args: []string{"post", "--profile=work"}, want: []string{"post"}, profile: "work", tokens: []string{"--profile=work"}},
		{name: "profile two words", args: []string{"--profile", "work", "status", "--all"}, want: []string{"status", "--all"}, profile: "work", tokens: []string{"--profile", "work"}},
		{name: "no profile", args: []string{"post", "--no-profile", "HEAD"}, want: []string{"post", "HEAD"}, no: true, tokens: []string{"--no-profile"}},
		{name: "after the first free argument the words are rbt's", args: []string{"post", "HEAD", "--dry-run"}, want: []string{"post", "HEAD", "--dry-run"}},
		{name: "after a bare --", args: []string{"post", "--", "--dry-run"}, want: []string{"post", "--", "--dry-run"}},
		{name: "the value of an rbt option is not a flag", args: []string{"post", "--summary", "--dry-run", "HEAD"}, want: []string{"post", "--summary", "--dry-run", "HEAD"}},
		{name: "an rbt option's value is skipped, then the flag is found", args: []string{"post", "--summary", "x", "--dry-run"}, want: []string{"post", "--summary", "x"}, dry: true, tokens: []string{"--dry-run"}},
		{name: "flags only", args: []string{"--version"}, want: []string{"--version"}},
		{name: "an unknown word keeps its flags", args: []string{"frobnicate", "--dry-run"}, want: []string{"frobnicate", "--dry-run"}},
		{name: "a wrapper verb keeps its flags", args: []string{"profile", "add", "x", "--profile", "y"}, want: []string{"profile", "add", "x", "--profile", "y"}},
		{name: "nothing", args: nil, want: nil},
		{name: "--bug repeats, takes lists, and --bug= is one word", args: []string{"post", "--bug", "A-1", "--bug=A-2,A-3", "-r", "9"},
			want: []string{"post", "-r", "9"}, tokens: []string{"--bug", "A-1", "--bug=A-2,A-3"}, bugs: []string{"A-1", "A-2", "A-3"}},
		{name: "--no-bugs is a wrapper flag on post", args: []string{"post", "--no-bugs", "-r", "9"}, want: []string{"post", "-r", "9"}, tokens: []string{"--no-bugs"}, noBugs: true},
		{name: "--no-bugs and --bug together", args: []string{"post", "--no-bugs", "--bug", "A-1"}, want: []string{"post"}, tokens: []string{"--no-bugs", "--bug", "A-1"}, bugs: []string{"A-1"}, noBugs: true},
		{name: "--no-bugs is rbt's after another verb", args: []string{"close", "--no-bugs"}, want: []string{"close", "--no-bugs"}},
		{name: "--no-bugs after the first free argument is rbt's", args: []string{"post", "HEAD", "--no-bugs"}, want: []string{"post", "HEAD", "--no-bugs"}},
		{name: "--no-bugs before the verb is a flags-only call", args: []string{"--no-bugs", "post"}, want: []string{"--no-bugs", "post"}},
		{name: "--bug is rbt's after another verb", args: []string{"close", "--bug", "x", "12"}, want: []string{"close", "--bug", "x", "12"}},
		{name: "--bug before the verb is a flags-only call", args: []string{"--bug", "x", "post"}, want: []string{"--bug", "x", "post"}},
		{name: "--bug after the first free argument is rbt's", args: []string{"post", "HEAD", "--bug", "x"}, want: []string{"post", "HEAD", "--bug", "x"}},
		{name: "--bug after a bare -- is rbt's", args: []string{"post", "--", "--bug", "x"}, want: []string{"post", "--", "--bug", "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, rest, err := splitOwnFlags(tc.args)
			if !slices.Equal(o.Bugs, tc.bugs) {
				t.Errorf("bugs = %q, want %q", o.Bugs, tc.bugs)
			}
			if o.NoBugs != tc.noBugs {
				t.Errorf("NoBugs = %v, want %v", o.NoBugs, tc.noBugs)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(rest, tc.want) {
				t.Errorf("rest = %q, want %q", rest, tc.want)
			}
			if o.DryRun != tc.dry || o.NoProfile != tc.no || o.Profile != tc.profile {
				t.Errorf("own = %+v, want dry=%v no=%v profile=%q", o, tc.dry, tc.no, tc.profile)
			}
			if !slices.Equal(o.Tokens, tc.tokens) {
				t.Errorf("tokens = %q, want %q", o.Tokens, tc.tokens)
			}
		})
	}
	for _, args := range [][]string{{"--profile"}, {"post", "--profile"}, {"-P"}, {"--profile="}, {"--profile", "--dry-run", "post"}} {
		if _, _, err := splitOwnFlags(args); err == nil {
			t.Errorf("splitOwnFlags(%q) accepted a --profile without a name", args)
		}
	}
	for _, args := range [][]string{{"post", "--bug"}, {"post", "--bug", "-r", "5"}, {"post", "--bug="}, {"post", "--bug", ""}, {"post", "--bug=,"}} {
		_, _, err := splitOwnFlags(args)
		if err == nil || err.Error() != "--bug needs a bug ID" {
			t.Errorf("splitOwnFlags(%q) error = %v, want `--bug needs a bug ID`", args, err)
		}
	}
	// An ID that starts with "-" is refused in the =-form too (WR-02).
	for _, args := range [][]string{{"post", "--bug=-x"}, {"post", "--bug=A-1,-x"}, {"post", "-r", "5", "--bug=-x"}} {
		_, _, err := splitOwnFlags(args)
		if err == nil || !strings.HasPrefix(err.Error(), "--bug: ") || !strings.Contains(err.Error(), `"-x" must not start with "-"`) {
			t.Errorf("splitOwnFlags(%q) error = %v, want the leading-dash refusal", args, err)
		}
	}
}

// storeWith writes a profiles file with the given profiles, the first default.
func storeWith(t *testing.T, ps ...Profile) *ProfileStore {
	t.Helper()
	s := &ProfileStore{Path: filepath.Join(t.TempDir(), "rbt.yaml")}
	for _, p := range ps {
		if err := s.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(ps) > 0 {
		if err := s.SetDefault(ps[0].Name); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// TestDryRun: --dry-run prints the exact command line as one pasteable line on
// stdout and what was injected on stderr, exits 0 and starts nothing, with rbt
// missing from PATH too (WRAP-05, D-10, T-04-17).
func TestDryRun(t *testing.T) {
	for _, form := range [][]string{{"--dry-run", "post", "--publish"}, {"post", "--dry-run", "--publish"}} {
		t.Run(strings.Join(form, " "), func(t *testing.T) {
			w := newWrapEnv(t, nil, errors.New("rbt is not installed"), nil)
			w.a.Ctx.AddonConfig = storeWith(t, workProfile()).Path
			if rc := w.a.safeWrap(form); rc != 0 {
				t.Fatalf("rc = %d, want 0\nstderr: %s", rc, w.stderr)
			}
			want := "rbt post --server=https://rb.example.com --repository=core --target-groups=core --publish\n"
			if got := w.a.Stdout.(interface{ String() string }).String(); got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
			wantErr := "→ rbt profile work (default)\n" +
				"injected: --server=https://rb.example.com (profile work)\n" +
				"injected: --repository=core (profile work)\n" +
				"injected: --target-groups=core (profile work)\n"
			if got := w.stderr.String(); got != wantErr {
				t.Errorf("stderr = %q, want %q", got, wantErr)
			}
			if len(w.execs) != 0 {
				t.Errorf("a dry run started rbt: %+v", w.execs)
			}
		})
	}
	t.Run("hostile values stay one pasteable word each", func(t *testing.T) {
		w := newWrapEnv(t, nil, errors.New("no rbt"), nil)
		p := workProfile()
		p.TargetGroups = "a b; rm -rf ~"
		p.Branch = "it's"
		w.a.Ctx.AddonConfig = storeWith(t, p).Path
		if rc := w.a.safeWrap([]string{"post", "--dry-run", "--summary=x y", "~/diff"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		got := w.a.Stdout.(interface{ String() string }).String()
		for _, want := range []string{
			`--target-groups='a b; rm -rf ~'`,
			`--branch='it'\''s'`,
			`--summary='x y'`,
			` ~/diff`, // a leading ~/ is left for the shell, as shellarg.Quote does
		} {
			if !strings.Contains(got, want) {
				t.Errorf("stdout %q lacks %q", got, want)
			}
		}
	})
	t.Run("--bug merges with the user's --bugs-closed into one token and names its source", func(t *testing.T) {
		w := newWrapEnv(t, nil, errors.New("no rbt"), nil)
		w.a.Ctx.AddonConfig = filepath.Join(t.TempDir(), "rbt.yaml")
		if rc := w.a.safeWrap([]string{"--dry-run", "post", "--bug", "A-1", "--bugs-closed=X"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		if got, want := w.a.Stdout.(interface{ String() string }).String(), "rbt post --bugs-closed=X,A-1\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
		if got := w.stderr.String(); !strings.Contains(got, "injected: --bugs-closed=X,A-1 (--bugs-closed + --bug)\n") {
			t.Errorf("stderr = %q, want the injected line naming both sources", got)
		}
	})
	t.Run("a --bugs-closed alone is not rewritten and not announced", func(t *testing.T) {
		w := newWrapEnv(t, nil, errors.New("no rbt"), nil)
		w.a.Ctx.AddonConfig = filepath.Join(t.TempDir(), "rbt.yaml")
		if rc := w.a.safeWrap([]string{"--dry-run", "post", "--bugs-closed=X"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		if got, want := w.a.Stdout.(interface{ String() string }).String(), "rbt post --bugs-closed=X\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
		if got := w.stderr.String(); strings.Contains(got, "injected:") {
			t.Errorf("stderr = %q, want no injected line", got)
		}
	})
	t.Run("no profile and --no-profile say so and still print the line", func(t *testing.T) {
		for _, tc := range []struct {
			args []string
			note string
		}{
			{[]string{"--dry-run", "status"}, "no rbt profile applies here\n"},
			{[]string{"--dry-run", "--no-profile", "status"}, "no rbt profile (--no-profile)\n"},
		} {
			w := newWrapEnv(t, nil, errors.New("no rbt"), nil)
			w.a.Ctx.AddonConfig = filepath.Join(t.TempDir(), "rbt.yaml")
			if rc := w.a.safeWrap(tc.args); rc != 0 {
				t.Fatalf("%q: rc = %d", tc.args, rc)
			}
			if got := w.stderr.String(); got != tc.note {
				t.Errorf("%q: stderr = %q, want %q", tc.args, got, tc.note)
			}
			if got := w.a.Stdout.(interface{ String() string }).String(); got != "rbt status\n" {
				t.Errorf("%q: stdout = %q", tc.args, got)
			}
		}
	})
}

// TestWrapGuard: with MW_RBT_WRAP_ACTIVE set the wrapper strips nothing and
// injects nothing; the whole line reaches real rbt verbatim (Pitfall 9).
func TestWrapGuard(t *testing.T) {
	w := newWrapEnv(t, map[string]string{envWrapActive: "1"}, nil, nil)
	w.a.Ctx.AddonConfig = storeWith(t, workProfile()).Path
	if rc := w.a.safeWrap([]string{"--dry-run", "post", "--profile", "work"}); rc != 0 {
		t.Fatalf("rc = %d", rc)
	}
	if len(w.execs) != 1 {
		t.Fatalf("execRbt calls = %d, want 1", len(w.execs))
	}
	if want := []string{"rbt", "--dry-run", "post", "--profile", "work"}; !slices.Equal(w.execs[0].argv, want) {
		t.Errorf("argv = %q, want %q", w.execs[0].argv, want)
	}
	if w.stderr.Len() != 0 {
		t.Errorf("a nested call printed %q", w.stderr)
	}
}

// TestWrapAnnounce: the profile line appears for a verb that has profile options
// and not for a flags-only call or a word rbt does not know (D-09, D-14).
func TestWrapAnnounce(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		// post runs rbt as a waited child (Plan 04-12): the stand-in prints nothing, so
		// the wrapper adds its could-not-read line after the profile line.
		{"post", []string{"post", "HEAD"}, "→ rbt profile work (default)\ncould not read the new review request id\n"},
		{"flags only", []string{"--version"}, ""},
		{"unknown word", []string{"frobnicate"}, ""},
		{"verb without profile options", []string{"list-repo-types"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWrapEnv(t, nil, nil, nil)
			w.a.Ctx.AddonConfig = storeWith(t, workProfile()).Path
			if rc := w.a.safeWrap(tc.args); rc != 0 {
				t.Fatalf("rc = %d", rc)
			}
			if got := w.stderr.String(); got != tc.want {
				t.Errorf("stderr = %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("a profile named for one call", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		other := workProfile()
		other.Name, other.Server = "other", "https://other.example.com"
		w.a.Ctx.AddonConfig = storeWith(t, workProfile(), other).Path
		if rc := w.a.safeWrap([]string{"-P", "other", "status"}); rc != 0 {
			t.Fatalf("rc = %d", rc)
		}
		if got, want := w.stderr.String(), "→ rbt profile other (--profile)\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if got, want := w.execs[0].argv[2], "--server=https://other.example.com"; got != want {
			t.Errorf("injected %q, want %q", got, want)
		}
	})
	t.Run("a missing named profile stops the call", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		w.a.Ctx.AddonConfig = storeWith(t, workProfile()).Path
		if rc := w.a.safeWrap([]string{"--profile", "nosuch", "post"}); rc != 2 {
			t.Errorf("rc = %d, want 2", rc)
		}
		if len(w.execs) != 0 {
			t.Error("rbt ran although the named profile does not exist")
		}
		if !strings.Contains(w.stderr.String(), "rbt profile nosuch does not exist (from --profile)") {
			t.Errorf("stderr = %q", w.stderr)
		}
	})
	t.Run("a --profile without a name is a usage error", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		if rc := w.a.safeWrap([]string{"post", "--profile"}); rc != 2 {
			t.Errorf("rc = %d, want 2", rc)
		}
		if len(w.execs) != 0 {
			t.Error("rbt ran after a usage error")
		}
	})
}

// TestSelectProfile: the one-call override beats the default, a name that does not
// exist never falls back, --no-profile injects nothing (D-07, D-08, D-11).
func TestSelectProfile(t *testing.T) {
	other := workProfile()
	other.Name = "other"
	newApp := func(t *testing.T, env map[string]string, path string) *App {
		w := newWrapEnv(t, env, nil, nil)
		w.a.Ctx.AddonConfig = path
		return w.a
	}
	store := storeWith(t, workProfile(), other)

	t.Run("default", func(t *testing.T) {
		sel, err := newApp(t, nil, store.Path).selectProfile(ownFlags{})
		if err != nil || sel.Profile == nil || sel.Profile.Name != "work" || sel.Why != whyDefault {
			t.Errorf("sel = %+v, err = %v", sel, err)
		}
	})
	t.Run("flag beats the default and the environment", func(t *testing.T) {
		a := newApp(t, map[string]string{envProfile: "work"}, store.Path)
		sel, err := a.selectProfile(ownFlags{Profile: "other"})
		if err != nil || sel.Profile.Name != "other" || sel.Why != whyFlag {
			t.Errorf("sel = %+v, err = %v", sel, err)
		}
	})
	t.Run("environment beats the default", func(t *testing.T) {
		sel, err := newApp(t, map[string]string{envProfile: "other"}, store.Path).selectProfile(ownFlags{})
		if err != nil || sel.Profile.Name != "other" || sel.Why != whyEnv {
			t.Errorf("sel = %+v, err = %v", sel, err)
		}
	})
	t.Run("a missing name never falls back", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			app  *App
			own  ownFlags
		}{
			{"flag", newApp(t, nil, store.Path), ownFlags{Profile: "nosuch"}},
			{"environment", newApp(t, map[string]string{envProfile: "nosuch"}, store.Path), ownFlags{}},
		} {
			sel, err := tc.app.selectProfile(tc.own)
			if !errors.Is(err, errNoSuchProfile) || sel.Profile != nil {
				t.Errorf("%s: sel = %+v, err = %v, want errNoSuchProfile and no profile", tc.name, sel, err)
			}
		}
	})
	t.Run("no-profile", func(t *testing.T) {
		sel, err := newApp(t, nil, store.Path).selectProfile(ownFlags{NoProfile: true, Profile: "other"})
		if err != nil || sel.Profile != nil || sel.Why != whyNoProfile {
			t.Errorf("sel = %+v, err = %v", sel, err)
		}
	})
	t.Run("a default naming a missing profile is one warning and none", func(t *testing.T) {
		s := &ProfileStore{Path: filepath.Join(t.TempDir(), "rbt.yaml")}
		if err := s.Add(workProfile()); err != nil {
			t.Fatal(err)
		}
		if err := s.SetDefault("work"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Remove("work"); err != nil {
			t.Fatal(err)
		}
		w := newWrapEnv(t, nil, nil, nil)
		w.a.Ctx.AddonConfig = s.Path
		sel, err := w.a.selectProfile(ownFlags{})
		if err != nil || sel.Profile != nil {
			t.Errorf("sel = %+v, err = %v", sel, err)
		}
		if got := strings.Count(w.stderr.String(), "does not exist"); got != 1 {
			t.Errorf("warnings = %d, want 1: %q", got, w.stderr)
		}
	})
	t.Run("no file is no profile and no noise", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		w.a.Ctx.AddonConfig = filepath.Join(t.TempDir(), "rbt.yaml")
		sel, err := w.a.selectProfile(ownFlags{})
		if err != nil || sel.Profile != nil || w.stderr.Len() != 0 {
			t.Errorf("sel = %+v, err = %v, stderr = %q", sel, err, w.stderr)
		}
	})
}

// branchEnv is a wrap fixture for the branch source: the bug scan reads branch
// (with a base, so no commit-scan note) and counts its calls in asked, gitBranch
// answers branch, and no terminal or prompt can open unasked.
type branchEnv struct {
	*wrapEnv
	dir   string
	asked int
}

// newBranchEnv builds the fixture with the profiles stored (the first is the
// default) and the named branch checked out.
func newBranchEnv(t *testing.T, branch string, ps ...Profile) *branchEnv {
	t.Helper()
	t.Setenv("MW_COMMAND_NAMES", `{"review":"rv","rbt":"rbt"}`)
	e := &branchEnv{wrapEnv: newWrapEnv(t, nil, nil, nil)}
	path := storeWith(t, ps...).Path
	e.dir = filepath.Dir(path)
	ctx := addonsdk.FromEnv()
	ctx.AddonConfig, ctx.ConfigDir, ctx.CommandID = path, e.dir, "rbt"
	e.a.Ctx = ctx
	oldBranch, oldTTY, oldPrompt, oldScan := gitBranch, openTTY, runBugPrompt, scanForPost
	t.Cleanup(func() { gitBranch, openTTY, runBugPrompt, scanForPost = oldBranch, oldTTY, oldPrompt, oldScan })
	gitBranch = func() string { return branch }
	scanForPost = func(string, bool) gitScan { e.asked++; return gitScan{Branch: branch, Base: "main"} }
	openTTY = func() (*os.File, error) { return nil, errors.New("no controlling terminal") }
	runBugPrompt = func(*os.File, string, []bugChoice) (string, error) {
		t.Error("the bug prompt opened, want it not to")
		return "skip", nil
	}
	return e
}

func (e *branchEnv) stdout() string { return e.a.Stdout.(interface{ String() string }).String() }

// withBranchRule is profileOn with the branch rule set.
func withBranchRule(rule string) Profile {
	p := profileOn("work", "https://rb.test")
	p.BugFromBranch = rule
	return p
}

// TestBranchBugPost: a profile that sets bug_from_branch turns the current branch
// into --bugs-closed on a new post that carries no bug of its own, says where it
// came from, and does nothing on any other call (RBT-15, D-14, D-10, D-16).
func TestBranchBugPost(t *testing.T) {
	const id = `[A-Z]+-[0-9]+`
	const head = "rbt post --server=https://rb.test --repository=core"
	for _, tc := range []struct {
		name   string
		rule   string
		branch string
		args   []string
		want   string // dry-run stdout
		asked  int
	}{
		{"whole match", id, "JIRA-1234-fix-login", []string{"--dry-run", "post"}, head + " --bugs-closed=JIRA-1234\n", 1},
		{"capture group", `feature/([A-Z]+-[0-9]+)`, "feature/ABC-7-x", []string{"--dry-run", "post"}, head + " --bugs-closed=ABC-7\n", 1},
		{"the user's words follow", id, "JIRA-1234-x", []string{"--dry-run", "post", "--summary", "s", "HEAD"}, head + " --bugs-closed=JIRA-1234 --summary s HEAD\n", 1},
		{"--bug of the user", id, "JIRA-1234-x", []string{"--dry-run", "post", "--bug", "A-1"}, head + " --bugs-closed=A-1\n", 0},
		{"--bugs-closed two words", id, "JIRA-1234-x", []string{"--dry-run", "post", "--bugs-closed", "X"}, head + " --bugs-closed X\n", 0},
		{"--bugs-closed prefix", id, "JIRA-1234-x", []string{"--dry-run", "post", "--bu", "X"}, head + " --bu X\n", 0},
		{"--bugs-closed equals", id, "JIRA-1234-x", []string{"--dry-run", "post", "--bugs-closed=X"}, head + " --bugs-closed=X\n", 0},
		{"--no-bugs", id, "JIRA-1234-x", []string{"--dry-run", "post", "--no-bugs"}, head + "\n", 0},
		{"post -r", id, "JIRA-1234-x", []string{"--dry-run", "post", "-r", "5"}, head + " -r 5\n", 0},
		{"post -u", id, "JIRA-1234-x", []string{"--dry-run", "post", "-u"}, head + " -u\n", 0},
		{"post --update", id, "JIRA-1234-x", []string{"--dry-run", "post", "--update"}, head + " --update\n", 0},
		{"no match", id, "main", []string{"--dry-run", "post"}, head + "\n", 1},
		{"no branch", id, "", []string{"--dry-run", "post"}, head + "\n", 1},
		{"rule unset: the built-in default is only asked about, so nothing is sent", "", "JIRA-1234-x", []string{"--dry-run", "post"}, head + "\n", 1},
		{"another verb, git is not asked", id, "JIRA-1234-x", []string{"--dry-run", "status"}, "rbt status --server=https://rb.test --repository=core\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBranchEnv(t, tc.branch, withBranchRule(tc.rule))
			if rc := e.a.safeWrap(tc.args); rc != 0 {
				t.Fatalf("rc = %d\n%s", rc, e.stderr)
			}
			if got := e.stdout(); got != tc.want {
				t.Errorf("stdout = %q, want %q", got, tc.want)
			}
			if e.asked != tc.asked {
				t.Errorf("git scanned %d times, want %d", e.asked, tc.asked)
			}
		})
	}
	t.Run("dry-run names the branch as the source", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-1234-fix-login", withBranchRule(id))
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d", rc)
		}
		want := "→ rbt profile work (default)\n" +
			"injected: --server=https://rb.test (profile work)\n" +
			"injected: --repository=core (profile work)\n" +
			"injected: --bugs-closed=JIRA-1234 (branch JIRA-1234-fix-login)\n" +
			"detected: JIRA-1234 (branch JIRA-1234-fix-login)\n"
		if got := e.stderr.String(); got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})
	t.Run("a profile --bugs-closed extra is only a default: the branch wins", func(t *testing.T) {
		p := withBranchRule(id)
		p.Extra = []string{"--bugs-closed=7"}
		e := newBranchEnv(t, "JIRA-1234-x", p)
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d", rc)
		}
		if got, want := e.stdout(), head+" --bugs-closed=JIRA-1234\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
	})
	t.Run("a hostile branch cannot break the label", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-1\x1b[2Jx", withBranchRule(id))
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d", rc)
		}
		if strings.ContainsRune(e.stderr.String(), 0x1b) {
			t.Errorf("stderr holds an escape character: %q", e.stderr)
		}
	})
	t.Run("a stored regex that does not compile is ignored with one line", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-1234-x", withBranchRule("ZZZ"))
		file := filepath.Join(e.dir, "rbt.yaml")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(strings.Replace(string(data), "ZZZ", "'('", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		if got, want := e.stdout(), head+"\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
		line := "rbt profile work: bug_from_branch is not a valid regular expression; ignored (see rv doctor)\n"
		if got := e.stderr.String(); strings.Count(got, line) != 1 {
			t.Errorf("stderr = %q, want the line %q once", got, line)
		}
	})
	t.Run("update never reads the branch", func(t *testing.T) {
		e := newUpdEnv(t, "https://rb.test", withBranchRule(id))
		asked := 0
		oldBranch, oldScan := gitBranch, scanForPost
		t.Cleanup(func() { gitBranch, scanForPost = oldBranch, oldScan })
		gitBranch = func() string { asked++; return "JIRA-1234-x" }
		scanForPost = func(string, bool) gitScan { asked++; return gitScan{Branch: "JIRA-1234-x", Base: "main"} }
		if rc := e.a.runUpdate([]string{"p72-fix"}); rc != 0 {
			t.Fatalf("rc = %d: %s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.test", "--repository=core", "-r", "4567"}
		if got := e.argv(t); !slices.Equal(got, want) {
			t.Errorf("argv = %q, want %q", got, want)
		}
		if asked != 0 {
			t.Errorf("update asked git for the branch %d times, want 0", asked)
		}
	})
	t.Run("without a terminal the branch bug is saved with the request", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-1234-fix-login", withBranchRule(id))
		runChildFn = func(path string, argv, envv []string, tee bool) (int, []byte, error) {
			e.execs = append(e.execs, execCall{path: path, argv: slices.Clone(argv), env: slices.Clone(envv)})
			return 0, post("77", "https://rb.test"), nil
		}
		if rc := e.a.safeWrap([]string{"post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.test", "--repository=core", "--bugs-closed=JIRA-1234"}
		if len(e.execs) != 1 || !slices.Equal(e.execs[0].argv, want) {
			t.Fatalf("execs = %+v, want one call with %q", e.execs, want)
		}
		rec, ok := (&RecordStore{Path: filepath.Join(e.dir, recordsFile)}).FindByID("https://rb.test", 77)
		if !ok {
			t.Fatalf("request 77 was not saved\n%s", e.stderr)
		}
		if !slices.Equal(rec.Bugs, []string{"JIRA-1234"}) {
			t.Errorf("saved bugs = %q, want [JIRA-1234]", rec.Bugs)
		}
	})
}

// TestPostInertWithoutBugs: for a user who passes no bug ID and whose profile has
// no bug fields, or has only fields that find nothing, every wrapped call is what
// Phase 4 made it: the argv rbt gets, the injected list, the announce line and the
// dry-run output are equal for both profiles and equal to the literals below
// (RBT-17, D-16). The expectations are written out; nothing is computed by the
// code under test. Since D-22 a profile without patterns uses the built-in
// default, so both profiles scan on a new post; the branch here holds no hit.
func TestPostInertWithoutBugs(t *testing.T) {
	const (
		announce = "→ rbt profile work (default)\n"
		injected = "injected: --server=https://rb.test (profile work)\n" +
			"injected: --repository=core (profile work)\n"
		unread = "could not read the new review request id\n"
	)
	profileA := profileOn("work", "https://rb.test")
	profileB := profileA
	profileB.BugURL = "https://jira.test/browse/{id}"
	profileB.BugFromBranch = `[A-Z]+-[0-9]+`
	const branch = "main-work" // the rule above finds nothing in it

	cases := []struct {
		name   string
		args   []string
		argv   []string
		wantB  int // bug scans on a new post (both profiles: A uses the built-in default)
		isPost bool
	}{
		{"post", []string{"post"}, []string{"rbt", "post", "--server=https://rb.test", "--repository=core"}, 1, true},
		{"post -r", []string{"post", "-r", "5"}, []string{"rbt", "post", "--server=https://rb.test", "--repository=core", "-r", "5"}, 0, true},
		{"post with words", []string{"post", "--summary", "x", "HEAD"}, []string{"rbt", "post", "--server=https://rb.test", "--repository=core", "--summary", "x", "HEAD"}, 1, true},
		{"post --bugs-closed", []string{"post", "--bugs-closed=X"}, []string{"rbt", "post", "--server=https://rb.test", "--repository=core", "--bugs-closed=X"}, 0, true},
		{"dry-run post", []string{"--dry-run", "post"}, []string{"rbt", "post", "--server=https://rb.test", "--repository=core"}, 1, true},
		{"status", []string{"status"}, []string{"rbt", "status", "--server=https://rb.test", "--repository=core"}, 0, false},
		{"close", []string{"close", "5"}, []string{"rbt", "close", "--server=https://rb.test", "--repository=core", "5"}, 0, false},
		{"diff", []string{"diff"}, []string{"rbt", "diff", "--server=https://rb.test", "--repository=core"}, 0, false},
	}
	for _, p := range []struct {
		name string
		prof Profile
	}{{"A", profileA}, {"B", profileB}} {
		for _, tc := range cases {
			t.Run(p.name+"/"+tc.name, func(t *testing.T) {
				e := newBranchEnv(t, branch, p.prof)
				if rc := e.a.safeWrap(tc.args); rc != 0 {
					t.Fatalf("rc = %d\n%s", rc, e.stderr)
				}
				dry := tc.args[0] == "--dry-run"
				if dry {
					if got, want := e.stdout(), strings.Join(tc.argv, " ")+"\n"; got != want {
						t.Errorf("stdout = %q, want %q", got, want)
					}
					if got, want := e.stderr.String(), announce+injected; got != want {
						t.Errorf("stderr = %q, want %q", got, want)
					}
					if len(e.execs) != 0 {
						t.Errorf("a dry run started rbt: %+v", e.execs)
					}
				} else {
					if len(e.execs) != 1 || !slices.Equal(e.execs[0].argv, tc.argv) {
						t.Errorf("execs = %+v, want one call with %q", e.execs, tc.argv)
					}
					want := announce
					if tc.isPost {
						want += unread
					}
					if got := e.stderr.String(); got != want {
						t.Errorf("stderr = %q, want %q", got, want)
					}
				}
				if e.asked != tc.wantB {
					t.Errorf("git scanned %d times, want %d", e.asked, tc.wantB)
				}
			})
			if tc.args[0] == "--dry-run" {
				continue
			}
			t.Run(p.name+"/"+tc.name+" (dry run)", func(t *testing.T) {
				e := newBranchEnv(t, branch, p.prof)
				if rc := e.a.safeWrap(slices.Concat([]string{"--dry-run"}, tc.args)); rc != 0 {
					t.Fatalf("rc = %d\n%s", rc, e.stderr)
				}
				if got, want := e.stdout(), strings.Join(tc.argv, " ")+"\n"; got != want {
					t.Errorf("stdout = %q, want %q", got, want)
				}
				if got, want := e.stderr.String(), announce+injected; got != want {
					t.Errorf("stderr = %q, want %q", got, want)
				}
			})
		}
	}
	t.Run("a profile with only bug_url injects nothing", func(t *testing.T) {
		only := Profile{Name: "work", BugURL: "https://jira.test/browse/{id}"}
		for _, tc := range []struct {
			args  []string
			want  string
			asked int
		}{
			{[]string{"--dry-run", "post"}, "rbt post\n", 1},
			{[]string{"--dry-run", "post", "--summary", "x"}, "rbt post --summary x\n", 1},
			{[]string{"--dry-run", "status"}, "rbt status\n", 0},
		} {
			e := newBranchEnv(t, branch, only)
			if rc := e.a.safeWrap(tc.args); rc != 0 {
				t.Fatalf("%q: rc = %d\n%s", tc.args, rc, e.stderr)
			}
			if got := e.stdout(); got != tc.want {
				t.Errorf("%q: stdout = %q, want %q", tc.args, got, tc.want)
			}
			if got := e.stderr.String(); got != announce {
				t.Errorf("%q: stderr = %q, want just %q", tc.args, got, announce)
			}
			if e.asked != tc.asked {
				t.Errorf("%q: git scanned %d times, want %d (built-in default on a new post only)", tc.args, e.asked, tc.asked)
			}
		}
	})
}

// stubAccepts makes rbtAcceptsAPIToken answer accepted for every verb and counts
// how often it is asked.
func stubAccepts(t *testing.T, accepted bool) *int {
	t.Helper()
	old := rbtAcceptsAPIToken
	t.Cleanup(func() { rbtAcceptsAPIToken = old })
	calls := 0
	rbtAcceptsAPIToken = func(string) (bool, error) {
		calls++
		return accepted, nil
	}
	return &calls
}

// stubAcceptsVerbs makes rbtAcceptsAPIToken answer accepted only for the verbs in
// accepted, and records the verbs it was asked about.
func stubAcceptsVerbs(t *testing.T, accepted ...string) *[]string {
	t.Helper()
	old := rbtAcceptsAPIToken
	t.Cleanup(func() { rbtAcceptsAPIToken = old })
	var asked []string
	rbtAcceptsAPIToken = func(verb string) (bool, error) {
		asked = append(asked, verb)
		return slices.Contains(accepted, verb), nil
	}
	return &asked
}

// tokenProfile is the D-10 profile with an api_token.
func tokenProfile() Profile {
	p := workProfile()
	p.APIToken = "s3cret"
	return p
}

const (
	tokenNote            = "api_token of rbt profile work not sent: this rbt does not accept --api-token"
	tokenNoServerNote    = "api_token of rbt profile work not sent: the profile has no server"
	tokenServerTypedNote = "api_token of rbt profile work not sent: --server was typed"
)

// TestBuildPlanAPIToken: the api_token goes in as one --api-token=TOKEN token right
// after --server, only when rbt says it accepts the option; otherwise a note says
// it was not sent. The question is asked only when a token is set, the verb takes
// --server in 0.6 and the user did not type --api-token (D-27).
func TestBuildPlanAPIToken(t *testing.T) {
	t.Run("accepted: right after --server, recorded and kept as the secret", func(t *testing.T) {
		calls := stubAccepts(t, true)
		pl := buildPlan("post", []string{"HEAD"}, selected(tokenProfile()))
		want := []string{"rbt", "post", "--server=https://rb.example.com", "--api-token=s3cret", "--repository=core", "--target-groups=core", "HEAD"}
		if !slices.Equal(pl.Argv, want) {
			t.Errorf("argv = %q, want %q", pl.Argv, want)
		}
		if len(pl.Injected) != 4 || pl.Injected[1] != (Injection{Token: "--api-token=s3cret", Source: "profile work"}) {
			t.Errorf("injected = %+v, want --api-token=s3cret from profile work second", pl.Injected)
		}
		if pl.Secret != "s3cret" || len(pl.Notes) != 0 || *calls != 1 {
			t.Errorf("secret %q, notes %q, asked %d; want s3cret, none, 1", pl.Secret, pl.Notes, *calls)
		}
	})
	// A-CR-01: the token is bound to the profile's server. Without the profile's own
	// --server on the line, rbt would take the server from the user's --server or
	// the repository's .reviewboardrc, and the token would go to that host.
	t.Run("no server in the profile: no injection, no probe, one note", func(t *testing.T) {
		calls := stubAccepts(t, true)
		p := tokenProfile()
		p.Server = ""
		pl := buildPlan("status", nil, selected(p))
		if want := []string{"rbt", "status", "--repository=core"}; !slices.Equal(pl.Argv, want) {
			t.Errorf("argv = %q, want %q", pl.Argv, want)
		}
		if *calls != 0 || pl.Secret != "" || !slices.Equal(pl.Notes, []string{tokenNoServerNote}) {
			t.Errorf("asked %d, secret %q, notes %q; want 0, none, %q", *calls, pl.Secret, pl.Notes, tokenNoServerNote)
		}
	})
	for _, typed := range [][]string{
		{"--server", "https://other.example.com"},
		{"--server=https://other.example.com", "HEAD"},
		{"--serv=https://other.example.com"},
		{"HEAD", "--server", "https://other.example.com"},
	} {
		t.Run("user typed "+strings.Join(typed, " ")+": no injection, no probe, one note", func(t *testing.T) {
			calls := stubAccepts(t, true)
			pl := buildPlan("post", typed, selected(tokenProfile()))
			want := slices.Concat([]string{"rbt", "post", "--repository=core", "--target-groups=core"}, typed)
			if !slices.Equal(pl.Argv, want) {
				t.Errorf("argv = %q, want %q", pl.Argv, want)
			}
			if *calls != 0 || pl.Secret != "" || !slices.Equal(pl.Notes, []string{tokenServerTypedNote}) {
				t.Errorf("asked %d, secret %q, notes %q; want 0, none, %q", *calls, pl.Secret, pl.Notes, tokenServerTypedNote)
			}
		})
	}
	t.Run("the notes fit 80 columns and never hold the token", func(t *testing.T) {
		for _, n := range []string{tokenNote, tokenNoServerNote, tokenServerTypedNote} {
			if len(n) > 80 || strings.Contains(n, "s3cret") {
				t.Errorf("note %q is %d columns or holds the token", n, len(n))
			}
		}
	})
	t.Run("not accepted: nothing sent, one note", func(t *testing.T) {
		calls := stubAccepts(t, false)
		pl := buildPlan("post", []string{"HEAD"}, selected(tokenProfile()))
		want := []string{"rbt", "post", "--server=https://rb.example.com", "--repository=core", "--target-groups=core", "HEAD"}
		if !slices.Equal(pl.Argv, want) {
			t.Errorf("argv = %q, want %q", pl.Argv, want)
		}
		if pl.Secret != "" || !slices.Equal(pl.Notes, []string{tokenNote}) || *calls != 1 {
			t.Errorf("secret %q, notes %q, asked %d; want none, the note, 1", pl.Secret, pl.Notes, *calls)
		}
	})
	for _, typed := range [][]string{{"--api-tok", "x"}, {"--api-token=x"}, {"HEAD", "--ap", "x"}} {
		t.Run("typed "+strings.Join(typed, " ")+": no injection, no probe, no note", func(t *testing.T) {
			calls := stubAccepts(t, true)
			pl := buildPlan("post", typed, selected(tokenProfile()))
			want := slices.Concat([]string{"rbt", "post", "--server=https://rb.example.com", "--repository=core", "--target-groups=core"}, typed)
			if !slices.Equal(pl.Argv, want) {
				t.Errorf("argv = %q, want %q", pl.Argv, want)
			}
			if *calls != 0 || pl.Secret != "" || len(pl.Notes) != 0 {
				t.Errorf("asked %d, secret %q, notes %q; want 0, none, none", *calls, pl.Secret, pl.Notes)
			}
		})
	}
	// A-WR-06: the verb being run is asked about, and only a verb whose own help
	// lists --api-token gets the token.
	t.Run("the verb being run is asked; only an accepting verb gets the token", func(t *testing.T) {
		asked := stubAcceptsVerbs(t, "post")
		post := buildPlan("post", []string{"HEAD"}, selected(tokenProfile()))
		status := buildPlan("status", nil, selected(tokenProfile()))
		if !slices.Equal(*asked, []string{"post", "status"}) {
			t.Errorf("asked about %q, want [post status]", *asked)
		}
		if post.Secret != "s3cret" || !slices.Contains(post.Argv, "--api-token=s3cret") {
			t.Errorf("post argv %q, secret %q; want the token", post.Argv, post.Secret)
		}
		if status.Secret != "" || slices.ContainsFunc(status.Argv, func(w string) bool { return strings.Contains(w, "api-token") }) ||
			!slices.Equal(status.Notes, []string{tokenNote}) {
			t.Errorf("status argv %q, secret %q, notes %q; want no token and the note", status.Argv, status.Secret, status.Notes)
		}
	})
	t.Run("a verb without --server in 0.6 never asks", func(t *testing.T) {
		calls := stubAccepts(t, true)
		pl := buildPlan("list-repo-types", nil, selected(tokenProfile()))
		if !slices.Equal(pl.Argv, []string{"rbt", "list-repo-types"}) || *calls != 0 || len(pl.Notes) != 0 {
			t.Errorf("argv %q, asked %d, notes %q; want no token, 0, none", pl.Argv, *calls, pl.Notes)
		}
	})
	t.Run("no token, no profile, a word rbt does not know: never asks", func(t *testing.T) {
		calls := stubAccepts(t, true)
		buildPlan("post", []string{"HEAD"}, selected(workProfile()))
		buildPlan("post", []string{"HEAD"}, Selection{})
		buildPlan("frobnicate", nil, selected(tokenProfile()))
		if *calls != 0 {
			t.Errorf("asked %d times, want 0", *calls)
		}
	})
	t.Run("a real call sends the token and prints neither it nor its note", func(t *testing.T) {
		stubAccepts(t, true)
		w := newWrapEnv(t, nil, nil, nil)
		w.a.Ctx.AddonConfig = storeWith(t, tokenProfile()).Path
		if rc := w.a.safeWrap([]string{"status"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		if len(w.execs) != 1 || !slices.Contains(w.execs[0].argv, "--api-token=s3cret") {
			var argvs [][]string
			for _, e := range w.execs {
				argvs = append(argvs, e.argv)
			}
			t.Fatalf("rbt calls = %q, want one call with --api-token=s3cret", argvs)
		}
		if got, want := w.stderr.String(), "→ rbt profile work (default)\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})
	t.Run("a refused token is announced after the profile line", func(t *testing.T) {
		stubAccepts(t, false)
		w := newWrapEnv(t, nil, nil, nil)
		w.a.Ctx.AddonConfig = storeWith(t, tokenProfile()).Path
		if rc := w.a.safeWrap([]string{"status"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		if got, want := w.stderr.String(), "→ rbt profile work (default)\n"+tokenNote+"\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if slices.ContainsFunc(w.execs[0].argv, func(s string) bool { return strings.Contains(s, "s3cret") }) {
			t.Errorf("argv %q holds the token although rbt refuses it", w.execs[0].argv)
		}
	})
	t.Run("an error running rbt never shows the token", func(t *testing.T) {
		stubAccepts(t, true)
		w := newWrapEnv(t, nil, nil, errors.New("cannot start rbt post --api-token=s3cret"))
		w.a.Ctx.AddonConfig = storeWith(t, tokenProfile()).Path
		if rc := w.a.safeWrap([]string{"post", "HEAD"}); rc == 0 {
			t.Fatal("rc = 0, want the run failure")
		}
		if got := w.stderr.String(); strings.Contains(got, "s3cret") || !strings.Contains(got, "--api-token=****") {
			t.Errorf("stderr = %q, want the error with the token masked", got)
		}
	})
}

// TestDryRunMasksToken: --dry-run shows --api-token=**** on stdout and in the
// injected line, never the token; a refused token shows the note (D-28).
func TestDryRunMasksToken(t *testing.T) {
	t.Run("accepted", func(t *testing.T) {
		stubAccepts(t, true)
		w := newWrapEnv(t, nil, nil, nil)
		w.a.Ctx.AddonConfig = storeWith(t, tokenProfile()).Path
		if rc := w.a.safeWrap([]string{"--dry-run", "post", "HEAD"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		stdout := w.a.Stdout.(interface{ String() string }).String()
		if want := "rbt post --server=https://rb.example.com --api-token=**** --repository=core --target-groups=core HEAD\n"; stdout != want {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
		stderr := w.stderr.String()
		if !strings.Contains(stderr, "injected: --api-token=**** (profile work)\n") {
			t.Errorf("stderr = %q, want the masked injected line", stderr)
		}
		if strings.Contains(stdout+stderr, "s3cret") {
			t.Errorf("the dry run printed the token:\n%s%s", stdout, stderr)
		}
		if len(w.execs) != 0 {
			t.Errorf("a dry run started rbt %d times", len(w.execs))
		}
	})
	t.Run("not accepted", func(t *testing.T) {
		stubAccepts(t, false)
		w := newWrapEnv(t, nil, errors.New("no rbt"), nil)
		w.a.Ctx.AddonConfig = storeWith(t, tokenProfile()).Path
		if rc := w.a.safeWrap([]string{"--dry-run", "post", "HEAD"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		stdout := w.a.Stdout.(interface{ String() string }).String()
		if want := "rbt post --server=https://rb.example.com --repository=core --target-groups=core HEAD\n"; stdout != want {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
		stderr := w.stderr.String()
		if !strings.HasPrefix(stderr, "→ rbt profile work (default)\n"+tokenNote+"\n") {
			t.Errorf("stderr = %q, want the profile line then the note", stderr)
		}
		if strings.Contains(stdout+stderr, "s3cret") || strings.Count(stderr, tokenNote) != 1 {
			t.Errorf("stdout %q, stderr %q: want no token and the note once", stdout, stderr)
		}
	})
	// A-IN-04: a token the user typed is masked in the dry run too, in every
	// spelling userPassedAPIToken recognises; words after a bare -- are not options.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--api-token=XYZ-typed", "HEAD"}, "--api-token=**** HEAD"},
		{[]string{"--api-token", "XYZ-typed", "HEAD"}, "--api-token **** HEAD"},
		{[]string{"--api-tok", "XYZ-typed"}, "--api-tok ****"},
		{[]string{"--ap=XYZ-typed"}, "--ap=****"},
	} {
		t.Run("typed "+strings.Join(tc.args, " "), func(t *testing.T) {
			stubAccepts(t, true)
			w := newWrapEnv(t, nil, nil, nil)
			w.a.Ctx.AddonConfig = storeWith(t, tokenProfile()).Path
			if rc := w.a.safeWrap(slices.Concat([]string{"--dry-run", "post"}, tc.args)); rc != 0 {
				t.Fatalf("rc = %d\n%s", rc, w.stderr)
			}
			stdout := w.a.Stdout.(interface{ String() string }).String()
			want := "rbt post --server=https://rb.example.com --repository=core --target-groups=core " + tc.want + "\n"
			if stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
		})
	}
	t.Run("after a bare -- the word is not an option: the profile token is sent, masked", func(t *testing.T) {
		stubAccepts(t, true)
		w := newWrapEnv(t, nil, nil, nil)
		w.a.Ctx.AddonConfig = storeWith(t, tokenProfile()).Path
		if rc := w.a.safeWrap([]string{"--dry-run", "post", "--", "--api-token=XYZ-typed"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		want := "rbt post --server=https://rb.example.com --api-token=**** --repository=core --target-groups=core -- --api-token=XYZ-typed\n"
		if got := w.a.Stdout.(interface{ String() string }).String(); got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
	})
	t.Run("a typed token is masked on a flags-only line too", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		if rc := w.a.safeWrap([]string{"--dry-run", "--api-token", "XYZ-typed"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		if got := w.a.Stdout.(interface{ String() string }).String(); got != "rbt --api-token ****\n" {
			t.Errorf("stdout = %q, want the token masked", got)
		}
	})
	t.Run("a user value holding the token is masked too", func(t *testing.T) {
		stubAccepts(t, true)
		w := newWrapEnv(t, nil, nil, nil)
		w.a.Ctx.AddonConfig = storeWith(t, tokenProfile()).Path
		if rc := w.a.safeWrap([]string{"--dry-run", "post", "--summary=s3cret here"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, w.stderr)
		}
		if got := w.a.Stdout.(interface{ String() string }).String() + w.stderr.String(); strings.Contains(got, "s3cret") {
			t.Errorf("output holds the token: %q", got)
		}
	})
}

// execArgvs is the argv of each recorded call, for a failure message that must
// not print the environment the call carried.
func execArgvs(cs []execCall) [][]string {
	out := make([][]string, len(cs))
	for i, c := range cs {
		out[i] = c.argv
	}
	return out
}

// stubScan makes scanForPost answer scan, records the tracking branch it was given
// and counts its calls.
func stubScan(t *testing.T, scan gitScan) (calls *int, tracking *[]string) {
	t.Helper()
	old := scanForPost
	t.Cleanup(func() { scanForPost = old })
	n, seen := 0, []string{}
	scanForPost = func(tb string, _ bool) gitScan { n++; seen = append(seen, tb); return scan }
	return &n, &seen
}

// detectScan is the built-in example of D-24: a JIRA branch and a commit whose
// body names another ID.
var detectScan = gitScan{
	Branch:  "JIRA-12-fix",
	Base:    "main",
	Commits: []commitText{{Short: "3f2a1c", Subject: "fix null deref", Body: "JIRA-15"}},
}

// bugPatternProfile is profileOn with the user's real pattern (D-23).
func bugPatternProfile() Profile {
	p := profileOn("work", "https://rb.test")
	p.BugPatterns = []BugPattern{{Match: `[Bb]ug[ _-]?([0-9]+)`}}
	return p
}

func detectedIDs(ds []detected) []string {
	out := []string{}
	for _, d := range ds {
		out = append(out, d.ID)
	}
	return out
}

// TestDetectForPost: detection runs only on a new post with a selected profile and
// no bug of the user's in sight; a profile pattern's branch hit is automatic and
// every other hit is asked about (D-20, D-22, D-24, D-34).
func TestDetectForPost(t *testing.T) {
	builtin := profileOn("work", "https://rb.test")
	off := builtin
	off.BugDetect = "off"
	for _, tc := range []struct {
		name  string
		sel   Selection
		own   ownFlags
		words []string
	}{
		{"no profile", Selection{Why: whyNoProfile}, ownFlags{}, nil},
		{"--bug", selected(builtin), ownFlags{Bugs: []string{"A"}}, nil},
		{"--no-bugs", selected(builtin), ownFlags{NoBugs: true}, nil},
		{"--bugs-closed X", selected(builtin), ownFlags{}, []string{"--bugs-closed", "X"}},
		{"--bugs X (a 0.6 prefix)", selected(builtin), ownFlags{}, []string{"--bugs", "X"}},
		{"--bugs-closed=X", selected(builtin), ownFlags{}, []string{"--bugs-closed=X"}},
		{"-r 5", selected(builtin), ownFlags{}, []string{"-r", "5"}},
		{"-u", selected(builtin), ownFlags{}, []string{"-u"}},
		{"bug_detect off", selected(off), ownFlags{}, nil},
		{"post --help", selected(builtin), ownFlags{}, []string{"--help"}},
		{"post -h", selected(builtin), ownFlags{}, []string{"--summary", "s", "-h"}},
	} {
		t.Run("skipped: "+tc.name, func(t *testing.T) {
			w := newWrapEnv(t, nil, nil, nil)
			calls, _ := stubScan(t, detectScan)
			d := w.a.detectForPost(tc.sel, tc.own, tc.words)
			if len(d.All) != 0 || len(d.Auto) != 0 || len(d.Ask) != 0 {
				t.Errorf("detection = %+v, want nothing", d)
			}
			if *calls != 0 {
				t.Errorf("git scanned %d times, want 0", *calls)
			}
		})
	}
	t.Run("a profile pattern's branch hit is automatic", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		calls, _ := stubScan(t, gitScan{Branch: "bug-123456-fix", Base: "main"})
		d := w.a.detectForPost(selected(bugPatternProfile()), ownFlags{}, []string{"--summary", "s"})
		if *calls != 1 {
			t.Errorf("git scanned %d times, want 1", *calls)
		}
		if got := detectedIDs(d.Auto); !slices.Equal(got, []string{"123456"}) {
			t.Errorf("Auto = %q, want [123456]", got)
		}
		if len(d.Ask) != 0 {
			t.Errorf("Ask = %+v, want none", d.Ask)
		}
		if got := detectedIDs(d.All); !slices.Equal(got, []string{"123456"}) {
			t.Errorf("All = %q, want [123456]", got)
		}
		if d.Branch != "bug-123456-fix" {
			t.Errorf("Branch = %q, want bug-123456-fix", d.Branch)
		}
	})
	t.Run("the built-in default is only asked about, branch first", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		stubScan(t, detectScan)
		d := w.a.detectForPost(selected(builtin), ownFlags{}, nil)
		if len(d.Auto) != 0 {
			t.Errorf("Auto = %+v, want none", d.Auto)
		}
		want := []detected{
			{ID: "JIRA-12", Source: "branch JIRA-12-fix", FromBranch: true},
			{ID: "JIRA-15", Source: "commit 3f2a1c: fix null deref"},
		}
		if !slices.Equal(d.Ask, want) {
			t.Errorf("Ask = %+v, want %+v", d.Ask, want)
		}
		if !slices.Equal(d.All, want) {
			t.Errorf("All = %+v, want %+v", d.All, want)
		}
	})
	// A-WR-04: only a lone ID is sent without asking. A second ID, from the commits
	// or from the branch name, puts every ID on the checklist, the branch ones ticked.
	t.Run("a profile pattern's commit hit makes the branch hit asked too", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		stubScan(t, gitScan{Branch: "bug-1-fix", Base: "main", Commits: []commitText{{Short: "abc", Subject: "Bug 2 fixed"}}})
		d := w.a.detectForPost(selected(bugPatternProfile()), ownFlags{}, nil)
		if len(d.Auto) != 0 {
			t.Errorf("Auto = %+v, want none", d.Auto)
		}
		if got := detectedIDs(d.Ask); !slices.Equal(got, []string{"1", "2"}) {
			t.Errorf("Ask = %q, want [1 2]", got)
		}
		if got := detectedIDs(d.All); !slices.Equal(got, []string{"1", "2"}) {
			t.Errorf("All = %q, want [1 2]", got)
		}
	})
	t.Run("two profile matches in the branch name are both asked", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		stubScan(t, gitScan{Branch: "123-fix-2fa", Base: "main"})
		d := w.a.detectForPost(selected(withBranchRule(`([0-9]+)`)), ownFlags{}, nil)
		if len(d.Auto) != 0 {
			t.Errorf("Auto = %+v, want none", d.Auto)
		}
		if got := detectedIDs(d.Ask); !slices.Equal(got, []string{"123", "2"}) {
			t.Errorf("Ask = %q, want [123 2]", got)
		}
	})
	t.Run("a commit repeating the branch ID is still one ID, sent", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		stubScan(t, gitScan{Branch: "bug-1-fix", Base: "main", Commits: []commitText{{Short: "abc", Subject: "Bug 1 fixed"}}})
		d := w.a.detectForPost(selected(bugPatternProfile()), ownFlags{}, nil)
		if got := detectedIDs(d.Auto); !slices.Equal(got, []string{"1"}) || len(d.Ask) != 0 {
			t.Errorf("Auto = %q, Ask = %+v; want [1] and none", got, d.Ask)
		}
	})
	t.Run("the old bug_from_branch counts as a profile pattern", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		stubScan(t, gitScan{Branch: "JIRA-7-x", Base: "main"})
		d := w.a.detectForPost(selected(withBranchRule(`[A-Z]+-[0-9]+`)), ownFlags{}, nil)
		if got := detectedIDs(d.Auto); !slices.Equal(got, []string{"JIRA-7"}) {
			t.Errorf("Auto = %q, want [JIRA-7]", got)
		}
	})
	// A-WR-08: revisions, --tracking-branch, --parent or --revision-range typed on
	// the line choose the diff; the scan's own range may hold other commits, so
	// only the branch name is read.
	for _, words := range [][]string{
		{"HEAD~2..HEAD"},
		{"abc123"},
		{"--summary", "s", "HEAD"},
		{"--tracking-branch", "origin/release-7"},
		{"--tracking-branch=origin/release-7"},
		{"--parent", "feature-base"},
		{"--revision-range=a:b"},
		{"--", "HEAD"},
	} {
		t.Run("typed range "+strings.Join(words, " ")+": branch name only", func(t *testing.T) {
			w := newWrapEnv(t, nil, nil, nil)
			old := scanForPost
			t.Cleanup(func() { scanForPost = old })
			var branchOnly []bool
			scanForPost = func(_ string, only bool) gitScan { branchOnly = append(branchOnly, only); return detectScan }
			d := w.a.detectForPost(selected(builtin), ownFlags{}, words)
			if !slices.Equal(branchOnly, []bool{true}) {
				t.Errorf("scan asked with branchOnly %v, want [true]", branchOnly)
			}
			if got := detectedIDs(d.All); !slices.Equal(got, []string{"JIRA-12"}) {
				t.Errorf("All = %q, want the branch hit only", got)
			}
			if d.Note != typedRangeNote {
				t.Errorf("Note = %q, want %q", d.Note, typedRangeNote)
			}
		})
	}
	t.Run("options that do not choose the diff keep the commit scan", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		old := scanForPost
		t.Cleanup(func() { scanForPost = old })
		var branchOnly []bool
		scanForPost = func(_ string, only bool) gitScan { branchOnly = append(branchOnly, only); return detectScan }
		d := w.a.detectForPost(selected(builtin), ownFlags{}, []string{"--summary", "s", "--publish"})
		if !slices.Equal(branchOnly, []bool{false}) || len(d.All) != 2 {
			t.Errorf("branchOnly %v, All %q; want [false] and both hits", branchOnly, detectedIDs(d.All))
		}
	})
	t.Run("the profile's tracking branch is the scan's base", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		_, tracking := stubScan(t, gitScan{})
		p := builtin
		p.TrackingBranch = "origin/release"
		w.a.detectForPost(selected(p), ownFlags{}, nil)
		if !slices.Equal(*tracking, []string{"origin/release"}) {
			t.Errorf("scan got tracking branches %q, want [origin/release]", *tracking)
		}
	})
	t.Run("no base: a note says only the branch was read", func(t *testing.T) {
		w := newWrapEnv(t, nil, nil, nil)
		stubScan(t, gitScan{Branch: "JIRA-12-fix"})
		if d := w.a.detectForPost(selected(builtin), ownFlags{}, nil); d.Note == "" {
			t.Error("Note is empty, want the branch-only note")
		}
		stubScan(t, detectScan)
		if d := w.a.detectForPost(selected(builtin), ownFlags{}, nil); d.Note != "" {
			t.Errorf("Note = %q, want none (a base resolved)", d.Note)
		}
	})
}

// capturePlan registers a run hook that keeps the plan runPlan ran, restored when
// the test ends.
func capturePlan(t *testing.T) *Plan {
	t.Helper()
	old := slices.Clone(runHooks)
	t.Cleanup(func() { runHooks = old })
	var got Plan
	registerRunHook(runHook{Name: "test-capture", Wants: func(_ *App, p Plan) bool { got = p; return false }})
	return &got
}

// TestPostDetectNoTTY: without a terminal nothing detected-only is sent and nothing
// is said; the automatic profile-branch hit still is, and every hit is on the plan
// for the save form (D-24).
func TestPostDetectNoTTY(t *testing.T) {
	const head = "rbt post --server=https://rb.test --repository=core"
	t.Run("built-in hits only: no token, no new line", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
		scanForPost = func(string, bool) gitScan { e.asked++; return detectScan }
		plan := capturePlan(t)
		if rc := e.a.safeWrap([]string{"post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.test", "--repository=core"}
		if len(e.execs) != 1 || !slices.Equal(e.execs[0].argv, want) {
			t.Fatalf("execs = %q, want one call with %q", execArgvs(e.execs), want)
		}
		if got, want := e.stderr.String(), "→ rbt profile work (default)\ncould not read the new review request id\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if got := detectedIDs(plan.Detected); !slices.Equal(got, []string{"JIRA-12", "JIRA-15"}) {
			t.Errorf("Plan.Detected = %q, want [JIRA-12 JIRA-15]", got)
		}
	})
	t.Run("a lone profile-branch hit is sent", func(t *testing.T) {
		e := newBranchEnv(t, "bug-123456-fix", bugPatternProfile())
		scanForPost = func(string, bool) gitScan { e.asked++; return gitScan{Branch: "bug-123456-fix", Base: "main"} }
		if rc := e.a.safeWrap([]string{"post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.test", "--repository=core", "--bugs-closed=123456"}
		if len(e.execs) != 1 || !slices.Equal(e.execs[0].argv, want) {
			t.Fatalf("execs = %q, want one call with %q", execArgvs(e.execs), want)
		}
	})
	// A-WR-04: with a second ID the branch hit is asked too, and without a terminal
	// nothing detected is sent.
	t.Run("a profile-branch hit next to a commit hit is not sent", func(t *testing.T) {
		e := newBranchEnv(t, "bug-123456-fix", bugPatternProfile())
		scanForPost = func(string, bool) gitScan {
			e.asked++
			return gitScan{Branch: "bug-123456-fix", Base: "main", Commits: []commitText{{Short: "abc", Subject: "Bug 2 fixed"}}}
		}
		plan := capturePlan(t)
		if rc := e.a.safeWrap([]string{"post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		want := []string{"rbt", "post", "--server=https://rb.test", "--repository=core"}
		if len(e.execs) != 1 || !slices.Equal(e.execs[0].argv, want) {
			t.Fatalf("execs = %q, want one call with %q", execArgvs(e.execs), want)
		}
		if got := detectedIDs(plan.Detected); !slices.Equal(got, []string{"123456", "2"}) {
			t.Errorf("Plan.Detected = %q, want [123456 2]", got)
		}
	})
	t.Run("the dry run sends no detected-only ID either", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
		scanForPost = func(string, bool) gitScan { return detectScan }
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		if got := e.stdout(); got != head+"\n" {
			t.Errorf("stdout = %q, want %q", got, head+"\n")
		}
	})
}

// TestTakeBugPrefix: a bug: prefix on --bug is stripped (D-15), and an alias: one
// is refused, because --bug takes a bug ID.
func TestTakeBugPrefix(t *testing.T) {
	for _, tc := range []struct {
		args []string
		bugs []string
	}{
		{[]string{"post", "--bug", "bug:A-1"}, []string{"A-1"}},
		{[]string{"post", "--bug=bug:A-1,bug:A-2"}, []string{"A-1", "A-2"}},
		{[]string{"post", "--bug", "bug:A-1 B-2"}, []string{"A-1", "B-2"}},
	} {
		o, _, err := splitOwnFlags(tc.args)
		if err != nil {
			t.Fatalf("%q: %v", tc.args, err)
		}
		if !slices.Equal(o.Bugs, tc.bugs) {
			t.Errorf("%q: Bugs = %q, want %q", tc.args, o.Bugs, tc.bugs)
		}
	}
	for _, args := range [][]string{{"post", "--bug", "alias:x"}, {"post", "--bug=A-1,alias:x"}} {
		_, _, err := splitOwnFlags(args)
		if err == nil || !strings.HasPrefix(err.Error(), "--bug takes a bug ID") {
			t.Errorf("%q: error = %v, want `--bug takes a bug ID…`", args, err)
		}
	}
	if _, _, err := splitOwnFlags([]string{"post", "--bug", "bug:"}); err == nil {
		t.Error("--bug bug: (an empty ID) was accepted")
	}
}

// promptCall is one call of the stubbed pre-post checklist.
type promptCall struct {
	title string
	items []detectItem
}

// stubDetectPrompt gives the wrapper a terminal and a checklist that answers with
// answer (and err); it returns the calls the checklist saw.
func stubDetectPrompt(t *testing.T, answer []string, err error) *[]promptCall {
	t.Helper()
	oldTTY, oldPrompt := openTTY, runDetectPrompt
	t.Cleanup(func() { openTTY, runDetectPrompt = oldTTY, oldPrompt })
	openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	var calls []promptCall
	runDetectPrompt = func(_ *os.File, title string, items []detectItem) ([]string, error) {
		calls = append(calls, promptCall{title, slices.Clone(items)})
		return answer, err
	}
	return &calls
}

// TestPostDetectAsk: on a terminal every hit that is not automatic is asked about
// before rbt runs, the branch hit ticked and commit hits not; only what the user
// ticks is sent, next to the automatic profile-branch hit (D-24).
func TestPostDetectAsk(t *testing.T) {
	const srv = "--server=https://rb.test"
	builtinItems := []detectItem{
		{ID: "JIRA-12", Label: "JIRA-12   (branch JIRA-12-fix)", Ticked: true},
		{ID: "JIRA-15", Label: "JIRA-15   (commit 3f2a1c: fix null deref)"},
	}
	for _, tc := range []struct {
		name   string
		answer []string
		argv   []string
	}{
		{"both ticked", []string{"JIRA-12", "JIRA-15"}, []string{"rbt", "post", srv, "--repository=core", "--bugs-closed=JIRA-12,JIRA-15"}},
		{"nothing ticked (or esc)", nil, []string{"rbt", "post", srv, "--repository=core"}},
		{"an answer outside the list is dropped", []string{"JIRA-15", "EVIL-1"}, []string{"rbt", "post", srv, "--repository=core", "--bugs-closed=JIRA-15"}},
	} {
		t.Run("built-in: "+tc.name, func(t *testing.T) {
			e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
			scanForPost = func(string, bool) gitScan { return detectScan }
			calls := stubDetectPrompt(t, tc.answer, nil)
			if rc := e.a.safeWrap([]string{"post"}); rc != 0 {
				t.Fatalf("rc = %d\n%s", rc, e.stderr)
			}
			if len(*calls) != 1 {
				t.Fatalf("the checklist was asked %d times, want 1", len(*calls))
			}
			if c := (*calls)[0]; c.title != detectTitle || !slices.Equal(c.items, builtinItems) {
				t.Errorf("checklist = %q %+v, want %q %+v", c.title, c.items, detectTitle, builtinItems)
			}
			if len(e.execs) != 1 || !slices.Equal(e.execs[0].argv, tc.argv) {
				t.Errorf("execs = %q, want one call with %q", execArgvs(e.execs), tc.argv)
			}
		})
	}
	t.Run("a profile-branch hit next to a commit hit is asked ticked; the commit hit unticked", func(t *testing.T) {
		e := newBranchEnv(t, "bug-123456-fix", bugPatternProfile())
		scanForPost = func(string, bool) gitScan {
			return gitScan{Branch: "bug-123456-fix", Base: "main", Commits: []commitText{{Short: "abc", Subject: "Bug 2 fixed"}}}
		}
		calls := stubDetectPrompt(t, []string{"123456", "2"}, nil)
		if rc := e.a.safeWrap([]string{"post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		want := []detectItem{
			{ID: "123456", Label: "123456   (branch bug-123456-fix)", Ticked: true},
			{ID: "2", Label: "2   (commit abc: Bug 2 fixed)"},
		}
		if len(*calls) != 1 || !slices.Equal((*calls)[0].items, want) {
			t.Fatalf("checklist calls = %+v, want one with %+v", *calls, want)
		}
		argv := []string{"rbt", "post", srv, "--repository=core", "--bugs-closed=123456,2"}
		if len(e.execs) != 1 || !slices.Equal(e.execs[0].argv, argv) {
			t.Errorf("execs = %q, want one call with %q", execArgvs(e.execs), argv)
		}
	})
	t.Run("only automatic hits: nothing is asked", func(t *testing.T) {
		e := newBranchEnv(t, "bug-123456-fix", bugPatternProfile())
		scanForPost = func(string, bool) gitScan { return gitScan{Branch: "bug-123456-fix", Base: "main"} }
		calls := stubDetectPrompt(t, nil, nil)
		if rc := e.a.safeWrap([]string{"post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		if len(*calls) != 0 {
			t.Errorf("the checklist was asked %d times, want 0", len(*calls))
		}
	})
	t.Run("a signal while it is open ends the wrapper before rbt runs", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
		scanForPost = func(string, bool) gitScan { return detectScan }
		stubDetectPrompt(t, nil, &formrun.InterruptedError{Signal: syscall.SIGTERM})
		if rc := e.a.safeWrap([]string{"post"}); rc != 128+int(syscall.SIGTERM) {
			t.Errorf("rc = %d, want %d", rc, 128+int(syscall.SIGTERM))
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran after the interrupt: %q", execArgvs(e.execs))
		}
	})
	// A-WR-05: Ctrl-C is the universal abort key, so it never creates the request.
	t.Run("ctrl+c aborts: no rbt, exit 130", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
		scanForPost = func(string, bool) gitScan { return detectScan }
		stubDetectPrompt(t, nil, formrun.ErrFormAborted)
		if rc := e.a.safeWrap([]string{"post"}); rc != 130 {
			t.Errorf("rc = %d, want 130", rc)
		}
		if len(e.execs) != 0 {
			t.Errorf("rbt ran after Ctrl-C: %q", execArgvs(e.execs))
		}
		if strings.Contains(e.stderr.String(), "posting without") {
			t.Errorf("stderr = %q, want no posting-without line", e.stderr)
		}
	})
	t.Run("a checklist that fails posts without and says so", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
		scanForPost = func(string, bool) gitScan { return detectScan }
		stubDetectPrompt(t, nil, errors.New("no screen"))
		if rc := e.a.safeWrap([]string{"post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		argv := []string{"rbt", "post", srv, "--repository=core"}
		if len(e.execs) != 1 || !slices.Equal(e.execs[0].argv, argv) {
			t.Errorf("execs = %q, want one call with %q", execArgvs(e.execs), argv)
		}
		if !strings.Contains(e.stderr.String(), "could not ask about the detected bug IDs: no screen; posting without them\n") {
			t.Errorf("stderr = %q, want the could-not-ask line", e.stderr)
		}
	})
}

// TestDryRunDetected: --dry-run reports every detected ID with its source and what
// would be asked, never asks, and shows the automatic hit in the planned argv (D-25).
func TestDryRunDetected(t *testing.T) {
	const head = "rbt post --server=https://rb.test --repository=core"
	t.Run("built-in hits are reported and would be asked", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
		scanForPost = func(string, bool) gitScan { return detectScan }
		calls := stubDetectPrompt(t, []string{"JIRA-12"}, nil)
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		if len(*calls) != 0 {
			t.Errorf("a dry run asked the checklist %d times", len(*calls))
		}
		if got := e.stdout(); got != head+"\n" {
			t.Errorf("stdout = %q, want %q", got, head+"\n")
		}
		want := "→ rbt profile work (default)\n" +
			"injected: --server=https://rb.test (profile work)\n" +
			"injected: --repository=core (profile work)\n" +
			"detected: JIRA-12 (branch JIRA-12-fix)\n" +
			"detected: JIRA-15 (commit 3f2a1c: fix null deref)\n" +
			"would ask: JIRA-12 (ticked), JIRA-15\n"
		if got := e.stderr.String(); got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})
	t.Run("a profile-branch hit is in the argv and reported, nothing would be asked", func(t *testing.T) {
		e := newBranchEnv(t, "bug-123456-fix", bugPatternProfile())
		scanForPost = func(string, bool) gitScan { return gitScan{Branch: "bug-123456-fix", Base: "main"} }
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		if got, want := e.stdout(), head+" --bugs-closed=123456\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
		got := e.stderr.String()
		if !strings.Contains(got, "injected: --bugs-closed=123456 (branch bug-123456-fix)\ndetected: 123456 (branch bug-123456-fix)\n") {
			t.Errorf("stderr = %q, want the injected then the detected line", got)
		}
		if strings.Contains(got, "would ask") {
			t.Errorf("stderr = %q, want no would-ask line", got)
		}
	})
	t.Run("a profile-branch hit next to a commit hit would be asked, ticked", func(t *testing.T) {
		e := newBranchEnv(t, "bug-123456-fix", bugPatternProfile())
		scanForPost = func(string, bool) gitScan {
			return gitScan{Branch: "bug-123456-fix", Base: "main", Commits: []commitText{{Short: "abc", Subject: "Bug 2 fixed"}}}
		}
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		if got := e.stdout(); got != head+"\n" {
			t.Errorf("stdout = %q, want %q", got, head+"\n")
		}
		if got := e.stderr.String(); !strings.HasSuffix(got, "would ask: 123456 (ticked), 2\n") {
			t.Errorf("stderr = %q, want both IDs in the would-ask line", got)
		}
	})
	t.Run("no base: the dry run says only the branch was read", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
		scanForPost = func(string, bool) gitScan { return gitScan{Branch: "JIRA-12-fix"} }
		if rc := e.a.safeWrap([]string{"--dry-run", "post"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		if got := e.stderr.String(); !strings.HasSuffix(got, "would ask: JIRA-12 (ticked)\nbug detection read the branch name only: no base branch to read commits from (set tracking_branch in the rbt profile)\n") {
			t.Errorf("stderr = %q, want the would-ask line then the branch-only note", got)
		}
	})
	t.Run("skipped detection prints nothing", func(t *testing.T) {
		e := newBranchEnv(t, "JIRA-12-fix", profileOn("work", "https://rb.test"))
		scanForPost = func(string, bool) gitScan { return detectScan }
		if rc := e.a.safeWrap([]string{"--dry-run", "post", "--no-bugs"}); rc != 0 {
			t.Fatalf("rc = %d\n%s", rc, e.stderr)
		}
		if got := e.stderr.String(); strings.Contains(got, "detected:") || strings.Contains(got, "would ask") {
			t.Errorf("stderr = %q, want no detection lines", got)
		}
	})
}

package rbtaddon

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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

package rbtaddon

import (
	"slices"
	"testing"
)

// TestSplitBugIDs: bug IDs are split the way RBTools 0.6 post.py splits
// --bugs-closed (strip ", " then re.split("[, ]+")): comma and space only. A tab
// stays inside the ID so validBugID can refuse it.
func TestSplitBugIDs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"A-1", []string{"A-1"}},
		{"A-1,A-2", []string{"A-1", "A-2"}},
		{" A-1 , A-2 ,", []string{"A-1", "A-2"}},
		{"A-1  A-2", []string{"A-1", "A-2"}},
		{"A\tB", []string{"A\tB"}},
		{"", nil},
		{",, ", nil},
	}
	for _, tc := range cases {
		got := splitBugIDs(tc.in)
		if len(got) == 0 && len(tc.want) == 0 {
			continue
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("splitBugIDs(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestListedBugs: the IDs that count are the ones rbt 0.6 would read from the argv
// the wrapper sent: the last --bugs-closed (any accepted spelling), never a token
// after the first free argument (D-03).
func TestListedBugs(t *testing.T) {
	cases := []struct {
		name        string
		argv        []string
		ids         []string
		invalid     []string
		wantNothing bool
	}{
		{name: "equals form", argv: []string{"rbt", "post", "--bugs-closed=A-1,A-2"}, ids: []string{"A-1", "A-2"}},
		{name: "last one wins, as argparse store", argv: []string{"rbt", "post", "--bugs-closed", "A-1", "--bugs-closed", "B-1"}, ids: []string{"B-1"}},
		{name: "a unique prefix --bu", argv: []string{"rbt", "post", "--bu", "X"}, ids: []string{"X"}},
		{name: "a unique prefix --bugs-close=", argv: []string{"rbt", "post", "--bugs-close=Y"}, ids: []string{"Y"}},
		{name: "after the first free argument rbt does not read it", argv: []string{"rbt", "post", "HEAD", "--bugs-closed=Z"}, wantNothing: true},
		{name: "exact-string de-duplication", argv: []string{"rbt", "post", "--bugs-closed=A-1,A-1"}, ids: []string{"A-1"}},
		{name: "an ID with a tab is invalid and not listed", argv: []string{"rbt", "post", "--bugs-closed=A\tB,C"}, ids: []string{"C"}, invalid: []string{"A\tB"}},
		{name: "an empty value sends nothing", argv: []string{"rbt", "post", "--bugs-closed="}, wantNothing: true},
		{name: "no bug option", argv: []string{"rbt", "post", "-r", "5"}, wantNothing: true},
		{name: "an injected token is counted like any other", argv: []string{"rbt", "post", "--bugs-closed=P-1", "-r", "5"}, ids: []string{"P-1"}},
		{name: "short argv", argv: []string{"rbt"}, wantNothing: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ids, invalid := listedBugs(tc.argv)
			if tc.wantNothing {
				if len(ids) != 0 || len(invalid) != 0 {
					t.Fatalf("listedBugs(%q) = %q, %q, want nothing", tc.argv, ids, invalid)
				}
				return
			}
			if !slices.Equal(ids, tc.ids) {
				t.Errorf("ids = %q, want %q", ids, tc.ids)
			}
			if !slices.Equal(invalid, tc.invalid) {
				t.Errorf("invalid = %q, want %q", invalid, tc.invalid)
			}
		})
	}
}

// TestMergeBugs: order-preserving exact-string de-duplication; empty IDs dropped.
func TestMergeBugs(t *testing.T) {
	got := mergeBugs([]string{"A-1", "A-2"}, nil, []string{"A-2", "", "B-1"})
	if want := []string{"A-1", "A-2", "B-1"}; !slices.Equal(got, want) {
		t.Errorf("mergeBugs = %q, want %q", got, want)
	}
}

// TestBugsClosedToken: always the one-token = form, so an ID that starts with a
// dash can never be read by rbt as an option (T-04.3-01).
func TestBugsClosedToken(t *testing.T) {
	if got, want := bugsClosedToken([]string{"A-1", "-x"}), "--bugs-closed=A-1,-x"; got != want {
		t.Errorf("bugsClosedToken = %q, want %q", got, want)
	}
}

// TestBugsLabel: singular or plural, every ID sanitised.
func TestBugsLabel(t *testing.T) {
	if got, want := bugsLabel([]string{"A-1"}), "bug A-1"; got != want {
		t.Errorf("bugsLabel one = %q, want %q", got, want)
	}
	if got, want := bugsLabel([]string{"A-1", "A-2"}), "bugs A-1, A-2"; got != want {
		t.Errorf("bugsLabel two = %q, want %q", got, want)
	}
	if got := bugsLabel([]string{"A\x1b[31m"}); got == "bug A\x1b[31m" {
		t.Errorf("bugsLabel did not sanitise a control character: %q", got)
	}
}

// TestBugFlagPrefix pins how rbt 0.6's argparse reads every spelling around
// --bugs-closed, through the generated option table (which is derived from the real
// parser). The oracle corpus agrees with it for `post` with `--bu` and
// `--bugs-close` (both resolve to bugs_closed) and `--b` (ambiguous: basedir,
// branch, bugs-closed). `--bug` and `--bugs` themselves are not corpus cases: they
// lie strictly between two resolving corpus entries. Plan 13 can add them with
// `make gen-rbt-oracle`. --no-bugs is no rbt option, so the wrapper owns it freely.
func TestBugFlagPrefix(t *testing.T) {
	p := parserFor("post")
	for _, tok := range []string{"--bug", "--bug=A", "--bugs", "--bugs-closed", "--bu", "--bugs-close"} {
		c := p.classify(tok)
		if !c.opt || c.ambiguous || c.ref == nil {
			t.Errorf("post %s: opt=%v ambiguous=%v ref=%v, want an unambiguous option", tok, c.opt, c.ambiguous, c.ref)
			continue
		}
		if c.ref.spec.Dest != "bugs_closed" {
			t.Errorf("post %s resolves to dest %q, want bugs_closed", tok, c.ref.spec.Dest)
		}
	}
	if c := p.classify("--b"); !c.ambiguous {
		t.Errorf("post --b: ambiguous=%v, want true (basedir, branch, bugs-closed)", c.ambiguous)
	}
	if c := p.classify("--no-bugs"); c.ref != nil || c.ambiguous {
		t.Errorf("post --no-bugs: ref=%v ambiguous=%v, want an option rbt does not have", c.ref, c.ambiguous)
	}
	for _, verb := range rbtVerbs {
		if verb == "post" {
			continue
		}
		vp := parserFor(verb)
		for _, tok := range []string{"--bug", "--bug=A", "--bugs", "--bugs-closed", "--bu", "--bugs-close"} {
			if c := vp.classify(tok); c.ref != nil && c.ref.spec.Dest == "bugs_closed" {
				t.Errorf("%s %s resolves to bugs_closed; only post has that option", verb, tok)
			}
		}
	}
}

// TestUserBugValues: every --bugs-closed value rbt would read is found, in order,
// with the option and value tokens that carry it; a token after the first free
// argument belongs to rbt and is not one of them.
func TestUserBugValues(t *testing.T) {
	cases := []struct {
		name   string
		rest   []string
		values []string
		drop   []int
	}{
		{"two words twice", []string{"--bugs-closed", "A", "--bugs-closed", "B"}, []string{"A", "B"}, []int{0, 1, 2, 3}},
		{"equals prefix", []string{"--bugs-close=A"}, []string{"A"}, []int{0}},
		{"short prefix and a list", []string{"-r", "9", "--bu=X,Y", "HEAD"}, []string{"X,Y"}, []int{2}},
		{"after the first free argument", []string{"HEAD", "--bugs-closed=Z"}, nil, nil},
		{"nothing", []string{"-r", "9"}, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values, drop := userBugValues(tc.rest)
			slices.Sort(drop)
			if !slices.Equal(values, tc.values) || !slices.Equal(drop, tc.drop) {
				t.Errorf("userBugValues(%q) = %q, %v; want %q, %v", tc.rest, values, drop, tc.values, tc.drop)
			}
		})
	}
}

// TestPlanBugs: the user's bug tokens and the wrapper's sources become one =-form
// token, and the user's own tokens for it are removed; with no wrapper source the
// line comes back untouched (D-09, D-16, T-04.3-05).
func TestPlanBugs(t *testing.T) {
	cases := []struct {
		name   string
		rest   []string
		src    bugSources
		out    []string
		token  string // "" means no injection
		source string
	}{
		{name: "no sources, nothing typed", rest: []string{"-r", "9"}, out: []string{"-r", "9"}},
		{name: "no sources leaves the user's --bugs-closed byte-identical", rest: []string{"--bugs-closed", "A", "-r", "9"}, out: []string{"--bugs-closed", "A", "-r", "9"}},
		{name: "no sources, two typed values are merged so rbt's last-wins drops none", rest: []string{"--bugs-closed", "A-1", "-r", "9", "--bugs-closed", "A-2"},
			out: []string{"-r", "9"}, token: "--bugs-closed=A-1,A-2", source: "--bugs-closed"},
		{name: "no sources, two typed values in other spellings and a list", rest: []string{"--bu=A-1,A-2", "--bugs", "A-3", "HEAD"},
			out: []string{"HEAD"}, token: "--bugs-closed=A-1,A-2,A-3", source: "--bugs-closed"},
		{name: "no sources, the same value twice is still one token", rest: []string{"--bugs-closed=A-1", "--bugs-closed=A-1"},
			out: []string{}, token: "--bugs-closed=A-1", source: "--bugs-closed"},
		{name: "no sources, a second --bugs-closed after a free argument is rbt's", rest: []string{"--bugs-closed=A-1", "HEAD", "--bugs-closed=A-2"},
			out: []string{"--bugs-closed=A-1", "HEAD", "--bugs-closed=A-2"}},
		{name: "own merges after the user's two-word value", rest: []string{"--bugs-closed", "X", "-r", "9"}, src: bugSources{Own: []string{"A-1"}},
			out: []string{"-r", "9"}, token: "--bugs-closed=X,A-1", source: "--bugs-closed + --bug"},
		{name: "own merges after a user prefix list", rest: []string{"--bu=X,Y", "HEAD"}, src: bugSources{Own: []string{"A-1"}},
			out: []string{"HEAD"}, token: "--bugs-closed=X,Y,A-1", source: "--bugs-closed + --bug"},
		{name: "own repeats are de-duplicated", rest: []string{"-r", "9"}, src: bugSources{Own: []string{"A-1", "A-1"}},
			out: []string{"-r", "9"}, token: "--bugs-closed=A-1", source: "--bug"},
		{name: "a --bugs-closed after a free argument is a free argument", rest: []string{"HEAD", "--bugs-closed=Z"}, src: bugSources{Own: []string{"A-1"}},
			out: []string{"HEAD", "--bugs-closed=Z"}, token: "--bugs-closed=A-1", source: "--bug"},
		{name: "record first, then own", rest: nil, src: bugSources{Record: []string{"R-1"}, RecordAlias: "p72-fix", Own: []string{"A-1"}},
			out: nil, token: "--bugs-closed=R-1,A-1", source: "record p72-fix + --bug"},
		{name: "branch alone", rest: []string{"HEAD"}, src: bugSources{Branch: "JIRA-7", BranchName: "JIRA-7-x"},
			out: []string{"HEAD"}, token: "--bugs-closed=JIRA-7", source: "branch JIRA-7-x"},
		{name: "every source in the documented order", rest: []string{"--bugs-closed=U-1"}, src: bugSources{Record: []string{"R-1"}, RecordAlias: "a", Own: []string{"O-1"}, Branch: "B-1", BranchName: "B-1-n"},
			out: nil, token: "--bugs-closed=R-1,U-1,O-1,B-1", source: "record a + --bugs-closed + --bug + branch B-1-n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := slices.Clone(tc.rest)
			out, inj := planBugs(tc.rest, tc.src)
			if !slices.Equal(tc.rest, in) {
				t.Errorf("planBugs changed its input: %q -> %q", in, tc.rest)
			}
			if !slices.Equal(out, tc.out) {
				t.Errorf("out = %q, want %q", out, tc.out)
			}
			if tc.token == "" {
				if inj != nil {
					t.Errorf("inj = %+v, want nil", inj)
				}
				return
			}
			if inj == nil || inj.Token != tc.token || inj.Source != tc.source {
				t.Errorf("inj = %+v, want {%s %s}", inj, tc.token, tc.source)
			}
		})
	}
}

// TestPlanBugsDetected: the IDs the user ticked in the pre-post checklist (Checked)
// join the one --bugs-closed token after record, user, --bug and the automatic
// branch hit, de-duplicated, with the label `detected` (D-24); with no source at
// all the line is still untouched (D-16).
func TestPlanBugsDetected(t *testing.T) {
	cases := []struct {
		name   string
		rest   []string
		src    bugSources
		out    []string
		token  string
		source string
	}{
		{name: "checked alone", rest: []string{"HEAD"}, src: bugSources{Checked: []string{"JIRA-12", "JIRA-15"}},
			out: []string{"HEAD"}, token: "--bugs-closed=JIRA-12,JIRA-15", source: "detected"},
		{name: "branch hit then checked", rest: nil, src: bugSources{Branch: "123456", BranchName: "bug-123456-fix", Checked: []string{"JIRA-15"}},
			out: nil, token: "--bugs-closed=123456,JIRA-15", source: "branch bug-123456-fix + detected"},
		{name: "every source in order, repeats dropped", rest: []string{"--bugs-closed=U-1"},
			src: bugSources{Record: []string{"R-1"}, RecordAlias: "a", Own: []string{"O-1"}, Branch: "B-1", BranchName: "B-1-n", Checked: []string{"B-1", "C-1", "U-1"}},
			out: nil, token: "--bugs-closed=R-1,U-1,O-1,B-1,C-1", source: "record a + --bugs-closed + --bug + branch B-1-n + detected"},
		{name: "a hostile checked ID cannot break the label", rest: nil, src: bugSources{Checked: []string{"X-1"}},
			out: nil, token: "--bugs-closed=X-1", source: "detected"},
		{name: "no source: untouched, no token", rest: []string{"-r", "9"}, src: bugSources{Checked: nil}, out: []string{"-r", "9"}},
		{name: "an empty checked list is no source", rest: []string{"HEAD"}, src: bugSources{Checked: []string{}}, out: []string{"HEAD"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, inj := planBugs(tc.rest, tc.src)
			if !slices.Equal(out, tc.out) {
				t.Errorf("out = %q, want %q", out, tc.out)
			}
			if tc.token == "" {
				if inj != nil {
					t.Errorf("inj = %+v, want nil", inj)
				}
				return
			}
			if inj == nil || inj.Token != tc.token || inj.Source != tc.source {
				t.Errorf("inj = %+v, want {%s %s}", inj, tc.token, tc.source)
			}
		})
	}
}

package rbtaddon

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// The oracle: testdata/oracle/optable.json and optable_gen.go are generated from
// the real RBTools 0.6 releases by `make gen-rbt-oracle` (tools/rbt-oracle). These
// tests need no Docker; they pin that the generated Go table equals the committed
// JSON and that the facts the wrapper relies on hold.

type oracleOption struct {
	Longs   []string `json:"longs"`
	Shorts  []string `json:"shorts"`
	Dest    string   `json:"dest"`
	Takes   string   `json:"takes"`
	Choices []string `json:"choices"`
	Since   string   `json:"since"`
}

type oracleVerb struct {
	Name    string         `json:"name"`
	Options []oracleOption `json:"options"`
}

type oracleTable struct {
	Schema   int          `json:"schema"`
	Releases []string     `json:"releases"`
	Verbs    []oracleVerb `json:"verbs"`
}

func loadOracleTable(t *testing.T) oracleTable {
	t.Helper()
	data, err := os.ReadFile("testdata/oracle/optable.json")
	if err != nil {
		t.Fatal(err)
	}
	var tb oracleTable
	if err := json.Unmarshal(data, &tb); err != nil {
		t.Fatalf("optable.json: %v", err)
	}
	return tb
}

var takesNames = map[valueKind]string{takesNone: "none", takesValue: "value", takesOptional: "optional"}

// TestOracleDrift fails when optable_gen.go and testdata/oracle/optable.json
// disagree, field by field, in either direction. Regenerate with
// `make gen-rbt-oracle`; never edit either by hand.
func TestOracleDrift(t *testing.T) {
	tb := loadOracleTable(t)
	if tb.Schema != 1 {
		t.Fatalf("optable.json schema = %d, want 1", tb.Schema)
	}
	var names []string
	for _, v := range tb.Verbs {
		names = append(names, v.Name)
	}
	if !slices.Equal(names, rbtVerbs) {
		t.Fatalf("verbs: optable.json %v, optable_gen.go %v", names, rbtVerbs)
	}
	if len(verbOptions) != len(tb.Verbs) {
		t.Errorf("optable_gen.go has options for %d verbs, optable.json for %d", len(verbOptions), len(tb.Verbs))
	}
	for _, v := range tb.Verbs {
		gen := verbOptions[v.Name]
		if len(gen) != len(v.Options) {
			t.Errorf("%s: optable.json has %d options, optable_gen.go %d", v.Name, len(v.Options), len(gen))
			continue
		}
		for i, o := range v.Options {
			g := gen[i]
			where := v.Name + " option " + strings.Join(append(append([]string{}, o.Longs...), o.Shorts...), "/")
			if !slices.Equal(o.Longs, g.Longs) {
				t.Errorf("%s: longs json %v, go %v", where, o.Longs, g.Longs)
			}
			if !slices.Equal(o.Shorts, g.Shorts) {
				t.Errorf("%s: shorts json %v, go %v", where, o.Shorts, g.Shorts)
			}
			if o.Dest != g.Dest {
				t.Errorf("%s: dest json %q, go %q", where, o.Dest, g.Dest)
			}
			if o.Takes != takesNames[g.Takes] {
				t.Errorf("%s: takes json %q, go %q", where, o.Takes, takesNames[g.Takes])
			}
			if o.Since != g.Since {
				t.Errorf("%s: since json %q, go %q", where, o.Since, g.Since)
			}
			if !slices.Equal(o.Choices, g.Choices) {
				t.Errorf("%s: choices json %v, go %v", where, o.Choices, g.Choices)
			}
		}
	}
}

// TestOracleVerbs pins RESEARCH F2 (the ten verbs) and F3 (--depends-on is new in
// 0.6.1, so a 0.6.0 user would get exit 2 from it).
func TestOracleVerbs(t *testing.T) {
	want := []string{"api-get", "attach", "close", "diff", "list-repo-types", "patch", "post", "publish", "setup-repo", "status"}
	if !slices.Equal(rbtVerbs, want) {
		t.Fatalf("rbtVerbs = %v, want %v", rbtVerbs, want)
	}
	dep, ok := optionByLong("post", "--depends-on")
	if !ok {
		t.Fatal("post has no --depends-on")
	}
	if dep.Since != "0.6.1" {
		t.Errorf("post --depends-on Since = %q, want 0.6.1", dep.Since)
	}
	for _, long := range []string{"--target-groups", "--server", "--repository"} {
		o, ok := optionByLong("post", long)
		if !ok || o.Since != "0.6" || o.Takes != takesValue {
			t.Errorf("post %s = %+v (found %v), want a value option since 0.6", long, o, ok)
		}
	}
	// F3: the p4 options of setup-repo arrived in 0.6.1 as well.
	for _, long := range []string{"--p4-client", "--p4-passwd", "--p4-port"} {
		if o, ok := optionByLong("setup-repo", long); !ok || o.Since != "0.6.1" {
			t.Errorf("setup-repo %s = %+v (found %v), want since 0.6.1", long, o, ok)
		}
	}
	// -g's optional value is constrained (F11).
	g, ok := optionByLong("post", "--guess-fields")
	if !ok || g.Takes != takesOptional || !slices.Equal(g.Choices, []string{"auto", "yes", "no"}) || !slices.Equal(g.Shorts, []string{"-g"}) {
		t.Errorf("post --guess-fields = %+v (found %v)", g, ok)
	}
}

// intendedOverlap is one place where a wrapper flag deliberately overlaps an rbt
// 0.6 spelling, and the only one TestOwnFlagsFree accepts.
type intendedOverlap struct{ verb, long, own string }

// TestOwnFlagsFree pins D-04: the wrapper's own flags clash with no rbt 0.6
// spelling and cannot be read as an abbreviation of one, for any verb, with one
// documented exception. rbt 0.6 accepts --bug as a unique prefix of post's
// --bugs-closed; the wrapper takes --bug itself, only after the verb post, and
// rewrites it into one --bugs-closed= token, so this overlap is intended (CONTEXT
// D-09). The exemption must be hit exactly once: a second hit would be a new clash,
// no hit means the exemption is stale.
func TestOwnFlagsFree(t *testing.T) {
	ownLongs := []string{"--profile", "--no-profile", "--dry-run", "--bug", "--no-bugs"}
	ownShort := "-P"
	allowed := []intendedOverlap{{verb: "post", long: "--bugs-closed", own: "--bug"}}
	hits := map[intendedOverlap]int{}
	for _, verb := range rbtVerbs {
		for _, o := range verbOptions[verb] {
			for _, s := range o.Shorts {
				if s == ownShort {
					t.Errorf("%s: %s is an rbt option (%v), the wrapper's short form clashes", verb, ownShort, o.Longs)
				}
			}
			for _, long := range o.Longs {
				for _, own := range ownLongs {
					if long == own {
						t.Errorf("%s: rbt has %s itself", verb, own)
					}
					if strings.HasPrefix(long, own) {
						ov := intendedOverlap{verb: verb, long: long, own: own}
						if slices.Contains(allowed, ov) {
							hits[ov]++
						} else {
							t.Errorf("%s: rbt option %s starts with the wrapper flag %s", verb, long, own)
						}
					}
					// the other direction: an abbreviation of the wrapper flag that is
					// itself a full rbt option would be taken by rbt, not the wrapper
					if strings.HasPrefix(own, long) {
						t.Errorf("%s: rbt option %s is a prefix of the wrapper flag %s", verb, long, own)
					}
				}
			}
		}
	}
	for _, ov := range allowed {
		if hits[ov] != 1 {
			t.Errorf("the intended overlap %+v was hit %d times, want exactly 1 (stale exemption or a new clash)", ov, hits[ov])
		}
	}
}

type corpusCase struct {
	Verb       string   `json:"verb"`
	Args       []string `json:"args"`
	Dests      []string `json:"dests"`
	Rest       []string `json:"rest"`
	Error      string   `json:"error"`
	ErrorIndex int      `json:"error_index"`
	// Values holds, per dest, the string argparse kept (the last one when an
	// option is repeated). Corpora written before this field existed have none.
	Values map[string]string `json:"values"`
}

// TestOracleCorpus replays every case that real Python 2.7 argparse (RBTools
// 0.6.3) answered through scan: the options argparse assigned, the free
// arguments it left, and the error class and token when it refused the line.
// A case the detector gets wrong means a wrong injection decision.
func TestOracleCorpus(t *testing.T) {
	data, err := os.ReadFile("testdata/oracle/argparse-corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Schema int          `json:"schema"`
		Cases  []corpusCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if corpus.Schema != 1 || len(corpus.Cases) < 300 {
		t.Fatalf("corpus: schema %d, %d cases", corpus.Schema, len(corpus.Cases))
	}
	classes := map[string]int{}
	failures := 0
	fail := func(c corpusCase, format string, args ...any) {
		failures++
		if failures <= 25 {
			t.Errorf("%s %q: "+format, append([]any{c.Verb, c.Args}, args...)...)
		}
	}
	for _, c := range corpus.Cases {
		classes[c.Error]++
		toks, class := parseArgs(c.Verb, c.Args)
		if class != c.Error {
			fail(c, "error class %q, argparse said %q (scan %v)", class, c.Error, kinds(toks))
			continue
		}
		if c.Error != "" {
			at := -1
			for _, s := range toks {
				if s.Kind == tokError {
					at = s.Index
					break
				}
			}
			if at < 0 {
				fail(c, "argparse refused the line (%s) but scan has no tokError (scan %v)", c.Error, kinds(toks))
			} else if c.ErrorIndex >= 0 && at != c.ErrorIndex {
				fail(c, "tokError at %d, argparse named token %d (%s)", at, c.ErrorIndex, c.Error)
			}
			continue
		}
		assigned := map[string]bool{}
		first := -1
		for _, s := range toks {
			switch s.Kind {
			case tokOption:
				assigned[s.Dest] = true
			case tokPositional, tokTerminator:
				if first < 0 {
					first = s.Index
				}
			case tokError:
				fail(c, "scan reports an error argparse did not (scan %v)", kinds(toks))
			}
		}
		var gotDests []string
		for d := range assigned {
			gotDests = append(gotDests, d)
		}
		slices.Sort(gotDests)
		wantDests := slices.Clone(c.Dests)
		slices.Sort(wantDests)
		if !slices.Equal(gotDests, wantDests) {
			fail(c, "dests %v, argparse assigned %v", gotDests, wantDests)
		}
		var rest []string
		if first >= 0 {
			rest = c.Args[first:]
			// every token from the first free argument on is free: no option, no value
			for _, s := range toks {
				if s.Index >= first && s.Kind != tokPositional && s.Kind != tokTerminator {
					fail(c, "token %d after the first free argument is %v", s.Index, s.Kind)
				}
			}
		}
		if !slices.Equal(rest, c.Rest) && !(len(rest) == 0 && len(c.Rest) == 0) {
			fail(c, "free arguments %q, argparse left %q", rest, c.Rest)
		}
	}
	if failures > 0 {
		t.Fatalf("%d of %d corpus cases disagree with real argparse", failures, len(corpus.Cases))
	}
	// the corpus must hold every class, or a vacuous pass could hide a gap
	for _, class := range []string{"", "ambiguous", "unrecognized", "expected-argument", "invalid-choice", "ignored-explicit"} {
		if classes[class] == 0 {
			t.Errorf("corpus has no %q case", class)
		}
	}
}

// TestOracleCorpusValues replays the value real argparse kept for --bugs-closed.
// Real RBTools 0.6 keeps the last value when the option is repeated and accepts
// --bug, --bugs and --bugs-closed (and their =value forms) as one option, so the
// wrapper's reading of the user's IDs (userBugValues, last value) must equal it
// on every post case, and a post line that never reached bugs_closed must give
// no value at all (D-03, D-09).
func TestOracleCorpusValues(t *testing.T) {
	data, err := os.ReadFile("testdata/oracle/argparse-corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []corpusCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	var bugExact, repeated, replayed, silent int
	failures := 0
	fail := func(c corpusCase, format string, args ...any) {
		failures++
		if failures <= 25 {
			t.Errorf("post %q: "+format, append([]any{c.Args}, args...)...)
		}
	}
	for _, c := range corpus.Cases {
		if c.Verb != "post" {
			continue
		}
		if slices.Contains(c.Args, "--bug") && c.Error == "" {
			bugExact++
		}
		n := 0
		for _, a := range c.Args {
			if a == "--bugs-closed" {
				n++
			}
		}
		if n >= 2 && c.Error == "" {
			repeated++
		}
		if c.Error != "" {
			continue
		}
		got, _ := userBugValues(c.Args)
		want, has := c.Values["bugs_closed"]
		switch {
		case has:
			replayed++
			if len(got) == 0 || got[len(got)-1] != want {
				fail(c, "wrapper reads %q, argparse kept %q", got, want)
			}
		case !slices.Contains(c.Dests, "bugs_closed"):
			silent++
			if len(got) != 0 {
				fail(c, "wrapper reads %q, argparse assigned no bugs_closed", got)
			}
		default:
			fail(c, "bugs_closed assigned but the corpus has no value for it")
		}
		// Two or more values: rbt keeps the last, the wrapper merges them all into
		// one token, so the ID argparse kept is sent along with the ones it dropped
		// (WR-01).
		if len(got) >= 2 {
			_, inj := planBugs(c.Args, bugSources{})
			if inj == nil {
				fail(c, "%d --bugs-closed values left unmerged", len(got))
			} else {
				sent := splitBugIDs(strings.TrimPrefix(inj.Token, "--bugs-closed="))
				for _, v := range got {
					for _, id := range splitBugIDs(v) {
						if !slices.Contains(sent, id) {
							fail(c, "merged token %q lacks %q", inj.Token, id)
						}
					}
				}
			}
		}
		// the explicit cases of the generator, by name
		if slices.Equal(c.Args, []string{"--bug", "val"}) {
			if !slices.Equal(c.Dests, []string{"bugs_closed"}) || want != "val" {
				fail(c, "--bug val: dests %v, value %q, want [bugs_closed] and val", c.Dests, want)
			}
		}
	}
	if failures > 0 {
		t.Fatalf("%d post cases disagree with the value real argparse kept", failures)
	}
	if bugExact == 0 {
		t.Error("corpus has no post case with exactly --bug")
	}
	if repeated == 0 {
		t.Error("corpus has no post case with --bugs-closed twice")
	}
	if replayed < 10 || silent < 10 {
		t.Errorf("corpus replays %d valued and %d silent post cases, want at least 10 of each", replayed, silent)
	}
}

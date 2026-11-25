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

// findOption returns the option of verb that has the given long spelling.
func findOption(verb, long string) (optSpec, bool) {
	for _, o := range verbOptions[verb] {
		if slices.Contains(o.Longs, long) {
			return o, true
		}
	}
	return optSpec{}, false
}

// TestOracleVerbs pins RESEARCH F2 (the ten verbs) and F3 (--depends-on is new in
// 0.6.1, so a 0.6.0 user would get exit 2 from it).
func TestOracleVerbs(t *testing.T) {
	want := []string{"api-get", "attach", "close", "diff", "list-repo-types", "patch", "post", "publish", "setup-repo", "status"}
	if !slices.Equal(rbtVerbs, want) {
		t.Fatalf("rbtVerbs = %v, want %v", rbtVerbs, want)
	}
	dep, ok := findOption("post", "--depends-on")
	if !ok {
		t.Fatal("post has no --depends-on")
	}
	if dep.Since != "0.6.1" {
		t.Errorf("post --depends-on Since = %q, want 0.6.1", dep.Since)
	}
	for _, long := range []string{"--target-groups", "--server", "--repository"} {
		o, ok := findOption("post", long)
		if !ok || o.Since != "0.6" || o.Takes != takesValue {
			t.Errorf("post %s = %+v (found %v), want a value option since 0.6", long, o, ok)
		}
	}
	// F3: the p4 options of setup-repo arrived in 0.6.1 as well.
	for _, long := range []string{"--p4-client", "--p4-passwd", "--p4-port"} {
		if o, ok := findOption("setup-repo", long); !ok || o.Since != "0.6.1" {
			t.Errorf("setup-repo %s = %+v (found %v), want since 0.6.1", long, o, ok)
		}
	}
	// -g's optional value is constrained (F11).
	g, ok := findOption("post", "--guess-fields")
	if !ok || g.Takes != takesOptional || !slices.Equal(g.Choices, []string{"auto", "yes", "no"}) || !slices.Equal(g.Shorts, []string{"-g"}) {
		t.Errorf("post --guess-fields = %+v (found %v)", g, ok)
	}
}

// TestOwnFlagsFree pins D-04: the wrapper's own flags clash with no rbt 0.6
// spelling and cannot be read as an abbreviation of one, for any verb.
func TestOwnFlagsFree(t *testing.T) {
	ownLongs := []string{"--profile", "--no-profile", "--dry-run"}
	ownShort := "-P"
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
						t.Errorf("%s: rbt option %s starts with the wrapper flag %s", verb, long, own)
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
}

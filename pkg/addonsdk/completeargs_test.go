package addonsdk

import (
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"my-workspace/pkg/protocol"
)

func argSpecFixture() ArgSpec {
	fs := pflag.NewFlagSet("demo", pflag.ContinueOnError)
	fs.String("ref", "", "branch or tag")
	fs.StringP("parent", "p", "", "parent directory")
	fs.Bool("yes", false, "do not ask")
	fs.BoolP("quiet", "q", false, "be quiet")
	fs.String("hidden", "", "never offered")
	_ = fs.MarkHidden("hidden")
	cands := func(vals ...string) ValueFunc {
		return func(prefix string) []protocol.CompleteCandidate {
			var out []protocol.CompleteCandidate
			for _, v := range vals {
				if strings.HasPrefix(v, prefix) {
					out = append(out, protocol.CompleteCandidate{Value: v})
				}
			}
			return out
		}
	}
	return ArgSpec{
		Spec:       CommandSpec{Sub: "demo", Flags: fs},
		FlagValues: map[string]ValueFunc{"ref": cands("main", "mast", "dev"), "parent": cands("a/", "b/")},
	}
}

func values(ans protocol.CompleteAnswer) []string {
	var out []string
	for _, c := range ans.Candidates {
		out = append(out, c.Value)
	}
	return out
}

// TestCompleteArgs (FB-03, D-05, D-10): a flag prefix lists flags with their help
// lines, a flag that takes a value completes it from FlagValues, a boolean flag
// does not swallow the next word, --flag=value completes nothing (Pitfall 5) and
// positionals are counted without flags and their values.
func TestCompleteArgs(t *testing.T) {
	a := argSpecFixture()
	var seen []int
	a.Positional = func(index int, prefix string) []protocol.CompleteCandidate {
		seen = append(seen, index)
		return []protocol.CompleteCandidate{{Value: "pos" + prefix}}
	}

	t.Run("flags with help lines", func(t *testing.T) {
		ans := CompleteArgs(a, []string{"--"})
		got := values(ans)
		want := []string{"--parent", "--quiet", "--ref", "--yes", "--help"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("flags = %q, want %q (hidden flag must not be offered)", got, want)
		}
		if ans.Candidates[2].Description != "branch or tag" {
			t.Errorf("--ref description = %q", ans.Candidates[2].Description)
		}
		if got := values(CompleteArgs(a, []string{"x", "--re"})); !reflect.DeepEqual(got, []string{"--ref"}) {
			t.Errorf("--re = %q", got)
		}
		if got := values(CompleteArgs(a, []string{"-"})); len(got) != 7 || got[len(got)-1] != "--help" {
			t.Errorf("a lone dash lists flags and shorthands: %q", got)
		}
	})

	t.Run("flag values", func(t *testing.T) {
		if got := values(CompleteArgs(a, []string{"--ref", "ma"})); !reflect.DeepEqual(got, []string{"main", "mast"}) {
			t.Errorf("--ref ma = %q", got)
		}
		if got := values(CompleteArgs(a, []string{"--ref", ""})); len(got) != 3 {
			t.Errorf("--ref <empty> = %q", got)
		}
		if got := values(CompleteArgs(a, []string{"-p", ""})); !reflect.DeepEqual(got, []string{"a/", "b/"}) {
			t.Errorf("-p = %q (a shorthand takes the next word as its value)", got)
		}
		if got := values(CompleteArgs(a, []string{"--ref", "--ma"})); got != nil {
			t.Errorf("a value that looks like a flag completes from the value func: %q", got)
		}
		if got := values(CompleteArgs(a, []string{"--ref=ma"})); got != nil {
			t.Errorf("--ref=ma = %q, want nothing", got)
		}
	})

	t.Run("no space after folders", func(t *testing.T) {
		if ans := CompleteArgs(a, []string{"--parent", ""}); !ans.NoSpace {
			t.Errorf("folder candidates must ask for no space: %+v", ans)
		}
		if ans := CompleteArgs(a, []string{"--ref", "m"}); ans.NoSpace {
			t.Errorf("plain values keep the space: %+v", ans)
		}
		a2 := a
		a2.NoSpace = func(string) bool { return true }
		if ans := CompleteArgs(a2, []string{"--ref", "m"}); !ans.NoSpace {
			t.Errorf("an explicit NoSpace wins: %+v", ans)
		}
	})

	t.Run("value flag without a completer completes nothing", func(t *testing.T) {
		if ans := CompleteArgs(a, []string{"--hidden", "x"}); len(ans.Candidates) != 0 {
			t.Errorf("%+v", ans)
		}
	})

	t.Run("positionals are counted without flags and their values", func(t *testing.T) {
		seen = nil
		CompleteArgs(a, []string{""})
		CompleteArgs(a, []string{"one", ""})
		CompleteArgs(a, []string{"--yes", "one", "--ref", "main", "-q", "two", ""})
		CompleteArgs(a, []string{"--", "--yes", ""})
		CompleteArgs(a, []string{"-qp", "dir", "x"})
		CompleteArgs(a, []string{"-pdir", "x"})
		CompleteArgs(a, []string{"--ref=main", "x"})
		if want := []int{0, 1, 2, 1, 0, 0, 0}; !reflect.DeepEqual(seen, want) {
			t.Errorf("positional indexes = %v, want %v", seen, want)
		}
	})

	t.Run("a positional answer is relayed", func(t *testing.T) {
		if got := values(CompleteArgs(a, []string{"zz"})); !reflect.DeepEqual(got, []string{"poszz"}) {
			t.Errorf("%q", got)
		}
	})

	t.Run("nothing to say never fails", func(t *testing.T) {
		if ans := CompleteArgs(a, nil); ans.Candidates == nil || len(ans.Candidates) != 0 {
			t.Errorf("no words: %+v, want an empty non-nil list", ans)
		}
		none := ArgSpec{}
		if ans := CompleteArgs(none, []string{"x"}); ans.Candidates == nil || len(ans.Candidates) != 0 {
			t.Errorf("empty spec: %+v", ans)
		}
		if ans := CompleteArgs(none, []string{"-"}); len(values(ans)) != 1 || values(ans)[0] != "--help" {
			t.Errorf("a spec without a flag set still offers --help: %+v", ans)
		}
	})
}

package yamlio

import (
	"strings"
	"testing"
)

// TestCountDocuments: every YAML document is counted, a leading `---` starts no
// extra one, an empty or comment-only input counts 0, and a later document that
// does not parse is an error.
func TestCountDocuments(t *testing.T) {
	for in, want := range map[string]int{
		"":                       0,
		"# only a comment\n":     0,
		"a: 1\n":                 1,
		"---\na: 1\n":            1,
		"a: 1\n---\nb: 2\n":      2,
		"a: 1\n---\n# note\n":    2,
		"a: 1\n---\n":            2,
		"a: 1\n---\nb\n---\nc\n": 3,
	} {
		got, err := CountDocuments([]byte(in))
		if err != nil || got != want {
			t.Errorf("CountDocuments(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := CountDocuments([]byte("a: 1\n---\nb: [unclosed\n")); err == nil {
		t.Error("a later document that does not parse is not an error")
	}
}

// TestDocuments: every non-empty document is returned in order, an empty or
// null one is left out, and a document that does not parse fails the whole
// input.
func TestDocuments(t *testing.T) {
	for in, want := range map[string][]string{
		"":                               nil,
		"# only a comment\n":             nil,
		"a: 1\n":                         {"a"},
		"a: 1\n---\nb: 2\n":              {"a", "b"},
		"---\n---\nb: 2\n---\n~\n":       {"b"},
		"a: 1\n---\n# note\n---\nc: 3\n": {"a", "c"},
	} {
		docs, err := Documents([]byte(in))
		if err != nil {
			t.Fatalf("Documents(%q): %v", in, err)
		}
		var got []string
		for _, d := range docs {
			var m map[string]int
			if err := d.Decode(&m); err != nil {
				t.Fatalf("Documents(%q): decode: %v", in, err)
			}
			for k := range m {
				got = append(got, k)
			}
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("Documents(%q) keys %q, want %q", in, got, want)
		}
	}
	if _, err := Documents([]byte("a: 1\n---\nb: [unclosed\n")); err == nil {
		t.Error("a later document that does not parse is not an error")
	}
}

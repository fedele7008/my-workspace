package yamlio

import "testing"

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

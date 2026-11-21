package shelltest

import (
	"strings"
	"testing"
)

// TestSkeleton starts the walking skeleton: a live shell whose rc holds only the
// documented init line has the entry function, and the core answers through it.
// There is no config.yaml, so the built-in defaults apply.
func TestSkeleton(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		RequireContainer(t)
		h := NewHome(t)
		s := Start(t, h, Bash, Interactive, StartOpts{})

		if got := s.TypeOf("mw"); got != "function" {
			t.Fatalf("type -t mw = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		r := s.Run("mw version")
		if r.RC != 0 {
			t.Fatalf("mw version rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if !strings.Contains(s.Transcript(), "my-workspace ") {
			t.Fatalf("transcript lacks the version line:\n%s", s.Transcript())
		}
	})
}

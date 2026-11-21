package shelltest

import "testing"

// eachShell runs fn as a subtest per shell, in the interactive pty harness.
func eachShell(t *testing.T, fn func(t *testing.T, sh Shell)) {
	t.Helper()
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) { fn(t, sh) })
	}
}

// TestDirectives drives the example add-on's real directive channel (D-17)
// through live shells: one subtest group per directive behaviour, one subtest
// per shell, so the names read TestDirectives/<group>/<shell>.
func TestDirectives(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			if r := s.Run("bm go work"); r.RC != 0 {
				t.Fatalf("bm go work rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_LAST"); !ok || v != "work" {
				t.Fatalf("MW_EXAMPLE_LAST = %q (set %v) after bm go work, want work\ntranscript:\n%s", v, ok, s.Transcript())
			}
			if r := s.Run("bm forget"); r.RC != 0 {
				t.Fatalf("bm forget rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_LAST"); ok {
				t.Fatalf("MW_EXAMPLE_LAST = %q still set after bm forget\ntranscript:\n%s", v, s.Transcript())
			}
		})
	})
}

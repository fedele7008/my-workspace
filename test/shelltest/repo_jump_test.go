package shelltest

import (
	"strings"
	"testing"
)

// TestRepoJumpLine (FB-10, FB-11; D-10, D-11, D-12 as amended in Phase 03.1): in
// a live shell every jump says where it went. The picker row jump prints the
// profile and its folder; `rj p72/src/nope` falls back to `src` with a warning and
// the line shows the folder entered; `quiet_jump: true` drops the line but keeps
// the warning.
func TestRepoJumpLine(t *testing.T) {
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			t.Run("picker", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				seedAmbiguousHome(h)
				ranked := rankedDirs("prod")
				if len(ranked) != 3 {
					t.Fatalf("matcher ranks %v for prod, want all three", ranked)
				}
				s := Start(t, h, sh, Interactive, StartOpts{})

				r := s.RunKeys("rj prod", Key{WaitFor: "> prod", Send: "\r"})
				if r.RC != 0 {
					t.Fatalf("rj prod rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				var alias string
				for _, p := range ambiguousProfiles {
					if p.dir == ranked[0] {
						alias = p.alias
					}
				}
				want := "→ " + alias + " (~/work/" + ranked[0] + ")"
				if tr := s.Transcript(); !strings.Contains(tr, want) {
					t.Fatalf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			})

			t.Run("fallback", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				seedAmbiguousHome(h)
				s := Start(t, h, sh, Interactive, StartOpts{})

				r := s.Run("rj p72/src/nope")
				if r.RC != 0 {
					t.Fatalf("rj p72/src/nope rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if want := h.Path("work/prod-7.2/src"); r.PWD != want {
					t.Fatalf("PWD = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
				}
				tr := s.Transcript()
				for _, want := range []string{"stopped at src", "→ p72 (~/work/prod-7.2/src)"} {
					if !strings.Contains(tr, want) {
						t.Fatalf("transcript lacks %q\ntranscript:\n%s", want, tr)
					}
				}
			})

			t.Run("quiet", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				seedAmbiguousHome(h)
				h.WriteConfig("schema: 1\naddons:\n  repo:\n    enabled: true\n    settings:\n      quiet_jump: true\n")
				s := Start(t, h, sh, Interactive, StartOpts{})

				r := s.Run("rj p72/src/nope")
				if r.RC != 0 {
					t.Fatalf("rj p72/src/nope rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if want := h.Path("work/prod-7.2/src"); r.PWD != want {
					t.Fatalf("PWD = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
				}
				tr := s.Transcript()
				if !strings.Contains(tr, "stopped at src") {
					t.Fatalf("quiet_jump dropped the fallback warning\ntranscript:\n%s", tr)
				}
				if strings.Contains(tr, "→ p72") {
					t.Fatalf("quiet_jump still printed the destination line\ntranscript:\n%s", tr)
				}
			})
		})
	}
}

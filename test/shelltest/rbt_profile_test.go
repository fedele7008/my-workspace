package shelltest

import (
	"os"
	"strings"
	"testing"
)

// switchVar is the per-terminal rbt profile switch the add-on exports (D-05).
const switchVar = "MW_RBT_PROFILE_TERMINAL"

// readOut is what a command redirected into $MW_OUT/<name> wrote.
func readOut(t *testing.T, h *Home, name string) string {
	t.Helper()
	b, err := os.ReadFile(h.Path("out/" + name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

// TestRbtProfileSwitch (RBT-03; D-05, D-06): in a live bash, zsh and fish,
// `review profile use a` switches this terminal only, through the directive
// channel: the variable is exported in the live shell, `review profile` and the
// wrapper's own profile line say `a (this terminal)`, `review profile use --auto`
// unsets it again, and a second terminal of the same home keeps following the
// default while the first is switched.
func TestRbtProfileSwitch(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		enableRbt(h)
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{fakePATH}})

		for _, cmd := range []string{
			"review profile add a --server https://a.example.com",
			"review profile add b --server https://b.example.com",
			"review profile use b --global",
		} {
			if r := s.Run(cmd); r.RC != 0 {
				t.Fatalf("%q rc = %d\ntranscript:\n%s", cmd, r.RC, s.Transcript())
			}
		}
		if v, ok := s.Getenv(switchVar); ok {
			t.Fatalf("%s = %q before any switch, want unset\ntranscript:\n%s", switchVar, v, s.Transcript())
		}

		// Switch this terminal to a.
		if r := s.Run("review profile use a"); r.RC != 0 {
			t.Fatalf("review profile use a rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if v, ok := s.Getenv(switchVar); !ok || v != "a" {
			t.Fatalf("%s = %q (set: %v) after `review profile use a`, want a\ntranscript:\n%s", switchVar, v, ok, s.Transcript())
		}
		if r := s.Run(`review profile > "$MW_OUT/show"`); r.RC != 0 {
			t.Fatalf("review profile rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if got := strings.TrimSpace(readOut(t, h, "show")); got != "a (this terminal)" {
			t.Errorf("review profile printed %q, want %q\ntranscript:\n%s", got, "a (this terminal)", s.Transcript())
		}
		if r := s.Run(`rbt --dry-run status 2> "$MW_OUT/line"`); r.RC != 0 {
			t.Fatalf("rbt --dry-run status rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if got := readOut(t, h, "line"); !strings.Contains(got, "rbt profile a (this terminal)") {
			t.Errorf("rbt --dry-run status said %q, want it to name `rbt profile a (this terminal)`\ntranscript:\n%s", got, s.Transcript())
		}

		// A second terminal of the same home is unaffected.
		s2 := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{fakePATH}})
		if v, ok := s2.Getenv(switchVar); ok {
			t.Errorf("second terminal has %s = %q, want unset\ntranscript:\n%s", switchVar, v, s2.Transcript())
		}
		if r := s2.Run(`review profile > "$MW_OUT/show2"`); r.RC != 0 {
			t.Fatalf("second terminal: review profile rc = %d\ntranscript:\n%s", r.RC, s2.Transcript())
		}
		if got := strings.TrimSpace(readOut(t, h, "show2")); got != "b (default)" {
			t.Errorf("second terminal: review profile printed %q, want %q\ntranscript:\n%s", got, "b (default)", s2.Transcript())
		}

		// --auto unsets the switch in the first terminal.
		if r := s.Run("review profile use --auto"); r.RC != 0 {
			t.Fatalf("review profile use --auto rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if v, ok := s.Getenv(switchVar); ok {
			t.Errorf("%s = %q after --auto, want unset\ntranscript:\n%s", switchVar, v, s.Transcript())
		}
		if r := s.Run(`review profile > "$MW_OUT/show3"`); r.RC != 0 {
			t.Fatalf("review profile rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if got := strings.TrimSpace(readOut(t, h, "show3")); got != "b (default)" {
			t.Errorf("after --auto review profile printed %q, want %q\ntranscript:\n%s", got, "b (default)", s.Transcript())
		}
	})
}

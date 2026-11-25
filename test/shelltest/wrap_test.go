package shelltest

import (
	"os"
	"strings"
	"testing"
)

// enableRbt writes a config that enables the rbt add-on and nothing else: no
// wraps key, so the wrapper takes the default (override) shape.
func enableRbt(h *Home) {
	h.WriteConfig("schema: 1\naddons:\n  rbt:\n    enabled: true\n")
}

// fakeLog is the record the fake rbt wrote: one line per call, the called name and
// every argument each followed by a NUL byte.
func fakeLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fake log: %v", err)
	}
	return string(b)
}

// wrapModes are the long-lived modes the wrap tests run in: a wrapper is used by
// a person typing at a prompt, so the one-shot -c mode has nothing to prove.
var wrapModes = []Mode{Interactive, Login}

// TestWrapOverride (WRAP-01, RBT-05, SHELL-06; D-28): in a live bash, zsh and fish,
// with the rbt add-on enabled and no wraps key, `rbt` is the wrapper function and
// the fake rbt receives exactly the words typed, through the wrapper, the core
// `run --wrap` and the rbt add-on; `rbt-ordinary` reaches the fake rbt directly;
// rbt's exit status comes back from both; and nothing runs rbt at shell start. The
// wrapper is a function although a PATH rbt exists (D-07: no PATH lookup at init).
func TestWrapOverride(t *testing.T) {
	ForEachShellModeIn(t, wrapModes, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		enableRbt(h)
		logPath := h.Path("fake.log")
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}})

		// MUST NOT run rbt, or ask the add-on anything beyond the cached manifest
		// handshake, at shell start.
		if _, err := os.Stat(logPath); !os.IsNotExist(err) {
			t.Fatalf("the fake rbt log exists after shell start (stat err = %v); init must not run rbt\ntranscript:\n%s", err, s.Transcript())
		}
		if got := s.TypeOf("rbt"); got != "function" {
			t.Fatalf("type of rbt = %q, want function (override mode, PATH rbt present)\ntranscript:\n%s", got, s.Transcript())
		}
		if got := s.TypeOf("rbt-ordinary"); got != "function" {
			t.Fatalf("type of rbt-ordinary = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}

		for _, tc := range []struct{ name, cmd, want string }{
			{"wrapper", "rbt status --all", "rbt\x00status\x00--all\x00\n"},
			{"escape hatch", "rbt-ordinary post -r 42", "rbt\x00post\x00-r\x0042\x00\n"},
		} {
			_ = os.Remove(logPath)
			if r := s.Run(tc.cmd); r.RC != 0 {
				t.Fatalf("%s: %q rc = %d, want 0\ntranscript:\n%s", tc.name, tc.cmd, r.RC, s.Transcript())
			}
			if got := fakeLog(t, logPath); got != tc.want {
				t.Errorf("%s: %q reached the fake rbt as %q, want %q\ntranscript:\n%s", tc.name, tc.cmd, got, tc.want, s.Transcript())
			}
		}

		// SHELL-06: rbt's own exit status, from the wrapper and from the escape hatch.
		h3 := NewHome(t)
		enableRbt(h3)
		s3 := Start(t, h3, sh, mode, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath, "MW_FAKE_RC=3"}})
		for _, cmd := range []string{"rbt status", "rbt-ordinary status"} {
			if r := s3.Run(cmd); r.RC != 3 {
				t.Errorf("MW_FAKE_RC=3: %q rc = %d, want 3\ntranscript:\n%s", cmd, r.RC, strings.TrimSpace(s3.Transcript()))
			}
		}
	})
}

// TestWrapSideBySide (WRAP-02; D-28): with addons.rbt.wraps.rbt.mode set to
// side-by-side, rbt is untouched (the PATH file), rbt-enhanced is the wrapper and
// no escape hatch is defined, in bash, zsh and fish.
func TestWrapSideBySide(t *testing.T) {
	ForEachShellModeIn(t, wrapModes, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		h.WriteConfig("schema: 1\naddons:\n  rbt:\n    enabled: true\n    wraps:\n      rbt:\n        mode: side-by-side\n")
		logPath := h.Path("fake.log")
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}})

		if got := s.TypeOf("rbt"); got != "file" {
			t.Fatalf("type of rbt = %q, want file (side-by-side leaves rbt untouched)\ntranscript:\n%s", got, s.Transcript())
		}
		if got := s.TypeOf("rbt-enhanced"); got != "function" {
			t.Fatalf("type of rbt-enhanced = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		if got := s.TypeOf("rbt-ordinary"); got != "" {
			t.Fatalf("type of rbt-ordinary = %q, want nothing (side-by-side defines no escape hatch)\ntranscript:\n%s", got, s.Transcript())
		}
		if r := s.Run("rbt-enhanced status"); r.RC != 0 {
			t.Fatalf("rbt-enhanced status rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if got, want := fakeLog(t, logPath), "rbt\x00status\x00\n"; got != want {
			t.Errorf("rbt-enhanced status reached the fake rbt as %q, want %q\ntranscript:\n%s", got, want, s.Transcript())
		}
	})
}

// TestWrapNames (ROADMAP SC1: both names are configurable): commands.rbt renames
// the wrapper and wraps.rbt.original renames the escape hatch, in bash, zsh and
// fish.
func TestWrapNames(t *testing.T) {
	ForEachShellModeIn(t, wrapModes, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		h.WriteConfig("schema: 1\naddons:\n  rbt:\n    enabled: true\n    commands:\n      rbt: rr\n    wraps:\n      rbt:\n        original: rbt-plain\n")
		logPath := h.Path("fake.log")
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}})

		if got := s.TypeOf("rbt"); got != "file" {
			t.Fatalf("type of rbt = %q, want file (the wrapper is renamed to rr)\ntranscript:\n%s", got, s.Transcript())
		}
		for _, name := range []string{"rr", "rbt-plain"} {
			if got := s.TypeOf(name); got != "function" {
				t.Fatalf("type of %s = %q, want function\ntranscript:\n%s", name, got, s.Transcript())
			}
		}
		if got := s.TypeOf("rbt-ordinary"); got != "" {
			t.Fatalf("type of rbt-ordinary = %q, want nothing (renamed to rbt-plain)\ntranscript:\n%s", got, s.Transcript())
		}
		for _, cmd := range []string{"rr status", "rbt-plain status"} {
			_ = os.Remove(logPath)
			if r := s.Run(cmd); r.RC != 0 {
				t.Fatalf("%q rc = %d\ntranscript:\n%s", cmd, r.RC, s.Transcript())
			}
			if got, want := fakeLog(t, logPath), "rbt\x00status\x00\n"; got != want {
				t.Errorf("%q reached the fake rbt as %q, want %q\ntranscript:\n%s", cmd, got, want, s.Transcript())
			}
		}
	})
}

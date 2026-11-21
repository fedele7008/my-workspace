package shelltest

import (
	"os"
	"strings"
	"testing"
)

// cdpathDecoy is a directory that a relative `cd work` would reach through
// CDPATH. The functions use absolute targets, so landing here is a failure.
const cdpathDecoy = "/tmp/mwcdp"

// hostilePrelude is the rc text a hostile user might have before the init line.
// The constants are written to the container verbatim (no newline or encoding
// normalization); greet carries a UTF-8 value on purpose. The aliases come BEFORE
// the init line, which is the ordering that breaks a naive `name() {` definition.
var hostilePrelude = map[Shell]string{
	Bash: "set -eu\n" +
		"CDPATH=" + cdpathDecoy + ":/\n" +
		"alias bm='echo HIJACKED-bm'\n" +
		"alias mw='echo HIJACKED-mw'\n" +
		"alias greet='echo héllo'\n",
	Zsh: "setopt ksharrays nounset errexit\n" +
		"CDPATH=" + cdpathDecoy + ":/\n" +
		"alias bm='echo HIJACKED-bm'\n" +
		"alias mw='echo HIJACKED-mw'\n" +
		"alias r='echo HIJACKED-r'\n",
	Fish: "function bm; echo HIJACKED-bm; end\n" +
		"alias mw 'echo HIJACKED-mw'\n" +
		"set -gx CDPATH " + cdpathDecoy + " /\n",
}

// cdpathOnly sets nothing but CDPATH.
var cdpathOnly = map[Shell]string{
	Bash: "CDPATH=" + cdpathDecoy + ":/\n",
	Zsh:  "CDPATH=" + cdpathDecoy + ":/\n",
	Fish: "set -gx CDPATH " + cdpathDecoy + " /\n",
}

// makeDecoy creates /tmp/mwcdp/work and removes it when the test ends.
func makeDecoy(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(cdpathDecoy+"/work", 0o755); err != nil {
		t.Fatalf("create CDPATH decoy: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(cdpathDecoy) })
}

// reinit is the documented init line, run again in the live shell.
func reinit(sh Shell) string {
	if sh == Fish {
		return "my-workspace init fish | source"
	}
	return `eval "$(my-workspace init ` + string(sh) + `)"`
}

// hostileModes are the modes in which aliases exist: they only expand in
// interactive shells (PITFALLS Pitfall 16), so a `-c` shell would pass here while
// the real shell breaks.
var hostileModes = []Mode{Interactive, Login}

// TestHostileRC: with same-named aliases, errexit/nounset/ksharrays options and a
// CDPATH decoy, every generated function still defines, is a function, works,
// lands in the absolute target and survives the init line being sourced again.
// Never issue a failing command in these sessions: under errexit a function that
// returns non-zero ends the shell by design (RESEARCH Pitfall 2).
func TestHostileRC(t *testing.T) {
	ForEachShellModeIn(t, hostileModes, func(t *testing.T, sh Shell, mode Mode) {
		makeDecoy(t)
		h := NewHome(t)
		enableExample(h)
		s := Start(t, h, sh, mode, StartOpts{RCPrelude: hostilePrelude[sh]})

		for _, name := range []string{"bm", "mw"} {
			if got := s.TypeOf(name); got != "function" {
				t.Fatalf("type of %s = %q, want function\ntranscript:\n%s", name, got, s.Transcript())
			}
		}
		r := s.Run("bm go work")
		if r.RC != 0 {
			t.Fatalf("bm go work rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if want := h.Path("work"); r.PWD != want {
			t.Fatalf("PWD after bm go work = %q, want %q (CDPATH decoy is %s/work)\ntranscript:\n%s", r.PWD, want, cdpathDecoy, s.Transcript())
		}
		if r := s.Run("mw version"); r.RC != 0 {
			t.Fatalf("mw version rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if sh == Bash {
			// The UTF-8 alias value reached the shell byte for byte.
			if r := s.Run("greet"); r.RC != 0 || !strings.Contains(s.Transcript(), "héllo") {
				t.Fatalf("alias greet did not print héllo (rc %d)\ntranscript:\n%s", r.RC, s.Transcript())
			}
		}

		// Sourcing the init line again, twice, must leave the shell alive, PATH
		// unchanged and the functions working.
		pathBefore, ok := s.Getenv("PATH")
		if !ok {
			t.Fatal("PATH is unset")
		}
		for i := 0; i < 2; i++ {
			if r := s.Run(reinit(sh)); r.RC != 0 {
				t.Fatalf("re-source %d rc = %d\ntranscript:\n%s", i+1, r.RC, s.Transcript())
			}
		}
		if pathAfter, _ := s.Getenv("PATH"); pathAfter != pathBefore {
			t.Fatalf("PATH changed by re-sourcing init:\nbefore %q\nafter  %q", pathBefore, pathAfter)
		}
		if r := s.Run(`builtin cd "$HOME"`); r.RC != 0 {
			t.Fatalf("cd home rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if r := s.Run("bm go work"); r.RC != 0 || r.PWD != h.Path("work") {
			t.Fatalf("bm go work after re-source: rc %d, PWD %q, want %q\ntranscript:\n%s", r.RC, r.PWD, h.Path("work"), s.Transcript())
		}

		if strings.Contains(s.Transcript(), "HIJACKED") {
			t.Fatalf("an alias or function from the rc ran instead of the generated function:\n%s", s.Transcript())
		}
	})
}

// TestHostileRCEmpty is the TEST-04 empty edge: no prelude at all, and a prelude
// that only sets CDPATH, both give working functions.
func TestHostileRCEmpty(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prelude map[Shell]string
	}{
		{"empty", map[Shell]string{Bash: "", Zsh: "", Fish: ""}},
		{"cdpath-only", cdpathOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ForEachShellModeIn(t, hostileModes, func(t *testing.T, sh Shell, mode Mode) {
				makeDecoy(t)
				h := NewHome(t)
				enableExample(h)
				s := Start(t, h, sh, mode, StartOpts{RCPrelude: tc.prelude[sh]})
				assertJump(t, h, s, "bm")
				if r := s.Run("mw version"); r.RC != 0 {
					t.Fatalf("mw version rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
			})
		})
	}
}

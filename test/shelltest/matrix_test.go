package shelltest

import "testing"

// TestShellMatrix runs the walking-skeleton scenario in every lane, shell and
// mode: the entry function and the example add-on function exist, `mw version`
// succeeds, and `bm go work` changes the directory and exports MW_EXAMPLE_LAST in
// the same shell process. Results are named <lane>/<shell>/<mode>.
func TestShellMatrix(t *testing.T) {
	ForEachShellMode(t, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		enableExample(h)
		s := Start(t, h, sh, mode, StartOpts{})

		if got := s.TypeOf("bm"); got != "function" {
			t.Fatalf("type of bm = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		if r := s.Run("mw version"); r.RC != 0 {
			t.Fatalf("mw version rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		r := s.RunEnv("bm go work", "MW_EXAMPLE_LAST")
		if r.RC != 0 {
			t.Fatalf("bm go work rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if want := h.Path("work"); r.PWD != want {
			t.Fatalf("PWD after bm go work = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
		}
		if v := r.Env["MW_EXAMPLE_LAST"]; v == nil || *v != "work" {
			t.Fatalf("MW_EXAMPLE_LAST = %v, want work\ntranscript:\n%s", v, s.Transcript())
		}
	})
}

// TestModeSemantics proves each mode really is what its name says, so a mode
// recipe that silently degrades to another mode (the login and non-interactive rc
// wiring is the unverified assumption A10) fails here instead of passing the
// matrix on the wrong shell.
func TestModeSemantics(t *testing.T) {
	probe := func(sh Shell, what string) string {
		switch sh {
		case Bash:
			if what == "login" {
				return "shopt -q login_shell"
			}
			return "case $- in *i*) true;; *) false;; esac"
		case Zsh:
			return "[[ -o " + what + " ]]"
		default:
			return "status is-" + what
		}
	}
	ForEachShellMode(t, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		enableExample(h)
		s := Start(t, h, sh, mode, StartOpts{})
		for _, tc := range []struct {
			what string
			want bool
		}{
			{"login", mode == Login},
			{"interactive", mode != NonInteractive},
		} {
			got := s.Run(probe(sh, tc.what)).RC == 0
			if got != tc.want {
				t.Errorf("%s shell in %s mode: %s = %v, want %v", sh, mode, tc.what, got, tc.want)
			}
		}
	})
}

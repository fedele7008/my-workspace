package shelltest

import (
	"strings"
	"testing"
)

// enableExampleNamed enables the example add-on with the given command renames
// (YAML mapping body of addons.example.commands, for example "go: r") and the
// bookmark that assertJump uses.
func enableExampleNamed(h *Home, commands string) {
	h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n    commands:\n      " + commands + "\n")
	h.WriteFile(".config/my-workspace/example.yaml", "schema: 1\nbookmarks:\n  work: "+h.Path("work")+"\n")
}

// TestNamesZshR (D-19): `r` is a zsh builtin, so with addons.example.commands.go: r
// a new zsh warns, names the config entry, defines no function r and leaves the
// user's own alias r alone. bash and fish have no such builtin: r is a function
// there and `r go work` changes the directory.
func TestNamesZshR(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		enableExampleNamed(h, "go: r")
		opts := StartOpts{}
		if sh == Zsh {
			opts.RCPrelude = "alias r='echo user-r'\n"
		}
		s := Start(t, h, sh, mode, opts)

		if sh != Zsh {
			assertJump(t, h, s, "r")
			return
		}
		tr := s.Transcript()
		if !strings.Contains(tr, `"r" is a zsh builtin`) {
			t.Fatalf("no warning that r is a zsh builtin\ntranscript:\n%s", tr)
		}
		if !strings.Contains(tr, "addons.example.commands.go") {
			t.Fatalf("the warning does not name the config entry addons.example.commands.go\ntranscript:\n%s", tr)
		}
		if got := s.TypeOf("r"); got != "alias" {
			t.Fatalf("type of r = %q, want alias (the user's alias must stay untouched)\ntranscript:\n%s", got, s.Transcript())
		}
		// bm is not defined either: the override replaced the manifest default.
		if got := s.TypeOf("bm"); got == "function" {
			t.Fatalf("bm is a function although the command was renamed to r\ntranscript:\n%s", s.Transcript())
		}
	})
}

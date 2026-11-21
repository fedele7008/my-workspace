package shelltest

import (
	"os"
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

// renamedPrelude is what a hostile rc defines under the name repo before the init
// line: an alias in bash and zsh, a function in fish.
var renamedPrelude = map[Shell]string{
	Bash: "alias repo='echo HIJACKED-repo'\n",
	Zsh:  "alias repo='echo HIJACKED-repo'\n",
	Fish: "function repo; echo HIJACKED-repo; end\n",
}

// TestRenamedAliasSurvives (SHELL-03, D-19): a renamed command whose name equals a
// user alias (bash, zsh) or user function (fish) still defines, wins over the user's
// definition and works. Aliases only expand in interactive shells, so only the
// interactive and login modes are meaningful here.
func TestRenamedAliasSurvives(t *testing.T) {
	ForEachShellModeIn(t, hostileModes, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		enableExampleNamed(h, "go: repo")
		s := Start(t, h, sh, mode, StartOpts{RCPrelude: renamedPrelude[sh]})

		if got := s.TypeOf("repo"); got != "function" {
			t.Fatalf("type of repo = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		r := s.Run("repo go work")
		if r.RC != 0 || r.PWD != h.Path("work") {
			t.Fatalf("repo go work: rc %d, PWD %q, want 0 and %q\ntranscript:\n%s", r.RC, r.PWD, h.Path("work"), s.Transcript())
		}
		if strings.Contains(s.Transcript(), "HIJACKED-repo") {
			t.Fatalf("the user's own repo ran instead of the generated function\ntranscript:\n%s", s.Transcript())
		}
	})
}

// TestPathShadowAllowed (D-07): a name equal to a PATH binary registers cleanly.
// kubectl is on PATH here (the argv-logging fake). Init prints no warning, the
// function is defined and works, and the fake's log stays empty, so neither init
// nor the function ran the PATH binary: init does no PATH scanning.
func TestPathShadowAllowed(t *testing.T) {
	ForEachShellMode(t, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		enableExampleNamed(h, "go: kubectl")
		logPath := h.Path("fake.log")
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}})

		if strings.Contains(s.Transcript(), "kubectl") {
			t.Fatalf("init mentioned kubectl although the name is valid\ntranscript:\n%s", s.Transcript())
		}
		if got := s.TypeOf("kubectl"); got != "function" {
			t.Fatalf("type of kubectl = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		r := s.Run("kubectl go work")
		if r.RC != 0 || r.PWD != h.Path("work") {
			t.Fatalf("kubectl go work: rc %d, PWD %q, want 0 and %q\ntranscript:\n%s", r.RC, r.PWD, h.Path("work"), s.Transcript())
		}
		for _, line := range strings.Split(s.Transcript(), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "my-workspace:") && strings.Contains(line, "kubectl") {
				t.Fatalf("warning line mentions kubectl: %q\ntranscript:\n%s", line, s.Transcript())
			}
		}
		if data, err := os.ReadFile(logPath); err == nil && len(data) != 0 {
			t.Fatalf("the PATH kubectl ran: fake log = %q", data)
		} else if err != nil && !os.IsNotExist(err) {
			t.Fatalf("read fake log: %v", err)
		}
	})
}

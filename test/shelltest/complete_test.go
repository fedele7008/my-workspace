package shelltest

import (
	"os"
	"strings"
	"testing"
	"time"
)

// seedCompleteHome enables the repo add-on and registers the profiles notes,
// p72 and p73, whose folders exist.
func seedCompleteHome(h *Home) {
	enableRepo(h)
	h.WriteFile(".config/my-workspace/repo.yaml", `schema: 1
profiles:
  - alias: notes
    parent: ~/work
    dir: notes
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
  - alias: p73
    parent: ~/work
    dir: prod-7.3
    project: prod
    version: "7.3"
`)
	for _, d := range []string{"notes", "prod-7.2", "prod-7.3"} {
		h.WriteFile("work/"+d+"/.keep", "")
	}
}

// TestCompleteBash (FB-03, SHELL-09, D-05, D-07): in a live bash `rj no<Tab>`
// completes the alias and Enter jumps there; `rj p<Tab><Tab>` lists both p7x
// aliases. It runs in the min lane (bash 4.4.20) and the latest one.
func TestCompleteBash(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	seedCompleteHome(h)
	s := Start(t, h, Bash, Interactive, StartOpts{})

	r := s.RunTab("rj no", "notes")
	if r.RC != 0 {
		t.Fatalf("rj no<Tab> rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	if want := h.Path("work/notes"); r.PWD != want {
		t.Fatalf("PWD after `rj no<Tab>` = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
	}

	// The prompt shows the current directory, which is now .../notes: go home so a
	// "notes" in the listing can only be a candidate.
	if r := s.Run("cd"); r.RC != 0 {
		t.Fatalf("cd rc = %d", r.RC)
	}
	listing := s.TabList("rj p", "p73")
	for _, want := range []string{"p72", "p73"} {
		if !strings.Contains(listing, want) {
			t.Errorf("`rj p<Tab><Tab>` listing lacks %q:\n%s", want, listing)
		}
	}
	if strings.Contains(listing, "notes") {
		t.Errorf("`rj p<Tab><Tab>` offered notes:\n%s", listing)
	}
}

// zshCompinit is the rc prelude of a zsh user who runs compinit before the init
// line: -u skips the insecure-directories prompt and -D the dump file.
const zshCompinit = "autoload -Uz compinit && compinit -u -D"

// completeJump checks the tracer's promise on a live shell of any kind: `rj no`
// plus Tab becomes `rj notes` and Enter jumps there.
func completeJump(t *testing.T, h *Home, s *Session) {
	t.Helper()
	r := s.RunTab("rj no", "notes")
	if r.RC != 0 {
		t.Fatalf("rj no<Tab> rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	if want := h.Path("work/notes"); r.PWD != want {
		t.Fatalf("PWD after `rj no<Tab>` = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
	}
}

// TestCompleteZsh (FB-03, SHELL-09, D-07): in a live zsh with compinit run before
// the init line, `rj no<Tab>` completes the alias and Enter jumps there, through
// the same __complete-fn protocol as bash.
func TestCompleteZsh(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	seedCompleteHome(h)
	s := Start(t, h, Zsh, Interactive, StartOpts{RCPrelude: zshCompinit})
	completeJump(t, h, s)
}

// TestCompleteFish (FB-03, SHELL-09, D-07): the same in a live fish.
func TestCompleteFish(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	seedCompleteHome(h)
	s := Start(t, h, Fish, Interactive, StartOpts{})
	completeJump(t, h, s)
}

// faultAddon writes the POSIX sh add-on my-workspace-<name> into <home>/addons: it
// answers __manifest (complete feature, one command id go with the default name
// fn), touches <home>/addons/called-<name> when it is asked to complete, then runs
// completeBody; any other verb exits 0.
func faultAddon(t *testing.T, h *Home, name, fn, completeBody string) {
	t.Helper()
	dir := h.Path("addons")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"__manifest) printf '%s\\n' '{\"protocol\":1,\"name\":\"" + name + "\",\"version\":\"1\",\"features\":[\"complete\"],\"commands\":[{\"id\":\"go\",\"default_name\":\"" + fn + "\"}]}'; exit 0;;\n" +
		"__complete) : > '" + dir + "/called-" + name + "'\n" + completeBody + "\n;;\n" +
		"esac\nexit 0\n"
	if err := os.WriteFile(dir+"/my-workspace-"+name, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// offeredNothing returns what the line editor wrote between the typed text and
// the harness's own tail ("; echo ...") after the last occurrence of typed: the
// completion's whole visible effect on the prompt line.
func offeredNothing(t *testing.T, s *Session, typed string) string {
	t.Helper()
	tr := s.Transcript()
	i := strings.LastIndex(tr, typed)
	if i < 0 {
		t.Fatalf("%q is not in the transcript:\n%s", typed, tr)
	}
	rest := tr[i+len(typed):]
	j := strings.Index(rest, "; echo")
	if j < 0 {
		t.Fatalf("no tail after %q in the transcript:\n%s", typed, tr)
	}
	return rest[:j]
}

func called(h *Home, name string) bool {
	_, err := os.Stat(h.Path("addons/called-" + name))
	return err == nil
}

// TestCompleteFault (D-09, D-10, T-03.2-24, T-03.2-26): a slow, failing or lying
// add-on never makes Tab slow or noisy. Tab comes back well inside two seconds and
// the prompt line shows nothing but what the user typed (a bell is not text), and
// an escape sequence in a candidate never reaches the terminal.
func TestCompleteFault(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	faultAddon(t, h, "slow", "sl", "sleep 5")
	faultAddon(t, h, "liar", "li", "echo 'not json'")
	faultAddon(t, h, "esc", "es", `printf '%s\n' '{"candidates":[{"value":"bad\u001b[31mred"},{"value":"good"}]}'`)
	faultAddon(t, h, "fails", "fa", "echo oops >&2; echo 'Completion ended with directive: ShellCompDirectiveError'; exit 1")
	h.WriteConfig("schema: 1\naddons:\n  slow:\n    enabled: true\n  liar:\n    enabled: true\n  esc:\n    enabled: true\n  fails:\n    enabled: true\n")
	s := Start(t, h, Bash, Interactive, StartOpts{ExtraEnv: []string{"MW_ADDON_DIR=" + h.Path("addons")}})

	for _, tc := range []struct{ addon, typed string }{
		{"slow", "sl x"}, {"liar", "li x"}, {"fails", "fa x"},
	} {
		t.Run(tc.addon, func(t *testing.T) {
			start := time.Now()
			r := s.RunTab(tc.typed, "")
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("Tab took %s, want well under a second", d)
			}
			if r.RC != 0 {
				t.Fatalf("rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if !called(h, tc.addon) {
				t.Fatalf("the add-on was never asked to complete: the test proves nothing\ntranscript:\n%s", s.Transcript())
			}
			if got := offeredNothing(t, s, tc.typed); strings.Trim(got, "\a") != "" {
				t.Errorf("Tab wrote %q onto the prompt line, want nothing", got)
			}
		})
	}
	if tr := s.Transcript(); strings.Contains(tr, "Completion") || strings.Contains(tr, "oops") {
		t.Errorf("the transcript holds text of a failed add-on:\n%s", tr)
	}

	t.Run("a hostile candidate is dropped and a good one still completes", func(t *testing.T) {
		r := s.RunTab("es ", "good")
		if r.RC != 0 {
			t.Fatalf("rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if !called(h, "esc") {
			t.Fatal("the add-on was never asked to complete")
		}
		if tr := s.Transcript(); strings.ContainsRune(tr, 0x1b) || strings.Contains(tr, "red") {
			t.Errorf("the escape candidate reached the terminal:\n%q", tr)
		}
	})
}

// TestCompleteLive (D-07): the completer asks the core on every Tab, so turning an
// add-on off is felt in a shell that is already open, with no new shell.
func TestCompleteLive(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	seedCompleteHome(h)
	s := Start(t, h, Bash, Interactive, StartOpts{})

	if r := s.RunTab("rj no", "notes"); r.RC != 0 || r.PWD != h.Path("work/notes") {
		t.Fatalf("before disabling: rc = %d, PWD = %q\ntranscript:\n%s", r.RC, r.PWD, s.Transcript())
	}
	if r := s.Run("cd"); r.RC != 0 {
		t.Fatalf("cd rc = %d", r.RC)
	}
	if r := s.Run("my-workspace addons disable repo"); r.RC != 0 {
		t.Fatalf("addons disable rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
	}

	r := s.RunTab("rj no", "")
	if got := offeredNothing(t, s, "rj no"); strings.Trim(got, "\a") != "" {
		t.Errorf("Tab after disabling still wrote %q onto the line", got)
	}
	if r.RC == 0 || r.PWD != h.Dir {
		t.Errorf("rc = %d, PWD = %q: the line must not have jumped (the add-on is off)\ntranscript:\n%s", r.RC, r.PWD, s.Transcript())
	}
}

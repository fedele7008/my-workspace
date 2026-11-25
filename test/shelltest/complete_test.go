package shelltest

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

// zshBare keeps zsh from reading the system-wide zshrc, which on Ubuntu runs
// compinit for every user (the fish31 lane is Ubuntu 20.04): the tests that need a
// zsh without compdef at init time would otherwise depend on the distribution.
func zshBare(h *Home) { h.WriteFile("z/.zshenv", "setopt no_global_rcs\n") }

// startComplete starts an Interactive session of sh with the completion home and
// whatever opts the test needs; zsh gets compinit before init unless opts say
// otherwise.
func startComplete(t *testing.T, h *Home, sh Shell, o StartOpts) *Session {
	t.Helper()
	if sh == Zsh && o.RCPrelude == "" && o.RCPostlude == "" {
		o.RCPrelude = zshCompinit
	}
	return Start(t, h, sh, Interactive, o)
}

// ansiSeq matches a CSI escape sequence (colours, cursor moves) in a transcript.
var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// TestCompleteDescriptions (FB-03, D-08): zsh and fish list the candidates with
// the profile's project, version and abbreviated path next to each alias. bash
// shows bare candidates, which TestCompleteBash keeps asserting.
func TestCompleteDescriptions(t *testing.T) {
	RequireContainer(t)
	for _, sh := range []Shell{Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			seedCompleteHome(h)
			s := startComplete(t, h, sh, StartOpts{})
			var listing string
			if sh == Fish {
				// fish draws its pager only on a terminal that can move the cursor, and
				// the harness's TERM=dumb shows none (any other TERM stops the harness
				// from reading fish's output at all). `complete -C` prints what Tab
				// would offer, descriptions included, from the same registered
				// completion (RESEARCH A4: it works in an interactive session).
				from := len(s.Transcript())
				if r := s.Run("complete -C 'rj p'"); r.RC != 0 {
					t.Fatalf("complete -C rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				listing = s.Transcript()[from:]
			} else {
				listing = s.TabList("rj p", "p73")
			}
			// The terminal lays the listing out in columns, with colours: compare
			// the words only.
			flat := strings.Join(strings.Fields(ansiSeq.ReplaceAllString(listing, "")), " ")
			for _, want := range []string{"p72", "p73", "prod 7.2 ~/work/prod-7.2", "prod 7.3 ~/work/prod-7.3"} {
				if !strings.Contains(flat, want) {
					t.Errorf("`rj p<Tab><Tab>` listing lacks %q:\n%s", want, listing)
				}
			}
			if strings.Contains(flat, "notes") {
				t.Errorf("`rj p<Tab><Tab>` offered notes:\n%s", listing)
			}
		})
	}
}

// TestCompleteZshCompinitOrder (SHELL-09, Pitfall 3): the user's rc may run
// compinit before the init line or after it. With compinit after, compdef does
// not exist while init runs, so the registration waits for a one-shot precmd hook;
// either way the first prompt completes `rj no` to notes.
func TestCompleteZshCompinitOrder(t *testing.T) {
	RequireContainer(t)
	for _, tc := range []struct {
		name string
		opts StartOpts
	}{
		{"before", StartOpts{RCPrelude: zshCompinit}},
		// The prelude proves the premise: compdef must not exist yet while init runs.
		{"after", StartOpts{RCPrelude: "(( $+functions[compdef] )) && print -r MW_COMPDEF_EARLY", RCPostlude: zshCompinit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHome(t)
			seedCompleteHome(h)
			zshBare(h)
			s := Start(t, h, Zsh, Interactive, tc.opts)
			if tr := s.Transcript(); strings.Contains(tr, "MW_COMPDEF_EARLY") {
				t.Fatalf("compdef already existed when init ran: the case proves nothing\ntranscript:\n%s", tr)
			}
			if r := s.Run(`[[ ${_comps[rj]} == __mw_c_rj ]]`); r.RC != 0 {
				t.Fatalf("rj is not registered with the completion system (rc %d)\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r := s.Run(`(( ${precmd_functions[(I)__mw_complete_late]:-0} == 0 ))`); r.RC != 0 {
				t.Errorf("the one-shot precmd hook is still installed after the first prompt (rc %d)", r.RC)
			}
			completeJump(t, h, s)
		})
	}
}

// TestCompleteResource (SHELL-07): an rc that sources init twice leaves exactly one
// completion per function in every shell, and Tab still completes.
func TestCompleteResource(t *testing.T) {
	RequireContainer(t)
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			seedCompleteHome(h)
			o := StartOpts{RCPostlude: initLine(sh)}
			if sh == Zsh {
				zshBare(h)
				o.RCPrelude = zshCompinit
			}
			s := Start(t, h, sh, Interactive, o)
			var one string
			switch sh {
			case Bash:
				one = `test "$(complete -p rj | wc -l)" -eq 1`
			case Zsh:
				// Registered once however often compdef ran, and no hook is left over.
				one = `local -a __h; __h=(${(M)precmd_functions:#__mw_complete_late}); [[ ${_comps[rj]} == __mw_c_rj && $#__h -le 1 ]]`
			case Fish:
				// `complete -c rj` lists nothing in fish 3.1 and the listing format differs
				// between versions (`-c rj` in 3.1, bare `rj` in 4.x): filter the whole list.
				one = `test (complete | string match -r -- ' rj -a .\(__mw_c_rj\)' | count) -eq 1`
			}
			if r := s.Run(one); r.RC != 0 {
				t.Fatalf("after sourcing init twice there is not exactly one completion of rj (rc %d)\ntranscript:\n%s", r.RC, s.Transcript())
			}
			completeJump(t, h, s)
		})
	}

	// With compdef missing at init time and never defined, the hook is added once
	// however often init is sourced, and it stays (it waits for a compinit that never
	// comes).
	t.Run("zsh hook added once", func(t *testing.T) {
		h := NewHome(t)
		seedCompleteHome(h)
		zshBare(h)
		s := Start(t, h, Zsh, Interactive, StartOpts{RCPostlude: initLine(Zsh) + "\n" + initLine(Zsh)})
		if r := s.Run(`local -a __h; __h=(${(M)precmd_functions:#__mw_complete_late}); (( $#__h == 1 ))`); r.RC != 0 {
			t.Fatalf("__mw_complete_late is not in precmd_functions exactly once (rc %d)\ntranscript:\n%s", r.RC, s.Transcript())
		}
	})
}

// TestCompleteNoCompinit (D-09, Pitfall 3): a zsh user without any compinit gets a
// clean shell: no error output, plain commands and the jump function work, and
// completion is simply absent.
func TestCompleteNoCompinit(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	seedCompleteHome(h)
	zshBare(h)
	s := Start(t, h, Zsh, Interactive, StartOpts{})
	noisy := func(tr string) {
		t.Helper()
		for _, bad := range []string{"compdef", "command not found", "not found", "__mw_", "no such", "parse error"} {
			if strings.Contains(strings.ToLower(tr), bad) {
				t.Errorf("the transcript holds %q, a sign of noise on the prompt:\n%s", bad, tr)
			}
		}
	}
	// What the shell printed while the rc ran, before any command of the test.
	noisy(s.Transcript())
	if r := s.Run("(( ! $+functions[compdef] ))"); r.RC != 0 {
		t.Fatalf("compdef exists in this zsh: the case proves nothing (rc %d)", r.RC)
	}
	// Judge only what the shell prints from here on: the transcript so far holds the
	// echo of the premise check above, which names compdef itself.
	from := len(s.Transcript())
	if r := s.Run("true"); r.RC != 0 {
		t.Fatalf("true rc = %d", r.RC)
	}
	if r := s.Run("rj notes"); r.RC != 0 || r.PWD != h.Path("work/notes") {
		t.Fatalf("rj notes: rc = %d, PWD = %q\ntranscript:\n%s", r.RC, r.PWD, s.Transcript())
	}
	noisy(s.Transcript()[from:])
}

// TestCompleteNoSpace (RESEARCH A1, A3): a candidate that ends in a slash with the
// add-on's no_space set leaves the cursor right behind it, in zsh (compadd with an empty suffix) and in
// fish (no space after a trailing slash).
func TestCompleteNoSpace(t *testing.T) {
	RequireContainer(t)
	for _, sh := range []Shell{Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			faultAddon(t, h, "slash", "ns", `printf '%s\n' '{"candidates":[{"value":"sub/"}],"no_space":true}'`)
			h.WriteConfig("schema: 1\naddons:\n  slash:\n    enabled: true\n")
			o := StartOpts{ExtraEnv: []string{"MW_ADDON_DIR=" + h.Path("addons")}}
			if sh == Zsh {
				o.RCPrelude = zshCompinit
			}
			s := Start(t, h, sh, Interactive, o)
			s.RunTab("ns ", "sub/")
			if got := offeredNothing(t, s, "ns "); strings.Trim(got, "\a") != "sub/" {
				t.Errorf("the line after Tab reads %q behind the typed text, want %q (no space after the slash)", got, "sub/")
			}
		})
	}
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

// listCandidates returns what Tab offers for typed, as one flat string of words.
// bash and zsh list them on a second Tab (TabList waits for waitFor, which must
// show up in the listing). fish draws its pager only on a terminal that can move
// the cursor and the harness's TERM=dumb shows none, so there `complete -C` prints
// what Tab would offer from the same registered completion.
func listCandidates(t *testing.T, s *Session, sh Shell, typed, waitFor string) string {
	t.Helper()
	var listing string
	if sh == Fish {
		from := len(s.Transcript())
		if r := s.Run("complete -C '" + typed + "'"); r.RC != 0 {
			t.Fatalf("complete -C rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		listing = s.Transcript()[from:]
	} else {
		listing = s.TabList(typed, waitFor)
	}
	return strings.Join(strings.Fields(ansiSeq.ReplaceAllString(listing, "")), " ")
}

// TestCompleteSubfolder (FB-03, D-06): `rj p72/<Tab>` completes one folder level of
// the repository per Tab like cd: a partial name completes to `p72/src/` with the
// cursor right behind the slash, the next Tab goes one level down, Enter jumps
// there, hidden folders appear only once the user types a dot. In bash, zsh and
// fish.
func TestCompleteSubfolder(t *testing.T) {
	RequireContainer(t)
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			seedCompleteHome(h)
			for _, d := range []string{"src/main", "docs", ".hidden"} {
				h.WriteFile("work/prod-7.2/"+d+"/.keep", "")
			}
			s := startComplete(t, h, sh, StartOpts{})

			r := s.RunTab("rj p72/s", "p72/src/")
			if want := h.Path("work/prod-7.2/src"); r.RC != 0 || r.PWD != want {
				t.Fatalf("rj p72/s<Tab>: rc = %d, PWD = %q, want %q\ntranscript:\n%s", r.RC, r.PWD, want, s.Transcript())
			}
			r = s.RunTab("rj p72/src/m", "p72/src/main/")
			if want := h.Path("work/prod-7.2/src/main"); r.RC != 0 || r.PWD != want {
				t.Fatalf("rj p72/src/m<Tab>: rc = %d, PWD = %q, want %q\ntranscript:\n%s", r.RC, r.PWD, want, s.Transcript())
			}
			if r := s.Run("cd"); r.RC != 0 {
				t.Fatalf("cd rc = %d", r.RC)
			}

			flat := listCandidates(t, s, sh, "rj p72/", "docs")
			for _, want := range []string{"docs", "src"} {
				if !strings.Contains(flat, want) {
					t.Errorf("`rj p72/<Tab><Tab>` lacks %q:\n%s", want, flat)
				}
			}
			if strings.Contains(flat, ".hidden") {
				t.Errorf("`rj p72/<Tab><Tab>` offered a hidden folder before a dot was typed:\n%s", flat)
			}
			if flat := listCandidates(t, s, sh, "rj p72/.", ".hidden"); !strings.Contains(flat, ".hidden") {
				t.Errorf("`rj p72/.<Tab>` lacks .hidden:\n%s", flat)
			}
		})
	}
}

// TestCompleteRepo (FB-03, D-05, D-08): Tab on the repo command knows its
// sub-commands, their flags with the help lines, the profile targets of edit and rm,
// the fixed values of --ref-type and the folders of the DIR values, in every shell.
// zsh and fish show the descriptions next to the candidates. `rm` is never run:
// it would delete a profile, so the lines are only listed.
func TestCompleteRepo(t *testing.T) {
	RequireContainer(t)
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			seedCompleteHome(h)
			s := startComplete(t, h, sh, StartOpts{})
			has := func(flat string, line string, wants ...string) {
				t.Helper()
				for _, w := range wants {
					if !strings.Contains(flat, w) {
						t.Errorf("`%s` lacks %q:\n%s", line, w, flat)
					}
				}
			}

			flat := listCandidates(t, s, sh, "repo ed", "edit")
			has(flat, "repo ed<Tab>", "edit")
			flat = listCandidates(t, s, sh, "repo rm no", "notes")
			has(flat, "repo rm no<Tab>", "notes")
			if strings.Contains(flat, "p72") {
				t.Errorf("`repo rm no<Tab>` offered p72:\n%s", flat)
			}
			flat = listCandidates(t, s, sh, "repo edit p7", "p73")
			has(flat, "repo edit p7<Tab>", "p72", "p73")
			flat = listCandidates(t, s, sh, "repo clone --re", "--ref")
			has(flat, "repo clone --re<Tab>", "--ref")

			flat = listCandidates(t, s, sh, "repo add --ref", "--ref-type")
			has(flat, "repo add --ref<Tab>", "--ref", "--ref-type")
			flat = listCandidates(t, s, sh, "repo add --ref-type ", "commit")
			has(flat, "repo add --ref-type <Tab>", "branch", "tag", "commit")

			if sh != Bash {
				// D-08: bash shows bare candidates, zsh and fish the help lines.
				flat = listCandidates(t, s, sh, "repo add --ref", "--ref-type")
				has(flat, "repo add --ref<Tab>", "branch, tag or commit")
				flat = listCandidates(t, s, sh, "repo l", "list")
				has(flat, "repo l<Tab>", "ls", "list", "list every profile")
			}

			// DIR values: one folder level per Tab; the typed ~ stays a ~, so the
			// shell still expands it when the line runs.
			flat = listCandidates(t, s, sh, "repo scan ~/wo", "work/")
			has(flat, "repo scan ~/wo<Tab>", "work/")
			if strings.Contains(flat, `\~`) {
				t.Errorf("the completed ~ was escaped, the shell would not expand it:\n%s", flat)
			}
			// Running the completed line proves the tilde was kept: scan fails on a
			// folder named "~" or "\~", and succeeds on the home's work folder.
			if r := s.RunTab("repo scan ~/wo", "work/"); r.RC != 0 {
				t.Errorf("repo scan ~/wo<Tab> then Enter: rc = %d (the completed word must keep its ~)\ntranscript:\n%s", r.RC, s.Transcript())
			}
			flat = listCandidates(t, s, sh, "repo add --path ~/work/prod-7.", "prod-7.3")
			has(flat, "repo add --path ~/work/prod-7.<Tab>", "prod-7.2", "prod-7.3")
		})
	}
}

// TestCompleteHostile (FB-03, T-03.2-51): the folders of a cloned repository can be
// named anything. A name with a space, a quote, a double quote or a command
// substitution completes to a word the shell reads back as exactly that name, and
// running the completed line enters the folder and creates no file: completion is
// data, never code. In bash, zsh and fish.
func TestCompleteHostile(t *testing.T) {
	RequireContainer(t)
	names := []struct {
		typed, wait, dir string
	}{
		{"rj p72/a", "b/", "a b"},
		{"rj p72/i", "s/", "it's"},
		// A bare $ would start parameter completion in zsh and fish, as it should; a
		// typed backslash makes it the literal character.
		{`rj p72/\$`, "PWNED", "$(touch PWNED)"},
		{"rj p72/x", "y/", `x"y`},
	}
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			seedCompleteHome(h)
			for _, n := range names {
				h.WriteFile("work/prod-7.2/"+n.dir+"/.keep", "")
			}
			s := startComplete(t, h, sh, StartOpts{})
			for _, n := range names {
				r := s.RunTab(n.typed, n.wait)
				want := h.Path("work/prod-7.2/" + n.dir)
				if r.RC != 0 || r.PWD != want {
					t.Errorf("%s<Tab> then Enter: rc = %d, PWD = %q, want %q\ntranscript:\n%s", n.typed, r.RC, r.PWD, want, s.Transcript())
				}
			}
			// The only thing named PWNED may be the folder's own pieces: a file of that
			// name anywhere under the home means the name ran as code.
			_ = filepath.WalkDir(h.Dir, func(path string, d fs.DirEntry, err error) error {
				if err == nil && d.Name() == "PWNED" {
					t.Errorf("completion created %s: a folder name was run as code", path)
				}
				return nil
			})
			if _, err := os.Stat(h.Path("work/prod-7.2/$(touch PWNED)")); err != nil {
				t.Errorf("the hostile folder is gone: %v", err)
			}
		})
	}
}

// completeEntryShells are the shells whose entry function is checked.
var completeEntryShells = []Shell{Bash, Zsh, Fish}

// TestCompleteEntry (FB-03, SHELL-09, D-05): the entry function completes the
// core's own commands through cobra's `__complete`. The example add-on sits in the
// add-on directory without being enabled and repo is enabled, so the add-on names
// that `addons enable` offers show what Tab may find without running anything. The
// directory holds just those two (links to the lane's binaries): fish draws no
// pager on the harness's TERM=dumb, so the test needs exactly one candidate, and
// every add-on the lane image gains later (rbt, kube, env) would otherwise be a
// second one.
// The file-fallback subtest checks that a command taking a file falls back to the
// shell's own file completion and that --work-root asks for folders only.
func TestCompleteEntry(t *testing.T) {
	RequireContainer(t)
	for _, sh := range completeEntryShells {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			enableRepo(h)
			dir := h.Path("addons")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"my-workspace-example", "my-workspace-repo"} {
				if err := os.Symlink("/opt/mw/addons/"+name, filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			s := startComplete(t, h, sh, StartOpts{ExtraEnv: []string{"MW_ADDON_DIR=" + dir}})

			// A unique prefix completes and Enter runs the command.
			r := s.RunTab("mw ad", "addons")
			if r.RC != 0 {
				t.Fatalf("`mw ad<Tab>` then Enter: rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}

			// Only a discovered add-on that is not enabled is offered to enable.
			listing := s.TabList("mw addons enable ", "example")
			if !strings.Contains(listing, "example") {
				t.Errorf("`mw addons enable <Tab>` does not offer example:\n%s", listing)
			}
			if strings.Contains(listing, "repo") {
				t.Errorf("`mw addons enable <Tab>` offers the enabled add-on repo:\n%s", listing)
			}

			t.Run("file-fallback", func(t *testing.T) {
				h.WriteFile("ws.mwbundle", "x")
				h.WriteFile("wfile.txt", "x")
				listing := s.TabList("mw import ws", "ws.mwbundle")
				if !strings.Contains(listing, "ws.mwbundle") {
					t.Errorf("`mw import ws<Tab>` does not complete the file:\n%s", listing)
				}
				// A folder-only value: the work folder, not the plain file next to it.
				listing = s.TabList("mw import --work-root w", "work/")
				if !strings.Contains(listing, "work/") || strings.Contains(listing, "wfile.txt") {
					t.Errorf("`mw import --work-root w<Tab>` must offer folders only:\n%s", listing)
				}
				// A command without a file argument offers none: Tab leaves the line as typed
				// (Enter then runs it and doctor refuses the stray argument).
				s.RunTab("mw doctor w", "")
				if got := offeredNothing(t, s, "mw doctor w"); strings.Trim(got, "\a") != "" {
					t.Errorf("`mw doctor w<Tab>` wrote %q onto the line, want nothing", got)
				}
			})
		})
	}
}

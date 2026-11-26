package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// cloneFixture clones release/7.2 of the fixture remote into ~/work/prod-7.2
// with the lane's real git, so `repo add` and the forms have a real checkout to
// read.
func cloneFixture(t *testing.T, h *Home) string {
	t.Helper()
	remote := makeRemote(t, h)
	dest := h.Path("work/prod-7.2")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := gitIn(h.Dir, h.Env(), "clone", "-q", "-b", "release/7.2", "--", remote, dest); err != nil {
		t.Fatalf("clone fixture: %v", err)
	}
	return dest
}

// fullScreenCmd wraps cmdline so it runs with TERM=xterm-256color, which makes huh
// draw its full-screen form (the harness default TERM=dumb is its line mode), for
// that one command only. The session itself keeps TERM=dumb: fish 4 asks a
// terminal that is not dumb for its capabilities at startup and waits for an
// answer a pty harness never sends, so a session started with xterm TERM would
// stall in the latest lane before its first command.
func fullScreenCmd(sh Shell, cmdline string) string {
	if sh == Fish {
		return "begin; set -lx TERM xterm-256color; " + cmdline + "; end"
	}
	return "TERM=xterm-256color " + cmdline
}

// wantYAML fails the test for every fragment repo.yaml lacks.
func wantYAML(t *testing.T, h *Home, fragments ...string) {
	t.Helper()
	yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml"))
	for _, w := range fragments {
		if !strings.Contains(yaml, w) {
			t.Errorf("repo.yaml lacks %q:\n%s", w, yaml)
		}
	}
}

// TestRepoAddForm (REPO-03, D-03, D-13): `repo add` with no flags inside a clone
// opens the full-screen form on the terminal, prefilled from the checkout; an
// alias and one Enter register the profile (Enter submits from the first field
// when every field is valid) and `rj p72` jumps to it. The harness default
// TERM=dumb is huh's line mode, which has no D-13 keys, so the session sets
// TERM=xterm-256color; line mode has its own proof in TestRepoFormTypeAhead.
func TestRepoAddForm(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			dest := cloneFixture(t, h)
			s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{"TERM=xterm-256color"}})

			if r := s.Run("cd ~/work/prod-7.2"); r.RC != 0 || r.PWD != dest {
				t.Fatalf("cd rc = %d, PWD = %q\ntranscript:\n%s", r.RC, r.PWD, s.Transcript())
			}
			r := s.RunKeys("repo add", Key{"Alias", "p72\r"})
			if r.RC != 0 {
				t.Fatalf("repo add rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r := s.Run("cd /"); r.RC != 0 {
				t.Fatalf("cd / rc = %d", r.RC)
			}
			r = s.Run("rj p72")
			if r.RC != 0 || r.PWD != dest {
				t.Fatalf("rj p72 rc = %d, PWD = %q, want %q\ntranscript:\n%s", r.RC, r.PWD, dest, s.Transcript())
			}
			wantYAML(t, h, "alias: p72", "project: prod", `version: "7.2"`, "ref: release/7.2", "ref_type: branch")
		})
	}
}

// TestRepoAddInfer (D-17): with flags, every field that was not given comes from
// the checkout, so `repo add --alias p72` inside the clone is a complete profile.
func TestRepoAddInfer(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			cloneFixture(t, h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			if r := s.Run("cd ~/work/prod-7.2"); r.RC != 0 {
				t.Fatalf("cd rc = %d", r.RC)
			}
			r := s.Run("repo add --alias p72")
			if r.RC != 0 {
				t.Fatalf("repo add --alias rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			wantYAML(t, h, "alias: p72", "project: prod", `version: "7.2"`, "ref: release/7.2", "ref_type: branch")
		})
	}
}

// seedEditHome registers p72 (with a hand comment and an unknown key) over a
// stand-in clone directory; edit never reads the checkout.
func seedEditHome(h *Home) {
	enableRepo(h)
	h.WriteFile(".config/my-workspace/repo.yaml", `schema: 1
profiles:
  # production, kept by hand
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
    remote: git@example.com:team/prod.git
    ref: release/7.2
    ref_type: branch
    notes: keep me
`)
	h.WriteFile("work/prod-7.2/.git/HEAD", "ref: refs/heads/release/7.2\n")
}

// TestRepoEditForm (REPO-07, D-03, D-13): `repo edit p72` with no flags opens
// the full-screen form prefilled with the stored values. Ctrl-N and Ctrl-J move
// down to Version, the prefilled 7.2 is cleared and 7.20 typed, and one Enter
// submits from that field: only Version changes, written as a string, and every
// comment and other value survives. The D-13 keys exist only in the full-screen
// form (the harness default TERM=dumb is huh's line mode, which has none), so the
// session sets TERM=xterm-256color. Every field title is on screen from the first
// frame, so a wait for a later title would not prove that focus moved: each key
// waits for the redraw the previous one caused instead.
func TestRepoEditForm(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedEditHome(h)
			s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{"TERM=xterm-256color"}})

			// The first wait is for the last title of the first frame, so the next
			// two match only the redraws the movements cause (a changed line is
			// redrawn, an unchanged one is not). The edit and Enter go out in one
			// write: they all reach the focused Version field in order.
			r := s.RunKeys("repo edit p72",
				Key{"Ref type", "\x0e"}, // Ctrl-N: Alias to Project
				Key{"Project", "\n"},    // Ctrl-J: Project to Version
				Key{"Version", "\x05\x157.20\r"})
			if r.RC != 0 {
				t.Fatalf("repo edit rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			wantYAML(t, h, `version: "7.20"`, "# production, kept by hand", "notes: keep me",
				"alias: p72", "project: prod", "ref: release/7.2", "ref_type: branch",
				"remote: git@example.com:team/prod.git")
			if y := readFile(t, h.Path(".config/my-workspace/repo.yaml")); strings.Contains(y, `"7.2"`) {
				t.Errorf("the old version is still in repo.yaml:\n%s", y)
			}
		})
	}
}

// TestRepoEditFormFolder (Q414-EDITPATH): the last field of the edit form is the
// checkout's folder. The old folder is a stand-in; work/prod-new is the clone it
// was renamed to. Ctrl-N six times reaches Folder, Ctrl-E and Ctrl-U clear the
// prefilled ~/work/prod-7.2, the new path is typed and one Enter saves: parent and
// dir follow, every other value and comment stays.
func TestRepoEditFormFolder(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedEditHome(h)
			h.WriteFile("work/prod-new/.git/HEAD", "ref: refs/heads/release/7.2\n")
			s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{"TERM=xterm-256color"}})

			r := s.RunKeys("repo edit p72",
				Key{"Folder", "\x0e\x0e\x0e\x0e\x0e\x0e\x05\x15~/work/prod-new\r"})
			if r.RC != 0 {
				t.Fatalf("repo edit rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			wantYAML(t, h, "dir: prod-new", "parent: ~/work", "alias: p72", "notes: keep me",
				"# production, kept by hand", "project: prod", "ref: release/7.2")
			if y := readFile(t, h.Path(".config/my-workspace/repo.yaml")); strings.Contains(y, "prod-7.2") {
				t.Errorf("the old folder is still in repo.yaml:\n%s", y)
			}
		})
	}
}

// TestRepoEditFormKeys (D-13): Ctrl-N three times reaches Remote URL, Ctrl-A puts
// the cursor at the start of its text, and Ctrl-K moves up to Version instead of
// deleting the text (a kill-line there would empty the remote). One Enter then
// submits: the stored remote and version are unchanged. The keys go out in one
// write; the form handles a move before it reads the next key.
func TestRepoEditFormKeys(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedEditHome(h)
			s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{"TERM=xterm-256color"}})

			r := s.RunKeys("repo edit p72", Key{"Alias", "\x0e\x0e\x0e\x01\x0b\r"})
			if r.RC != 0 {
				t.Fatalf("repo edit rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			wantYAML(t, h, "remote: git@example.com:team/prod.git", `version: "7.2"`,
				"alias: p72", "project: prod", "ref: release/7.2", "notes: keep me")
		})
	}
}

// TestRepoEditEditor (D-03 --editor): `repo edit p72 --editor` runs $VISUAL on
// the entry and stores what the editor saved.
func TestRepoEditEditor(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedEditHome(h)
			h.WriteFile("bin/ed.sh", "for f; do :; done\n"+
				"sed 's/^version:.*/version: \"7.30\"/' \"$f\" > \"$f.new\" && cat \"$f.new\" > \"$f\" && rm \"$f.new\"\n")
			s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{"VISUAL=sh " + h.Path("bin/ed.sh")}})

			r := s.Run("repo edit p72 --editor")
			if r.RC != 0 {
				t.Fatalf("repo edit --editor rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			wantYAML(t, h, `version: "7.30"`, "# production, kept by hand", "notes: keep me")
		})
	}
}

// TestRepoAddFormCancel (T-02-38): Ctrl-C at the first prompt writes nothing and
// exits 130.
func TestRepoAddFormCancel(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			cloneFixture(t, h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			if r := s.Run("cd ~/work/prod-7.2"); r.RC != 0 {
				t.Fatalf("cd rc = %d", r.RC)
			}
			r := s.RunKeys("repo add", Key{"Alias", "\x03"})
			if r.RC != 130 {
				t.Fatalf("repo add after Ctrl-C rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if _, err := os.Stat(h.Path(".config/my-workspace/repo.yaml")); err == nil {
				t.Errorf("a cancelled form created repo.yaml:\n%s", readFile(t, h.Path(".config/my-workspace/repo.yaml")))
			}
		})
	}
}

// TestRepoCloneForm (D-15, REPO-02, D-13): a remote whose project cannot be
// inferred (its path ends in `/.git`) makes `repo clone` ask for Alias, Project
// and Version in the full-screen form (TERM=xterm-256color; line mode has no
// D-13 keys), then clone into the directory built from the answers. Ctrl-N moves
// from Alias to Project, the project is typed and one Enter submits from there.
func TestRepoCloneForm(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			if err := buildRemote(h.Path("remotes/x/.git"), h.Env()); err != nil {
				t.Fatalf("build git fixture: %v", err)
			}
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys(fullScreenCmd(sh, "repo clone ~/remotes/x/.git release/7.2"),
				Key{"Alias", "\x0eprodx\r"})
			if r.RC != 0 {
				t.Fatalf("repo clone rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if want := h.Path("work/prodx-7.2"); r.PWD != want {
				t.Fatalf("PWD after repo clone = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
			wantYAML(t, h, "project: prodx", `version: "7.2"`, "dir: prodx-7.2", "ref: release/7.2")
		})
	}
}

// TestRepoScanSelect (D-21, REPO-04): on a terminal and without --yes, `repo scan`
// prints the table and a multi-select of the new clones, all pre-selected.
// Toggling the first option (detached, first in walk order) off and confirming
// registers every other new clone and leaves that one out.
func TestRepoScanSelect(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			remote := makeRemote(t, h)
			if err := buildScanTree(remote, h.Path("work"), h.Env()); err != nil {
				t.Fatalf("build scan tree: %v", err)
			}
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys("repo scan ~/work",
				Key{"Register these clones?", ""},
				Key{"Enter a number", "1\r"},
				Key{"Enter a number", "0\r"})
			if r.RC != 0 {
				t.Fatalf("repo scan rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml"))
			if strings.Contains(yaml, "dir: detached") {
				t.Errorf("the deselected clone was registered:\n%s", yaml)
			}
			for _, w := range []string{"dir: prod-7.2", "dir: tagged"} {
				if !strings.Contains(yaml, w) {
					t.Errorf("repo.yaml lacks %q:\n%s", w, yaml)
				}
			}
		})
	}
}

// TestRepoScanSelectCancel (T-02-38): Ctrl-C in the selection registers nothing
// and exits 130.
func TestRepoScanSelectCancel(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			remote := makeRemote(t, h)
			if err := buildScanTree(remote, h.Path("work"), h.Env()); err != nil {
				t.Fatalf("build scan tree: %v", err)
			}
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys("repo scan ~/work", Key{"Enter a number", "\x03"})
			if r.RC != 130 {
				t.Fatalf("repo scan after Ctrl-C rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if _, err := os.Stat(h.Path(".config/my-workspace/repo.yaml")); err == nil {
				t.Errorf("a cancelled selection created repo.yaml:\n%s", readFile(t, h.Path(".config/my-workspace/repo.yaml")))
			}
		})
	}
}

// TestRepoScanSelectFullScreen (UAT G-02-2, D-21): on a full-screen terminal the
// multi-select shows every clone the user is asked to approve. The last option in
// walk order (tagged) is waited for before Enter, so a viewport one row short
// (huh v2.0.3 sized it options minus title lines) times out instead of passing.
// A Ctrl-Z typed before Enter is ignored (UAT G-02-1): the form stays open and
// Enter still submits. The footer is formrun's checklist hint (D-03), not huh's.
func TestRepoScanSelectFullScreen(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			remote := makeRemote(t, h)
			if err := buildScanTree(remote, h.Path("work"), h.Env()); err != nil {
				t.Fatalf("build scan tree: %v", err)
			}
			s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{"TERM=xterm-256color"}})

			before := len(s.Transcript())
			r := s.RunKeys(`repo scan ~/work > "$MW_OUT/scan.out"`,
				Key{WaitFor: "Register these clones?", Send: ""},
				Key{WaitFor: "~/work/tagged", Send: "\x1a\r"})
			if r.RC != 0 {
				t.Fatalf("repo scan rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			drawn := s.Transcript()[before:]
			if i := strings.Index(drawn, "Register these clones?"); i >= 0 {
				drawn = drawn[i:]
			} else {
				t.Fatalf("the form was never drawn:\n%s", drawn)
			}
			for _, w := range []string{"~/work/detached", "~/work/prod/7.10", "~/work/prod-7.2", "~/work/tagged"} {
				if !strings.Contains(drawn, w) {
					t.Errorf("the multi-select never drew %q:\n%s", w, drawn)
				}
			}
			// The footer names the keys that act (D-03): huh's own would say
			// "/ filter" and "enter confirm".
			plain := strings.Join(strings.Fields(ansi.Strip(drawn)), " ")
			for _, w := range []string{"space pick", "ctrl+a all/none", "enter register", "esc cancel"} {
				if !strings.Contains(plain, w) {
					t.Errorf("the checklist footer lacks %q:\n%s", w, plain)
				}
			}
			for _, w := range []string{"/ filter", "enter confirm"} {
				if strings.Contains(plain, w) {
					t.Errorf("the checklist footer still shows huh's %q:\n%s", w, plain)
				}
			}
			wantYAML(t, h, "dir: detached", "dir: prod-7.2", "dir: tagged", "7.10")
			if out := readFile(t, h.Path("out/scan.out")); out != "" {
				t.Errorf("the form wrote to stdout: %q", out)
			}
		})
	}
}

// TestRepoFormCtrlZLineMode (UAT G-02-1, forms half, line mode): the harness's
// TERM=dumb puts huh in its line mode on a cooked terminal, where Ctrl-Z is the
// kernel's suspend key for the whole job. Before the fix it stopped core run and
// the add-on and the clone's cd never landed. Ctrl-Z is ignored while a form is
// open: typed at a prompt or inside an answer it changes nothing, and the
// terminal's suspend character is back (`stty -a`) after the form ends, whether
// it was answered or cancelled with Ctrl-C.
func TestRepoFormCtrlZLineMode(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			if err := buildRemote(h.Path("remotes/x/.git"), h.Env()); err != nil {
				t.Fatalf("build git fixture: %v", err)
			}
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys("repo clone ~/remotes/x/.git release/7.2",
				Key{"Alias", "\x1a\r"},
				Key{"Project", "pro\x1adx\r"},
				Key{"Version", "\r"})
			if r.RC != 0 {
				t.Fatalf("repo clone rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			want := h.Path("work/prodx-7.2")
			if r.PWD != want {
				t.Fatalf("PWD after repo clone = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
			wantYAML(t, h, "project: prodx", `version: "7.2"`, "dir: prodx-7.2")

			wantSusp := func(when string) {
				t.Helper()
				if r := s.Run(`stty -a > "$MW_OUT/stty"`); r.RC != 0 {
					t.Fatalf("stty rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if got := readFile(t, h.Path("out/stty")); !strings.Contains(got, "susp = ^Z") {
					t.Errorf("the suspend character is not back %s:\n%s", when, got)
				}
			}
			wantSusp("after a submit")

			r = s.RunKeys("repo clone ~/remotes/x/.git release/7.2", Key{"Alias", "\x1a\x03"})
			if r.RC != 130 {
				t.Fatalf("repo clone after Ctrl-Z, Ctrl-C rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r.PWD != want {
				t.Errorf("PWD after the cancel = %q, want %q", r.PWD, want)
			}
			wantSusp("after a Ctrl-C")
		})
	}
}

// TestRepoFormTypeAhead (user decision 2026-11-23, "Ignore typed-ahead Enter"):
// `repo add` is written in one burst together with an Enter typed ahead. The
// form must never see that Enter: after it has drawn, the alias is typed and the
// profile registered with that alias and the values the checkout gave, never an
// unseen form submitted as it stood. Without the discard it fails per shell
// because the typed-ahead Enter reaches the form differently: bash leaves the
// terminal's ICRNL off while its line editor runs, so the byte stays a CR, which
// submits the prefilled form at once (no alias); zsh keeps ICRNL on, so the same
// key is queued as LF, which D-13 reads as "next field", and the alias lands in
// Project. Both modes are covered: full-screen (TERM=xterm-256color for the one
// command, see fullScreenCmd) and huh's line mode (the harness default TERM=dumb).
func TestRepoFormTypeAhead(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			for _, mode := range []string{"full-screen", "line"} {
				t.Run(mode, func(t *testing.T) {
					RequireContainer(t)
					h := NewHome(t)
					enableRepo(h)
					dest := cloneFixture(t, h)
					s := Start(t, h, sh, Interactive, StartOpts{})

					if r := s.Run("cd ~/work/prod-7.2"); r.RC != 0 || r.PWD != dest {
						t.Fatalf("cd rc = %d, PWD = %q\ntranscript:\n%s", r.RC, r.PWD, s.Transcript())
					}
					cmd := "repo add"
					keys := []Key{{"Alias", "p72\r"}}
					if mode == "full-screen" {
						cmd = fullScreenCmd(sh, cmd)
					} else {
						// Line mode asks the fields one by one: Enter accepts each default.
						for _, title := range []string{"Project", "Version", "Remote URL", "Branch or tag", "Ref type"} {
							keys = append(keys, Key{title, "\r"})
						}
					}
					r := s.runWith(cmd, keys, "\r")
					if r.RC != 0 {
						t.Fatalf("repo add rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
					}
					wantYAML(t, h, "alias: p72", `version: "7.2"`, "ref: release/7.2")
					var project []string
					for _, line := range strings.Split(readFile(t, h.Path(".config/my-workspace/repo.yaml")), "\n") {
						if strings.Contains(line, "project:") {
							project = append(project, strings.TrimSpace(line))
						}
					}
					if len(project) != 1 || project[0] != "project: prod # project name" {
						t.Errorf("project lines = %q, want exactly [\"project: prod # project name\"]\ntranscript:\n%s", project, s.Transcript())
					}
				})
			}
		})
	}
}

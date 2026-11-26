package shelltest

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"my-workspace/internal/matcher"
)

// seedPickerHome enables the repo add-on and registers three profiles of project
// prod: p710 (7.10), p72 (7.2) and old (6.9, whose directory is not created).
// With nothing used yet the picker lists them in that order (D-12: project, then
// natural-descending version).
func seedPickerHome(h *Home) {
	enableRepo(h)
	h.WriteFile(".config/my-workspace/repo.yaml", `schema: 1
profiles:
  - alias: p710
    parent: ~/work
    dir: p710
    project: prod
    version: "7.10"
    remote: git@example.com:team/prod.git
    ref: release/7.10
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
    remote: git@example.com:team/prod.git
    ref: release/7.2
  - alias: old
    parent: ~/work
    dir: prod-6.9
    project: prod
    version: "6.9"
    remote: git@example.com:team/prod.git
    ref: release/6.9
`)
	h.WriteFile("work/p710/.git/HEAD", "ref: refs/heads/release/7.10\n")
	h.WriteFile("work/prod-7.2/.git/HEAD", "ref: refs/heads/release/7.2\n")
}

// TestRepoPicker (REPO-06): `rj` with no argument opens the core-drawn picker on
// the terminal; Down then Enter cds the live shell to the second row, in every
// shell.
func TestRepoPicker(t *testing.T) {
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedPickerHome(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys("rj", Key{WaitFor: "3/3", Send: "\x1b[B\r"})
			if r.RC != 0 {
				t.Fatalf("rj rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if want := h.Path("work/prod-7.2"); r.PWD != want {
				t.Fatalf("PWD after Down+Enter = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
		})
	}
}

// TestRepoPickerStdoutClean (ADDON-06): the picker is never drawn on captured
// stdout. In `x="$(rj)"` the picker still opens on the terminal, Enter picks, and
// x stays empty because the only thing the add-on writes to stdout is nothing.
func TestRepoPickerStdoutClean(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedPickerHome(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys(`x="$(rj)"; printf '[%s]' "$x" > "$MW_OUT/x"`, Key{WaitFor: "3/3", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got := readFile(t, h.Path("out/x")); got != "[]" {
				t.Fatalf("captured stdout = %q, want %q\ntranscript:\n%s", got, "[]", s.Transcript())
			}
		})
	}
}

// ambiguousProfile is one prod profile of seedAmbiguousHome.
type ambiguousProfile struct{ alias, version, dir string }

// ambiguousProfiles are listed in the never-used D-12 order (project, then
// natural-descending version): p710, p72, p69.
var ambiguousProfiles = []ambiguousProfile{
	{"p710", "7.10", "p710"},
	{"p72", "7.2", "prod-7.2"},
	{"p69", "6.9", "prod-6.9"},
}

// seedAmbiguousHome enables repo and registers three prod profiles whose
// directories all exist (prod has several versions, so `prod` is ambiguous at
// tier 5 and matches all three). p72 has a src subdirectory.
func seedAmbiguousHome(h *Home) {
	enableRepo(h)
	h.WriteFile(".config/my-workspace/repo.yaml", `schema: 1
profiles:
  - alias: p710
    parent: ~/work
    dir: p710
    project: prod
    version: "7.10"
    remote: git@example.com:team/prod.git
    ref: release/7.10
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
    remote: git@example.com:team/prod.git
    ref: release/7.2
  - alias: p69
    parent: ~/work
    dir: prod-6.9
    project: prod
    version: "6.9"
    remote: git@example.com:team/prod.git
    ref: release/6.9
`)
	for _, p := range ambiguousProfiles {
		h.WriteFile("work/"+p.dir+"/.git/HEAD", "ref: refs/heads/release/"+p.version+"\n")
	}
	h.WriteFile("work/prod-7.2/src/.keep", "")
}

// rankedDirs returns the directory names of seedAmbiguousHome's profiles as the
// picker lists them for query: matcher.Find over the joined alias, project,
// version and directory in the never-used order, equal scores keeping that
// order. The expected row is computed with the shared matcher instead of
// hard-coded because the fuzzy scores are an implementation detail; the test
// also checks the picker ranks exactly like the matcher.
func rankedDirs(query string) []string {
	hays := make([]string, len(ambiguousProfiles))
	for i, p := range ambiguousProfiles {
		hays[i] = matcher.Join([]string{p.alias, "prod", p.version, p.dir})
	}
	var out []string
	for _, m := range matcher.Find(query, hays) {
		out = append(out, ambiguousProfiles[m.Index].dir)
	}
	return out
}

// pickerShells are the shells the picker tests run in.
var pickerShells = []Shell{Bash, Zsh, Fish}

// TestRepoPickerAmbiguous (D-07, D-14 as amended in Phase 03.1, FB-12): `rj prod`
// matches three profiles, so the core picker opens with `prod` already typed.
// Down moves with Ctrl-N and Ctrl-J (0x0A), Up with Ctrl-P and Ctrl-K; Enter
// selects; Ctrl-Z is ignored and the picker keeps reading keys. Each case has its
// own home because a jump records recent use, which would reorder the ranking
// rankedDirs assumes (never used).
func TestRepoPickerAmbiguous(t *testing.T) {
	cases := []struct {
		name, send string
		want       int // index into the ranked directories
	}{
		{"ctrl-n-enter", "\x0e\r", 1},
		{"ctrl-p-up", "\x0e\x0e\x10\r", 1},
		{"ctrl-j-down", "\n\r", 1},
		{"ctrl-k-up", "\x0e\x0e\x0b\r", 1},
		{"ctrl-z-ignored", "\x1a\x0e\r", 1},
	}
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					RequireContainer(t)
					h := NewHome(t)
					seedAmbiguousHome(h)
					ranked := rankedDirs("prod")
					if len(ranked) != 3 {
						t.Fatalf("matcher ranks %v for prod, want all three", ranked)
					}
					s := Start(t, h, sh, Interactive, StartOpts{})

					r := s.RunKeys("rj prod", Key{WaitFor: "> prod", Send: c.send})
					if r.RC != 0 {
						t.Fatalf("rj prod rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
					}
					if want := h.Path("work/" + ranked[c.want]); r.PWD != want {
						t.Fatalf("PWD = %q, want ranked profile %d %q (ranking %v)\ntranscript:\n%s", r.PWD, c.want, want, ranked, s.Transcript())
					}
				})
			}
		})
	}
}

// TestRepoPickerTypeAhead (UAT G-02-1, D-14 as amended in Phase 03.1): an Enter
// typed before the picker starts must select the first ranked row. "same-burst"
// writes the command line and the Enter in one pty write: zsh's line editor keeps
// ICRNL on and stores the Enter as LF, bash and fish keep CR. "after-start"
// writes the Enter while rj is starting, on the cooked terminal, so it reaches
// the picker as LF in every shell (or as CR if the picker is already raw). The
// picker's own reader (pendingReader) turns an LF that was already queued when
// raw mode began into Enter. "after-draw" waits for the drawn frame first: an LF
// typed after raw mode is Ctrl-J and moves down to the second ranked row.
func TestRepoPickerTypeAhead(t *testing.T) {
	cases := []struct {
		name string
		run  func(s *Session) Result
		want int // index into the ranked directories
	}{
		{"same-burst", func(s *Session) Result { return s.RunTypeAhead("rj prod", "\r") }, 0},
		{"after-start", func(s *Session) Result {
			// The format keeps the literal READY out of the command line.
			return s.RunKeys("printf 'RE%sDY\\n' A; rj prod", Key{WaitFor: "READY", Send: "\r"})
		}, 0},
		{"after-draw", func(s *Session) Result {
			return s.RunKeys("rj prod", Key{WaitFor: "> prod", Send: "\n\r"})
		}, 1},
	}
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					RequireContainer(t)
					h := NewHome(t)
					seedAmbiguousHome(h)
					ranked := rankedDirs("prod")
					if len(ranked) != 3 {
						t.Fatalf("matcher ranks %v for prod, want all three", ranked)
					}
					s := Start(t, h, sh, Interactive, StartOpts{})

					r := c.run(s)
					if r.RC != 0 {
						t.Fatalf("rj prod rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
					}
					if want := h.Path("work/" + ranked[c.want]); r.PWD != want {
						t.Fatalf("PWD = %q, want ranked profile %d %q (ranking %v)\ntranscript:\n%s", r.PWD, c.want, want, ranked, s.Transcript())
					}
				})
			}
		})
	}
}

// TestRepoPickerRestoresTerminal (T-03.1-02): after the picker exits the shell's
// terminal is back in the mode it had before. The picker switches the terminal
// to raw mode itself (typeahead_linux.go) and must hand it back: the line
// discipline flags that raw mode clears (icanon, echo, isig, icrnl, opost) read
// the same in the next command as in one run before the picker, so the check does
// not depend on how each shell sets its terminal up.
func TestRepoPickerRestoresTerminal(t *testing.T) {
	// One flag per line, sorted, comma separated; written to a file so the
	// command line is the same in bash, zsh and fish.
	const flags = `stty -a | tr ' ;' '\n\n' | grep -xE -e '-?(icanon|echo|isig|icrnl|opost)' | sort | tr '\n' , > "$MW_OUT/%s"`
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedAmbiguousHome(h)
			s := Start(t, h, sh, Interactive, StartOpts{})
			read := func(name string) string {
				b, err := os.ReadFile(h.Path("out/" + name))
				if err != nil {
					t.Fatalf("read %s: %v\ntranscript:\n%s", name, err, s.Transcript())
				}
				return string(b)
			}

			if r := s.Run(fmt.Sprintf(flags, "stty.before")); r.RC != 0 {
				t.Fatalf("stty before: rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			before := read("stty.before")
			if !strings.Contains(before, "icanon") || !strings.Contains(before, "echo") {
				t.Fatalf("cooked flags before the picker = %q, want icanon and echo\ntranscript:\n%s", before, s.Transcript())
			}
			if r := s.RunKeys("rj prod", Key{WaitFor: "> prod", Send: "\x1b"}); r.RC != 130 {
				t.Fatalf("rj prod rc = %d, want 130 (cancelled)\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r := s.Run(fmt.Sprintf(flags, "stty.after")); r.RC != 0 {
				t.Fatalf("stty after: rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if after := read("stty.after"); after != before {
				t.Fatalf("terminal flags after the picker = %q, before = %q\ntranscript:\n%s", after, before, s.Transcript())
			}
		})
	}
}

// TestRepoPickerSubpath (D-10): `rj prod/src` opens the picker on `prod` and the
// subpath is applied after the selection.
func TestRepoPickerSubpath(t *testing.T) {
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedAmbiguousHome(h)
			ranked := rankedDirs("prod")
			row := slices.Index(ranked, "prod-7.2")
			if row < 0 {
				t.Fatalf("p72 is not among the matches %v", ranked)
			}
			send := ""
			for range row {
				send += "\x1b[B"
			}
			send += "\r"
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.RunKeys("rj prod/src", Key{WaitFor: "> prod", Send: send})
			if r.RC != 0 {
				t.Fatalf("rj prod/src rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if want := h.Path("work/prod-7.2/src"); r.PWD != want {
				t.Fatalf("PWD = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
		})
	}
}

// TestRepoPickerCancel (D-14): Esc and Ctrl-C leave the shell where it was and
// the function returns 130, in every shell. The no-directive property is what
// the unchanged PWD proves.
func TestRepoPickerCancel(t *testing.T) {
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			seedPickerHome(h)
			s := Start(t, h, sh, Interactive, StartOpts{})
			start := s.Run("true").PWD

			for _, key := range []struct{ name, send string }{{"esc", "\x1b"}, {"ctrl-c", "\x03"}} {
				r := s.RunKeys("rj", Key{WaitFor: "3/3", Send: key.send})
				if r.RC != 130 {
					t.Fatalf("%s: rj rc = %d, want 130\ntranscript:\n%s", key.name, r.RC, s.Transcript())
				}
				if r.PWD != start {
					t.Fatalf("%s: PWD = %q, want it unchanged at %q\ntranscript:\n%s", key.name, r.PWD, start, s.Transcript())
				}
			}
		})
	}
}

// TestRepoPickerNoColor: the colour profile comes from the tty the picker draws
// on, not from stdout. The function runs inside `$(...)`, so its stdout is a
// pipe: without NO_COLOR under TERM=xterm-256color the picker still draws a
// 256-colour foreground on the tty, and with NO_COLOR=1 it draws no colour
// sequence at all.
func TestRepoPickerNoColor(t *testing.T) {
	const colour = "\x1b[38;"
	drawn := func(t *testing.T, extra ...string) string {
		RequireContainer(t)
		h := NewHome(t)
		seedPickerHome(h)
		s := Start(t, h, Bash, Interactive, StartOpts{ExtraEnv: append([]string{"TERM=xterm-256color"}, extra...)})
		before := len(s.Transcript())
		r := s.RunKeys(`x="$(rj)"`, Key{WaitFor: "3/3", Send: "\r"})
		if r.RC != 0 {
			t.Fatalf("rj rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		return s.Transcript()[before:]
	}
	t.Run("bash", func(t *testing.T) {
		if got := drawn(t, "NO_COLOR=1"); strings.Contains(got, colour) {
			t.Errorf("NO_COLOR=1 transcript holds a colour sequence:\n%q", got)
		}
		if got := drawn(t); !strings.Contains(got, colour) {
			t.Errorf("without NO_COLOR the transcript holds no colour sequence:\n%q", got)
		}
	})
}

// seedFiveProfiles enables the repo add-on with `ui` as the config.yaml's ui
// section (indented under a ui: key by the caller) and registers five prod
// profiles in the never-used D-12 order: p710, p72, p71, p69, p68. Every ref cell
// holds "release/", so the number of rows a frame drew is the number of those in
// the transcript.
func seedFiveProfiles(h *Home, ui string) {
	h.WriteConfig("schema: 1\naddons:\n  repo:\n    enabled: true\n" + ui)
	var b strings.Builder
	b.WriteString("schema: 1\nprofiles:\n")
	for _, p := range []struct{ alias, version string }{{"p710", "7.10"}, {"p72", "7.2"}, {"p71", "7.1"}, {"p69", "6.9"}, {"p68", "6.8"}} {
		fmt.Fprintf(&b, "  - alias: %s\n    parent: ~/work\n    dir: %s\n    project: prod\n    version: %q\n    remote: git@example.com:team/prod.git\n    ref: release/%s\n",
			p.alias, p.alias, p.version, p.version)
		h.WriteFile("work/"+p.alias+"/.git/HEAD", "ref: refs/heads/release/"+p.version+"\n")
	}
	h.WriteFile(".config/my-workspace/repo.yaml", b.String())
}

// TestRepoPickerUI (D-22, D-23, D-25, FB-16): the core draws the add-ons' picker
// from config.yaml's `ui:` section. max_rows 3 and cursor ">" give a three-row
// window with a ">" gutter; symbols: unicode keeps the ASCII fallback from
// producing that ">" by itself, so a cursor setting that is ignored fails the
// test. A max_rows of 0 only falls back: init warns with the key path, the
// picker shows its default window, and doctor does not call the file broken.
func TestRepoPickerUI(t *testing.T) {
	const ref = "release/"
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			t.Run("rows-and-cursor", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				seedFiveProfiles(h, "ui:\n  symbols: unicode\n  picker:\n    max_rows: 3\n    cursor: \">\"\n")
				s := Start(t, h, sh, Interactive, StartOpts{})

				before := len(s.Transcript())
				r := s.RunKeys("rj", Key{WaitFor: "5/5", Send: "\x1b"})
				if r.RC != 130 {
					t.Fatalf("rj rc = %d, want 130 (cancelled)\ntranscript:\n%s", r.RC, s.Transcript())
				}
				drawn := s.Transcript()[before:]
				if n := strings.Count(drawn, ref); n != 3 {
					t.Errorf("picker drew %d profile rows, want 3 (max_rows)\ntranscript:\n%s", n, drawn)
				}
				if plain := ansi.Strip(drawn); !strings.Contains(plain, "> p710") || strings.Contains(plain, "▸") {
					t.Errorf("cursor row does not start with the configured \">\" gutter\ntranscript:\n%s", plain)
				}
			})

			t.Run("fullscreen", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				seedFiveProfiles(h, "ui:\n  theme: mono\n  picker:\n    layout: fullscreen\n    prompt: bottom\n")
				s := Start(t, h, sh, Interactive, StartOpts{})

				before := len(s.Transcript())
				r := s.RunKeys("rj", Key{WaitFor: "5/5", Send: "\x1b"})
				if r.RC != 130 {
					t.Fatalf("rj rc = %d, want 130 (cancelled)\ntranscript:\n%s", r.RC, s.Transcript())
				}
				drawn := s.Transcript()[before:]
				if !strings.Contains(drawn, "\x1b[?1049h") || !strings.Contains(drawn, "\x1b[?1049l") {
					t.Errorf("fullscreen layout did not enter and leave the alternate screen\ntranscript:\n%q", drawn)
				}
				// Prompt at the bottom: the count line is drawn before the prompt (the
				// renderer drops the prompt's trailing space, so look for the ">" alone).
				plain := ansi.Strip(drawn)
				if c, p := strings.Index(plain, "5/5"), strings.LastIndex(plain, ">"); c < 0 || p < c {
					t.Errorf("prompt is not below the count line\ntranscript:\n%s", plain)
				}
			})

			t.Run("bad-rows", func(t *testing.T) {
				RequireContainer(t)
				h := NewHome(t)
				seedFiveProfiles(h, "ui:\n  picker:\n    max_rows: 0\n")
				s := Start(t, h, sh, Interactive, StartOpts{})

				if r := s.Run(`my-workspace init bash 2> "$MW_OUT/init.err" > /dev/null`); r.RC != 0 {
					t.Fatalf("init rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if got := readFile(t, h.Path("out/init.err")); !strings.Contains(got, "ui.picker.max_rows") {
					t.Errorf("init stderr = %q, want a warning naming ui.picker.max_rows", got)
				}
				s.Run(`my-workspace doctor > "$MW_OUT/doctor.out" 2>&1`)
				if got := readFile(t, h.Path("out/doctor.out")); !strings.Contains(got, "config.yaml valid") {
					t.Errorf("doctor does not call config.yaml valid for a bad ui value:\n%s", got)
				}

				before := len(s.Transcript())
				r := s.RunKeys("rj", Key{WaitFor: "5/5", Send: "\x1b"})
				if r.RC != 130 {
					t.Fatalf("rj rc = %d, want 130 (cancelled)\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if drawn := s.Transcript()[before:]; strings.Count(drawn, ref) != 5 {
					t.Errorf("picker drew %d rows, want the default window of all 5\ntranscript:\n%s", strings.Count(drawn, ref), drawn)
				}
			})
		})
	}
}

// TestRepoRmPick (D-05, D-08): `repo rm` with no target opens the core picker on
// the terminal; Enter on the first row asks `[y/N]` there, and y removes that
// profile (the folder stays). A second run answered n removes nothing and leaves
// repo.yaml byte for byte as it was.
func TestRepoRmPick(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	seedPickerHome(h)
	s := Start(t, h, Bash, Interactive, StartOpts{})
	file := h.Path(".config/my-workspace/repo.yaml")

	r := s.RunKeys("repo rm",
		Key{WaitFor: "3/3", Send: "\r"},
		Key{WaitFor: "the folder is not touched [y/N]", Send: "y\r"})
	if r.RC != 0 {
		t.Fatalf("repo rm rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "p710") || !strings.Contains(string(data), "alias: p72") {
		t.Fatalf("after y, repo.yaml should lack only p710:\n%s\ntranscript:\n%s", data, s.Transcript())
	}
	if _, err := os.Stat(h.Path("work/p710/.git")); err != nil {
		t.Errorf("the folder was touched: %v", err)
	}
	if !strings.Contains(s.Transcript(), "remove p710 (~/work/p710)?") {
		t.Errorf("the prompt does not name the profile and its folder:\n%s", s.Transcript())
	}

	r = s.RunKeys("repo rm",
		Key{WaitFor: "2/2", Send: "\r"},
		Key{WaitFor: "the folder is not touched [y/N]", Send: "n\r"})
	if r.RC != 0 {
		t.Fatalf("repo rm answered n: rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(data) {
		t.Errorf("n changed repo.yaml:\n%s", after)
	}
	if !strings.Contains(s.Transcript(), "nothing removed") {
		t.Errorf("n did not say nothing removed:\n%s", s.Transcript())
	}
}

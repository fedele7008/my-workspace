package shelltest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"my-workspace/internal/yamlio"
)

// eachShell runs fn as a subtest per shell, in the interactive pty harness.
func eachShell(t *testing.T, fn func(t *testing.T, sh Shell)) {
	t.Helper()
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) { fn(t, sh) })
	}
}

// emitCmd builds `bm emit [--exit N] <line>...` for the live shell. Every JSON
// argument goes through the dialect quoter, so these tests share no quoting
// logic with ad-hoc strings.
func emitCmd(t *testing.T, sh Shell, exit int, lines ...string) string {
	t.Helper()
	d := dialectOf(t, sh)
	parts := []string{"bm emit"}
	if exit >= 0 {
		parts = append(parts, fmt.Sprintf("--exit %d", exit))
	}
	for _, l := range lines {
		q, err := d.Quote(l)
		if err != nil {
			t.Fatalf("quote %q: %v", l, err)
		}
		parts = append(parts, q)
	}
	return strings.Join(parts, " ")
}

func exportLine(name, value string) string {
	return fmt.Sprintf(`{"op":"export","name":%q,"value":%q}`, name, value)
}

func unsetLine(name string) string { return fmt.Sprintf(`{"op":"unset","name":%q}`, name) }

func cdLine(path string) string { return fmt.Sprintf(`{"op":"cd","path":%q}`, path) }

// countOnPath has the live shell count the PATH entries equal to want and
// reads the number back from a file the shell wrote.
func countOnPath(t *testing.T, s *Session, h *Home, sh Shell, want string) int {
	t.Helper()
	d := dialectOf(t, sh)
	q, err := d.Quote(want)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(h.Path("out/pc"))
	if sh == Fish {
		s.Run(fmt.Sprintf(`set -l n 0; for e in $PATH; if test "$e" = %s; set n (math $n + 1); end; end; echo $n > "$MW_OUT/pc"`, q))
	} else {
		s.Run(fmt.Sprintf(`printf '%%s\n' "$PATH" | tr ':' '\n' | grep -cxF -- %s > "$MW_OUT/pc"; :`, q))
	}
	var n int
	if _, err := fmt.Sscan(readFile(t, h.Path("out/pc")), &n); err != nil {
		t.Fatalf("parse PATH count: %v\ntranscript:\n%s", err, s.Transcript())
	}
	return n
}

// TestDirectives drives the example add-on's real directive channel (D-17)
// through live shells: one subtest group per directive behaviour, one subtest
// per shell, so the names read TestDirectives/<group>/<shell>.
func TestDirectives(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			if r := s.Run("bm go work"); r.RC != 0 {
				t.Fatalf("bm go work rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_LAST"); !ok || v != "work" {
				t.Fatalf("MW_EXAMPLE_LAST = %q (set %v) after bm go work, want work\ntranscript:\n%s", v, ok, s.Transcript())
			}
			if r := s.Run("bm forget"); r.RC != 0 {
				t.Fatalf("bm forget rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_LAST"); ok {
				t.Fatalf("MW_EXAMPLE_LAST = %q still set after bm forget\ntranscript:\n%s", v, s.Transcript())
			}
		})
	})

	t.Run("path", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, Interactive, StartOpts{})
			dir := h.Path("work")

			if n := countOnPath(t, s, h, sh, dir); n != 0 {
				t.Fatalf("%d entries for %s before bm path", n, dir)
			}
			for i := 0; i < 2; i++ {
				if r := s.Run("bm path work"); r.RC != 0 {
					t.Fatalf("bm path work (#%d) rc = %d\ntranscript:\n%s", i+1, r.RC, s.Transcript())
				}
			}
			if n := countOnPath(t, s, h, sh, dir); n != 1 {
				t.Fatalf("%d PATH entries for %s after bm path twice, want exactly 1\ntranscript:\n%s", n, dir, s.Transcript())
			}
			if r := s.Run("bm unpath work"); r.RC != 0 {
				t.Fatalf("bm unpath work rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if n := countOnPath(t, s, h, sh, dir); n != 0 {
				t.Fatalf("%d PATH entries for %s after bm unpath, want 0\ntranscript:\n%s", n, dir, s.Transcript())
			}
			// The original PATH survived the round trip: the shell can still run
			// ordinary commands from it.
			if r := s.Run("true"); r.RC != 0 {
				t.Fatalf("true rc = %d after PATH round trip\ntranscript:\n%s", r.RC, s.Transcript())
			}
		})
	})

	t.Run("rejected", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, Interactive, StartOpts{})
			before := s.Run(":").PWD

			r := s.Run(emitCmd(t, sh, -1,
				exportLine("MW_EXAMPLE_A", "1"),
				cdLine(h.Path("work")),
				`{"op":"bogus"}`))
			if r.RC != 65 {
				t.Fatalf("rc = %d, want 65\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_A"); ok {
				t.Fatalf("MW_EXAMPLE_A = %q was applied from a rejected batch\ntranscript:\n%s", v, s.Transcript())
			}
			if r.PWD != before {
				t.Fatalf("PWD changed from %q to %q on a rejected batch", before, r.PWD)
			}
			tr := s.Transcript()
			if !strings.Contains(tr, "no directives applied") || !strings.Contains(tr, "directive line 3") {
				t.Fatalf("transcript lacks the line-numbered reason:\n%s", tr)
			}
		})
	})

	t.Run("nonzero", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.Run(emitCmd(t, sh, 3, exportLine("MW_EXAMPLE_A", "kept")))
			if r.RC != 3 {
				t.Fatalf("rc = %d, want the add-on's 3\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_A"); !ok || v != "kept" {
				t.Fatalf("MW_EXAMPLE_A = %q (set %v), want valid directives applied despite the exit code\ntranscript:\n%s", v, ok, s.Transcript())
			}
		})
	})

	t.Run("order", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			for _, d := range []string{"a", "b"} {
				if err := os.MkdirAll(h.Path(d), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			s := Start(t, h, sh, Interactive, StartOpts{})

			if r := s.Run(emitCmd(t, sh, -1, exportLine("MW_EXAMPLE_O", "1"), unsetLine("MW_EXAMPLE_O"))); r.RC != 0 {
				t.Fatalf("export+unset rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_O"); ok {
				t.Fatalf("MW_EXAMPLE_O = %q: unset after export did not win", v)
			}
			r := s.Run(emitCmd(t, sh, -1, cdLine(h.Path("a")), cdLine(h.Path("b"))))
			if r.RC != 0 || r.PWD != h.Path("b") {
				t.Fatalf("two cds: rc = %d, PWD = %q, want %q\ntranscript:\n%s", r.RC, r.PWD, h.Path("b"), s.Transcript())
			}
			// Reverse order of unset and export: the export wins.
			if r := s.Run(emitCmd(t, sh, -1, unsetLine("MW_EXAMPLE_O"), exportLine("MW_EXAMPLE_O", "2"))); r.RC != 0 {
				t.Fatalf("unset+export rc = %d", r.RC)
			}
			if v, ok := s.Getenv("MW_EXAMPLE_O"); !ok || v != "2" {
				t.Fatalf("MW_EXAMPLE_O = %q (set %v), want 2", v, ok)
			}
		})
	})

	t.Run("empty", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, Interactive, StartOpts{})
			before := s.Run(":").PWD

			r := s.Run(emitCmd(t, sh, -1))
			if r.RC != 0 || r.PWD != before {
				t.Fatalf("empty batch: rc = %d, PWD = %q (was %q)\ntranscript:\n%s", r.RC, r.PWD, before, s.Transcript())
			}
			if r := s.Run(emitCmd(t, sh, -1, exportLine("MW_EXAMPLE_V", ""))); r.RC != 0 {
				t.Fatalf("empty-value export rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_V"); !ok || v != "" {
				t.Fatalf("MW_EXAMPLE_V = %q (set %v), want set and empty", v, ok)
			}
		})
	})

	t.Run("concurrent", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			type side struct {
				h    *Home
				s    *Session
				want string
				pwd  []string
			}
			sides := make([]*side, 2)
			for i, name := range []string{"a", "b"} {
				h := NewHome(t)
				h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n")
				h.WriteFile(".config/my-workspace/example.yaml",
					"schema: 1\nbookmarks:\n  "+name+": "+h.Path(name)+"\n")
				if err := os.MkdirAll(h.Path(name), 0o700); err != nil {
					t.Fatal(err)
				}
				sides[i] = &side{h: h, want: h.Path(name)}
				sides[i].s = Start(t, h, sh, Interactive, StartOpts{})
			}
			var wg sync.WaitGroup
			for i, name := range []string{"a", "b"} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					sd := sides[i]
					for n := 0; n < 10; n++ {
						r := sd.s.Run("bm go " + name)
						sd.pwd = append(sd.pwd, fmt.Sprintf("%d:%s", r.RC, r.PWD))
						// Step out so each iteration really changes directory again.
						sd.s.Run("cd /")
					}
				}()
			}
			wg.Wait()
			for _, sd := range sides {
				if len(sd.pwd) != 10 {
					t.Fatalf("a session did not finish: %v", sd.pwd)
				}
				for _, got := range sd.pwd {
					if got != "0:"+sd.want {
						t.Fatalf("concurrent bm go: got %q, want %q (every run)\nall: %v", got, "0:"+sd.want, sd.pwd)
					}
				}
			}
		})
	})

	// hostile: a bookmark whose directory name holds every character a shell
	// treats specially. `bm go evil` must land in exactly that directory and
	// nothing in the name may run (SHELL-05, T-01-08).
	t.Run("hostile", func(t *testing.T) {
		eachShell(t, func(t *testing.T, sh Shell) {
			RequireContainer(t)
			h := NewHome(t)
			evil := filepath.Join(h.Dir, "ev il'\"\\\n$(touch PWNED)")
			if err := os.MkdirAll(evil, 0o700); err != nil {
				t.Fatal(err)
			}
			cfg, err := yamlio.Marshal(struct {
				Schema    int               `yaml:"schema"`
				Bookmarks map[string]string `yaml:"bookmarks"`
			}{1, map[string]string{"evil": evil}})
			if err != nil {
				t.Fatal(err)
			}
			h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n")
			h.WriteFile(".config/my-workspace/example.yaml", string(cfg))
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.Run("bm go evil")
			if r.RC != 0 {
				t.Fatalf("bm go evil rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r.PWD != evil {
				t.Fatalf("PWD = %q, want %q\ntranscript:\n%s", r.PWD, evil, s.Transcript())
			}
			if v, ok := s.Getenv("MW_EXAMPLE_LAST"); !ok || v != "evil" {
				t.Fatalf("MW_EXAMPLE_LAST = %q (set %v), want evil", v, ok)
			}
			noPwned(t, h.Dir)
		})
	})
}

// TestRunUnsafeDirectiveFile: `run` refuses a MW_DIRECTIVE_FILE that is a
// symlink, not a regular file or not empty. Nothing is written (a mistaken
// MW_DIRECTIVE_FILE=~/.bashrc can never be clobbered) and run exits 70
// (T-01-11). Ownership by another uid is covered by the directive unit test,
// since a container test runs as one non-root user.
func TestRunUnsafeDirectiveFile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, h *Home) (shellFile, victim string)
	}{
		{"symlink", func(t *testing.T, h *Home) (string, string) {
			victim := directiveFile(t, h)
			link := h.Path("tmp/link")
			if err := os.Symlink(victim, link); err != nil {
				t.Fatal(err)
			}
			return link, victim
		}},
		{"directory", func(t *testing.T, h *Home) (string, string) {
			dir := h.Path("tmp/adir")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			return dir, ""
		}},
		{"non-empty", func(t *testing.T, h *Home) (string, string) {
			f := directiveFile(t, h)
			if err := os.WriteFile(f, []byte("keep\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return f, f
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHome(t)
			enableExample(h)
			shellFile, victim := tc.setup(t, h)
			r := runCore(t, h, []string{"MW_DIRECTIVE_FILE=" + shellFile, "MW_SHELL=bash"},
				"run", "example", "go", "--", "go", "work")
			if r.RC != 70 {
				t.Fatalf("run rc = %d, want 70\nstderr:\n%s", r.RC, r.Stderr)
			}
			if victim != "" {
				want := ""
				if tc.name == "non-empty" {
					want = "keep\n"
				}
				if got := readFile(t, victim); got != want {
					t.Fatalf("file behind %s = %q, want %q (nothing may be written)", tc.name, got, want)
				}
			}
		})
	}
}

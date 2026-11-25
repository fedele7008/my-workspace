package shelltest

import (
	"bytes"
	"embed"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
)

// update rewrites the golden files instead of comparing against them. Run from
// the repo root:  go test ./test/shelltest -run '^TestRenderGolden$' -update
// (the package directory is the working directory, so the paths below resolve).
var update = flag.Bool("update", false, "rewrite testdata/golden/*.golden from a fresh render")

//go:embed testdata/golden/*.golden
var goldenFS embed.FS

// fnSpec is the add-on function every test in this file renders: function bm
// runs command go of add-on example.
var fnSpec = dialect.FunctionSpec{Name: "bm", Addon: "example", CommandID: "go"}

// standinScript is a POSIX sh stand-in for the core's `run`: it logs its argv
// (NUL-separated) and MW_SHELL, copies a canned directive file into
// MW_DIRECTIVE_FILE and exits with a canned status.
const standinScript = `#!/bin/sh
printf '%s\0' "$@" >> "$HOME/standin.log"
printf '%s' "$MW_SHELL" > "$HOME/standin.shell"
if [ -n "${MW_DIRECTIVE_FILE-}" ] && [ -e "$MW_DIRECTIVE_FILE" ] && [ -e "$HOME/standin.directives" ]; then
  cat "$HOME/standin.directives" > "$MW_DIRECTIVE_FILE"
fi
rc=0
if [ -f "$HOME/standin.rc" ]; then rc=$(cat "$HOME/standin.rc"); fi
exit "$rc"
`

func dialectOf(t *testing.T, sh Shell) dialect.Shell {
	t.Helper()
	d, err := dialect.Parse(string(sh))
	if err != nil {
		t.Fatalf("dialect.Parse(%s): %v", sh, err)
	}
	return d
}

// TestFunctionTemplate proves the add-on function template in live shells
// against a stand-in core: directives are applied, the core's status is
// returned, the temp file is removed and a mktemp failure is reported.
func TestFunctionTemplate(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			d := dialectOf(t, sh)

			// setup builds a home with the stand-in core, an empty temp dir and
			// the canned directives, then starts the shell with the rendered
			// function as the rc postlude.
			setup := func(t *testing.T, directives bool, rc string, extra ...string) (*Home, *Session) {
				t.Helper()
				h := NewHome(t)
				bin := h.Path("bin/mw-standin")
				h.WriteFile("bin/mw-standin", standinScript)
				if err := os.Chmod(bin, 0o755); err != nil {
					t.Fatalf("chmod stand-in: %v", err)
				}
				if err := os.MkdirAll(h.Path("tmp"), 0o700); err != nil {
					t.Fatalf("mkdir tmp: %v", err)
				}
				if directives {
					cd, err := d.RenderCd(h.Path("work"))
					if err != nil {
						t.Fatal(err)
					}
					ex, err := d.RenderExport("MW_EXAMPLE_LAST", "work")
					if err != nil {
						t.Fatal(err)
					}
					h.WriteFile("standin.directives", cd+ex)
				}
				if rc != "" {
					h.WriteFile("standin.rc", rc)
				}
				fn, err := d.RenderFunction(bin, fnSpec)
				if err != nil {
					t.Fatal(err)
				}
				env := append([]string{"TMPDIR=" + h.Path("tmp")}, extra...)
				return h, Start(t, h, sh, Interactive, StartOpts{RCPostlude: fn, ExtraEnv: env})
			}

			t.Run("ok", func(t *testing.T) {
				h, s := setup(t, true, "")
				r := s.Run("bm go work")
				if r.RC != 0 {
					t.Fatalf("rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if r.PWD != h.Path("work") {
					t.Errorf("PWD = %q, want %q", r.PWD, h.Path("work"))
				}
				if v, ok := s.Getenv("MW_EXAMPLE_LAST"); !ok || v != "work" {
					t.Errorf("MW_EXAMPLE_LAST = %q (set=%v), want work", v, ok)
				}
				log, err := os.ReadFile(h.Path("standin.log"))
				if err != nil {
					t.Fatalf("read standin.log: %v", err)
				}
				if want := "run\x00example\x00go\x00--\x00go\x00work\x00"; string(log) != want {
					t.Errorf("core argv = %q, want %q", log, want)
				}
				shell, err := os.ReadFile(h.Path("standin.shell"))
				if err != nil || string(shell) != string(sh) {
					t.Errorf("MW_SHELL = %q (err %v), want %s", shell, err, sh)
				}
				assertEmptyDir(t, h.Path("tmp"))
			})

			t.Run("rc", func(t *testing.T) {
				h, s := setup(t, true, "3")
				r := s.Run("bm go work")
				if r.RC != 3 {
					t.Fatalf("rc = %d, want 3\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if r.PWD != h.Path("work") {
					t.Errorf("directives not applied with a non-zero status: PWD = %q, want %q", r.PWD, h.Path("work"))
				}
				if v, ok := s.Getenv("MW_EXAMPLE_LAST"); !ok || v != "work" {
					t.Errorf("MW_EXAMPLE_LAST = %q (set=%v), want work", v, ok)
				}
				assertEmptyDir(t, h.Path("tmp"))
			})

			t.Run("empty", func(t *testing.T) {
				h, s := setup(t, false, "")
				r := s.Run("bm go work")
				if r.RC != 0 {
					t.Fatalf("rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if r.PWD != h.Dir {
					t.Errorf("PWD = %q, want unchanged %q", r.PWD, h.Dir)
				}
				if _, ok := s.Getenv("MW_EXAMPLE_LAST"); ok {
					t.Error("MW_EXAMPLE_LAST is set although there were no directives")
				}
				assertEmptyDir(t, h.Path("tmp"))
			})

			// A stale XDG_RUNTIME_DIR (the variable survives su/sudo/ssh but the
			// directory does not) must fall back to TMPDIR, not refuse to run (WR-01).
			t.Run("staleXDG", func(t *testing.T) {
				h, s := setup(t, true, "", "XDG_RUNTIME_DIR=/nonexistent-mw")
				r := s.Run("bm go work")
				if r.RC != 0 {
					t.Fatalf("rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if r.PWD != h.Path("work") {
					t.Errorf("PWD = %q, want %q", r.PWD, h.Path("work"))
				}
				assertEmptyDir(t, h.Path("tmp"))
			})

			// Both XDG_RUNTIME_DIR and TMPDIR unusable: the function falls back to /tmp.
			t.Run("staleXDGAndTMPDIR", func(t *testing.T) {
				h, s := setup(t, true, "", "XDG_RUNTIME_DIR=/nonexistent-mw", "TMPDIR=/nonexistent-mw2")
				r := s.Run("bm go work")
				if r.RC != 0 {
					t.Fatalf("rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if r.PWD != h.Path("work") {
					t.Errorf("PWD = %q, want %q", r.PWD, h.Path("work"))
				}
			})

			// Only when every candidate fails (mktemp itself broken) is the command
			// refused, with a message naming the function.
			t.Run("mktempfail", func(t *testing.T) {
				h := NewHome(t)
				h.WriteFile("failbin/mktemp", "#!/bin/sh\nexit 1\n")
				if err := os.Chmod(h.Path("failbin/mktemp"), 0o755); err != nil {
					t.Fatal(err)
				}
				h, s := setup(t, true, "", "PATH="+h.Path("failbin")+":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin")
				r := s.Run("bm go work")
				if r.RC != 1 {
					t.Fatalf("rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript())
				}
				tr := s.Transcript()
				if !strings.Contains(tr, "mktemp failed") || !strings.Contains(tr, "bm") {
					t.Errorf("transcript lacks the mktemp failure message naming bm:\n%s", tr)
				}
				if _, err := os.Stat(h.Path("standin.log")); err == nil {
					t.Error("the core ran although mktemp failed")
				}
			})

			// The opposite of the plain function (D-29): a wrapper whose directive file
			// cannot be made does not refuse, it says so and runs the real command, with
			// the arguments unchanged and rbt's own status. The core is never started.
			t.Run("wrapMktempfail", func(t *testing.T) {
				h := NewHome(t)
				h.WriteFile("failbin/mktemp", "#!/bin/sh\nexit 1\n")
				if err := os.Chmod(h.Path("failbin/mktemp"), 0o755); err != nil {
					t.Fatal(err)
				}
				h, s := setupWrap(t, d, sh, h, "failbin")
				logPath := h.Path("fake.log")
				r := s.Run("rbt post -r 42")
				if r.RC != 4 {
					t.Fatalf("rc = %d, want rbt's own 4\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if want := "my-workspace: rbt: mktemp failed; running the original rbt"; !strings.Contains(s.Transcript(), want) {
					t.Errorf("transcript lacks %q\n%s", want, s.Transcript())
				}
				if got, want := fakeLog(t, logPath), "rbt\x00post\x00-r\x0042\x00\n"; got != want {
					t.Errorf("real rbt was called as %q, want %q", got, want)
				}
				if _, err := os.Stat(h.Path("standin.log")); err == nil {
					t.Error("the core ran although mktemp failed")
				}
			})
		})
	}
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, e := range ents {
		// fish before 4.0 keeps its own runtime directory fish.<user> under $TMPDIR
		// when XDG_RUNTIME_DIR is unset; it is fish's, not a leaked directive file.
		if e.IsDir() && strings.HasPrefix(e.Name(), "fish.") {
			continue
		}
		names = append(names, e.Name())
	}
	if len(names) != 0 {
		t.Errorf("%s is not empty after the call: %v", dir, names)
	}
}

// renderSample renders the init text pinned by the golden files: the entry
// function, the add-on function, then a cd and an export directive whose
// values are hostile on purpose. Nothing here contains a caret (fish 3.1 reads
// a bare one as a stderr redirect, Pitfall 8).
func renderSample(t *testing.T, sh Shell) string {
	t.Helper()
	d := dialectOf(t, sh)
	const core = "/opt/mw/bin/my-workspace"
	hostileDir := "/tmp/mw h/it's \"q\" back\\slash $(touch PWNED)"
	hostileVal := "it's a back\\slash\nsecond line $(touch PWNED)"

	var b strings.Builder
	for _, step := range []func() (string, error){
		func() (string, error) { return d.RenderEntry(core, "mw") },
		func() (string, error) { return d.RenderFunction(core, fnSpec) },
		func() (string, error) { return d.RenderCd(hostileDir) },
		func() (string, error) { return d.RenderExport("MW_EXAMPLE_LAST", hostileVal) },
	} {
		part, err := step()
		if err != nil {
			t.Fatalf("render sample for %s: %v", sh, err)
		}
		if !strings.HasSuffix(part, "\n") {
			part += "\n"
		}
		b.WriteString(part)
	}
	return b.String()
}

// renderWrapSample is the wrapper text init writes for an override wrap of rbt:
// the wrapper function followed by its escape hatch rbt-ordinary, with a fixed
// core path, so the golden file pins both templates byte for byte.
func renderWrapSample(t *testing.T, sh Shell) string {
	t.Helper()
	d := dialectOf(t, sh)
	const core = "/opt/mw/bin/my-workspace"
	var b strings.Builder
	for _, step := range []func() (string, error){
		func() (string, error) {
			return d.RenderWrap(core, dialect.FunctionSpec{Name: "rbt", Addon: "rbt", CommandID: "rbt", Wrap: "rbt", Kind: dialect.KindWrap})
		},
		func() (string, error) {
			return d.RenderWrapOriginal(dialect.FunctionSpec{Name: "rbt-ordinary", Wrap: "rbt", Kind: dialect.KindOriginal})
		},
	} {
		part, err := step()
		if err != nil {
			t.Fatalf("render wrap sample for %s: %v", sh, err)
		}
		if !strings.HasSuffix(part, "\n") {
			part += "\n"
		}
		b.WriteString(part)
	}
	return b.String()
}

// renderCompleteSample is the completion text init writes for a function in shell
// sh: the shared completer once, then the stub of the example function and of one
// whose core path, add-on and command id are hostile on purpose, then the entry
// function's stub (for the name mw, as in a default setup).
func renderCompleteSample(t *testing.T, sh Shell) string {
	t.Helper()
	d := dialectOf(t, sh)
	const core = "/opt/mw/bin/my-workspace"
	var b strings.Builder
	for _, step := range []func() (string, error){
		func() (string, error) { return d.RenderCompletePrelude() },
		func() (string, error) { return d.RenderComplete(core, fnSpec) },
		func() (string, error) {
			return d.RenderComplete("/tmp/mw h/it's", dialect.FunctionSpec{Name: "rj-2", Addon: "re'po", CommandID: "ju$(touch PWNED)mp"})
		},
		func() (string, error) { return d.RenderEntryComplete(core, "mw") },
	} {
		part, err := step()
		if err != nil {
			t.Fatalf("render completion sample: %v", err)
		}
		if !strings.HasSuffix(part, "\n") {
			part += "\n"
		}
		b.WriteString(part)
	}
	return b.String()
}

// TestRenderGolden compares each shell's rendered init text with its golden
// file byte for byte. It needs no shell, so it runs on the host and in every
// lane. -update rewrites the files; review the diff before committing.
func TestRenderGolden(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			got := renderSample(t, sh)
			path := filepath.Join("testdata", "golden", string(sh)+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatalf("write %s: %v", path, err)
				}
				return
			}
			want, err := goldenFS.ReadFile("testdata/golden/" + string(sh) + ".golden")
			if err != nil {
				t.Fatalf("read embedded golden: %v", err)
			}
			if !bytes.Equal([]byte(got), want) {
				t.Fatalf("rendered %s init text differs from %s (rerun with -update after reviewing)\n--- got ---\n%s\n--- want ---\n%s", sh, path, got, want)
			}
		})
	}
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		name := "wrap-" + string(sh)
		t.Run(name, func(t *testing.T) {
			got := renderWrapSample(t, sh)
			path := filepath.Join("testdata", "golden", name+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatalf("write %s: %v", path, err)
				}
				return
			}
			want, err := goldenFS.ReadFile("testdata/golden/" + name + ".golden")
			if err != nil {
				t.Fatalf("read embedded golden: %v", err)
			}
			if !bytes.Equal([]byte(got), want) {
				t.Fatalf("rendered %s wrapper text differs from %s (rerun with -update after reviewing)\n--- got ---\n%s\n--- want ---\n%s", sh, path, got, want)
			}
		})
	}
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		name := "complete-" + string(sh)
		t.Run(name, func(t *testing.T) {
			got := renderCompleteSample(t, sh)
			path := filepath.Join("testdata", "golden", name+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatalf("write %s: %v", path, err)
				}
				return
			}
			want, err := goldenFS.ReadFile("testdata/golden/" + name + ".golden")
			if err != nil {
				t.Fatalf("read embedded golden: %v", err)
			}
			if !bytes.Equal([]byte(got), want) {
				t.Fatalf("rendered %s completion text differs from %s (rerun with -update after reviewing)\n--- got ---\n%s\n--- want ---\n%s", sh, path, got, want)
			}
		})
	}
}

// TestRenderSyntax runs each golden file through its shell's syntax-only mode
// inside the lane. Nothing is executed, so the hostile values cannot run.
func TestRenderSyntax(t *testing.T) {
	modes := map[Shell][]string{
		Bash: {"bash", "--norc", "--noprofile", "-n"},
		Zsh:  {"zsh", "-f", "-n"},
		Fish: {"fish", "--no-execute"},
	}
	// Each golden file with the shell that must accept it: the init text and the
	// completion text and the wrapper text of every shell.
	for _, g := range []struct {
		name   string
		sh     Shell
		golden string
	}{
		{"bash", Bash, "bash"}, {"zsh", Zsh, "zsh"}, {"fish", Fish, "fish"},
		{"complete-bash", Bash, "complete-bash"}, {"complete-zsh", Zsh, "complete-zsh"}, {"complete-fish", Fish, "complete-fish"},
		{"wrap-bash", Bash, "wrap-bash"}, {"wrap-zsh", Zsh, "wrap-zsh"}, {"wrap-fish", Fish, "wrap-fish"},
	} {
		sh := g.sh
		t.Run(g.name, func(t *testing.T) {
			RequireContainer(t)
			golden, err := goldenFS.ReadFile("testdata/golden/" + g.golden + ".golden")
			if err != nil {
				t.Fatalf("read embedded golden: %v", err)
			}
			dir := t.TempDir()
			file := filepath.Join(dir, "init."+string(sh))
			if err := os.WriteFile(file, golden, 0o600); err != nil {
				t.Fatal(err)
			}
			argv := append(append([]string{}, modes[sh]...), file)
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Dir = dir
			cmd.Env = []string{
				"HOME=" + dir,
				"PATH=/usr/local/bin:/usr/bin:/bin",
				"XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
				"XDG_DATA_HOME=" + filepath.Join(dir, "data"),
				"LANG=C.UTF-8",
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("%s: %v\nstdout: %s\nstderr: %s", strings.Join(argv, " "), err, stdout.String(), stderr.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("%s wrote to stderr: %q", strings.Join(argv, " "), stderr.String())
			}
		})
	}
}

// setupWrap starts a shell whose rc defines the rendered wrapper and escape hatch
// of rbt over a stand-in core, with the fake rbt on PATH (after the optional
// failbin directory of h, which holds a failing mktemp). MW_FAKE_RC=4 makes the
// fake rbt exit 4, so a returned status is told from the shell's own.
func setupWrap(t *testing.T, d dialect.Shell, sh Shell, h *Home, failDir string) (*Home, *Session) {
	t.Helper()
	h.WriteFile("bin/mw-standin", standinScript)
	if err := os.Chmod(h.Path("bin/mw-standin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.Path("tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	wrap, err := d.RenderWrap(h.Path("bin/mw-standin"), dialect.FunctionSpec{Name: "rbt", Addon: "rbt", CommandID: "rbt", Wrap: "rbt", Kind: dialect.KindWrap})
	if err != nil {
		t.Fatal(err)
	}
	orig, err := d.RenderWrapOriginal(dialect.FunctionSpec{Name: "rbt-ordinary", Wrap: "rbt", Kind: dialect.KindOriginal})
	if err != nil {
		t.Fatal(err)
	}
	path := fixturesBin + ":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin"
	if failDir != "" {
		path = h.Path(failDir) + ":" + path
	}
	env := []string{"TMPDIR=" + h.Path("tmp"), "PATH=" + path, "MW_FAKE_LOG=" + h.Path("fake.log"), "MW_FAKE_RC=4"}
	return h, Start(t, h, sh, Interactive, StartOpts{RCPostlude: wrap + orig, ExtraEnv: env})
}

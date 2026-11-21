package shelltest

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"my-workspace/internal/yamlio"
)

// confCase is one row of the conformance table. Every row runs in every lane,
// shell and mode (ForEachShellMode), as the subtest <lane>/<shell>/<mode>/<name>.
type confCase struct {
	name string
	// configYAML is config.yaml and exampleYAML is example.yaml. An empty value
	// means the default: example enabled, and one bookmark work -> $HOME/work.
	// The token @HOME@ stands for the test home directory.
	configYAML  string
	exampleYAML string
	// setup runs before the shell starts, for directories and extra files.
	setup func(t *testing.T, h *Home)
	// prelude is rc text that runs before the documented init line, per shell.
	prelude map[Shell]string
	// check drives the started session. In NonInteractive mode every Run is a
	// fresh process, so a sequence-dependent step must share one command line.
	check func(t *testing.T, h *Home, s *Session, mode Mode)
}

const (
	defaultConfYAML    = "schema: 1\naddons:\n  example:\n    enabled: true\n"
	defaultExampleYAML = "schema: 1\nbookmarks:\n  work: @HOME@/work\n"
)

func (c confCase) files(h *Home) (config, example string) {
	config, example = c.configYAML, c.exampleYAML
	if config == "" {
		config = defaultConfYAML
	}
	if example == "" {
		example = defaultExampleYAML
	}
	return strings.ReplaceAll(config, "@HOME@", h.Dir), strings.ReplaceAll(example, "@HOME@", h.Dir)
}

// pathCountCmd is a command-line fragment that has the live shell count the PATH
// entries equal to want and write the number to $MW_OUT/<file>. It ends with a
// no-op so the command line's status is 0. It is a fragment, not a Run, so a
// NonInteractive row can put it in the same command line as the steps it checks.
func pathCountCmd(t *testing.T, sh Shell, want, file string) string {
	t.Helper()
	q, err := dialectOf(t, sh).Quote(want)
	if err != nil {
		t.Fatalf("quote %q: %v", want, err)
	}
	if sh == Fish {
		return fmt.Sprintf(`set -l n 0; for e in $PATH; if test "$e" = %s; set n (math $n + 1); end; end; echo $n > "$MW_OUT/%s"; :`, q, file)
	}
	return fmt.Sprintf(`printf '%%s\n' "$PATH" | tr ':' '\n' | grep -cxF -- %s > "$MW_OUT/%s"; :`, q, file)
}

// pathDumpCmd writes the live PATH to $MW_OUT/<file>, as a command-line fragment.
func pathDumpCmd(sh Shell, file string) string {
	if sh == Fish {
		return fmt.Sprintf(`string join : $PATH > "$MW_OUT/%s"`, file)
	}
	return fmt.Sprintf(`printf %%s "$PATH" > "$MW_OUT/%s"`, file)
}

// outCount reads a number a pathCountCmd fragment wrote.
func outCount(t *testing.T, h *Home, s *Session, file string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(readFile(t, h.Path("out/"+file))))
	if err != nil {
		t.Fatalf("parse %s: %v\ntranscript:\n%s", file, err, s.Transcript())
	}
	return n
}

// binDirsYAML is an example.yaml with bookmark work and bin_dirs [$HOME/bm-bin].
const binDirsYAML = "schema: 1\nbookmarks:\n  work: @HOME@/work\nbin_dirs:\n  - @HOME@/bm-bin\n"

func makeBmBin(t *testing.T, h *Home) {
	t.Helper()
	if err := os.MkdirAll(h.Path("bm-bin"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// wantEnv checks a variable a RunEnv step read back.
func wantEnv(t *testing.T, s *Session, r Result, name, want string) {
	t.Helper()
	if v := r.Env[name]; v == nil || *v != want {
		got := "<unset>"
		if v != nil {
			got = strconv.Quote(*v)
		}
		t.Fatalf("%s = %s, want %q\ntranscript:\n%s", name, got, want, s.Transcript())
	}
}

func wantUnset(t *testing.T, s *Session, r Result, name string) {
	t.Helper()
	if v := r.Env[name]; v != nil {
		t.Fatalf("%s = %q, want it unset\ntranscript:\n%s", name, *v, s.Transcript())
	}
}

func wantNotFunction(t *testing.T, s *Session, name string) {
	t.Helper()
	if got := s.TypeOf(name); got == "function" {
		t.Fatalf("%s is a function, want none\ntranscript:\n%s", name, s.Transcript())
	}
}

// confCases is the conformance table: every protocol feature of the example
// add-on, in one place (ADDON-07).
func confCases() []confCase {
	return []confCase{
		{
			// go: cd plus export through the manifest's default function name bm.
			name: "go",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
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
			},
		},
		{
			// entry: core.entry_name renames the entry function (D-02).
			name:       "entry",
			configYAML: "schema: 1\ncore:\n  entry_name: ws\naddons:\n  example:\n    enabled: true\n",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				if r := s.Run("ws version"); r.RC != 0 {
					t.Fatalf("ws version rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				wantNotFunction(t, s, "mw")
			},
		},
		{
			// override: addons.example.commands renames the add-on's function (D-03).
			name:       "override",
			configYAML: "schema: 1\naddons:\n  example:\n    enabled: true\n    commands:\n      go: jump\n",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				r := s.Run("jump go work")
				if r.RC != 0 || r.PWD != h.Path("work") {
					t.Fatalf("jump go work: rc = %d, PWD = %q, want 0 and %q\ntranscript:\n%s", r.RC, r.PWD, h.Path("work"), s.Transcript())
				}
				wantNotFunction(t, s, "bm")
			},
		},
		{
			// forget: the unset directive. Both steps share one command line.
			name: "forget",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				r := s.RunEnv("bm go work; bm forget", "MW_EXAMPLE_LAST")
				if r.RC != 0 {
					t.Fatalf("bm forget rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				wantUnset(t, s, r, "MW_EXAMPLE_LAST")
			},
		},
		{
			// path: path_prepend is idempotent and path_remove undoes it.
			name: "path",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				dir := h.Path("work")
				line := strings.Join([]string{
					pathCountCmd(t, s.sh, dir, "pc0"),
					"bm path work", "bm path work",
					pathCountCmd(t, s.sh, dir, "pc1"),
					"bm unpath work",
					pathCountCmd(t, s.sh, dir, "pc2"),
				}, "; ")
				if r := s.Run(line); r.RC != 0 {
					t.Fatalf("rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				for file, want := range map[string]int{"pc0": 0, "pc1": 1, "pc2": 0} {
					if n := outCount(t, h, s, file); n != want {
						t.Fatalf("%s: %d PATH entries for %s, want %d (pc0 before, pc1 after path twice, pc2 after unpath)\ntranscript:\n%s", file, n, dir, want, s.Transcript())
					}
				}
			},
		},
		{
			// initdirs: the manifest export and the __init path_prepend reach a new shell (D-21).
			name:        "initdirs",
			exampleYAML: binDirsYAML,
			setup:       makeBmBin,
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				r := s.RunEnv(pathCountCmd(t, s.sh, h.Path("bm-bin"), "pc"), "MW_EXAMPLE_READY")
				wantEnv(t, s, r, "MW_EXAMPLE_READY", "1")
				if n := outCount(t, h, s, "pc"); n != 1 {
					t.Fatalf("%d PATH entries for %s in a new shell, want exactly 1\ntranscript:\n%s", n, h.Path("bm-bin"), s.Transcript())
				}
			},
		},
		{
			// resource: re-sourcing the init line leaves PATH byte-equal and the
			// functions working (SC2, SHELL-07). A NonInteractive process does not
			// outlive a Run, so it sources the line twice inside one command line.
			name:        "resource",
			exampleYAML: binDirsYAML,
			setup:       makeBmBin,
			check: func(t *testing.T, h *Home, s *Session, mode Mode) {
				twice := initLine(s.sh) + "; " + initLine(s.sh)
				if mode == NonInteractive {
					r := s.RunEnv(pathDumpCmd(s.sh, "p0")+"; "+twice+"; "+pathDumpCmd(s.sh, "p1")+"; bm go work", "MW_EXAMPLE_LAST")
					if r.RC != 0 || r.PWD != h.Path("work") {
						t.Fatalf("bm go work after re-sourcing: rc = %d, PWD = %q\ntranscript:\n%s", r.RC, r.PWD, s.Transcript())
					}
					wantEnv(t, s, r, "MW_EXAMPLE_LAST", "work")
				} else {
					s.Run(pathDumpCmd(s.sh, "p0"))
					for i := 1; i <= 2; i++ {
						if r := s.Run(initLine(s.sh)); r.RC != 0 {
							t.Fatalf("re-sourcing init (#%d) rc = %d\ntranscript:\n%s", i, r.RC, s.Transcript())
						}
					}
					s.Run(pathDumpCmd(s.sh, "p1"))
					assertJump(t, h, s, "bm")
				}
				if before, after := readFile(t, h.Path("out/p0")), readFile(t, h.Path("out/p1")); before != after {
					t.Fatalf("PATH changed by re-sourcing init\n before: %q\n  after: %q", before, after)
				}
			},
		},
		{
			// hostile: every character a shell treats specially in a bookmark path (SC2).
			name: "hostile",
			setup: func(t *testing.T, h *Home) {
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
				h.WriteFile(".config/my-workspace/example.yaml", string(cfg))
			},
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				evil := filepath.Join(h.Dir, "ev il'\"\\\n$(touch PWNED)")
				r := s.RunEnv("bm go evil", "MW_EXAMPLE_LAST")
				if r.RC != 0 || r.PWD != evil {
					t.Fatalf("bm go evil: rc = %d, PWD = %q, want 0 and %q\ntranscript:\n%s", r.RC, r.PWD, evil, s.Transcript())
				}
				wantEnv(t, s, r, "MW_EXAMPLE_LAST", "evil")
				noPwned(t, h.Dir)
			},
		},
		{
			// exitcode: valid directives apply and the add-on's own status is the command's status.
			name: "exitcode",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				r := s.RunEnv(emitCmd(t, s.sh, 3, exportLine("MW_EXAMPLE_A", "kept")), "MW_EXAMPLE_A")
				if r.RC != 3 {
					t.Fatalf("rc = %d, want the add-on's 3\ntranscript:\n%s", r.RC, s.Transcript())
				}
				wantEnv(t, s, r, "MW_EXAMPLE_A", "kept")
			},
		},
		{
			// rejected: one unknown op rejects the whole batch with 65, nothing applied (D-14).
			name: "rejected",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				r := s.RunEnv(emitCmd(t, s.sh, -1,
					exportLine("MW_EXAMPLE_A", "1"),
					cdLine(h.Path("work")),
					`{"op":"bogus"}`), "MW_EXAMPLE_A")
				if r.RC != 65 {
					t.Fatalf("rc = %d, want 65\ntranscript:\n%s", r.RC, s.Transcript())
				}
				wantUnset(t, s, r, "MW_EXAMPLE_A")
				if r.PWD != h.Dir {
					t.Fatalf("PWD = %q after a rejected batch, want the unchanged %q", r.PWD, h.Dir)
				}
				if tr := s.Transcript(); !strings.Contains(tr, "no directives applied") {
					t.Fatalf("transcript lacks the rejection message:\n%s", tr)
				}
			},
		},
		{
			// passthrough: the add-on's own stdout reaches the terminal. The transcript
			// is checked because this is add-on output, not typed input; the bookmark
			// name appears nowhere in what the harness types.
			name:        "passthrough",
			exampleYAML: "schema: 1\nbookmarks:\n  work: @HOME@/work\n  zebra-mark: @HOME@/z\n",
			check: func(t *testing.T, h *Home, s *Session, _ Mode) {
				if r := s.Run("bm list"); r.RC != 0 {
					t.Fatalf("bm list rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if tr := s.Transcript(); !strings.Contains(tr, "zebra-mark") {
					t.Fatalf("bm list output did not reach the terminal\ntranscript:\n%s", tr)
				}
			},
		},
	}
}

// TestConformance runs every table row in every lane, shell and mode (ADDON-07,
// SC1, SC2).
func TestConformance(t *testing.T) {
	cases := confCases()
	ForEachShellMode(t, func(t *testing.T, sh Shell, mode Mode) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				h := NewHome(t)
				config, example := c.files(h)
				h.WriteConfig(config)
				h.WriteFile(".config/my-workspace/example.yaml", example)
				if c.setup != nil {
					c.setup(t, h)
				}
				s := Start(t, h, sh, mode, StartOpts{RCPrelude: c.prelude[sh]})
				c.check(t, h, s, mode)
			})
		}
	})
}

// syntaxGate is the shell's syntax-only mode: bash -n, zsh -n, fish --no-execute.
func syntaxGate(sh Shell, file string) *exec.Cmd {
	switch sh {
	case Bash:
		return exec.Command("bash", "--norc", "--noprofile", "-n", file)
	case Zsh:
		return exec.Command("zsh", "-f", "-n", file)
	}
	return exec.Command("fish", "--no-execute", file)
}

// runSyntaxGate runs the gate with an explicit, isolated environment (fish 3.1
// has no --no-config: isolation is the temp XDG dirs) and returns its status and
// stderr.
func runSyntaxGate(t *testing.T, h *Home, sh Shell, file string) (rc int, stderr string) {
	t.Helper()
	cmd := syntaxGate(sh, file)
	cmd.Dir = h.Dir
	cmd.Env = append(h.Env(), "XDG_DATA_HOME="+h.Path(".local/share"))
	var eb bytes.Buffer
	cmd.Stderr = &eb
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run %v: %v", cmd.Args, err)
		}
		rc = ee.ExitCode()
	}
	return rc, eb.String()
}

// TestInitSyntax applies CLAUDE.md's syntax gates to the real composed init
// output of `my-workspace init <sh>` for a config that enables example, once per
// lane and shell (the output does not depend on the mode). It holds the entry
// function, the bm function, the manifest export and the __init path_prepend.
// Plan 01-02's golden files gate the template text the same way.
func TestInitSyntax(t *testing.T) {
	RequireContainer(t)
	t.Run(Lane(), func(t *testing.T) {
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			t.Run(string(sh), func(t *testing.T) {
				h := NewHome(t)
				writeInitExample(h, "", "")

				cmd := exec.Command(coreBin, "init", string(sh))
				cmd.Dir = h.Dir
				cmd.Env = h.Env()
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				if err := cmd.Run(); err != nil {
					t.Fatalf("my-workspace init %s: %v\nstderr:\n%s", sh, err, stderr.String())
				}
				out := stdout.String()
				for _, want := range []string{"mw", "bm", "MW_EXAMPLE_READY", h.Path("bm-bin")} {
					if !strings.Contains(out, want) {
						t.Fatalf("init output lacks %q (config enables example with bin_dirs):\n%s", want, out)
					}
				}
				file := h.Path("out/init." + string(sh))
				if err := os.WriteFile(file, []byte(out), 0o600); err != nil {
					t.Fatal(err)
				}

				if rc, errOut := runSyntaxGate(t, h, sh, file); rc != 0 || errOut != "" {
					t.Fatalf("%s syntax gate on the init output: rc = %d, stderr = %q\ninit output:\n%s", sh, rc, errOut, out)
				}

				// Control: the gate must reject a truncated script, or a pass above
				// would mean nothing.
				broken := h.Path("out/broken." + string(sh))
				if err := os.WriteFile(broken, []byte("if true\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if sh != Fish {
					if err := os.WriteFile(broken, []byte("if true; then\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if rc, _ := runSyntaxGate(t, h, sh, broken); rc == 0 {
					t.Fatalf("%s syntax gate accepted a truncated if: the gate is not checking anything", sh)
				}
			})
		}
	})
}

package shelltest

import (
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// hostileCorpus is the 41-string quoting corpus of RESEARCH Code Examples
// (SHELL-05): every shell metacharacter class, every quote and backslash
// sequence, control bytes, wide Unicode and one value too large for a pipe
// buffer. The injection payloads (touch PWNED) would leave a marker file if any
// of them were ever executed. dialect_test.go keeps a copy for the pure-Go
// properties; both assert the same length.
func hostileCorpus() []string {
	return []string{
		"",                          // 1 empty
		" ",                         // 2 space
		"'",                         // 3 single quote
		"''",                        // 4 two single quotes
		"it's",                      // 5 embedded single quote
		`"`,                         // 6 double quote
		"$(touch PWNED)",            // 7 command substitution
		"`touch PWNED`",             // 8 backtick command
		`\`,                         // 9 lone backslash
		`a\`,                        // 10 trailing backslash
		`\\`,                        // 11 two backslashes
		`\'`,                        // 12 backslash quote
		`\n`,                        // 13 literal backslash-n
		`a\\b`,                      // 14 doubled backslash inside text
		"\n",                        // 15 real newline
		"-n",                        // 16 echo option
		"-e",                        // 17 echo option
		"~",                         // 18 tilde
		"*",                         // 19 glob
		"héllo wörld 中文",            // 20 unicode
		"\U0001F600 emoji",          // 21 emoji
		";touch PWNED;",             // 22 command separator
		"&",                         // 23 ampersand
		"|",                         // 24 pipe
		"#",                         // 25 comment
		"%s",                        // 26 printf verb
		"\x01\x02",                  // 27 control bytes
		"\t",                        // 28 tab
		"\r",                        // 29 carriage return
		"$HOME",                     // 30 variable
		"{a,b}",                     // 31 brace expansion
		":",                         // 32 colon
		"a:b",                       // 33 colon inside text
		strings.Repeat("x", 100000), // 34 very long
		`'\''`,                      // 35 the POSIX escape sequence itself
		`\'\'`,                      // 36 repeated backslash quote
		"\x7f",                      // 37 DEL
		"\x1b[31m",                  // 38 ANSI escape
		" ",                         // 39 line separator
		"'; touch PWNED; '",         // 40 quote breakout attempt
		`"$(touch PWNED)"`,          // 41 command substitution in double quotes
	}
}

func TestHostileCorpusSize(t *testing.T) {
	if n := len(hostileCorpus()); n != 41 {
		t.Fatalf("corpus has %d strings, want exactly 41", n)
	}
}

// noPwned fails when a file named PWNED exists anywhere under the given roots:
// the marker every injection payload in the corpus would create.
func noPwned(t *testing.T, roots ...string) {
	t.Helper()
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Name() == "PWNED" {
				t.Errorf("PWNED exists at %s: an injected command ran", path)
			}
			return nil
		})
	}
}

// oneShot has a fresh non-interactive shell source script (which holds the
// rendered export) and write $MW_EXAMPLE_Q to a file, returning those bytes. The
// shell gets an explicit environment and a fresh cwd, never the test process's
// own (bash --norc --noprofile, zsh -f, fish with empty XDG dirs: fish 3.1 has
// no --no-config).
func oneShot(t *testing.T, sh Shell, script, cwd, home string) ([]byte, error) {
	t.Helper()
	out := filepath.Join(home, "q.out")
	_ = os.Remove(out)
	const body = `. "$MW_T_SCRIPT"; printf %s "$MW_EXAMPLE_Q" > "$MW_T_OUT"`
	const fishBody = `source "$MW_T_SCRIPT"; printf %s "$MW_EXAMPLE_Q" > "$MW_T_OUT"`
	var cmd *exec.Cmd
	switch sh {
	case Bash:
		cmd = exec.Command("bash", "--norc", "--noprofile", "-c", body)
	case Zsh:
		cmd = exec.Command("zsh", "-f", "-c", body)
	case Fish:
		cmd = exec.Command("fish", "-c", fishBody)
	default:
		t.Fatalf("unknown shell %q", sh)
	}
	cmd.Dir = cwd
	cmd.Env = []string{
		"HOME=" + home,
		"PATH=/opt/mw/bin:/usr/local/bin:/usr/bin:/bin",
		"TERM=dumb",
		"LANG=C.UTF-8",
		"XDG_CONFIG_HOME=" + filepath.Join(home, "xdgc"),
		"XDG_DATA_HOME=" + filepath.Join(home, "xdgd"),
		"MW_T_SCRIPT=" + script,
		"MW_T_OUT=" + out,
	}
	if combined, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s: %v\n%s", sh, err, combined)
	}
	return os.ReadFile(out)
}

// FuzzQuoteRoundTrip is the real-shell oracle for the quoting layer (SHELL-05,
// T-01-08): for every value, the line RenderExport produces, sourced by a real
// bash, zsh and fish, makes the shell read back exactly the original bytes, and
// nothing in the value runs. The seeds are the 41-string corpus and run as
// ordinary test cases in the container; `-test.fuzz` explores beyond them
// (without coverage guidance, since the work happens in child shells).
func FuzzQuoteRoundTrip(f *testing.F) {
	for _, s := range hostileCorpus() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		RequireContainer(t)
		if !utf8.ValidString(s) {
			t.Skip("fish stores invalid UTF-8 bytes specially; the corpus is valid UTF-8")
		}
		home, err := os.MkdirTemp("", "mwq-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(home) })
		cwd := filepath.Join(home, "cwd")
		if err := os.MkdirAll(cwd, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			d := dialectOf(t, sh)
			line, err := d.RenderExport("MW_EXAMPLE_Q", s)
			if strings.ContainsRune(s, 0) {
				if err == nil {
					t.Errorf("%s: RenderExport accepted a NUL byte", sh)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s: RenderExport(%q): %v", sh, s, err)
			}
			script := filepath.Join(home, "script."+string(sh))
			if err := os.WriteFile(script, []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := oneShot(t, sh, script, cwd, home)
			if err != nil {
				t.Errorf("%s: value %q: %v", sh, trunc(s), err)
				continue
			}
			if string(got) != s {
				t.Errorf("%s: read back %q, want %q", sh, trunc(string(got)), trunc(s))
			}
		}
		noPwned(t, cwd, home)
	})
}

func trunc(s string) string {
	if len(s) > 80 {
		return s[:80] + fmt.Sprintf("... (%d bytes)", len(s))
	}
	return s
}

// randomStrings returns n deterministic NUL-free valid-UTF-8 strings of 0 to 64
// runes drawn from ASCII 0x01-0x7f plus a fixed set of multi-byte runes.
func randomStrings(n int) []string {
	r := rand.New(rand.NewSource(1))
	alphabet := make([]rune, 0, 131)
	for c := rune(1); c <= 0x7f; c++ {
		alphabet = append(alphabet, c)
	}
	alphabet = append(alphabet, 'é', '中', '\U0001F600', ' ')
	out := make([]string, n)
	for i := range out {
		runes := make([]rune, r.Intn(65))
		for j := range runes {
			runes[j] = alphabet[r.Intn(len(alphabet))]
		}
		out[i] = string(runes)
	}
	return out
}

// TestQuoteRoundTripBatch is the same oracle through the interactive pty
// session: the corpus plus 200 deterministic random strings, rendered as
// MW_EXAMPLE_Q<i> exports into one script that the live shell sources once and
// then dumps one variable per file. No name ends in PATH (Pitfall 11: fish
// splits *PATH variables on colons).
func TestQuoteRoundTripBatch(t *testing.T) {
	values := append(hostileCorpus(), randomStrings(200)...)
	eachShell(t, func(t *testing.T, sh Shell) {
		RequireContainer(t)
		h := NewHome(t)
		d := dialectOf(t, sh)
		var export, dump strings.Builder
		for i, v := range values {
			line, err := d.RenderExport(fmt.Sprintf("MW_EXAMPLE_Q%d", i), v)
			if err != nil {
				t.Fatalf("RenderExport #%d (%q): %v", i, trunc(v), err)
			}
			export.WriteString(line)
			fmt.Fprintf(&dump, "printf %%s \"$MW_EXAMPLE_Q%d\" > \"$MW_OUT/q%d\"\n", i, i)
		}
		h.WriteFile("batch-export", export.String())
		h.WriteFile("batch-dump", dump.String())
		s := Start(t, h, sh, Interactive, StartOpts{})

		src := "."
		if sh == Fish {
			src = "source"
		}
		for _, f := range []string{"batch-export", "batch-dump"} {
			if r := s.Run(src + " " + h.Path(f)); r.RC != 0 {
				t.Fatalf("%s %s rc = %d\ntranscript:\n%s", src, f, r.RC, trunc(s.Transcript()))
			}
		}
		bad := 0
		for i, v := range values {
			got, err := os.ReadFile(h.Path(fmt.Sprintf("out/q%d", i)))
			if err != nil {
				t.Errorf("value #%d was never dumped: %v", i, err)
				bad++
			} else if string(got) != v {
				t.Errorf("value #%d: read back %q, want %q", i, trunc(string(got)), trunc(v))
				bad++
			}
			if bad > 10 {
				t.Fatal("too many mismatches; stopping")
			}
		}
		noPwned(t, h.Dir)
	})
}

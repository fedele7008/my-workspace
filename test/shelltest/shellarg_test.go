package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"my-workspace/internal/matcher"
	"my-workspace/internal/repoaddon"
)

// TestShellArgRoundTrip is the real-shell oracle for the words doctor, mv and
// relocate print inside command hints (WR-04): bash, zsh and fish read every
// ShellArg word back as the original bytes, nothing in it runs, and a value the
// terminal text is cleaned of becomes a placeholder that is no word at all. A
// leading ~ stays unquoted, so it expands to the user's home in all three.
func TestShellArgRoundTrip(t *testing.T) {
	RequireContainer(t)
	home, err := os.MkdirTemp("", "mwsa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	cwd := filepath.Join(home, "cwd")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	values := append(hostileCorpus(), randomStrings(200)...)
	values = append(values, "my project", "a;b", "$(x)", "it's", `a\b`, `a\`, "한글 폴더")
	// A backslash right before a quoted run that holds a parenthesis: fish 3.1
	// failed the whole line with "Mismatched parenthesis" for these.
	values = append(values, `\)`, `a\(b)`, `x)\(y`, `\'(`, `\\(`)

	for _, sh := range []Shell{Bash, Zsh, Fish} {
		out := filepath.Join(home, "out."+string(sh))
		for _, v := range values {
			if strings.HasPrefix(v, "~") || !utf8.ValidString(v) {
				continue // tilde is covered below; the corpus is valid UTF-8
			}
			word := repoaddon.ShellArg(v)
			if strings.HasPrefix(word, "<") { // only the placeholder starts with "<": a word never does
				if matcher.Sanitize(v) == v {
					t.Errorf("ShellArg(%q) = %q, a placeholder for a value that prints fine", trunc(v), word)
				}
				continue
			}
			if matcher.Sanitize(v) != v {
				t.Errorf("ShellArg(%q) = %q, want the placeholder for an unprintable value", trunc(v), trunc(word))
				continue
			}
			script := filepath.Join(home, "script."+string(sh))
			if err := os.WriteFile(script, []byte("printf %s "+word+" > '"+out+"'\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := oneShot(t, sh, script, cwd, home); err != nil {
				t.Errorf("%s: ShellArg(%q) = %q: %v", sh, trunc(v), trunc(word), err)
				continue
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != v {
				t.Errorf("%s: ShellArg(%q) = %q read back as %q", sh, trunc(v), trunc(word), trunc(string(got)))
			}
		}
		for in, want := range map[string]string{"~": home, "~/": home + "/", "~/my work": home + "/my work", "~/it's": home + "/it's"} {
			script := filepath.Join(home, "tilde."+string(sh))
			if err := os.WriteFile(script, []byte("printf %s "+repoaddon.ShellArg(in)+" > '"+out+"'\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := oneShot(t, sh, script, cwd, home); err != nil {
				t.Errorf("%s: ShellArg(%q): %v", sh, in, err)
				continue
			}
			if got, _ := os.ReadFile(out); string(got) != want {
				t.Errorf("%s: ShellArg(%q) read back as %q, want %q", sh, in, got, want)
			}
		}
	}
	noPwned(t, cwd, home)
}

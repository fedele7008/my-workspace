package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"my-workspace/internal/matcher"
	"my-workspace/internal/rbtaddon"
)

// TestDryRunOptionWordRoundTrip is the real-shell oracle for the words of the rbt
// --dry-run line (T-04-17): an injected `--option=value` word keeps its option name
// unquoted and quotes only the value, and bash, zsh and fish read it back as the
// original bytes as one word, whatever the value holds. A value that starts with ~
// is quoted whole, so no shell expands it after the =.
func TestDryRunOptionWordRoundTrip(t *testing.T) {
	RequireContainer(t)
	home, err := os.MkdirTemp("", "mwdr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	cwd := filepath.Join(home, "cwd")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	values := append(hostileCorpus(), randomStrings(100)...)
	values = append(values, "https://rb.example.com", "core", "a b; rm -rf ~", "it's", `a\b`, "=x", "~/x", "~", "a=b", "한글", "", "-x")

	for _, sh := range []Shell{Bash, Zsh, Fish} {
		out := filepath.Join(home, "out."+string(sh))
		for _, v := range values {
			if !utf8.ValidString(v) || matcher.Sanitize(v) != v {
				continue // an unprintable value is a placeholder, covered by TestShellArgRoundTrip
			}
			tok := "--target-groups=" + v
			word := rbtaddon.QuoteWord(tok)
			script := filepath.Join(home, "script."+string(sh))
			if err := os.WriteFile(script, []byte("printf %s "+word+" > '"+out+"'\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := oneShot(t, sh, script, cwd, home); err != nil {
				t.Errorf("%s: QuoteWord(%q) = %q: %v", sh, trunc(tok), trunc(word), err)
				continue
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tok {
				t.Errorf("%s: QuoteWord(%q) = %q read back as %q", sh, trunc(tok), trunc(word), trunc(string(got)))
			}
		}
	}
	// the common line stays readable
	if got, want := rbtaddon.QuoteWord("--server=https://rb.example.com"), "--server=https://rb.example.com"; got != want {
		t.Errorf("QuoteWord = %q, want %q", got, want)
	}
	if got := rbtaddon.QuoteWord("--x=~/y"); !strings.HasPrefix(got, "'") {
		t.Errorf("QuoteWord(--x=~/y) = %q, want the whole word quoted", got)
	}
	noPwned(t, cwd, home)
}

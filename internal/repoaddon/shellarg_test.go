package repoaddon

import "testing"

// TestShellArgDelegates pins that ShellArg is the shared quoter: the table of
// spellings is TestQuote in internal/shellarg, the real-shell round trip is
// TestShellArgRoundTrip in test/shelltest.
func TestShellArgDelegates(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"prod-7.2", "prod-7.2"},
		{"~/my project", "~/'my project'"},
		{"it's", `'it'\''s'`},
		{`a\b`, `'a'"\\"'b'`},
		{"a\nb", "<name with unprintable characters>"},
	} {
		if got := ShellArg(tc.in); got != tc.want {
			t.Errorf("ShellArg(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

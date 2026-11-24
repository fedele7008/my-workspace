package repoaddon

import "testing"

// TestShellArg pins the spelling of the quoted words (WR-04). The real-shell
// round trip (bash, zsh and fish read every word back as the original bytes) is
// TestShellArgRoundTrip in test/shelltest, which runs in the Docker lanes.
func TestShellArg(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"prod-7.2", "prod-7.2"},
		{"~/work/prod", "~/work/prod"},
		{"~", "~"},
		{"~/", "~/"},
		{"~/my project", "~/'my project'"},
		{"~user/x", `'~user/x'`},
		{"/srv/a b", `'/srv/a b'`},
		{"a;b", `'a;b'`},
		{"$(touch PWNED)", `'$(touch PWNED)'`},
		{"`x`", "'`x`'"},
		{"it's", `'it'\''s'`},
		{`a\b`, `'a'"\\"'b'`},
		{`a\`, `'a'"\\"''`},
		{`\)`, `''"\\"')'`},
		{"", "''"},
		{"*", "'*'"},
		{"a=b", "'a=b'"},
		{"git@example.com:team/x.git", "git@example.com:team/x.git"},
		{"https://***@example.com/x.git", "'https://***@example.com/x.git'"},
		{"héllo 中文", "'héllo 中文'"},
		{"한글", "한글"},
		{"a\nb", unprintableArg},
		{"a\x1bb", unprintableArg},
		{"a\x00b", unprintableArg},
		{"a‮b", unprintableArg},
		{"a\xffb", unprintableArg},
	} {
		if got := ShellArg(tc.in); got != tc.want {
			t.Errorf("ShellArg(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

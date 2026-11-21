package dialect

import (
	"strings"
	"testing"
)

func TestQuotePOSIX(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", `''`},
		{"plain", `'plain'`},
		{"it's", `'it'\''s'`},
		{"'", `''\'''`},
		{`a\b`, `'a\b'`},
		{"$(touch PWNED)", `'$(touch PWNED)'`},
		{"line1\nline2", "'line1\nline2'"},
	}
	for _, c := range cases {
		got, err := QuotePOSIX(c.in)
		if err != nil {
			t.Fatalf("QuotePOSIX(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("QuotePOSIX(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if _, err := QuotePOSIX("a\x00b"); err == nil {
		t.Error("QuotePOSIX accepted a NUL byte")
	}
}

func TestParse(t *testing.T) {
	if s, err := Parse("bash"); err != nil || s != Bash {
		t.Errorf("Parse(bash) = %q, %v", s, err)
	}
	for _, bad := range []string{"", "bogus", "BASH", "bash ", "sh"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
	}
}

func TestRenderEntryBash(t *testing.T) {
	got, err := Bash.RenderEntry("/opt/mw/bin/my-workspace", "mw")
	if err != nil {
		t.Fatal(err)
	}
	want := "\\builtin unalias -- mw 2>/dev/null || :\n" +
		"function mw { \\command '/opt/mw/bin/my-workspace' \"$@\"; }\n"
	if got != want {
		t.Errorf("RenderEntry =\n%q\nwant\n%q", got, want)
	}
	// unalias must sit on its own line, before the function (Pitfall 1).
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], `\builtin unalias -- `) || !strings.HasPrefix(lines[1], "function ") {
		t.Errorf("unexpected layout: %q", lines)
	}
}

func TestRenderEntryQuotesCorePath(t *testing.T) {
	got, err := Bash.RenderEntry("/tmp/o'hara dir/my-workspace", "mw")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `'/tmp/o'\''hara dir/my-workspace'`) {
		t.Errorf("core path not quoted: %q", got)
	}
}

func TestRenderEntryRejectsBadNames(t *testing.T) {
	bad := []string{
		"", "1mw", "-mw", "m w", "mw;touch x", "mw$(x)", "m'w", "mw\n", "mw.x", "a/b",
		"é", strings.Repeat("a", 33),
	}
	for _, n := range bad {
		if out, err := Bash.RenderEntry("/x", n); err == nil || out != "" {
			t.Errorf("RenderEntry accepted name %q (out=%q)", n, out)
		}
	}
	for _, n := range []string{"mw", "rbt-ordinary", "a_b", "A", strings.Repeat("a", 32)} {
		if _, err := Bash.RenderEntry("/x", n); err != nil {
			t.Errorf("RenderEntry rejected %q: %v", n, err)
		}
	}
}

func TestRenderEntryRejectsNULPath(t *testing.T) {
	if _, err := Bash.RenderEntry("/x\x00y", "mw"); err == nil {
		t.Error("accepted NUL in core path")
	}
}

func TestQuoteUnsupportedShell(t *testing.T) {
	if _, err := Shell("bogus").Quote("x"); err == nil {
		t.Error("unknown shell must not quote")
	}
}

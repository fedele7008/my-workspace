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
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		if s, err := Parse(string(sh)); err != nil || s != sh {
			t.Errorf("Parse(%s) = %q, %v", sh, s, err)
		}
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

func TestQuoteFish(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", `''`},
		{"plain", `'plain'`},
		{"it's", `'it\'s'`},
		{`a\b`, `'a\\b'`},
		{`a\b'c`, `'a\\b\'c'`},
		{`\'`, `'\\\''`},
		{"$(touch PWNED)", `'$(touch PWNED)'`},
		{"line1\nline2", "'line1\nline2'"},
	}
	for _, c := range cases {
		got, err := QuoteFish(c.in)
		if err != nil {
			t.Fatalf("QuoteFish(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("QuoteFish(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if _, err := QuoteFish("a\x00b"); err == nil {
		t.Error("QuoteFish accepted a NUL byte")
	}
	// Shell.Quote dispatches: POSIX for bash and zsh, fish rules for fish.
	for sh, want := range map[Shell]string{Bash: `'a'\''b\c'`, Zsh: `'a'\''b\c'`, Fish: `'a\'b\\c'`} {
		if got, err := sh.Quote(`a'b\c`); err != nil || got != want {
			t.Errorf("%s.Quote = %q, %v; want %q", sh, got, err, want)
		}
	}
}

var testSpec = FunctionSpec{Name: "bm", Addon: "example", CommandID: "go"}

func renderFn(t *testing.T, sh Shell) string {
	t.Helper()
	out, err := sh.RenderFunction("/opt/mw/bin/my-workspace", testSpec)
	if err != nil {
		t.Fatalf("%s.RenderFunction: %v", sh, err)
	}
	return out
}

func TestRenderFunctionShape(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		out := renderFn(t, sh)
		if !strings.HasSuffix(out, "\n") {
			t.Errorf("%s: output does not end with a newline", sh)
		}
		if !strings.Contains(out, "my-workspace: bm: mktemp failed; command not run") {
			t.Errorf("%s: missing the mktemp failure message:\n%s", sh, out)
		}
		if !strings.Contains(out, `'/opt/mw/bin/my-workspace' run`) && sh != Fish {
			t.Errorf("%s: core path not quoted before run:\n%s", sh, out)
		}
		if !strings.Contains(out, " -- ") {
			t.Errorf("%s: core call lacks the -- separator", sh)
		}
		if strings.Contains(out, "XDG_RUNTIME_DIR") == false || strings.Contains(out, "TMPDIR") == false {
			t.Errorf("%s: temp dir rule must name XDG_RUNTIME_DIR and TMPDIR", sh)
		}
	}
	for _, sh := range []Shell{Bash, Zsh} {
		lines := strings.Split(renderFn(t, sh), "\n")
		if lines[0] != `\builtin unalias -- bm 2>/dev/null || :` {
			t.Errorf("%s: first line = %q, want the unalias line alone", sh, lines[0])
		}
		if lines[1] != "function bm {" {
			t.Errorf("%s: second line = %q, want the function line alone", sh, lines[1])
		}
	}
	zsh := strings.Split(renderFn(t, Zsh), "\n")
	if strings.TrimSpace(zsh[2]) != "emulate -L zsh" {
		t.Errorf("zsh: first body line = %q, want emulate -L zsh", zsh[2])
	}
	if !strings.Contains(renderFn(t, Zsh), "MW_SHELL=zsh") || !strings.Contains(renderFn(t, Bash), "MW_SHELL=bash") {
		t.Error("MW_SHELL not set per shell")
	}
	fish := strings.Split(renderFn(t, Fish), "\n")
	found := false
	for i, l := range fish {
		if strings.Contains(l, "MW_DIRECTIVE_FILE=$__mw_f MW_SHELL=fish ") {
			found = true
			if i+1 >= len(fish) || strings.TrimSpace(fish[i+1]) != "set -l __mw_rc $status" {
				t.Errorf("fish: line after the core call must capture $status, got %q", fish[i+1])
			}
		}
	}
	if !found {
		t.Error("fish: core call line not found")
	}
	if strings.Contains(renderFn(t, Fish), "^") {
		t.Error("fish output contains a caret (stderr redirect in fish 3.1, Pitfall 8)")
	}
}

func TestRenderNameGuard(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		for _, n := range []string{"", "1x", "a b", "a;b"} {
			if out, err := sh.RenderFunction("/x", FunctionSpec{Name: n, Addon: "example", CommandID: "go"}); err == nil || out != "" {
				t.Errorf("%s.RenderFunction accepted name %q", sh, n)
			}
			if out, err := sh.RenderEntry("/x", n); err == nil || out != "" {
				t.Errorf("%s.RenderEntry accepted name %q", sh, n)
			}
		}
	}
}

func TestRenderFunctionQuotesAddonAndCommand(t *testing.T) {
	hostile := FunctionSpec{Name: "bm", Addon: "a'b$(x)", CommandID: "c d"}
	for sh, want := range map[Shell]string{
		Bash: `run 'a'\''b$(x)' 'c d' -- `,
		Zsh:  `run 'a'\''b$(x)' 'c d' -- `,
		Fish: `run 'a\'b$(x)' 'c d' -- `,
	} {
		out, err := sh.RenderFunction("/x", hostile)
		if err != nil {
			t.Fatalf("%s: %v", sh, err)
		}
		if !strings.Contains(out, want) {
			t.Errorf("%s: add-on and command id not quoted by the dialect quoter; want %q in\n%s", sh, want, out)
		}
	}
	if _, err := Bash.RenderFunction("/x\x00y", testSpec); err == nil {
		t.Error("accepted NUL in core path")
	}
}

func TestRenderCdExport(t *testing.T) {
	cases := []struct {
		sh               Shell
		wantCd, wantExpo string
	}{
		{Bash, "\\builtin cd -- '/a b/it'\\''s'\n", "export NAME='it'\\''s \\ x'\n"},
		{Zsh, "\\builtin cd -- '/a b/it'\\''s'\n", "export NAME='it'\\''s \\ x'\n"},
		{Fish, "builtin cd -- '/a b/it\\'s'\n", "set -gx NAME 'it\\'s \\\\ x'\n"},
	}
	for _, c := range cases {
		cd, err := c.sh.RenderCd("/a b/it's")
		if err != nil || cd != c.wantCd {
			t.Errorf("%s.RenderCd = %q, %v; want %q", c.sh, cd, err, c.wantCd)
		}
		ex, err := c.sh.RenderExport("NAME", `it's \ x`)
		if err != nil || ex != c.wantExpo {
			t.Errorf("%s.RenderExport = %q, %v; want %q", c.sh, ex, err, c.wantExpo)
		}
		if _, err := c.sh.RenderCd("/a\x00b"); err == nil {
			t.Errorf("%s.RenderCd accepted NUL", c.sh)
		}
		if _, err := c.sh.RenderExport("NAME", "a\x00b"); err == nil {
			t.Errorf("%s.RenderExport accepted NUL", c.sh)
		}
	}
}

func TestRenderUnset(t *testing.T) {
	for sh, want := range map[Shell]string{
		Bash: "\\builtin unset MW_EXAMPLE_LAST\n",
		Zsh:  "\\builtin unset MW_EXAMPLE_LAST\n",
		Fish: "set -e MW_EXAMPLE_LAST\n",
	} {
		got, err := sh.RenderUnset("MW_EXAMPLE_LAST")
		if err != nil || got != want {
			t.Errorf("%s RenderUnset = %q, %v; want %q", sh, got, err, want)
		}
	}
	if _, err := Shell("csh").RenderUnset("X"); err == nil {
		t.Error("RenderUnset accepted an unsupported shell")
	}
}

func TestRenderPathPrepend(t *testing.T) {
	bashWant := `case ":${PATH-}:" in *":"'/opt/x y'":"*) ;; *) PATH='/opt/x y'"${PATH:+:$PATH}"; export PATH;; esac` + "\n"
	fishWant := "contains -- '/opt/x y' $PATH; or set -gx PATH '/opt/x y' $PATH\n"
	for sh, want := range map[Shell]string{Bash: bashWant, Zsh: bashWant, Fish: fishWant} {
		got, err := sh.RenderPathPrepend("/opt/x y")
		if err != nil || got != want {
			t.Errorf("%s RenderPathPrepend = %q, %v; want %q", sh, got, err, want)
		}
	}
	if got, err := Fish.RenderPathPrepend("/it's"); err != nil || got != `contains -- '/it\'s' $PATH; or set -gx PATH '/it\'s' $PATH`+"\n" {
		t.Errorf("fish quoting of a quote: %q, %v", got, err)
	}
	if got, err := Bash.RenderPathPrepend("/it's"); err != nil || !strings.Contains(got, `'/it'\''s'`) {
		t.Errorf("posix quoting of a quote: %q, %v", got, err)
	}
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		if _, err := sh.RenderPathPrepend("/a\x00b"); err == nil {
			t.Errorf("%s RenderPathPrepend accepted NUL", sh)
		}
	}
}

func TestRenderPathSet(t *testing.T) {
	cases := []struct {
		sh      Shell
		entries []string
		want    string
	}{
		{Bash, []string{"/c", "/a"}, "PATH='/c:/a'; export PATH\n"},
		{Zsh, []string{"/c", "/a"}, "PATH='/c:/a'; export PATH\n"},
		{Fish, []string{"/c", "/a"}, "set -gx PATH '/c' '/a'\n"},
		{Bash, nil, "PATH=''; export PATH\n"},
		{Fish, nil, "set -gx PATH\n"},
		{Bash, []string{"/it's"}, `PATH='/it'\''s'; export PATH` + "\n"},
		{Fish, []string{"/it's"}, `set -gx PATH '/it\'s'` + "\n"},
	}
	for _, c := range cases {
		got, err := c.sh.RenderPathSet(c.entries)
		if err != nil || got != c.want {
			t.Errorf("%s RenderPathSet(%q) = %q, %v; want %q", c.sh, c.entries, got, err, c.want)
		}
	}
	for _, sh := range []Shell{Bash, Fish} {
		if _, err := sh.RenderPathSet([]string{"/a\x00"}); err == nil {
			t.Errorf("%s RenderPathSet accepted NUL", sh)
		}
	}
}

// hostileCorpus mirrors the 41-string corpus of test/shelltest/quote_test.go.
func hostileCorpus() []string {
	return []string{
		"", " ", "'", "''", "it's", `"`, "$(touch PWNED)", "`touch PWNED`",
		`\`, `a\`, `\\`, `\'`, `\n`, `a\\b`, "\n", "-n", "-e", "~", "*",
		"héllo wörld 中文", "\U0001F600 emoji", ";touch PWNED;", "&", "|", "#", "%s",
		"\x01\x02", "\t", "\r", "$HOME", "{a,b}", ":", "a:b", strings.Repeat("x", 100000),
		`'\''`, `\'\'`, "\x7f", "\x1b[31m", "\u2028", "'; touch PWNED; '", `"$(touch PWNED)"`,
	}
}

// unquotePOSIX decodes one POSIX single-quoted word made of quoted spans and
// the backslash-quote escape between them, as a POSIX shell would.
func unquotePOSIX(t *testing.T, q string) string {
	t.Helper()
	var out strings.Builder
	for i := 0; i < len(q); {
		switch {
		case q[i] == '\'':
			j := strings.IndexByte(q[i+1:], '\'')
			if j < 0 {
				t.Fatalf("unterminated single quote in %q", q)
			}
			out.WriteString(q[i+1 : i+1+j])
			i += j + 2
		case q[i] == '\\' && i+1 < len(q) && q[i+1] == '\'':
			out.WriteByte('\'')
			i += 2
		default:
			t.Fatalf("unquoted byte %q at %d in %q", q[i], i, q)
		}
	}
	return out.String()
}

// unquoteFish decodes one fish single-quoted word: only \\ and \' are escapes.
func unquoteFish(t *testing.T, q string) string {
	t.Helper()
	if len(q) < 2 || q[0] != '\'' || q[len(q)-1] != '\'' {
		t.Fatalf("fish quote %q is not wrapped in single quotes", q)
	}
	var out strings.Builder
	in := q[1 : len(q)-1]
	for i := 0; i < len(in); i++ {
		switch in[i] {
		case '\'':
			t.Fatalf("unescaped single quote at %d in %q", i, q)
		case '\\':
			if i+1 >= len(in) || (in[i+1] != '\\' && in[i+1] != '\'') {
				t.Fatalf("backslash that is not an escape at %d in %q", i, q)
			}
			i++
			out.WriteByte(in[i])
		default:
			out.WriteByte(in[i])
		}
	}
	return out.String()
}

func TestQuoteCorpusProperties(t *testing.T) {
	corpus := hostileCorpus()
	if len(corpus) != 41 {
		t.Fatalf("corpus has %d strings, want 41", len(corpus))
	}
	for _, s := range corpus {
		p, err := QuotePOSIX(s)
		if err != nil {
			t.Fatalf("QuotePOSIX(%.20q): %v", s, err)
		}
		if p[0] != '\'' || p[len(p)-1] != '\'' {
			t.Errorf("QuotePOSIX(%.20q) = %.30q: not wrapped in single quotes", s, p)
		}
		if got := unquotePOSIX(t, p); got != s {
			t.Errorf("QuotePOSIX(%.20q) decodes to %.20q", s, got)
		}
		f, err := QuoteFish(s)
		if err != nil {
			t.Fatalf("QuoteFish(%.20q): %v", s, err)
		}
		if got := unquoteFish(t, f); got != s {
			t.Errorf("QuoteFish(%.20q) decodes to %.20q", s, got)
		}
	}
	for _, q := range []func(string) (string, error){QuotePOSIX, QuoteFish} {
		if _, err := q("a\x00b"); err == nil {
			t.Error("a quoter accepted a NUL byte")
		}
	}
}

// TestRenderComplete (D-07, T-03.2-24): every shell has completer templates; the
// name is validated, and the core path, add-on and command id are quoted with the
// rules of that shell (a core path with spaces and quotes stays one word).
func TestRenderComplete(t *testing.T) {
	if Shell("tcsh").HasCompletion() {
		t.Error("an unknown shell has no completer templates")
	}
	if _, err := Shell("tcsh").RenderCompletePrelude(); err == nil {
		t.Error("tcsh.RenderCompletePrelude: want an error")
	}
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			if !sh.HasCompletion() {
				t.Fatalf("%s has completer templates", sh)
			}
			for _, bad := range []string{"r j; touch x", "", "1rj", "rj$(x)", "r'j"} {
				if _, err := sh.RenderComplete("/c", FunctionSpec{Name: bad, Addon: "repo", CommandID: "jump"}); err == nil {
					t.Errorf("name %q fails the charset and must be refused", bad)
				}
			}
			core, addon, cmd := "/o'dd/co re", "re'po", "ju$mp"
			got, err := sh.RenderComplete(core, FunctionSpec{Name: "rj", Addon: addon, CommandID: cmd})
			if err != nil {
				t.Fatal(err)
			}
			qc, _ := sh.Quote(core)
			qa, _ := sh.Quote(addon)
			qm, _ := sh.Quote(cmd)
			if want := qc + " __complete-fn " + qa + " " + qm; !strings.Contains(got, want) {
				t.Errorf("RenderComplete lacks the quoted words %q:\n%s", want, got)
			}
			if strings.Contains(got, core) || strings.Contains(got, addon) {
				t.Errorf("an unquoted core path or add-on name reached the stub:\n%s", got)
			}
			pre, err := sh.RenderCompletePrelude()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(pre, "__mw_complete") || !strings.Contains(pre, "2>/dev/null") {
				t.Errorf("the prelude lacks __mw_complete or silences nothing:\n%s", pre)
			}
			switch sh {
			case Bash:
				want := `__mw_c_rj() { __mw_complete '/o'\''dd/co re' __complete-fn 're'\''po' 'ju$mp'; }` + "\n" +
					`\builtin complete -F __mw_c_rj -- rj 2>/dev/null || :` + "\n"
				if got != want {
					t.Errorf("RenderComplete = %q, want %q", got, want)
				}
				for _, need := range []string{"__mw_complete()", `printf '%q'`, "compopt -o nospace"} {
					if !strings.Contains(pre, need) {
						t.Errorf("the prelude lacks %q:\n%s", need, pre)
					}
				}
			case Zsh:
				for _, need := range []string{"__mw_register rj", "__mw_c_rj()"} {
					if !strings.Contains(got, need) {
						t.Errorf("RenderComplete lacks %q:\n%s", need, got)
					}
				}
				// compinit belongs to the user: init must never call it (Pitfall 3).
				if strings.Contains(pre+got, "compinit") {
					t.Errorf("the zsh completer mentions compinit:\n%s%s", pre, got)
				}
				for _, need := range []string{"emulate -L zsh", "compadd -l", "__mw_complete_late", "precmd_functions"} {
					if !strings.Contains(pre, need) {
						t.Errorf("the prelude lacks %q:\n%s", need, pre)
					}
				}
				if strings.Contains(pre, "compadd -Q") || strings.Contains(pre, " -Q ") {
					t.Errorf("compadd must not be given -Q, so zsh quotes the candidates:\n%s", pre)
				}
			case Fish:
				for _, need := range []string{"complete -c rj -e", "complete -c rj -f -a '(__mw_c_rj)'", "function __mw_c_rj"} {
					if !strings.Contains(got, need) {
						t.Errorf("RenderComplete lacks %q:\n%s", need, got)
					}
				}
				if !strings.Contains(pre, "commandline -opc") || !strings.Contains(pre, "commandline -ct") {
					t.Errorf("the prelude must read the words with commandline -opc and -ct:\n%s", pre)
				}
			}
		})
	}
}

// TestRenderEntryComplete (T-01-01, FB-03): the entry stub names the core's own
// __complete, splices only a name that passes the charset, quotes the core path and
// is wired to the entry name in every shell.
func TestRenderEntryComplete(t *testing.T) {
	for _, sh := range allShells {
		t.Run(string(sh), func(t *testing.T) {
			for _, bad := range []string{"m w; touch x", "", "1mw", "mw$(x)", "m'w"} {
				if _, err := sh.RenderEntryComplete("/c", bad); err == nil {
					t.Errorf("name %q fails the charset and must be refused", bad)
				}
			}
			core := "/o'dd/co re"
			got, err := sh.RenderEntryComplete(core, "mw")
			if err != nil {
				t.Fatal(err)
			}
			qc, _ := sh.Quote(core)
			if want := qc + " __complete"; !strings.Contains(got, want) {
				t.Errorf("RenderEntryComplete lacks %q:\n%s", want, got)
			}
			if strings.Contains(got, core) || strings.Contains(got, "__complete-fn") {
				t.Errorf("an unquoted core path or an add-on call reached the entry stub:\n%s", got)
			}
			switch sh {
			case Bash:
				want := `__mw_e_mw() { __mw_complete '/o'\''dd/co re' __complete; }` + "\n" +
					`\builtin complete -F __mw_e_mw -- mw 2>/dev/null || :` + "\n"
				if got != want {
					t.Errorf("RenderEntryComplete = %q, want %q", got, want)
				}
			case Zsh:
				for _, need := range []string{"__mw_e_mw()", "__mw_register mw e"} {
					if !strings.Contains(got, need) {
						t.Errorf("RenderEntryComplete lacks %q:\n%s", need, got)
					}
				}
			case Fish:
				for _, need := range []string{"function __mw_e_mw", "complete -c mw -e", "complete -c mw -f -a '(__mw_e_mw)'"} {
					if !strings.Contains(got, need) {
						t.Errorf("RenderEntryComplete lacks %q:\n%s", need, got)
					}
				}
			}
		})
	}
}

// outsideSingleQuotes returns s with every single-quoted segment removed, the way
// a POSIX shell reads it: what is left is the text the shell would interpret. A
// backslash outside quotes escapes the next character, which is how the quoter
// writes an embedded quote (quote, backslash, quote, quote), so that quote does
// not open a segment.
func outsideSingleQuotes(s string) string {
	var b strings.Builder
	in := false
	for i := 0; i < len(s); i++ {
		switch {
		case in && s[i] == '\'':
			in = false
		case in:
		case s[i] == '\'':
			in = true
		case s[i] == '\\' && i+1 < len(s):
			i++ // the escaped character is a literal, not syntax
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// outsideFishQuotes is outsideSingleQuotes for fish: inside single quotes a
// backslash escapes the next character (only \\ and \' mean anything there), so
// an escaped quote does not close the segment; outside quotes it escapes the next
// character as well.
func outsideFishQuotes(s string) string {
	var b strings.Builder
	in := false
	for i := 0; i < len(s); i++ {
		switch {
		case in && s[i] == '\\' && i+1 < len(s):
			i++
		case in && s[i] == '\'':
			in = false
		case in:
		case s[i] == '\'':
			in = true
		case s[i] == '\\' && i+1 < len(s):
			i++
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// TestRenderWrap (T-04-01, T-04-49): RenderWrap and RenderWrapOriginal refuse a
// name that is not the anchored charset and a wrapped command that is not a plain
// program name, before anything is spliced; a hostile core path renders as one
// inert word. Every case runs for bash, zsh and fish; the fish wrapper keeps to
// the fish 3.1 floor (no &&, || or $( )).
func TestRenderWrap(t *testing.T) {
	spec := FunctionSpec{Name: "rbt", Addon: "rbt", CommandID: "rbt", Wrap: "rbt", Kind: KindWrap}
	orig := FunctionSpec{Name: "rbt-ordinary", Addon: "rbt", CommandID: "rbt", Wrap: "rbt", Kind: KindOriginal}

	t.Run("shape", func(t *testing.T) {
		for _, tc := range []struct {
			sh       Shell
			wrapWant []string
			origWant string
		}{
			{Bash, []string{
				`function rbt {`,
				`[ ! -x '/opt/mw/bin/my-workspace' ]`,
				`run --wrap 'rbt' 'rbt' 'rbt' -- "$@"`,
				// the message is two adjacent single-quoted words, the wrapped command quoted
				// on its own, which the shell joins into one
				`core binary not found; running the original ''rbt'`,
				`mktemp failed; running the original ''rbt'`,
				`\command 'rbt' "$@"`,
			}, "\\builtin unalias -- rbt-ordinary 2>/dev/null || :\n" +
				"function rbt-ordinary { \\command 'rbt' \"$@\"; }\n"},
			{Zsh, []string{
				`function rbt {`,
				`emulate -L zsh`,
				`[ ! -x '/opt/mw/bin/my-workspace' ]`,
				`MW_SHELL=zsh '/opt/mw/bin/my-workspace' run --wrap 'rbt' 'rbt' 'rbt' -- "$@"`,
				`core binary not found; running the original ''rbt'`,
				`mktemp failed; running the original ''rbt'`,
				`\command 'rbt' "$@"`,
			}, "\\builtin unalias -- rbt-ordinary 2>/dev/null || :\n" +
				"function rbt-ordinary { \\command 'rbt' \"$@\"; }\n"},
			{Fish, []string{
				`function rbt --description 'my-workspace: rbt rbt'`,
				`if not test -x '/opt/mw/bin/my-workspace'`,
				`MW_SHELL=fish '/opt/mw/bin/my-workspace' run --wrap 'rbt' 'rbt' 'rbt' -- $argv`,
				`core binary not found; running the original ''rbt'`,
				`mktemp failed; running the original ''rbt'`,
				`command 'rbt' $argv`,
				`return $status`,
			}, "function rbt-ordinary --description 'my-workspace: original rbt'\n" +
				"    command 'rbt' $argv\n" +
				"end\n"},
		} {
			t.Run(string(tc.sh), func(t *testing.T) {
				got, err := tc.sh.RenderWrap("/opt/mw/bin/my-workspace", spec)
				if err != nil {
					t.Fatal(err)
				}
				for _, want := range tc.wrapWant {
					if !strings.Contains(got, want) {
						t.Errorf("RenderWrap lacks %q:\n%s", want, got)
					}
				}
				if tc.sh == Fish {
					for _, bad := range []string{"&&", "||", "$("} {
						if strings.Contains(got, bad) {
							t.Errorf("fish RenderWrap contains %q (fish 3.1 has none of them):\n%s", bad, got)
						}
					}
				}
				got2, err := tc.sh.RenderWrapOriginal(orig)
				if err != nil {
					t.Fatal(err)
				}
				if got2 != tc.origWant {
					t.Errorf("RenderWrapOriginal =\n%q\nwant\n%q", got2, tc.origWant)
				}
			})
		}
	})

	t.Run("hostile names", func(t *testing.T) {
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			for _, n := range []string{"rbt;x", "rbt-ördinary", strings.Repeat("a", 33), "", "1rbt", "r bt", "rbt$(x)"} {
				s, o := spec, orig
				s.Name, o.Name = n, n
				if out, err := sh.RenderWrap("/x", s); err == nil || out != "" {
					t.Errorf("%s: RenderWrap accepted name %q (out=%q)", sh, n, out)
				}
				if out, err := sh.RenderWrapOriginal(o); err == nil || out != "" {
					t.Errorf("%s: RenderWrapOriginal accepted name %q (out=%q)", sh, n, out)
				}
			}
		}
	})

	t.Run("hostile wrapped command", func(t *testing.T) {
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			for _, c := range []string{"rbt;x", "-p", "", "r bt", "rbt$(x)", "rbt\n", strings.Repeat("a", 65)} {
				s, o := spec, orig
				s.Wrap, o.Wrap = c, c
				if out, err := sh.RenderWrap("/x", s); err == nil || out != "" {
					t.Errorf("%s: RenderWrap accepted wrapped command %q (out=%q)", sh, c, out)
				}
				if out, err := sh.RenderWrapOriginal(o); err == nil || out != "" {
					t.Errorf("%s: RenderWrapOriginal accepted wrapped command %q (out=%q)", sh, c, out)
				}
			}
		}
	})

	t.Run("hostile core path", func(t *testing.T) {
		const core = "/tmp/a b/it's $(x)/my-workspace"
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			got, err := sh.RenderWrap(core, spec)
			if err != nil {
				t.Fatal(err)
			}
			q, _ := sh.Quote(core)
			if strings.Count(got, q) < 2 {
				t.Errorf("%s: core path not quoted as %s in both uses:\n%s", sh, q, got)
			}
			outside := outsideSingleQuotes(got)
			if sh == Fish {
				outside = outsideFishQuotes(got)
			}
			for _, bad := range []string{"$(x)", "a b", "workspace"} {
				if strings.Contains(outside, bad) {
					t.Errorf("%s: %q reaches the shell unquoted:\n%s", sh, bad, got)
				}
			}
		}
	})

	t.Run("NUL", func(t *testing.T) {
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			if out, err := sh.RenderWrap("/x\x00y", spec); err == nil || out != "" {
				t.Errorf("%s: RenderWrap accepted a NUL core path (out=%q)", sh, out)
			}
		}
	})
}

package dialect

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

var allShells = []Shell{Bash, Zsh, Fish}

// generatedText is every piece of generated code of sh that invokes a word:
// the entry and add-on functions and the directive lines init can emit.
func generatedText(t *testing.T, sh Shell) string {
	t.Helper()
	var b strings.Builder
	entry, err := sh.RenderEntry("/opt/mw/bin/my-workspace", "mw")
	if err != nil {
		t.Fatalf("RenderEntry: %v", err)
	}
	fn, err := sh.RenderFunction("/opt/mw/bin/my-workspace", FunctionSpec{Name: "bm", Addon: "example", CommandID: "go"})
	if err != nil {
		t.Fatalf("RenderFunction: %v", err)
	}
	b.WriteString(entry + fn)
	if sh.hasWrap() {
		// The wrapper and the escape hatch invoke words too.
		wrap, err := sh.RenderWrap("/opt/mw/bin/my-workspace", FunctionSpec{Name: "rbt", Addon: "rbt", CommandID: "rbt", Wrap: "rbt", Kind: KindWrap})
		if err != nil {
			t.Fatalf("RenderWrap: %v", err)
		}
		orig, err := sh.RenderWrapOriginal(FunctionSpec{Name: "rbt-ordinary", Addon: "rbt", CommandID: "rbt", Wrap: "rbt", Kind: KindOriginal})
		if err != nil {
			t.Fatalf("RenderWrapOriginal: %v", err)
		}
		b.WriteString(wrap + orig)
	}
	if sh.HasCompletion() {
		// The completer is generated code too: the shared prelude and one stub.
		pre, err := sh.RenderCompletePrelude()
		if err != nil {
			t.Fatalf("RenderCompletePrelude: %v", err)
		}
		comp, err := sh.RenderComplete("/opt/mw/bin/my-workspace", FunctionSpec{Name: "bm", Addon: "example", CommandID: "go"})
		if err != nil {
			t.Fatalf("RenderComplete: %v", err)
		}
		ecomp, err := sh.RenderEntryComplete("/opt/mw/bin/my-workspace", "mw")
		if err != nil {
			t.Fatalf("RenderEntryComplete: %v", err)
		}
		b.WriteString(pre + comp + ecomp)
	}
	for _, render := range []func() (string, error){
		func() (string, error) { return sh.RenderPathPrepend("/x") },
		func() (string, error) { return sh.RenderExport("A", "b") },
		func() (string, error) { return sh.RenderCd("/x") },
		func() (string, error) { return sh.RenderUnset("A") },
	} {
		line, err := render()
		if err != nil {
			t.Fatalf("render directive: %v", err)
		}
		b.WriteString(line)
	}
	return b.String()
}

// TestTemplateWords: every word is really used by the generated code of that
// shell (so the list cannot rot into folklore), and the words the code cannot do
// without are all in it.
func TestTemplateWords(t *testing.T) {
	required := map[Shell][]string{
		Bash: {"[", "break", "builtin", "command", "continue", "export", "for", "function", "if", "return"},
		Zsh:  {"[", "break", "builtin", "command", "compadd", "compdef", "continue", "emulate", "export", "for", "function", "local", "return"},
		Fish: {"break", "builtin", "command", "contains", "continue", "end", "for", "function", "if", "return", "set", "source", "test"},
	}
	for _, sh := range allShells {
		t.Run(string(sh), func(t *testing.T) {
			words := TemplateWords(sh)
			if len(words) == 0 {
				t.Fatalf("TemplateWords(%s) is empty", sh)
			}
			if !sort.StringsAreSorted(words) {
				t.Errorf("TemplateWords(%s) = %v, want sorted", sh, words)
			}
			text := generatedText(t, sh)
			for _, w := range words {
				re := regexp.MustCompile(`(^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(w) + `($|[^A-Za-z0-9_-])`)
				if !re.MatchString(text) {
					t.Errorf("TemplateWords(%s) lists %q but the generated code never uses it:\n%s", sh, w, text)
				}
			}
			have := map[string]bool{}
			for _, w := range words {
				have[w] = true
			}
			for _, w := range required[sh] {
				if !have[w] {
					t.Errorf("TemplateWords(%s) = %v lacks %q", sh, words, w)
				}
			}
		})
	}
}

// TestShellNamesCommitted: the embedded lists exist for every lane, shell and
// kind, sorted and without duplicates.
func TestShellNamesCommitted(t *testing.T) {
	for _, lane := range Lanes {
		for _, sh := range allShells {
			for _, kind := range []string{"builtins", "reserved"} {
				list := ShellNames(lane, sh, kind)
				if len(list) == 0 {
					t.Errorf("no committed list %s-%s-%s", lane, sh, kind)
					continue
				}
				for i := 1; i < len(list); i++ {
					if list[i-1] >= list[i] {
						t.Errorf("%s-%s-%s is not sorted and unique at %q, %q", lane, sh, kind, list[i-1], list[i])
					}
				}
			}
		}
	}
	if got := ShellNames("nolane", Bash, "builtins"); got != nil {
		t.Errorf("unknown lane gave %v, want nil", got)
	}
}

func TestReservedOrBuiltin(t *testing.T) {
	for _, tc := range []struct {
		sh       Shell
		name     string
		wantKind string
		wantOK   bool
	}{
		{Zsh, "r", KindBuiltin, true},
		{Bash, "r", "", false},
		{Fish, "r", "", false},
		{Bash, "cd", KindBuiltin, true},
		{Bash, "if", KindReserved, true},
		{Zsh, "if", KindReserved, true},
		{Fish, "if", KindReserved, true},
		{Fish, "string", KindReserved, true}, // refused by fish 3.3+, builtin everywhere
		{Bash, "string", "", false},
		{Fish, "time", KindReserved, true}, // refused in min and latest only: the union applies
		{Bash, "kubectl", "", false},
		{Bash, "R", "", false}, // case-sensitive
	} {
		kind, ok := ReservedOrBuiltin(tc.sh, tc.name)
		if ok != tc.wantOK || kind != tc.wantKind {
			t.Errorf("ReservedOrBuiltin(%s, %q) = (%q, %v), want (%q, %v)", tc.sh, tc.name, kind, ok, tc.wantKind, tc.wantOK)
		}
	}
}

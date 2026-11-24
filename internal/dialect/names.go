package dialect

import (
	"embed"
	"sort"
	"strings"
	"sync"
)

// shellNamesFS holds the builtin and reserved-word lists generated from the real
// shells of every test lane (make gen-shell-names, D-19). The README keeps the
// directory non-empty so the package still builds before the lists exist.
//
//go:embed shellnames
var shellNamesFS embed.FS

// Lanes are the test lanes the lists are enumerated in, in the order of the
// Makefile.
var Lanes = []string{"min", "fish31", "latest"}

// Kinds of shell names the lists hold.
const (
	KindBuiltin  = "builtin"
	KindReserved = "reserved"
)

var (
	namesOnce sync.Once
	// names maps "<lane>-<shell>-<builtins|reserved>" to the sorted list.
	names map[string][]string
)

func loadNames() {
	names = map[string][]string{}
	ents, err := shellNamesFS.ReadDir("shellnames")
	if err != nil {
		return
	}
	for _, e := range ents {
		file := e.Name()
		key, ok := strings.CutSuffix(file, ".txt")
		if !ok {
			continue
		}
		data, err := shellNamesFS.ReadFile("shellnames/" + file)
		if err != nil {
			continue
		}
		var list []string
		for _, l := range strings.Split(string(data), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				list = append(list, l)
			}
		}
		sort.Strings(list)
		names[key] = list
	}
}

// ShellNames returns the committed names of one kind ("builtins" or "reserved")
// for shell sh as enumerated in lane, sorted. It returns nil for an unknown
// lane, shell or kind. The caller owns the returned slice.
func ShellNames(lane string, sh Shell, kind string) []string {
	namesOnce.Do(loadNames)
	return append([]string(nil), names[lane+"-"+string(sh)+"-"+kind]...)
}

// ReservedOrBuiltin reports whether name is a reserved word or a builtin of sh,
// as the union over ALL lanes: the version of the user's real shell is unknown
// when init runs, so a name that is a builtin of any tested version is treated as
// one (D-19). kind is KindReserved or KindBuiltin; a name that is both is reported
// as reserved. Matching is exact and case-sensitive, as in the shells.
func ReservedOrBuiltin(sh Shell, name string) (kind string, ok bool) {
	namesOnce.Do(loadNames)
	for _, k := range []struct{ file, kind string }{{"reserved", KindReserved}, {"builtins", KindBuiltin}} {
		for _, lane := range Lanes {
			list := names[lane+"-"+string(sh)+"-"+k.file]
			if i := sort.SearchStrings(list, name); i < len(list) && list[i] == name {
				return k.kind, true
			}
		}
	}
	return "", false
}

// templateWords are the words the generated code of each shell invokes in a way
// a user function of the same name could hijack (T-01-21). A backslash prefix
// defeats an alias but not a function, so the bash and zsh `\builtin` and
// `\command` prefixes count: the words are builtin and command themselves. Words
// that only appear behind a prefix (printf, cd, rm, mktemp) are not listed (nor are
// the fish completer's commandline, complete, string and count, which it calls
// as `builtin ...`); compadd and compdef are listed because zsh offers no way to
// protect them from a function of the same name, and so is the fish entry
// completer's math (it also calls fish's own __fish_complete_* helpers, whose names
// no user-chosen name can match); local
// and unalias are, as the research's conservative set, although \builtin protects
// them. Each word must occur in the generated code of that shell, which
// TestTemplateWords asserts, so the list cannot drift from the templates.
var templateWords = map[Shell][]string{
	Bash: {"[", "break", "builtin", "case", "command", "continue", "do", "done", "esac", "export", "fi", "for", "function", "if", "local", "return", "then", "unalias"},
	Zsh:  {"[", "break", "builtin", "case", "command", "compadd", "compdef", "continue", "do", "done", "else", "emulate", "esac", "export", "fi", "for", "function", "if", "local", "return", "then", "unalias"},
	Fish: {"and", "break", "builtin", "command", "contains", "continue", "end", "for", "function", "if", "math", "or", "return", "set", "source", "test"},
}

// TemplateWords returns the sorted template-internal words of sh (see
// templateWords). The caller owns the returned slice.
func TemplateWords(sh Shell) []string {
	w := append([]string(nil), templateWords[sh]...)
	sort.Strings(w)
	return w
}

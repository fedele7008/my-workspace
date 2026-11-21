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

// TemplateWords returns the words the generated code of sh invokes in a way a
// user function of the same name could hijack. This stub is replaced when the
// name tiers are completed (Plan 01-10 Task 2).
func TemplateWords(sh Shell) []string { return nil }

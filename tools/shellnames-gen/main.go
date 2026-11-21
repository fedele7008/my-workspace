// Command shellnames-gen turns the MWNAMES lines printed by the shell tests
// (TestDumpShellNames, one run per lane) into the committed list files under
// internal/dialect/shellnames. It is a host-side developer tool run by
// make gen-shell-names; all text processing happens here, in Go, so nothing
// depends on the macOS versus Linux flavor of sed or awk.
//
// Input line format: MWNAMES <lane> <shell> <builtins|reserved> <name>
// Output: <out>/<lane>-<shell>-<kind>.txt, sorted, unique, one name per line.
// Every one of the 18 combinations (3 lanes x 3 shells x 2 kinds) must be seen,
// or nothing is written and the exit status is non-zero.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var (
	lanes  = []string{"min", "fish31", "latest"}
	shells = []string{"bash", "zsh", "fish"}
	kinds  = []string{"builtins", "reserved"}
)

func contains(set []string, s string) bool {
	for _, x := range set {
		if x == s {
			return true
		}
	}
	return false
}

// parse reads MWNAMES lines from in and returns the names per file key
// (<lane>-<shell>-<kind>). Lines that do not start with the MWNAMES marker are
// ignored (go test -v prints its own lines around ours); a marker line that is
// malformed is an error, so a corrupted run cannot produce a quiet partial list.
func parse(in io.Reader) (map[string]map[string]bool, error) {
	got := map[string]map[string]bool{}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if !strings.HasPrefix(line, "MWNAMES ") {
			continue
		}
		f := strings.Split(line, " ")
		if len(f) != 5 || f[4] == "" {
			return nil, fmt.Errorf("line %d: malformed MWNAMES line %q", n, line)
		}
		lane, sh, kind, name := f[1], f[2], f[3], f[4]
		if !contains(lanes, lane) || !contains(shells, sh) || !contains(kinds, kind) {
			return nil, fmt.Errorf("line %d: unknown lane, shell or kind in %q", n, line)
		}
		key := lane + "-" + sh + "-" + kind
		if got[key] == nil {
			got[key] = map[string]bool{}
		}
		got[key][name] = true
	}
	return got, sc.Err()
}

// missing lists the combinations absent from got.
func missing(got map[string]map[string]bool) []string {
	var out []string
	for _, l := range lanes {
		for _, s := range shells {
			for _, k := range kinds {
				if key := l + "-" + s + "-" + k; len(got[key]) == 0 {
					out = append(out, key)
				}
			}
		}
	}
	return out
}

// write stores every list under dir, creating it when needed.
func write(dir string, got map[string]map[string]bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for key, set := range got {
		names := make([]string, 0, len(set))
		for n := range set {
			names = append(names, n)
		}
		sort.Strings(names)
		data := strings.Join(names, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(dir, key+".txt"), []byte(data), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func run(in io.Reader, dir string) error {
	got, err := parse(in)
	if err != nil {
		return err
	}
	if m := missing(got); len(m) > 0 {
		return fmt.Errorf("incomplete input, no names seen for %d of 18 lists (nothing written): %s", len(m), strings.Join(m, ", "))
	}
	return write(dir, got)
}

func main() {
	out := flag.String("out", "internal/dialect/shellnames", "directory the list files are written to")
	flag.Parse()
	if err := run(os.Stdin, *out); err != nil {
		fmt.Fprintln(os.Stderr, "shellnames-gen:", err)
		os.Exit(1)
	}
}

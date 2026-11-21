package shelltest

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
)

// The per-lane enumeration of shell builtins and reserved words (D-19). The
// committed lists under internal/dialect/shellnames are generated from these
// helpers (make gen-shell-names, through TestDumpShellNames) and checked against
// them in every lane (TestShellNamesDrift).

const (
	kindBuiltins = "builtins"
	kindReserved = "reserved"
)

// fishRefused is the RESEARCH Pattern 6 list of names `function NAME; end`
// refuses somewhere between fish 3.1 and 4.9. Each candidate is still tried in
// the live fish: a name stays in the committed list only if this lane's fish
// really refuses it, so the list is never a copy of memory.
var fishRefused = []string{
	"[", "_", "and", "argparse", "begin", "break", "builtin", "case", "command",
	"continue", "else", "end", "eval", "exec", "for", "function", "if", "not",
	"or", "read", "return", "set", "status", "string", "switch", "test", "time",
	"while",
}

// enumEnv is the explicit environment of an enumeration process: nothing is
// inherited, and HOME is a fresh directory so no rc of any shell is read.
func enumEnv(home string) []string {
	return []string{
		"HOME=" + home,
		"PATH=/opt/mw/bin:/usr/local/bin:/usr/bin:/bin",
		"TERM=dumb",
		"LANG=C.UTF-8",
		"XDG_CONFIG_HOME=" + home + "/.config",
		"XDG_CACHE_HOME=" + home + "/.cache",
		"XDG_DATA_HOME=" + home + "/.local/share",
		"ZDOTDIR=" + home,
	}
}

// enumRun runs argv and returns its stdout split into non-empty lines.
func enumRun(t *testing.T, home string, argv ...string) []string {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = home
	cmd.Env = enumEnv(home)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v\nstderr:\n%s", strings.Join(argv, " "), err, stderr.String())
	}
	var out []string
	for _, l := range strings.Split(stdout.String(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// sortedUnique returns the names sorted and without duplicates.
func sortedUnique(names []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// enumerateShell returns the live builtin and reserved-word names of sh in this
// lane, sorted and unique, keyed by kind.
func enumerateShell(t *testing.T, sh Shell) map[string][]string {
	t.Helper()
	home, err := os.MkdirTemp(os.Getenv("HOME"), "mwnames-")
	if err != nil {
		t.Fatalf("create enumeration home: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })

	var builtins, reserved []string
	switch sh {
	case Bash:
		builtins = enumRun(t, home, "bash", "--norc", "--noprofile", "-c", "compgen -b")
		reserved = enumRun(t, home, "bash", "--norc", "--noprofile", "-c", "compgen -k")
	case Zsh:
		builtins = enumRun(t, home, "zsh", "-f", "-c", "print -rl -- ${(k)builtins}")
		reserved = enumRun(t, home, "zsh", "-f", "-c", "print -rl -- ${(k)reswords}")
	case Fish:
		builtins = enumRun(t, home, "fish", "-c", "builtin -n")
		for _, name := range sortedUnique(append(append([]string(nil), builtins...), fishRefused...)) {
			q, qerr := dialect.QuoteFish(name)
			if qerr != nil {
				t.Fatalf("quote candidate %q: %v", name, qerr)
			}
			cmd := exec.Command("fish", "-c", "function "+q+"; end")
			cmd.Dir = home
			cmd.Env = enumEnv(home)
			if err := cmd.Run(); err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatalf("run fish for candidate %q: %v", name, err)
				}
				reserved = append(reserved, name)
			}
		}
	default:
		t.Fatalf("unknown shell %q", sh)
	}
	if len(builtins) == 0 || len(reserved) == 0 {
		t.Fatalf("%s: enumeration found %d builtins and %d reserved words; the shell did not answer", sh, len(builtins), len(reserved))
	}
	return map[string][]string{kindBuiltins: sortedUnique(builtins), kindReserved: sortedUnique(reserved)}
}

var enumShells = []Shell{Bash, Zsh, Fish}

// TestDumpShellNames prints the enumeration of this lane as MWNAMES lines, the
// input of tools/shellnames-gen. It runs only when MW_DUMP_NAMES=1, and only in a
// lane; make gen-shell-names is the one place that sets it.
func TestDumpShellNames(t *testing.T) {
	if os.Getenv("MW_DUMP_NAMES") != "1" {
		t.Skip("MW_DUMP_NAMES is not 1; run make gen-shell-names to regenerate the lists")
	}
	RequireContainer(t)
	lane := Lane()
	for _, sh := range enumShells {
		got := enumerateShell(t, sh)
		for _, kind := range []string{kindBuiltins, kindReserved} {
			for _, name := range got[kind] {
				fmt.Printf("MWNAMES %s %s %s %s\n", lane, sh, kind, name)
			}
		}
	}
}

// diffNames returns the names only in live (added) and only in committed
// (removed), both sorted.
func diffNames(live, committed []string) (added, removed []string) {
	in := func(set []string) map[string]bool {
		m := map[string]bool{}
		for _, n := range set {
			m[n] = true
		}
		return m
	}
	l, c := in(live), in(committed)
	for _, n := range live {
		if !c[n] {
			added = append(added, n)
		}
	}
	for _, n := range committed {
		if !l[n] {
			removed = append(removed, n)
		}
	}
	return added, removed
}

// TestShellNamesDrift fails when the committed builtin and reserved-word lists
// of this lane differ from what the lane's real shells report. It only reads;
// regeneration is the deliberate developer step make gen-shell-names.
func TestShellNamesDrift(t *testing.T) {
	RequireContainer(t)
	lane := Lane()
	for _, sh := range enumShells {
		live := enumerateShell(t, sh)
		for _, kind := range []string{kindBuiltins, kindReserved} {
			t.Run(fmt.Sprintf("%s/%s/%s", lane, sh, kind), func(t *testing.T) {
				committed := dialect.ShellNames(lane, dialect.Shell(sh), kind)
				if len(committed) == 0 {
					t.Fatalf("no committed %s %s list for lane %s: run make gen-shell-names and commit", sh, kind, lane)
				}
				added, removed := diffNames(live[kind], committed)
				if len(added) > 0 || len(removed) > 0 {
					t.Fatalf("committed %s %s list of lane %s differs from the live shell\n  in the shell, not committed: %v\n  committed, not in the shell: %v\nrun make gen-shell-names and commit",
						sh, kind, lane, added, removed)
				}
			})
		}
	}
}

// Package namecheck holds the static scans that tell whether a function name
// would hide something the user already has: a command on PATH, an alias in an rc
// file, a fish function file. Both `my-workspace doctor` and the add-on commands
// (`addons enable`, `addons rename`) use it, so they agree on what a clash is.
//
// Everything here is a text scan or a stat: no rc file is sourced, no shell is
// started and nothing found is executed.
package namecheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/rchook"
)

// MaxRCRead is how much of an rc file the alias scan reads.
const MaxRCRead = 1 << 20

// AliasFile is a file whose lines are scanned for aliases of a shell.
type AliasFile struct {
	Path  string
	Shell dialect.Shell
}

// RCAliasFiles are the files the static alias scan reads for the given shells:
// bash ~/.bashrc and ~/.bash_aliases, the zsh rc target (ZDOTDIR aware) and fish's
// config.fish. A shell whose rc file cannot be located is left out.
func RCAliasFiles(getenv func(string) string, shells []dialect.Shell) []AliasFile {
	var out []AliasFile
	home := getenv("HOME")
	for _, sh := range shells {
		switch sh {
		case dialect.Bash:
			out = append(out, AliasFile{filepath.Join(home, ".bashrc"), sh}, AliasFile{filepath.Join(home, ".bash_aliases"), sh})
		default:
			if p, err := rchook.TargetFor(sh, getenv); err == nil {
				out = append(out, AliasFile{p, sh})
			}
		}
	}
	return out
}

// AliasLine is the pattern of a line that defines name as an alias in sh's rc.
func AliasLine(sh dialect.Shell, name string) *regexp.Regexp {
	q := regexp.QuoteMeta(name)
	if sh == dialect.Fish {
		return regexp.MustCompile(`^\s*(?:alias|abbr(?:\s+(?:-a|--add))?)\s+` + q + `(?:\s|=|$)`)
	}
	return regexp.MustCompile(`^\s*alias\s+(?:-\S+\s+)*` + q + `=`)
}

// FindAlias reads at most max bytes of f as text and returns the 1-based number
// of the first line that defines name as an alias of f's shell. A file that cannot
// be read has no alias.
func FindAlias(f AliasFile, name string, max int64) (line int, ok bool) {
	data, err := fsutil.ReadResolved(f.Path, max)
	if err != nil {
		return 0, false
	}
	re := AliasLine(f.Shell, name)
	for i, l := range strings.Split(string(data), "\n") {
		if re.MatchString(l) {
			return i + 1, true
		}
	}
	return 0, false
}

// FishFunctionFile is $XDG_CONFIG_HOME/fish/functions/<name>.fish (default
// ~/.config) when that is a regular file: a function fish autoloads under the
// name.
func FishFunctionFile(getenv func(string) string, name string) (string, bool) {
	dir := filepath.Join(getenv("HOME"), ".config", "fish", "functions")
	if x := getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		dir = filepath.Join(x, "fish", "functions")
	}
	p := filepath.Join(dir, name+".fish")
	if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
		return p, true
	}
	return "", false
}

// statExec is how one PATH directory is asked about one name. Tests replace it to
// stand in for a directory that does not answer.
var statExec = func(dir, name string) (string, bool) {
	p := filepath.Join(dir, name)
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return "", false
	}
	return p, true
}

// PathCommand looks for an executable regular file called name in the absolute
// entries of pathEnv and returns the first one in PATH order. Every directory is
// asked in its own goroutine against one shared deadline of timeout, so a dead
// network mount costs at most that long and its directory is skipped.
func PathCommand(pathEnv, name string, timeout time.Duration) (path string, ok bool) {
	var dirs []string
	seen := map[string]bool{}
	for _, d := range filepath.SplitList(pathEnv) {
		if d == "" || !filepath.IsAbs(d) || seen[d] {
			continue
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	type answer struct {
		path string
		ok   bool
	}
	chans := make([]chan answer, len(dirs))
	for i, d := range dirs {
		ch := make(chan answer, 1)
		chans[i] = ch
		go func(dir string) {
			p, found := statExec(dir, name)
			ch <- answer{p, found}
		}(d)
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for _, ch := range chans {
		select {
		case a := <-ch:
			if a.ok {
				return a.path, true
			}
			continue
		default:
		}
		select {
		case a := <-ch:
			if a.ok {
				return a.path, true
			}
		case <-deadline.C:
			// The deadline is spent: take what has answered, skip the rest.
			for _, rest := range chans {
				select {
				case a := <-rest:
					if a.ok {
						return a.path, true
					}
				default:
				}
			}
			return "", false
		}
	}
	return "", false
}

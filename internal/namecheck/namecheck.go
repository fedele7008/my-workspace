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
	"time"
)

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

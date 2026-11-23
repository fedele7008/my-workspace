package doctor

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

// pathHit is one executable found in one PATH directory.
type pathHit struct{ Dir, Path string }

// pathScanner looks names up in the PATH directories. Every directory is looked
// at in its own goroutine and bounded by Env.StatTimeout, so a dead network
// mount costs one warning instead of a hang; a directory that timed out is
// remembered and not asked again.
type pathScanner struct {
	mu   sync.Mutex
	dead []string // directories that timed out, in the order they were found
}

func defaultStatDir(dir, name string) (string, bool) {
	p := filepath.Join(dir, name)
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return "", false
	}
	return p, true
}

// pathDirs are the absolute, non-empty PATH entries without repeats, in order:
// the same entries add-on discovery searches.
func pathDirs(pathEnv string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range filepath.SplitList(pathEnv) {
		if d == "" || !filepath.IsAbs(d) || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

func (p *pathScanner) isDead(dir string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range p.dead {
		if d == dir {
			return true
		}
	}
	return false
}

func (p *pathScanner) markDead(dir string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range p.dead {
		if d == dir {
			return
		}
	}
	p.dead = append(p.dead, dir)
}

// deadDirs are the directories that did not answer, in PATH order.
func (p *pathScanner) deadDirs(env Env) []string {
	var out []string
	for _, d := range pathDirs(env.Getenv("PATH")) {
		if p.isDead(d) {
			out = append(out, d)
		}
	}
	return out
}

// find returns, per name, the executables found in PATH order. Names are
// compared byte for byte and case-sensitively.
func (p *pathScanner) find(env Env, names []string) map[string][]pathHit {
	dirs := pathDirs(env.Getenv("PATH"))
	chans := make([]chan map[string]string, len(dirs))
	for i, d := range dirs {
		if p.isDead(d) {
			continue
		}
		ch := make(chan map[string]string, 1)
		chans[i] = ch
		go func(dir string, ch chan<- map[string]string) {
			m := map[string]string{}
			for _, n := range names {
				if path, ok := env.statDir(dir, n); ok {
					m[n] = path
				}
			}
			ch <- m
		}(d, ch)
	}
	deadline := time.Now().Add(env.StatTimeout)
	recv := func(ch <-chan map[string]string) (map[string]string, bool) {
		select {
		case m := <-ch:
			return m, true
		default:
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, false
		}
		t := time.NewTimer(rem)
		defer t.Stop()
		select {
		case m := <-ch:
			return m, true
		case <-t.C:
			return nil, false
		}
	}
	out := map[string][]pathHit{}
	for i, ch := range chans {
		if ch == nil {
			continue
		}
		m, ok := recv(ch)
		if !ok {
			p.markDead(dirs[i])
			continue
		}
		for _, n := range names {
			if path, found := m[n]; found {
				out[n] = append(out[n], pathHit{Dir: dirs[i], Path: path})
			}
		}
	}
	return out
}

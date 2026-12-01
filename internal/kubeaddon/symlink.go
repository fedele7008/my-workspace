package kubeaddon

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"my-workspace/internal/fsutil"
)

// The seams the tests replace: the hard link behind a backup (to force the copy
// fallback) and the clock behind a backup's stamp.
var (
	linkFn = os.Link
	nowFn  = time.Now
)

// backupPrefix starts the name of every backup of a real ~/.kube/config; the
// UTC stamp follows (config.mw-backup-20261201T060011Z), then -2, -3 ... when
// that name is taken. Docs and doctor refer to this name.
const backupPrefix = "config.mw-backup-"

// maxBackupTries bounds the search for a free backup name.
const maxBackupTries = 1000

// globalConfig is ~/.kube/config, the file kubectl, helm, k9s and scripts read
// when KUBECONFIG is unset.
func globalConfig(home string) string { return filepath.Join(home, ".kube", "config") }

// switchGlobal points ~/.kube/config at target (KUBE-03, D-05). The swap is a
// temporary symlink renamed over the path, so a concurrent reader sees the old
// file or the new link, never nothing; the add-on never deletes then links.
// ~/.kube is created 0700 when absent. What is at ~/.kube/config decides the
// rest:
//
//   - nothing: the link is created;
//   - a directory: refused, nothing changed;
//   - a regular file: it is kept first as config.mw-backup-<UTC stamp> (a hard
//     link, or an exclusive 0600 copy when links are impossible), a name never
//     overwritten; backup is that path. When the file is target itself, nothing
//     changes;
//   - a symlink already reading target: nothing changes;
//   - any other symlink: replaced (its target file is untouched); previous is
//     its text.
//
// A target whose path leads back through ~/.kube/config would become a link to
// itself and is refused. The caller holds the global lock (globalSwitch).
func switchGlobal(home, target string) (backup, previous string, err error) {
	cfg := globalConfig(home)
	dir := filepath.Dir(cfg)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	fi, err := os.Lstat(cfg)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fi = nil
	case err != nil:
		return "", "", err
	case fi.IsDir():
		return "", "", errors.New("~/.kube/config is a directory; nothing changed")
	case fi.Mode().IsRegular():
		if tfi, terr := os.Stat(target); terr == nil && os.SameFile(fi, tfi) {
			return "", "", nil
		}
	case fi.Mode()&fs.ModeSymlink != 0:
		previous, err = os.Readlink(cfg)
		if err != nil {
			return "", "", err
		}
		if previous == target {
			return "", "", nil
		}
	default:
		return "", "", fmt.Errorf("~/.kube/config is not a file or a symlink (%v); nothing changed", fi.Mode().Type())
	}
	if leadsTo(target, cfg) {
		return "", "", fmt.Errorf("%s leads back to ~/.kube/config; nothing changed", target)
	}
	if fi != nil && fi.Mode().IsRegular() {
		if backup, err = backupConfig(cfg, fi); err != nil {
			return "", "", fmt.Errorf("cannot back up ~/.kube/config (nothing changed): %w", err)
		}
	}
	tmp, err := tempLink(dir, target)
	if err != nil {
		return backup, "", err
	}
	if err := os.Rename(tmp, cfg); err != nil {
		_ = os.Remove(tmp)
		return backup, "", err
	}
	syncDir(dir)
	return backup, previous, nil
}

// globalSwitch is the whole global switch for c under the global lock
// (<stateDir>/kube/global.lock), so two terminals never interleave: the swap,
// then the cluster's name recorded in state.json (entries that share a file
// are told apart by it). A state.json that cannot be written after the swap
// succeeded comes back as a *stateError, which the caller turns into a
// warning.
func globalSwitch(stateDir, home string, c Cluster) (backup, previous string, err error) {
	if stateDir == "" {
		return "", "", errors.New("MW_STATE_DIR is unset: run the add-on through my-workspace")
	}
	err = fsutil.WithLock(globalLockPath(stateDir), func() error {
		var serr error
		backup, previous, serr = switchGlobal(home, c.Kubeconfig)
		if serr != nil {
			return serr
		}
		if uerr := updateState(stateDir, func(s *State) bool {
			if s.Global == c.Name {
				return false
			}
			s.Global = c.Name
			return true
		}); uerr != nil {
			return &stateError{uerr}
		}
		return nil
	})
	return backup, previous, err
}

// stateError is a state.json write that failed after the swap succeeded.
type stateError struct{ err error }

func (e *stateError) Error() string { return e.err.Error() }
func (e *stateError) Unwrap() error { return e.err }

// globalFile reports what ~/.kube/config is: "" when nothing is there, the
// symlink's text with isLink true, or the path itself for a regular file. A
// directory or any other kind is an error.
func globalFile(home string) (target string, isLink bool, err error) {
	cfg := globalConfig(home)
	fi, err := os.Lstat(cfg)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", false, nil
	case err != nil:
		return "", false, err
	case fi.Mode()&fs.ModeSymlink != 0:
		t, err := os.Readlink(cfg)
		return t, err == nil, err
	case fi.Mode().IsRegular():
		return cfg, false, nil
	}
	return cfg, false, errors.New("~/.kube/config is not a file or a symlink")
}

// isGlobal reports whether ~/.kube/config is c's kubeconfig file (by inode,
// through any symlink): the D-08 check before kube rm.
func isGlobal(home string, c Cluster) bool {
	g, err := os.Stat(globalConfig(home))
	if err != nil {
		return false
	}
	f, err := os.Stat(c.Kubeconfig)
	return err == nil && os.SameFile(g, f)
}

// backupConfig keeps the regular file cfg (fi) under the first free name
// config.mw-backup-<UTC stamp>[-N] beside it and returns that path. A hard
// link keeps the very inode; when linking fails for any reason other than a
// taken name, an exclusive copy with the file's permission bits (at most 0600)
// is written, synced and closed instead. No existing name is ever replaced.
func backupConfig(cfg string, fi fs.FileInfo) (string, error) {
	base := filepath.Join(filepath.Dir(cfg), backupPrefix+nowFn().UTC().Format("20060102T150405Z"))
	for i := 1; i <= maxBackupTries; i++ {
		name := base
		if i > 1 {
			name += "-" + strconv.Itoa(i)
		}
		err := linkFn(cfg, name)
		if err == nil {
			return name, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		err = copyExclusive(cfg, name, fi.Mode().Perm()&0o600)
		if err == nil {
			return name, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return "", err
	}
	return "", errors.New("no free backup name")
}

// copyExclusive copies src to the new file dst (O_EXCL, mode perm), syncing it
// before close; a partial dst is removed.
func copyExclusive(src, dst string, perm os.FileMode) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	// The umask may have cleared bits of perm; set exactly perm.
	if err = out.Chmod(perm); err != nil {
		return err
	}
	return out.Sync()
}

// tempLink creates a symlink to target under a fresh hidden name in dir
// (.config.mw-tmp-<pid>-<random>) and returns its path.
func tempLink(dir, target string) (string, error) {
	for range 10 {
		var r [6]byte
		if _, err := rand.Read(r[:]); err != nil {
			return "", err
		}
		tmp := filepath.Join(dir, ".config.mw-tmp-"+strconv.Itoa(os.Getpid())+"-"+hex.EncodeToString(r[:]))
		err := os.Symlink(target, tmp)
		if err == nil {
			return tmp, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", errors.New("no free temporary name in ~/.kube")
}

// syncDir flushes dir's entries to disk so the swap survives a crash; best
// effort.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// leadsTo reports whether resolving path walks through cfg: path is cfg, or a
// symlink in its chain (its own or a parent directory's) arrives at cfg.
func leadsTo(path, cfg string) bool {
	want := realDirJoin(cfg)
	cur := path
	for range maxLinkHops {
		if !filepath.IsAbs(cur) {
			return false
		}
		if realDirJoin(cur) == want {
			return true
		}
		next, err := os.Readlink(cur)
		if err != nil {
			return false
		}
		if !filepath.IsAbs(next) {
			next = filepath.Join(filepath.Dir(cur), next)
		}
		cur = filepath.Clean(next)
	}
	return true
}

// maxLinkHops bounds leadsTo's walk; a longer chain is treated as a loop.
const maxLinkHops = 40

// realDirJoin is p with its parent directory's symlinks resolved (the last
// element kept as is), or p cleaned when the parent cannot be resolved.
func realDirJoin(p string) string {
	if d, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(d, filepath.Base(p))
	}
	return filepath.Clean(p)
}

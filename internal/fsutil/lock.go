package fsutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gofrs/flock"
)

// LockTimeout bounds how long UpdateFile waits for another process to release
// the lock on a file; a hung holder yields ErrLockTimeout instead of a hang.
var LockTimeout = 5 * time.Second

// ErrLockTimeout is wrapped by the error UpdateFile returns when the lock could
// not be taken within LockTimeout.
var ErrLockTimeout = errors.New("timed out waiting for the file lock")

// maxSymlinkHops bounds the manual symlink walk of ResolveForWrite.
const maxSymlinkHops = 40

// ResolveForWrite returns the final real path a write to path would land on:
// the target of a (possibly dangling) symlink chain, or the path itself with its
// parent directory resolved when nothing exists there yet. Writing to the result
// means a rename never replaces a symlink and never crosses a filesystem.
func ResolveForWrite(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	cur := abs
	for hops := 0; ; hops++ {
		if hops > maxSymlinkHops {
			return "", fmt.Errorf("%s: too many levels of symbolic links", path)
		}
		fi, err := os.Lstat(cur)
		switch {
		case err == nil && fi.Mode()&os.ModeSymlink != 0:
			if real, rerr := filepath.EvalSymlinks(cur); rerr == nil {
				return real, nil
			}
			// A dangling link: follow one hop by hand, then look again.
			target, rerr := os.Readlink(cur)
			if rerr != nil {
				return "", rerr
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(cur), target)
			}
			cur = filepath.Clean(target)
		case err == nil:
			return filepath.EvalSymlinks(cur)
		case errors.Is(err, os.ErrNotExist):
			dir := filepath.Dir(cur)
			if real, rerr := filepath.EvalSymlinks(dir); rerr == nil {
				return filepath.Join(real, filepath.Base(cur)), nil
			}
			return cur, nil
		default:
			return "", err
		}
	}
}

// ReadResolved reads path through ResolveForWrite and ReadOwnedRegular, so a
// symlinked file is read from where UpdateFile writes it. A missing file is
// reported as os.ErrNotExist. Reads need no lock: writes are renames, so a
// reader sees the whole old or the whole new file.
func ReadResolved(path string, max int64) ([]byte, error) {
	resolved, err := ResolveForWrite(path)
	if err != nil {
		return nil, err
	}
	return ReadOwnedRegular(resolved, max)
}

// OpenResolved is ReadResolved's resolution and checks without the read: path is
// resolved through ResolveForWrite, opened without following a final symlink, and
// must be a regular file owned by the effective user. It returns the open file with
// no size cap, for callers that stream (a bundle can be far larger than memory). A
// missing file is reported as os.ErrNotExist. The caller closes the file.
func OpenResolved(path string) (*os.File, error) {
	resolved, err := ResolveForWrite(path)
	if err != nil {
		return nil, err
	}
	// O_NONBLOCK keeps the open of a FIFO from waiting for a writer; the
	// regular-file check below then refuses it. It changes nothing for a regular
	// file.
	f, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%s is not a regular file", resolved)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		_ = f.Close()
		return nil, errors.New("cannot determine file owner")
	}
	if int64(st.Uid) != int64(os.Geteuid()) {
		_ = f.Close()
		return nil, fmt.Errorf("%s is not owned by the current user", resolved)
	}
	return f, nil
}

// UpdateFile is the locked read-modify-write behind every user-file edit
// (CONF-03). It resolves path, takes an exclusive flock on a sibling lock file
// `.<base>.lock` (never on the data file: the rename replaces the data file's
// inode), reads the current content inside the lock (a missing file is old=nil),
// calls fn, and replaces the file atomically in its own directory unless fn
// returned the same bytes. An fn error leaves the file untouched. An existing
// file keeps its permission bits; perm applies only to a new file. The lock file
// is never removed.
func UpdateFile(path string, perm os.FileMode, max int64, fn func(old []byte) ([]byte, error)) error {
	return updateFile(path, perm, true, max, fn)
}

// UpdatePrivateFile is UpdateFile for a file that holds, or may come to hold, a
// secret (rbt.yaml with an api_token, D-28): every write is mode 0600, an
// existing file's group and other bits included. WriteFileAtomic writes the new
// bytes into a temp file created 0600 and renames it, so the new bytes are never
// in a file others can read, not even for a moment, and no chmod after the write
// can fail and leave them exposed. Same bytes are still no write.
func UpdatePrivateFile(path string, max int64, fn func(old []byte) ([]byte, error)) error {
	return updateFile(path, 0o600, false, max, fn)
}

// updateFile is UpdateFile; keepMode false writes perm over an existing file's mode.
func updateFile(path string, perm os.FileMode, keepMode bool, max int64, fn func(old []byte) ([]byte, error)) error {
	resolved, err := ResolveForWrite(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(resolved)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lockPath := filepath.Join(dir, "."+filepath.Base(resolved)+".lock")
	lock, err := acquire(lockPath)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Unlock() }()

	var old []byte
	mode := perm
	switch data, err := ReadOwnedRegular(resolved, max); {
	case err == nil:
		old = data
		if fi, serr := os.Stat(resolved); serr == nil && keepMode {
			mode = fi.Mode().Perm()
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return err
	}
	next, err := fn(old)
	if err != nil {
		return err
	}
	if (old != nil && bytes.Equal(next, old)) || (old == nil && len(next) == 0) {
		return nil
	}
	return WriteFileAtomic(resolved, next, mode)
}

// acquire takes an exclusive flock on lockPath (created 0600 when missing),
// waiting at most LockTimeout. A timeout is an error wrapping ErrLockTimeout
// that names the lock file. The caller unlocks.
func acquire(lockPath string) (*flock.Flock, error) { return acquireWait(lockPath, LockTimeout) }

// acquireWait is acquire with its own bound on the wait.
func acquireWait(lockPath string, wait time.Duration) (*flock.Flock, error) {
	lock := flock.New(lockPath, flock.SetPermissions(0o600))
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	got, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %s", ErrLockTimeout, lockPath)
		}
		return nil, fmt.Errorf("lock %s: %w", lockPath, err)
	}
	if !got {
		return nil, fmt.Errorf("%w: %s", ErrLockTimeout, lockPath)
	}
	return lock, nil
}

// WithLock runs fn while holding an exclusive flock on lockPath: the one
// whole-operation lock an install or uninstall takes so two terminals never
// interleave their renames and record writes (research Pitfall 9). The lock
// file is created 0600 (its directory 0700) and never removed; the wait is
// bounded by LockTimeout, after which WithLock returns an error wrapping
// ErrLockTimeout that names the lock file and fn does not run. fn's error is
// returned as is; the lock is released when WithLock returns.
//
// lockPath must differ from the lock UpdateFile takes for any file fn writes
// through UpdateFile (`.<base>.lock` beside that file): a second flock on the
// same lock file from this process would wait for the first and time out.
func WithLock(lockPath string, fn func() error) error {
	return WithLockWait(lockPath, LockTimeout, fn)
}

// WithLockWait is WithLock with its own bound on the wait instead of
// LockTimeout: a caller that must never stall, such as a shell start, waits
// briefly and treats ErrLockTimeout as "skip this time".
func WithLockWait(lockPath string, wait time.Duration, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return err
	}
	lock, err := acquireWait(lockPath, wait)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Unlock() }()
	return fn()
}

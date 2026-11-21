package fsutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// UpdateFile is the locked read-modify-write behind every user-file edit
// (CONF-03). It resolves path, takes an exclusive flock on a sibling lock file
// `.<base>.lock` (never on the data file: the rename replaces the data file's
// inode), reads the current content inside the lock (a missing file is old=nil),
// calls fn, and replaces the file atomically in its own directory unless fn
// returned the same bytes. An fn error leaves the file untouched. An existing
// file keeps its permission bits; perm applies only to a new file. The lock file
// is never removed.
func UpdateFile(path string, perm os.FileMode, max int64, fn func(old []byte) ([]byte, error)) error {
	resolved, err := ResolveForWrite(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(resolved)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lockPath := filepath.Join(dir, "."+filepath.Base(resolved)+".lock")
	lock := flock.New(lockPath)
	ctx, cancel := context.WithTimeout(context.Background(), LockTimeout)
	defer cancel()
	got, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return fmt.Errorf("%w: %s", ErrLockTimeout, lockPath)
		}
		return fmt.Errorf("lock %s: %w", lockPath, err)
	}
	if !got {
		return fmt.Errorf("%w: %s", ErrLockTimeout, lockPath)
	}
	defer func() { _ = lock.Unlock() }()

	var old []byte
	mode := perm
	switch data, err := ReadOwnedRegular(resolved, max); {
	case err == nil:
		old = data
		if fi, serr := os.Stat(resolved); serr == nil {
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

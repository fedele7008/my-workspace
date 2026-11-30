// Package fsutil holds the small file helpers behind the last-good cache: an
// atomic write, an atomic install of an executable, and a read that only trusts
// a regular file the caller owns.
package fsutil

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// WriteFileAtomic replaces path with data so that a concurrent reader sees
// either the whole old file or the whole new one, never a torn file, and a
// crash mid-write leaves the old file intact. The parent directory is created
// with mode 0700. When the file already holds exactly data with mode perm the
// call returns without touching it. The temp file lives in the same directory
// (a rename never crosses a filesystem) and is removed on any error. It is
// created 0600 (os.CreateTemp) and gets perm only after the data is written,
// so with perm 0600 the data is never in a file others can read.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm() == perm {
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
			return nil
		}
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// MkdirAllShared is os.MkdirAll(dir, perm) that also sets perm on every folder
// it created, so the result does not depend on the umask: under root's umask 077
// a bare MkdirAll(dir, 0o755) would make a shared add-on or bin dir 0700 and
// every other user could no longer reach what is installed there (A-WR-03). A
// folder that already existed is never touched.
func MkdirAllShared(dir string, perm os.FileMode) error {
	var created []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break
		}
		created = append(created, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := os.MkdirAll(dir, perm); err != nil {
		return err
	}
	for _, d := range created {
		if err := os.Chmod(d, perm); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// InstallFile streams r into a temp file next to dst (named .<base>.tmp-*),
// sets mode, fsyncs and renames it over dst, so a reader or an exec of dst sees
// the whole old file or the whole new one. The directory is created 0755 when
// missing (whatever the umask, see MkdirAllShared). A symlink at dst is replaced by the rename, never written through,
// so the file it pointed to stays untouched. The temp file is removed on every
// error. Renaming over a running executable is safe on Linux.
func InstallFile(dst string, r io.Reader, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := MkdirAllShared(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

// ReadOwnedRegular reads path only if it is a regular file (not a symlink)
// owned by the effective uid and at most max bytes. The checks run on the open
// descriptor (O_NOFOLLOW, then fstat), so the file cannot be swapped between
// the check and the read.
func ReadOwnedRegular(path string, max int64) ([]byte, error) {
	// O_NONBLOCK keeps the open of a FIFO from waiting for a writer; the
	// regular-file check below then refuses it. It changes nothing for a regular
	// file.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, errors.New("cannot determine file owner")
	}
	if int64(st.Uid) != int64(os.Geteuid()) {
		return nil, fmt.Errorf("%s is not owned by the current user", path)
	}
	if fi.Size() > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	return data, nil
}

// GCStale removes the regular files in dir whose name starts with prefix, that
// are owned by the effective uid and whose mtime is older than olderThan, and
// returns how many it removed. It looks at the entry itself (Lstat), never at a
// symlink's target, and leaves directories, other users' files and anything
// without the prefix alone, so it is safe to point at a shared temp dir. An
// empty prefix is refused: it would match every file. Individual files that
// cannot be inspected or removed are skipped; only an unreadable dir is an
// error.
//
// A bare prefix is too broad for an unattended delete in a shared directory;
// callers that own a well-known file shape should use GCStaleMatching.
func GCStale(dir, prefix string, olderThan time.Duration) (int, error) {
	if prefix == "" {
		return 0, errors.New("GCStale: empty prefix")
	}
	return gcStale(dir, func(name string, _ os.FileMode) bool {
		return strings.HasPrefix(name, prefix)
	}, olderThan)
}

// GCStaleMatching is GCStale for a precise name shape: it removes only regular
// files owned by the effective uid, older than olderThan, with permission bits
// exactly perm, whose whole name matches re. It exists so a sweep of a shared
// directory (/tmp, $XDG_RUNTIME_DIR) deletes only files in the exact shape the
// caller creates, never an unrelated file that happens to share a prefix.
func GCStaleMatching(dir string, re *regexp.Regexp, perm os.FileMode, olderThan time.Duration) (int, error) {
	if re == nil {
		return 0, errors.New("GCStaleMatching: nil pattern")
	}
	return gcStale(dir, func(name string, mode os.FileMode) bool {
		return re.MatchString(name) && mode.Perm() == perm
	}, olderThan)
}

// GCStaleDirs is GCStaleMatching for directories: it removes, with their
// content, the directories directly in dir owned by the effective uid, older
// than olderThan, with permission bits exactly perm, whose whole name matches
// re, and returns how many it removed. It looks at the entry itself (Lstat), so
// a symlink to a directory is left alone and never followed, and a file of that
// name is never touched. It exists for the private staging folders an
// interrupted install leaves behind (A-WR-01).
func GCStaleDirs(dir string, re *regexp.Regexp, perm os.FileMode, olderThan time.Duration) (int, error) {
	if re == nil {
		return 0, errors.New("GCStaleDirs: nil pattern")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-olderThan)
	euid := int64(os.Geteuid())
	removed := 0
	for _, e := range entries {
		if !re.MatchString(e.Name()) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() || fi.Mode().Perm() != perm {
			continue
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || int64(st.Uid) != euid {
			continue
		}
		if !fi.ModTime().Before(cutoff) {
			continue
		}
		if os.RemoveAll(path) == nil {
			removed++
		}
	}
	return removed, nil
}

func gcStale(dir string, match func(name string, mode os.FileMode) bool, olderThan time.Duration) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-olderThan)
	euid := int64(os.Geteuid())
	removed := 0
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if !match(e.Name(), fi.Mode()) {
			continue
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || int64(st.Uid) != euid {
			continue
		}
		if !fi.ModTime().Before(cutoff) {
			continue
		}
		if os.Remove(path) == nil {
			removed++
		}
	}
	return removed, nil
}

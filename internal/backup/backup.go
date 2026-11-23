// Package backup is the safety net of an import (D-16): before the core or an
// add-on changes a file of the user's, the old bytes are copied into one
// timestamped folder under the state directory, so a bad import can be undone by
// hand. One Session is one import. Nothing is created until the first copy is
// made, so an import that changes nothing leaves no folder behind, and nothing
// here ever deletes anything.
package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"my-workspace/internal/fsutil"
)

// maxFile caps the size of one file copied into a backup. The files an import
// changes are the user's own YAML files, which the loaders cap far lower.
const maxFile = 64 << 20

// stampLayout is the folder name of a session: the UTC time, sortable, with no
// character a shell or a file manager treats specially.
const stampLayout = "20060102T150405Z"

// ErrCrossDevice is what MoveIn returns when src and the session folder are on
// different file systems: a rename cannot move the folder there and nothing is
// copied instead (a working tree can be huge, and a copy-then-delete is exactly the
// in-place deletion the import avoids). Nothing has been changed.
var ErrCrossDevice = errors.New("the folder is on a different file system than the backup folder")

// rename is os.Rename; tests replace it to simulate a rename across file systems.
var rename = os.Rename

// Session is one backup folder, named for the time the import started.
type Session struct {
	root string
}

// New names the session folder <stateDir>/backups/<now in UTC as
// yyyymmddThhmmssZ>, with -2, -3, ... appended when that name is already taken
// (two imports in the same second). It creates nothing: the folder appears with
// the first Save, or when an add-on writes into AddonDir.
func New(stateDir string, now time.Time) *Session {
	base := filepath.Join(stateDir, "backups", now.UTC().Format(stampLayout))
	root := base
	for n := 2; ; n++ {
		if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
			break
		}
		root = fmt.Sprintf("%s-%d", base, n)
	}
	return &Session{root: root}
}

// Dir is the session folder, whether or not it exists yet.
func (s *Session) Dir() string { return s.root }

// AddonDir is the folder an add-on copies its files into: <Dir>/<name>. It is
// handed to the add-on as backup_dir and is created by the add-on's own first
// copy.
func (s *Session) AddonDir(name string) string { return filepath.Join(s.root, name) }

// Save copies the file at src into the session at the relative path rel and
// reports whether it made a copy. A src that does not exist needs no backup
// (false, nil). A copy already at rel is kept, so the first copy of a run is the
// original even when Save is called twice for the same file. Directories are
// created 0700 and the copy is 0600; a symlinked src is read through to the file
// it points at.
func (s *Session) Save(src, rel string) (bool, error) {
	if rel == "" || filepath.IsAbs(rel) || rel != filepath.Clean(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return false, fmt.Errorf("backup path %q is not a clean relative path", rel)
	}
	data, err := fsutil.ReadResolved(src, maxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	dst := filepath.Join(s.root, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(dst)
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dst)
		return false, fmt.Errorf("back up %s: %w", src, err)
	}
	return true, nil
}

// MoveIn moves src (a folder, or whatever stands there) into the session at the
// relative path rel with one rename, and returns its new path. It is how an
// overwrite keeps the old folder: nothing is copied and nothing is deleted. rel is
// held to the rules of Save and must not exist yet (nothing is replaced). A src on
// another file system is ErrCrossDevice. A refused or failed move changes nothing,
// and leaves no session folder behind that it created itself.
func (s *Session) MoveIn(src, rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) || rel != filepath.Clean(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("backup path %q is not a clean relative path", rel)
	}
	if _, err := os.Lstat(src); err != nil {
		return "", fmt.Errorf("back up %s: %w", src, err)
	}
	dst := filepath.Join(s.root, rel)
	if _, err := os.Lstat(dst); err == nil {
		return "", fmt.Errorf("back up %s: %s is already in the backup", src, dst)
	}
	// Remember which folders of the way to dst are new, to take them away again
	// when the rename does not happen.
	var made []string
	for d := filepath.Dir(dst); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break
		}
		made = append(made, d)
		if d == filepath.Dir(d) {
			break
		}
	}
	undo := func() {
		for _, d := range made { // deepest first; only empty folders go
			_ = os.Remove(d)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		undo()
		return "", fmt.Errorf("back up %s: %w", src, err)
	}
	if err := rename(src, dst); err != nil {
		undo()
		if errors.Is(err, syscall.EXDEV) {
			return "", ErrCrossDevice
		}
		return "", fmt.Errorf("back up %s: %w", src, err)
	}
	return dst, nil
}

// Used reports whether the session folder exists, that is, whether the core or an
// add-on has copied anything into it.
func (s *Session) Used() bool {
	_, err := os.Lstat(s.root)
	return err == nil
}

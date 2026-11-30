package install

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// stagePattern names the private staging folders PlaceAddon makes inside the
// add-on dir (os.MkdirTemp pattern). Discovery never looks inside them: their
// name does not start with the add-on prefix.
const stagePattern = ".mw-stage-*"

// ETXTBSY retry of the first run of a freshly written add-on (research
// Pitfall 4): a forked child of another goroutine may briefly hold the file.
const (
	checkAttempts = 3
	checkPause    = 50 * time.Millisecond
)

// ErrNotManaged is wrapped by RemoveAddon's refusal of an add-on that is not in
// a directory my-workspace manages (an add-on found only on PATH, T-04.2-19).
var ErrNotManaged = errors.New("not managed by my-workspace")

// PlaceRequest is one add-on to put in place.
type PlaceRequest struct {
	// Name is the add-on name; the file becomes <AddonDir>/my-workspace-<Name>.
	Name string
	// Open yields the add-on bytes (the embedded gunzip reader, or a verified
	// download). It is read exactly once.
	Open func() (io.ReadCloser, error)
	// WantSHA is the sha256 the bytes must have (lowercase hex).
	WantSHA string
	// MaxBytes caps the bytes read; 0 means MaxBinaryBytes.
	MaxBytes int64
	// Layout names the add-on dir.
	Layout Layout
	// Check runs the staged add-on once (`__manifest` through the hardened
	// runner) and returns its manifest.
	Check func(path string) (protocol.Manifest, error)
	// WantVersion, when set, is the version the manifest must report.
	WantVersion string
	// Source is recorded as the Component's source (embedded, or a cleaned
	// source description).
	Source string
}

// PlaceAddon puts an add-on in place without ever exposing an unchecked file
// under its final name (research Pattern 4 step 5, T-04.2-17, T-04.2-18):
//
//  1. a private staging folder (mode 0700) is made inside the add-on dir, so the
//     final rename stays on one filesystem;
//  2. the bytes are written there under the final file name, at most MaxBytes,
//     hashed as they are written, synced and closed;
//  3. a digest other than WantSHA is refused before anything is run;
//  4. the file is made 0755 and Check runs it once (retried briefly on
//     ETXTBSY); the manifest must report Name, a protocol in protocol.Supported
//     and WantVersion when set;
//  5. only then is the staged file renamed over <AddonDir>/my-workspace-<Name>
//     (a symlink there is replaced, never written through).
//
// The staging folder is removed on every path, so a refusal leaves the old
// add-on byte for byte as it was. The source is never read again after the
// digest matched: the checked file is the one renamed.
func PlaceAddon(r PlaceRequest) (Component, error) {
	if !config.ValidAddonName(r.Name) {
		return Component{}, fmt.Errorf("invalid add-on name %q", r.Name)
	}
	want := strings.ToLower(r.WantSHA)
	if !shaRE.MatchString(want) {
		return Component{}, fmt.Errorf("no valid sha256 for add-on %s", r.Name)
	}
	if r.Open == nil || r.Check == nil {
		return Component{}, errors.New("PlaceAddon needs Open and Check")
	}
	max := r.MaxBytes
	if max <= 0 {
		max = MaxBinaryBytes
	}
	if r.Layout.AddonDir == "" || !filepath.IsAbs(r.Layout.AddonDir) {
		return Component{}, errors.New("the add-on directory is not an absolute path")
	}
	if err := fsutil.MkdirAllShared(r.Layout.AddonDir, 0o755); err != nil {
		return Component{}, fmt.Errorf("create %s: %s", r.Layout.AddonDir, pathReason(err))
	}
	sweepStale(r.Layout.AddonDir)
	stage, err := os.MkdirTemp(r.Layout.AddonDir, stagePattern)
	if err != nil {
		return Component{}, fmt.Errorf("create a staging folder in %s: %s", r.Layout.AddonDir, pathReason(err))
	}
	defer os.RemoveAll(stage)
	if err := os.Chmod(stage, 0o700); err != nil {
		return Component{}, fmt.Errorf("staging folder: %s", pathReason(err))
	}

	staged := filepath.Join(stage, addonPrefix+r.Name)
	got, err := writeStaged(staged, r, max)
	if err != nil {
		return Component{}, err
	}
	if got != want {
		return Component{}, fmt.Errorf("checksum mismatch for add-on %s (wanted %s, got %s); nothing was installed", r.Name, want, got)
	}
	if err := os.Chmod(staged, 0o755); err != nil {
		return Component{}, fmt.Errorf("add-on %s: %s", r.Name, pathReason(err))
	}

	m, err := checkStaged(r.Check, staged)
	if err != nil {
		return Component{}, fmt.Errorf("add-on %s did not pass its check: %w; nothing was installed", r.Name, err)
	}
	switch {
	case m.Name != r.Name:
		return Component{}, fmt.Errorf("the add-on file for %s reports the name %q; nothing was installed", r.Name, m.Name)
	case !slices.Contains(protocol.Supported, m.Protocol):
		return Component{}, fmt.Errorf("add-on %s speaks protocol %d; this my-workspace supports %s; nothing was installed",
			r.Name, m.Protocol, protocolList())
	case r.WantVersion != "" && m.Version != r.WantVersion:
		return Component{}, fmt.Errorf("add-on %s reports version %s, expected %s; nothing was installed", r.Name, m.Version, r.WantVersion)
	}

	dst := r.Layout.AddonPath(r.Name)
	if err := os.Rename(staged, dst); err != nil {
		return Component{}, fmt.Errorf("install add-on %s to %s: %s", r.Name, dst, pathReason(err))
	}
	return Component{
		Version:     m.Version,
		Path:        dst,
		SHA256:      got,
		Source:      r.Source,
		InstalledAt: time.Now().UTC(),
		Protocol:    m.Protocol,
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
	}, nil
}

// writeStaged copies r.Open's bytes into a new file at path (mode 0600 until
// checked), failing past max bytes, and returns their sha256. The file is
// synced and closed before it returns, so no descriptor open for writing is left
// when the add-on is run (ETXTBSY).
func writeStaged(path string, r PlaceRequest, max int64) (string, error) {
	rc, err := r.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("stage add-on %s: %s", r.Name, pathReason(err))
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(rc, max+1))
	if err == nil && n > max {
		err = tooLarge(addonPrefix+r.Name, max)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		var ce *capError
		if errors.As(err, &ce) {
			return "", err
		}
		return "", fmt.Errorf("stage add-on %s: %s", r.Name, pathReason(err))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkStaged runs check, retrying while the run fails with ETXTBSY.
func checkStaged(check func(string) (protocol.Manifest, error), path string) (protocol.Manifest, error) {
	var (
		m   protocol.Manifest
		err error
	)
	for i := 0; i < checkAttempts; i++ {
		if i > 0 {
			time.Sleep(checkPause)
		}
		m, err = check(path)
		if !errors.Is(err, syscall.ETXTBSY) {
			break
		}
	}
	return m, err
}

// protocolList is protocol.Supported for a message: "protocol 1" or
// "protocols 1, 2".
func protocolList() string {
	s := make([]string, len(protocol.Supported))
	for i, v := range protocol.Supported {
		s[i] = fmt.Sprint(v)
	}
	if len(s) == 1 {
		return "protocol " + s[0]
	}
	return "protocols " + strings.Join(s, ", ")
}

// Found is an add-on file in a managed directory.
type Found struct{ Name, Path string }

// ManagedDirs are the directories my-workspace installs add-ons into and may
// remove them from: l.AddonDir, then the add-on dir next to l.CorePath
// (paths.CoreAddonDir), without duplicates or empty entries.
func ManagedDirs(l Layout) []string {
	var out []string
	for _, d := range []string{l.AddonDir, paths.CoreAddonDir(l.CorePath)} {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		d = filepath.Clean(d)
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// addonEntry reports whether the directory entry fi (from Lstat or ReadDir)
// counts as an installed add-on file: a regular file with an execute bit, or a
// symlink (whatever it points to; it is never followed).
func addonEntry(mode fs.FileMode) bool {
	if mode&fs.ModeSymlink != 0 {
		return true
	}
	return mode.IsRegular() && mode.Perm()&0o111 != 0
}

// Inventory lists the add-on files in the managed dirs: entries named
// my-workspace-<valid name> that are executable regular files or symlinks,
// decided from the directory entry alone (Lstat; a symlink is never followed and
// nothing is executed). The list is sorted by name, then path; a name present in
// two dirs is listed twice. Missing dirs are skipped.
func Inventory(managed []string) []Found {
	var out []Found
	for _, d := range managed {
		ents, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name, ok := strings.CutPrefix(e.Name(), addonPrefix)
			if !ok || !config.ValidAddonName(name) {
				continue
			}
			info, err := e.Info()
			if err != nil || !addonEntry(info.Mode()) {
				continue
			}
			out = append(out, Found{Name: name, Path: filepath.Join(d, e.Name())})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// removeFile is os.Remove (a test seam for the partial-failure cases of
// RemoveAddon).
var removeFile = os.Remove

// PartialRemoveError is RemoveAddon's error when the add-on was in several
// managed dirs and some copies were removed but others could not be (the other
// dir is root-owned, say). The add-on is then still installed in Remaining, so a
// caller that keeps a record must not treat this as "nothing happened"; use
// errors.As to read Removed and Remaining. It wraps the underlying failures.
type PartialRemoveError struct {
	// Removed are the files removed, Remaining the files that stayed, both in
	// managed-dir order.
	Removed, Remaining []string
	// Err is the joined removal failures.
	Err error
}

func (e *PartialRemoveError) Error() string {
	return fmt.Sprintf("removed %s, but not %s: %s", strings.Join(e.Removed, ", "),
		strings.Join(e.Remaining, ", "), e.Err)
}

func (e *PartialRemoveError) Unwrap() error { return e.Err }

// RemoveAddon removes the file my-workspace-<name> from every managed dir that
// holds it and returns the first path removed (T-04.2-19). Only that exact name
// is touched, decided with Lstat: a regular file or a symlink is removed (the
// symlink itself, never its target); a directory or any other kind of entry is
// refused before anything is removed. An add-on in none of the managed dirs
// (one found only on PATH, say) is refused with an error wrapping
// ErrNotManaged.
//
// Every copy is attempted even when one fails (A-WR-06). If none could be
// removed the error is a plain one and the path is "". If some could and some
// could not, the path is the first one removed and the error is a
// *PartialRemoveError, so the caller can say which copies are gone and which
// stay instead of reporting a clean failure after a deletion.
func RemoveAddon(name string, managed []string) (string, error) {
	if !config.ValidAddonName(name) {
		return "", fmt.Errorf("invalid add-on name %q", name)
	}
	file := addonPrefix + name
	var hits []string
	for _, d := range managed {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		p := filepath.Join(d, file)
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("%s: %s", p, pathReason(err))
		}
		if fi.Mode()&fs.ModeSymlink == 0 && !fi.Mode().IsRegular() {
			return "", fmt.Errorf("%s is not a file; nothing was removed", p)
		}
		hits = append(hits, p)
	}
	if len(hits) == 0 {
		return "", fmt.Errorf("%s is not in %s: %w", file, strings.Join(managed, ", "), ErrNotManaged)
	}
	var removed, remaining []string
	var errs []error
	for _, p := range hits {
		if err := removeFile(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			remaining = append(remaining, p)
			errs = append(errs, fmt.Errorf("remove %s: %w", p, underlying(err)))
			continue
		}
		removed = append(removed, p)
	}
	switch {
	case len(errs) == 0:
		return removed[0], nil
	case len(removed) == 0:
		return "", errors.Join(errs...)
	}
	return removed[0], &PartialRemoveError{Removed: removed, Remaining: remaining, Err: errors.Join(errs...)}
}

// underlying is err without its *os.PathError wrapper, so the path is not said
// twice in a message that already names it.
func underlying(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

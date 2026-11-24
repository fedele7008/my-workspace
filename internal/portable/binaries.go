package portable

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"my-workspace/internal/addon"
	"my-workspace/internal/bundle"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
)

// binDir is the folder of a bundle that holds programs; coreProgram is the file
// name of the core (add-ons are addon.Prefix plus their name).
const (
	binDir      = "bin/"
	coreProgram = "my-workspace"
)

// BinaryResult is what InstallBinaries did, or with a dry run would do, with one
// bundled program. Name is the program's file name (my-workspace,
// my-workspace-<addon>); it is empty for a result about the whole set. Action is
// install, same, keep, refuse or hold. hold is a program that would be installed
// and that the caller's allow predicate refused: nothing was written for it.
type BinaryResult struct{ Name, Action, Note string }

// PackBinaries reads the core (corePath, resolved by the caller) and each add-on's
// executable (addonExes maps an add-on name to the path addon.Resolve found) into
// bundle entries bin/my-workspace and bin/my-workspace-<name>, and returns the
// Binaries record for the manifest: the running machine's GOOS and GOARCH and the
// entry names in sorted order. A program larger than the bundle's program cap is
// refused before it is read (D-04).
func PackBinaries(corePath string, addonExes map[string]string) ([]bundle.Entry, *bundle.Binaries, error) {
	names := make([]string, 0, len(addonExes))
	for n := range addonExes {
		names = append(names, n)
	}
	sort.Strings(names)

	var entries []bundle.Entry
	add := func(entry, src string) error {
		data, err := readProgram(src)
		if err != nil {
			return err
		}
		entries = append(entries, bundle.Entry{Path: entry, Data: data})
		return nil
	}
	if err := add(binDir+coreProgram, corePath); err != nil {
		return nil, nil, err
	}
	for _, n := range names {
		if err := add(binDir+addon.Prefix+n, addonExes[n]); err != nil {
			return nil, nil, err
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	files := make([]string, len(entries))
	for i, e := range entries {
		files[i] = e.Path
	}
	return entries, &bundle.Binaries{OS: runtime.GOOS, Arch: runtime.GOARCH, Files: files}, nil
}

// readProgram reads an executable, refusing one larger than bundle.MaxProgramBytes
// without reading it.
func readProgram(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read program %s: %s", matcher.Sanitize(path), matcher.Sanitize(unwrapPathError(err)))
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read program %s: %s", matcher.Sanitize(path), matcher.Sanitize(unwrapPathError(err)))
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("program %s is not a regular file", matcher.Sanitize(path))
	}
	if fi.Size() > bundle.MaxProgramBytes {
		return nil, fmt.Errorf("program %s is larger than %d MiB; it cannot be put in a bundle", matcher.Sanitize(path), bundle.MaxProgramBytes>>20)
	}
	data, err := io.ReadAll(io.LimitReader(f, bundle.MaxProgramBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read program %s: %s", matcher.Sanitize(path), matcher.Sanitize(unwrapPathError(err)))
	}
	if len(data) > bundle.MaxProgramBytes {
		return nil, fmt.Errorf("program %s is larger than %d MiB; it cannot be put in a bundle", matcher.Sanitize(path), bundle.MaxProgramBytes>>20)
	}
	return data, nil
}

// InstallBinaries puts the programs a bundle carries where this machine looks for
// them (D-04, D-24), every one of them. It is installBinaries with no allow
// predicate. The rules:
//
//   - a bundle without programs gives nil;
//   - programs for another OS or CPU are all refused, with one result that says
//     so, before any program is looked at;
//   - an add-on goes to dirs.Addon/my-workspace-<name>, the core to
//     <home>/.local/bin/my-workspace, each only when that file is absent: the
//     same bytes are `same`, different bytes are kept as the user's own, and an
//     existing program is never replaced;
//   - right before a write the entry's size and sha256 are checked against the
//     manifest's record of it, and the written file has mode 0755;
//   - with dryRun nothing is created and the results say what would be done.
//
// The actions are install, same, keep, refuse and hold. This function itself
// executes nothing. Whether an add-on program from the bundle may be written at
// all is decided by the import's consent gate (installPrograms in consent.go),
// which calls installBinaries with an allow predicate: a written program of an
// enabled add-on is run by the import's add-on step and by every later shell
// start, so it must not be written without a yes.
//
// An I/O error on one program is returned (joined) after the others were tried.
func InstallBinaries(c *bundle.Contents, dirs paths.Dirs, home string, dryRun bool) ([]BinaryResult, error) {
	return installBinaries(c, dirs, home, dryRun, nil)
}

// installBinaries is InstallBinaries with a gate. allow == nil lets every program
// be written. Otherwise a program whose decision is install and whose file name
// allow refuses gets Action "hold" and is not written, in a dry run as well; same,
// keep and refuse do not depend on allow.
func installBinaries(c *bundle.Contents, dirs paths.Dirs, home string, dryRun bool, allow func(file string) bool) ([]BinaryResult, error) {
	b := c.Manifest.Binaries
	if b == nil || len(b.Files) == 0 {
		return nil, nil
	}
	if b.OS != runtime.GOOS || b.Arch != runtime.GOARCH {
		return []BinaryResult{{Action: "refuse", Note: fmt.Sprintf(
			"the bundle's programs are for %s/%s; this machine is %s/%s; install my-workspace and its add-ons for this machine instead",
			matcher.Sanitize(b.OS), matcher.Sanitize(b.Arch), runtime.GOOS, runtime.GOARCH)}}, nil
	}

	listed := make(map[string]bundle.File, len(c.Manifest.Files))
	for _, f := range c.Manifest.Files {
		listed[f.Path] = f
	}
	entries := append([]string(nil), b.Files...)
	sort.Strings(entries)

	var results []BinaryResult
	var errs []error
	for _, entry := range entries {
		file, ok := strings.CutPrefix(entry, binDir)
		if !ok || !isProgramName(file) {
			results = append(results, BinaryResult{Name: matcher.Sanitize(entry), Action: "refuse", Note: "not a program name"})
			continue
		}
		data, held := c.Files[entry]
		if !held {
			results = append(results, BinaryResult{Name: file, Action: "refuse", Note: "missing from the bundle"})
			continue
		}
		target := filepath.Join(dirs.Addon, file)
		if file == coreProgram {
			target = filepath.Join(home, ".local", "bin", coreProgram)
		}
		res, err := installOne(file, target, data, listed[entry], listed[entry].Path != "", dryRun, allow)
		results = append(results, res)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return results, errors.Join(errs...)
}

// isProgramName reports whether file is my-workspace or my-workspace-<name>.
func isProgramName(file string) bool {
	if file == coreProgram {
		return true
	}
	name, ok := strings.CutPrefix(file, addon.Prefix)
	return ok && name != "" && !strings.ContainsAny(name, "/\\")
}

// installOne is the decision for one program.
func installOne(file, target string, data []byte, rec bundle.File, haveRec, dryRun bool, allow func(file string) bool) (BinaryResult, error) {
	res := BinaryResult{Name: file}
	sum := sha256.Sum256(data)
	if !haveRec || rec.Size != int64(len(data)) || !strings.EqualFold(rec.SHA256, hex.EncodeToString(sum[:])) {
		res.Action, res.Note = "refuse", "checksum mismatch"
		return res, nil
	}
	fi, err := os.Lstat(target)
	switch {
	case err == nil:
		if sameFile(target, fi, data) {
			res.Action = "same"
		} else {
			res.Action, res.Note = "keep", "kept your installed "+file+" (differs from the bundle)"
		}
		return res, nil
	case !errors.Is(err, os.ErrNotExist):
		res.Action, res.Note = "refuse", "cannot look at "+matcher.Sanitize(target)+": "+matcher.Sanitize(unwrapPathError(err))
		return res, nil
	}
	if allow != nil && !allow(file) {
		res.Action = "hold"
		return res, nil
	}
	res.Action = "install"
	if dryRun {
		return res, nil
	}
	if err := writeProgram(target, data); err != nil {
		if errors.Is(err, os.ErrExist) {
			// Someone put a file there since the look above: it is theirs.
			res.Action, res.Note = "keep", "kept your installed "+file+" (differs from the bundle)"
			return res, nil
		}
		res.Action, res.Note = "refuse", "could not write it"
		return res, fmt.Errorf("install %s: %s", file, matcher.Sanitize(unwrapPathError(err)))
	}
	return res, nil
}

// sameFile reports whether the file at target (through a symlink, if it is one)
// holds exactly data.
func sameFile(target string, lfi os.FileInfo, data []byte) bool {
	fi := lfi
	if lfi.Mode()&os.ModeSymlink != 0 {
		var err error
		if fi, err = os.Stat(target); err != nil {
			return false
		}
	}
	if !fi.Mode().IsRegular() || fi.Size() != int64(len(data)) {
		return false
	}
	have, err := os.ReadFile(target)
	return err == nil && bytes.Equal(have, data)
}

// writeProgram creates target with mode 0755 and the given bytes, and never
// replaces a file that is there: the bytes go to a temporary file in the same
// folder, which is linked to the final name (that fails with os.ErrExist when the
// name is taken) and then removed. The folder is created 0755 when absent.
func writeProgram(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Link(name, target)
}

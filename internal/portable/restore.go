package portable

// Working trees on import (Phase 3.2, D-21): the repo add-on says where each tree
// belongs (protocol.ImportResult.Trees, it owns work_root), the core puts the
// folder there. A bundle is untrusted input, so extraction is built around
// os.Root: the tar is unpacked into a fresh hidden folder next to the target, no
// entry can leave that folder, and the folder is renamed into place only when the
// whole stream verified and the target is still absent. A folder that already
// exists is never written into: on a terminal the user chooses per tree to skip it,
// to restore next to it as <dir>.imported, or to overwrite (D-21, see AskTree).

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"my-workspace/internal/backup"
	"my-workspace/internal/bundle"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// exitInterrupted is the exit status of an import that was ended by Ctrl-C or
// SIGTERM while it restored trees.
const exitInterrupted = 130

// noteFolderExists is the note of a tree that was left alone because its folder is
// already there (D-21). appearedNote is its race twin.
const (
	noteFolderExists = "folder exists — tree not restored"
	noteAppeared     = "folder appeared during import — tree not restored"
)

// treeOutcome is what restoreTrees did, or with a dry run would do, for one tree.
// Action is restored, skipped, failed or would-restore; Note says why for the
// others.
type treeOutcome struct {
	ID, Target, Action, Note string
	// Via says how a restored tree met an existing folder: viaBeside when it was
	// restored next to it (Target is then the new folder), viaOverwrite when the old
	// folder was moved to Backup first, empty when there was none.
	Via, Backup string
}

const (
	viaBeside    = "beside"
	viaOverwrite = "overwrite"
)

// treeBackup is the part of a backup session an overwrite needs: moving the old
// folder in. *backup.Session is one; tests supply their own. A nil treeBackup means
// there is no backup folder to move into, so an overwrite is not offered.
type treeBackup interface {
	MoveIn(src, rel string) (string, error)
}

// line is the report line of an outcome; home collapses to ~.
func (o treeOutcome) line(home string) string {
	id := clean(o.ID)
	where := matcher.Sanitize(collapseHome(o.Target, home))
	switch o.Action {
	case "restored":
		if o.Via == viaBeside {
			return fmt.Sprintf("tree %s: restored next to it as %s", id, where)
		}
		if o.Via == viaOverwrite {
			return fmt.Sprintf("tree %s: restored; the old folder is in %s", id, matcher.Sanitize(collapseHome(o.Backup, home)))
		}
		return fmt.Sprintf("tree %s: restored to %s", id, where)
	case "would-restore":
		return fmt.Sprintf("tree %s: would restore to %s", id, where)
	case "failed":
		return fmt.Sprintf("tree %s: %s: failed: %s", id, where, clean(o.Note))
	}
	if o.Target == "" {
		return fmt.Sprintf("tree %s: not restored: %s", id, clean(o.Note))
	}
	return fmt.Sprintf("tree %s: %s: %s", id, where, clean(o.Note))
}

// restoreTrees puts the bundle's trees where targets (tree id -> folder, as the
// add-ons answered) say. For each tree of c.Manifest.Trees: no target means the
// add-on named no folder for it (skipped); a target that exists, whatever it is,
// is left untouched (skipped, `folder exists — tree not restored`) unless a terminal
// import asks (o.AskTree) and the user chooses to restore next to it or, with a
// backup session sess, to overwrite it: the old folder is then moved into sess as
// trees/<id> (after the stream verified, never deleted) and the tree takes its
// place. An absent target is, with a dry run, only announced and otherwise restored. The outcomes
// are returned in bundle order and printed through say, one line each.
//
// The bundle is read a second time for the extraction (the first read, in Import,
// verified every checksum). Trees are unpacked into hidden folders and renamed into
// place only after that second read verified too, so a bundle that changed between
// the two reads, or any failure of the stream, restores nothing. A cancelled ctx
// (Ctrl-C) removes what was unpacked and ends with exit 130.
func restoreTrees(ctx context.Context, o ImportOptions, c *bundle.Contents, targets map[string]protocol.TreeTarget, sess treeBackup, say func(string, ...any)) ([]treeOutcome, error) {
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	home := getenv("HOME")

	outcomes := map[string]treeOutcome{}
	want := map[string]wantTree{} // id -> where the tree is extracted to
	for _, t := range c.Manifest.Trees {
		tg, ok := targets[t.ID]
		if !ok {
			outcomes[t.ID] = treeOutcome{ID: t.ID, Action: "skipped", Note: "add-on " + t.Addon + " named no folder for it"}
			continue
		}
		_, err := os.Lstat(tg.Path)
		switch {
		case err == nil:
			choice, asked := TreeSkip, false
			if !o.DryRun && !o.Yes && o.AskTree != nil {
				choice, asked = o.AskTree(t.ID, tg.Path)
			}
			switch {
			case asked && choice == TreeBeside:
				alt, ok := besideTarget(tg.Path)
				if !ok {
					outcomes[t.ID] = treeOutcome{ID: t.ID, Action: "skipped", Note: "no free name next to " + collapseHome(tg.Path, home)}
					break
				}
				want[t.ID] = wantTree{target: alt, via: viaBeside}
			case asked && choice == TreeOverwrite && sess == nil:
				outcomes[t.ID] = treeOutcome{ID: t.ID, Action: "skipped", Note: "no backup folder to move " + collapseHome(tg.Path, home) + " into"}
			case asked && choice == TreeOverwrite:
				want[t.ID] = wantTree{target: tg.Path, via: viaOverwrite}
			default:
				outcomes[t.ID] = treeOutcome{ID: t.ID, Target: tg.Path, Action: "skipped", Note: noteFolderExists}
			}
		case !errors.Is(err, os.ErrNotExist):
			outcomes[t.ID] = treeOutcome{ID: t.ID, Target: tg.Path, Action: "failed", Note: unwrapPathError(err)}
		case o.DryRun:
			outcomes[t.ID] = treeOutcome{ID: t.ID, Target: tg.Path, Action: "would-restore"}
		default:
			want[t.ID] = wantTree{target: tg.Path}
		}
	}

	var runErr error
	if len(want) > 0 {
		runErr = extractWanted(ctx, o, want, sess, home, outcomes)
	}

	list := make([]treeOutcome, 0, len(c.Manifest.Trees))
	for _, t := range c.Manifest.Trees {
		if oc, ok := outcomes[t.ID]; ok {
			list = append(list, oc)
			say("%s", oc.line(home))
		}
	}
	return list, runErr
}

// wantTree is a tree to extract: the folder it ends up in and, when that is not
// the folder the add-on named, how it got there.
type wantTree struct{ target, via string }

// staged is a tree that was unpacked and waits for the stream to verify.
type staged struct{ id, tmp, target, via string }

// besideTarget is the first free name next to dir for a tree that must not replace
// it: dir.imported, then dir.imported.2 up to dir.imported.9. Nothing is ever
// replaced, so a taken name (of any kind) is skipped; false when all are taken.
func besideTarget(dir string) (string, bool) {
	for n := 1; n <= 9; n++ {
		cand := dir + ".imported"
		if n > 1 {
			cand = fmt.Sprintf("%s.imported.%d", dir, n)
		}
		if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand, true
		}
	}
	return "", false
}

// extractWanted reads the bundle once more and unpacks the trees in want, then
// renames them into place; it records each tree's outcome in outcomes. A returned
// error (an *ExitError) ends the import.
func extractWanted(ctx context.Context, o ImportOptions, want map[string]wantTree, sess treeBackup, home string, outcomes map[string]treeOutcome) error {
	f, err := fsutil.OpenResolved(o.Path)
	if err != nil {
		return fail(exitFailure, "read %s: %s", o.Path, matcher.Sanitize(unwrapPathError(err)))
	}
	defer f.Close()

	var pending []staged
	discard := func() {
		for _, s := range pending {
			forceRemove(s.tmp)
		}
		pending = nil
	}
	defer discard()

	c2, err := bundle.ReadStream(f, o.Password, func(t bundle.TreeEntry, r io.Reader) error {
		w, ok := want[t.ID]
		if !ok {
			return nil
		}
		target := w.target
		tmp, err := extractToTemp(ctx, r, target)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			outcomes[t.ID] = treeOutcome{ID: t.ID, Target: target, Action: "failed", Note: err.Error()}
		default:
			pending = append(pending, staged{t.ID, tmp, target, w.via})
		}
		return nil
	})
	switch {
	case ctx.Err() != nil:
		discard()
		return fail(exitInterrupted, "import interrupted while restoring trees")
	case err != nil:
		discard()
		return fail(exitFailure, "restore trees: %s", matcher.Sanitize(err.Error()))
	case len(c2.Bad) > 0:
		discard()
		return fail(exitFailure, "the bundle changed while it was read; no tree was restored")
	}
	for _, s := range pending {
		var saved string
		if s.via == viaOverwrite {
			// Only now, with the bundle verified and the tree unpacked: the old
			// folder moves into the backup (one rename, nothing deleted).
			var err error
			saved, err = sess.MoveIn(s.target, "trees/"+s.id)
			switch {
			case errors.Is(err, backup.ErrCrossDevice):
				forceRemove(s.tmp)
				outcomes[s.id] = treeOutcome{ID: s.id, Action: "skipped", Note: "cannot move " + collapseHome(s.target, home) + " into the backup (different file system)"}
				continue
			case err != nil:
				forceRemove(s.tmp)
				outcomes[s.id] = treeOutcome{ID: s.id, Target: s.target, Action: "failed", Note: "cannot move the old folder into the backup: " + err.Error()}
				continue
			}
		}
		switch err := placeTree(s.tmp, s.target); {
		case saved != "" && err != nil:
			outcomes[s.id] = treeOutcome{ID: s.id, Target: s.target, Action: "failed", Note: err.Error() + "; " + putBack(saved, s.target, home)}
		case errors.Is(err, errAppeared):
			outcomes[s.id] = treeOutcome{ID: s.id, Target: s.target, Action: "skipped", Note: noteAppeared}
		case err != nil:
			outcomes[s.id] = treeOutcome{ID: s.id, Target: s.target, Action: "failed", Note: err.Error()}
		default:
			outcomes[s.id] = treeOutcome{ID: s.id, Target: s.target, Action: "restored", Via: s.via, Backup: saved}
		}
	}
	pending = nil
	return nil
}

var errAppeared = errors.New(noteAppeared)

// putBack undoes an overwrite whose new folder could not be put in place: the old
// folder moves back from the backup when its place is still free. It returns the
// sentence that says where the old folder is.
func putBack(saved, target, home string) string {
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(saved, target); err == nil {
			return "the old folder is back in place"
		}
	}
	return "the old folder is in " + collapseHome(saved, home)
}

// extractTree unpacks the tar in r into a new hidden folder next to target and
// renames it to target, which must not exist when the rename happens. On any
// error, or when ctx is cancelled, the hidden folder is removed and target is
// absent.
func extractTree(ctx context.Context, r io.Reader, target string) error {
	tmp, err := extractToTemp(ctx, r, target)
	if err != nil {
		return err
	}
	return placeTree(tmp, target)
}

// placeTree renames the unpacked folder tmp to target when target is still absent;
// otherwise tmp is removed and errAppeared is returned.
func placeTree(tmp, target string) error {
	if _, err := os.Lstat(target); err == nil {
		forceRemove(tmp)
		return errAppeared
	} else if !errors.Is(err, os.ErrNotExist) {
		forceRemove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		forceRemove(tmp)
		return fmt.Errorf("move the folder into place: %s", unwrapPathError(err))
	}
	return nil
}

// newTempDir makes a hidden folder in parent with the mode mkdir would give it
// (0777 minus the umask) and returns it with that mode. During the unpacking the
// owner always has full access to it.
func newTempDir(parent string) (string, fs.FileMode, error) {
	for range 100 {
		var b [6]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", 0, err
		}
		dir := filepath.Join(parent, ".mw-tree-"+hex.EncodeToString(b[:]))
		err := os.Mkdir(dir, 0o777)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", 0, err
		}
		fi, err := os.Lstat(dir)
		if err != nil {
			_ = os.Remove(dir)
			return "", 0, err
		}
		mode := fi.Mode().Perm()
		if mode&0o700 != 0o700 {
			if err := os.Chmod(dir, mode|0o700); err != nil {
				_ = os.Remove(dir)
				return "", 0, err
			}
		}
		return dir, mode, nil
	}
	return "", 0, errors.New("cannot find a free temporary folder name")
}

// treeEntryName is the name of a tar entry as a clean relative slash path, or an
// error when it could point outside the folder.
func treeEntryName(hdr *tar.Header) (string, error) {
	name := hdr.Name
	if hdr.Typeflag == tar.TypeDir {
		name = strings.TrimSuffix(name, "/")
	}
	switch {
	case name == "" || name == ".":
		return "", fmt.Errorf("entry %q has no usable name", matcher.Sanitize(hdr.Name))
	case strings.ContainsRune(name, 0):
		return "", fmt.Errorf("entry %q has a NUL in its name", matcher.Sanitize(hdr.Name))
	case strings.HasPrefix(name, "/") || filepath.IsAbs(name):
		return "", fmt.Errorf("entry %q is an absolute path", matcher.Sanitize(hdr.Name))
	case path.Clean(name) != name || slices.Contains(strings.Split(name, "/"), ".."):
		return "", fmt.Errorf("entry %q is not a clean relative path", matcher.Sanitize(hdr.Name))
	}
	return name, nil
}

// dirFix is the mode and time a folder gets once everything inside it exists.
type dirFix struct {
	name  string
	mode  fs.FileMode
	mtime time.Time
}

// extractToTemp unpacks the PAX tar in r (directories, regular files and symlinks
// only; made by packTree) into a new hidden folder in target's parent folder, which
// is created when missing. Every file operation goes through os.Root on that
// folder, so a name or a symlink in the archive cannot reach outside it: a symlink
// is created with the text it carries and is never followed by a later entry.
// Modes are kept without setuid, setgid and sticky; modification times of files
// and folders are restored. It returns the hidden folder. On any error or when ctx
// is cancelled the folder is removed.
func extractToTemp(ctx context.Context, r io.Reader, target string) (tmp string, err error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("create %s: %s", filepath.Dir(target), unwrapPathError(err))
	}
	dir, rootMode, err := newTempDir(filepath.Dir(target))
	if err != nil {
		return "", fmt.Errorf("create a temporary folder: %s", unwrapPathError(err))
	}
	tmp = dir
	defer func() {
		if err != nil {
			forceRemove(dir) // not tmp: a return of "" has already cleared it
		}
	}()
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return "", err
	}
	defer root.Close()

	var dirs []dirFix
	// A sparse file (PAX 1.0) is read back as zeros that were never in the stream:
	// a few bytes of archive would grow into any size on disk. The bytes a file
	// claims must have been read from the stream, or the entry is refused.
	src := &countReader{r: ctxReader{ctx, r}}
	var claimed int64
	tr := tar.NewReader(src)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return "", cerr
			}
			return "", fmt.Errorf("read the tree: %s", matcher.Sanitize(err.Error()))
		}
		for k := range hdr.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse") {
				return "", fmt.Errorf("entry %q is a sparse file, which is not accepted", matcher.Sanitize(hdr.Name))
			}
		}
		name, err := treeEntryName(hdr)
		if err != nil {
			return "", err
		}
		mode := fs.FileMode(hdr.Mode) & 0o777 // setuid, setgid and sticky are dropped
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o700); err != nil {
				return "", fmt.Errorf("%s: %s", matcher.Sanitize(name), matcher.Sanitize(unwrapPathError(err)))
			}
			dirs = append(dirs, dirFix{name, mode, hdr.ModTime})
		case tar.TypeReg:
			if err := ensureParent(root, name); err != nil {
				return "", err
			}
			if err := writeRegular(root, name, mode, hdr, tr); err != nil {
				return "", err
			}
			if claimed += hdr.Size; src.n < claimed {
				return "", fmt.Errorf("entry %q is a sparse file, which is not accepted", matcher.Sanitize(hdr.Name))
			}
		case tar.TypeSymlink:
			if err := ensureParent(root, name); err != nil {
				return "", err
			}
			if err := root.Symlink(hdr.Linkname, name); err != nil {
				return "", fmt.Errorf("%s: %s", matcher.Sanitize(name), matcher.Sanitize(unwrapPathError(err)))
			}
		default:
			return "", fmt.Errorf("entry %q is a %s, which is not accepted", matcher.Sanitize(hdr.Name), typeName(hdr.Typeflag))
		}
	}

	// Folders last, deepest first: creating the files changed their times, and a
	// restrictive mode would stop work on what is inside.
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].name > dirs[j].name })
	for _, d := range dirs {
		if err := root.Chtimes(d.name, d.mtime, d.mtime); err != nil {
			return "", fmt.Errorf("%s: %s", matcher.Sanitize(d.name), matcher.Sanitize(unwrapPathError(err)))
		}
		if err := root.Chmod(d.name, d.mode); err != nil {
			return "", fmt.Errorf("%s: %s", matcher.Sanitize(d.name), matcher.Sanitize(unwrapPathError(err)))
		}
	}
	if err := os.Chmod(tmp, rootMode); err != nil {
		return "", err
	}
	return tmp, nil
}

// countReader counts the bytes read through it.
type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// ensureParent creates the folders above name inside root, readable by everyone
// the umask allows; an entry for such a folder later in the archive sets its mode.
func ensureParent(root *os.Root, name string) error {
	dir := path.Dir(name)
	if dir == "." {
		return nil
	}
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("%s: %s", matcher.Sanitize(dir), matcher.Sanitize(unwrapPathError(err)))
	}
	return nil
}

// writeRegular creates the file name (it must not exist) and copies exactly the
// bytes of its entry into it, then gives it its mode and time.
func writeRegular(root *os.Root, name string, mode fs.FileMode, hdr *tar.Header, tr io.Reader) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("%s: %s", matcher.Sanitize(name), matcher.Sanitize(unwrapPathError(err)))
	}
	n, err := io.Copy(f, io.LimitReader(tr, hdr.Size))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != hdr.Size {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return fmt.Errorf("%s: %s", matcher.Sanitize(name), matcher.Sanitize(unwrapPathError(err)))
	}
	if err := root.Chmod(name, mode); err != nil {
		return fmt.Errorf("%s: %s", matcher.Sanitize(name), matcher.Sanitize(unwrapPathError(err)))
	}
	if err := root.Chtimes(name, hdr.ModTime, hdr.ModTime); err != nil {
		return fmt.Errorf("%s: %s", matcher.Sanitize(name), matcher.Sanitize(unwrapPathError(err)))
	}
	return nil
}

// typeName says what a refused tar entry type is.
func typeName(t byte) string {
	switch t {
	case tar.TypeLink:
		return "hard link"
	case tar.TypeChar:
		return "character device"
	case tar.TypeBlock:
		return "block device"
	case tar.TypeFifo:
		return "named pipe"
	case tar.TypeGNUSparse:
		return "sparse file"
	}
	return fmt.Sprintf("special entry (type %q)", rune(t))
}

// forceRemove removes dir and everything in it, including folders whose mode
// stops the owner from listing them. It only ever walks dir (links are not
// followed).
func forceRemove(dir string) {
	if dir == "" {
		return
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}

// slimBundle is the bundle without its trees: the same manifest minus Trees and
// the same files, written as a format 1 bundle under the same password. It is what
// `import --resume` keeps for an add-on that cannot take its data now, so a
// gigabyte of tree data is not copied into the state folder (T-03.2-33).
func slimBundle(c *bundle.Contents, password string) ([]byte, error) {
	m := c.Manifest
	m.Trees = nil
	m.Format, m.MinReader = 0, 0
	entries := make([]bundle.Entry, 0, len(c.Files))
	for p, data := range c.Files {
		entries = append(entries, bundle.Entry{Path: p, Data: data})
	}
	var buf bytes.Buffer
	if err := bundle.Write(&buf, password, m, entries); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

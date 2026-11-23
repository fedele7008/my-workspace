package portable

// Working trees in a bundle (Phase 3.2, D-17, D-18): the add-on only declares which
// folders it has (protocol.TreeDecl); this file decides which declarations are safe
// to read (validateDecls), which the user asked for (selectTrees) and packs one
// folder byte for byte into a spooled tar (packTree). The bundle layer streams the
// spools (internal/bundle/stream.go).

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"my-workspace/internal/bundle"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// TreeSelection is what the user asked --with-trees to pack: every declared tree
// (All) or exactly the listed ids. Bare says the flag was written without a value,
// which makes a FILE argument that looks like a tree id suspicious (the user most
// likely meant --with-trees=<id>).
type TreeSelection struct {
	All  bool
	IDs  []string
	Bare bool
}

// declared is one tree an add-on offered that passed validateDecls.
type declared struct {
	Addon string
	Decl  protocol.TreeDecl
}

// treeIDRE is the spelling of a tree id: it names a tree on the command line and
// in a bundle, never a path.
var treeIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// expandHomePath expands a leading ~ against home; any other path is returned as
// it is.
func expandHomePath(p, home string) string {
	if home != "" && (p == "~" || strings.HasPrefix(p, "~/")) {
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// within reports whether resolved path p lies strictly below resolved root r, at a
// path-component boundary.
func within(p, r string) bool {
	if r == "" || !filepath.IsAbs(r) || !filepath.IsAbs(p) {
		return false
	}
	rel, err := filepath.Rel(r, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// validateDecls keeps the tree declarations of one add-on that the core may pack
// and says why it dropped the others (T-03.2-13: an add-on must not be able to
// make the core read /etc or someone else's folder). A declaration is kept when
//
//   - its id is spelled like a tree id and no earlier declaration (seen holds the
//     ids kept so far, over all add-ons) has it: a later duplicate is skipped;
//   - its path is absolute and is a real directory, not a symlink; and
//   - that directory lies below HOME or below the add-on's work root (workRoot, as
//     the add-on reported it, a leading ~ allowed), compared by real location so a
//     symlinked HOME still works and a symlinked parent cannot lead outside.
//
// Every other declaration is skipped with a warning line (no "export:" prefix).
func validateDecls(addon string, decls []protocol.TreeDecl, workRoot, home string, seen map[string]bool) ([]declared, []string) {
	var keep []declared
	var warns []string
	roots := make([]string, 0, 2)
	for _, r := range []string{home, expandHomePath(workRoot, home)} {
		if r == "" || !filepath.IsAbs(r) {
			continue
		}
		if real, err := filepath.EvalSymlinks(r); err == nil {
			roots = append(roots, real)
		}
	}
	for _, d := range decls {
		id := matcher.Sanitize(d.ID)
		if !treeIDRE.MatchString(d.ID) {
			warns = append(warns, fmt.Sprintf("tree %q: not a valid tree id; not packed", id))
			continue
		}
		if seen[d.ID] {
			warns = append(warns, fmt.Sprintf("tree %s: the id is already used by another tree; not packed", id))
			continue
		}
		if !filepath.IsAbs(d.Path) {
			warns = append(warns, fmt.Sprintf("tree %s: %s is not an absolute path; not packed", id, matcher.Sanitize(d.Path)))
			continue
		}
		clean := filepath.Clean(d.Path)
		fi, err := os.Lstat(clean)
		switch {
		case err == nil && fi.Mode()&fs.ModeSymlink != 0:
			warns = append(warns, fmt.Sprintf("tree %s: %s is a symlink, which is not followed; not packed", id, matcher.Sanitize(d.Path)))
			continue
		case err != nil || !fi.IsDir():
			warns = append(warns, fmt.Sprintf("tree %s: %s is not a folder; not packed", id, matcher.Sanitize(d.Path)))
			continue
		}
		real, err := filepath.EvalSymlinks(clean)
		inside := false
		if err == nil {
			for _, r := range roots {
				if within(real, r) {
					inside = true
					break
				}
			}
		}
		if !inside {
			warns = append(warns, fmt.Sprintf("tree %s: %s is outside HOME and the work root; not packed", id, matcher.Sanitize(d.Path)))
			continue
		}
		seen[d.ID] = true
		d.Path = clean
		keep = append(keep, declared{Addon: addon, Decl: d})
	}
	return keep, warns
}

// selectTrees picks the declarations the user asked for, in the order the add-ons
// declared them. An id nobody declared is an *ExitError with code 2 that lists the
// known ids, so nothing is packed (or written) for a typo.
func selectTrees(decls []declared, sel TreeSelection) ([]declared, error) {
	if sel.All {
		return decls, nil
	}
	known := make([]string, 0, len(decls))
	byID := make(map[string]declared, len(decls))
	for _, d := range decls {
		known = append(known, d.Decl.ID)
		byID[d.Decl.ID] = d
	}
	sort.Strings(known)
	want := map[string]bool{}
	for _, id := range sel.IDs {
		if _, ok := byID[id]; !ok {
			list := "none"
			if len(known) > 0 {
				list = strings.Join(known, ", ")
			}
			return nil, fail(2, "export: no tree %q to pack; known trees: %s", matcher.Sanitize(id), matcher.Sanitize(list))
		}
		want[id] = true
	}
	var out []declared
	for _, d := range decls {
		if want[d.Decl.ID] {
			out = append(out, d)
		}
	}
	return out, nil
}

// ctxReader stops a copy when ctx is cancelled.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// modeBits is the tar mode of a file mode: permissions plus setuid, setgid and
// sticky.
func modeBits(m fs.FileMode) int64 {
	bits := int64(m.Perm())
	if m&fs.ModeSetuid != 0 {
		bits |= 0o4000
	}
	if m&fs.ModeSetgid != 0 {
		bits |= 0o2000
	}
	if m&fs.ModeSticky != 0 {
		bits |= 0o1000
	}
	return bits
}

// kindOf names a file type that a tar of regular files, folders and symlinks
// cannot carry.
func kindOf(m fs.FileMode) string {
	switch {
	case m&fs.ModeSocket != 0:
		return "socket"
	case m&fs.ModeNamedPipe != 0:
		return "named pipe"
	case m&fs.ModeCharDevice != 0:
		return "character device"
	case m&fs.ModeDevice != 0:
		return "device"
	}
	return "special file"
}

// packTree writes the folder root, byte for byte, as an uncompressed PAX tar into a
// new 0600 file in spoolDir and returns its path with the manifest entry it fills
// in (Files, Bytes, Size, SHA256; the caller adds the rest). The tar holds
// directories (names end in a slash), regular files (content, mode, modification
// time) and symlinks (target text verbatim, never followed), with names relative
// to root. Everything is included: .git, untracked and ignored files. A hard link
// is stored as a second regular file. Sockets, named pipes and devices cannot be
// archived and are skipped, each with a note. Owners are not recorded.
//
// The tar is hashed while it is written, so the size and sha256 for the manifest
// cost no second read. A file that shrinks while it is read is padded with zeros
// and noted; one that grows is cut at the size its header said. Any read error
// stops the whole tree: a missing file would break "byte for byte". When ctx is
// cancelled, or on any error, the spool is removed and err is returned.
//
// progress, when not nil, is called after each file with the content bytes packed
// so far; total is 0 (unknown), the walk does not run twice.
func packTree(ctx context.Context, root, spoolDir string, progress func(done, total int64)) (spool string, te bundle.TreeEntry, notes []string, err error) {
	f, err := os.CreateTemp(spoolDir, ".mwtree-*.tar") // O_EXCL, mode 0600
	if err != nil {
		return "", te, nil, fmt.Errorf("create a spool file in %s: %w", spoolDir, err)
	}
	spoolPath := f.Name()
	spoolInfo, _ := f.Stat()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(spoolPath)
		}
	}()

	h := sha256.New()
	counter := &countWriter{}
	tw := tar.NewWriter(io.MultiWriter(f, h, counter))

	var files int
	var content int64
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return fmt.Errorf("%s: %s", matcher.Sanitize(p), matcher.Sanitize(unwrapPathError(werr)))
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		name := filepath.ToSlash(rel)
		fi, ierr := d.Info()
		if ierr != nil {
			return fmt.Errorf("%s: %s", matcher.Sanitize(p), matcher.Sanitize(unwrapPathError(ierr)))
		}
		mode := fi.Mode()
		hdr := &tar.Header{Name: name, Mode: modeBits(mode), ModTime: fi.ModTime().UTC(), Format: tar.FormatPAX}
		switch {
		case mode.IsDir():
			hdr.Typeflag = tar.TypeDir
			hdr.Name = name + "/"
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			files++
		case mode&fs.ModeSymlink != 0:
			target, lerr := os.Readlink(p)
			if lerr != nil {
				return fmt.Errorf("%s: %s", matcher.Sanitize(p), matcher.Sanitize(unwrapPathError(lerr)))
			}
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = target
			hdr.Mode = int64(mode.Perm())
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			files++
		case mode.IsRegular():
			if spoolInfo != nil && strings.HasPrefix(d.Name(), ".mwtree-") && os.SameFile(spoolInfo, fi) {
				return nil // the spool itself, when the bundle is written inside the tree
			}
			n, perr := packFile(ctx, tw, p, hdr, fi.Size(), &notes, name)
			if perr != nil {
				return perr
			}
			files++
			content += n
			if progress != nil {
				progress(content, 0)
			}
		default:
			notes = append(notes, fmt.Sprintf("skipped %s: %s cannot be archived", name, kindOf(mode)))
		}
		return nil
	})
	if walkErr != nil {
		return "", te, nil, walkErr
	}
	if err = ctx.Err(); err != nil {
		return "", te, nil, err
	}
	if err = tw.Close(); err != nil {
		return "", te, nil, fmt.Errorf("write the spool: %w", err)
	}
	if err = f.Sync(); err != nil {
		return "", te, nil, fmt.Errorf("write the spool: %w", err)
	}
	if err = f.Close(); err != nil {
		return "", te, nil, fmt.Errorf("write the spool: %w", err)
	}
	te = bundle.TreeEntry{
		Size:   counter.n,
		SHA256: hex.EncodeToString(h.Sum(nil)),
		Files:  files,
		Bytes:  content,
	}
	sort.Strings(notes)
	return spoolPath, te, notes, nil
}

// countWriter counts the bytes written through it.
type countWriter struct{ n int64 }

func (c *countWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

// packFile writes one regular file: its header, then exactly size bytes of content.
func packFile(ctx context.Context, tw *tar.Writer, path string, hdr *tar.Header, size int64, notes *[]string, name string) (int64, error) {
	src, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("%s: %s", matcher.Sanitize(path), matcher.Sanitize(unwrapPathError(err)))
	}
	defer src.Close()
	hdr.Typeflag = tar.TypeReg
	hdr.Size = size
	if err := tw.WriteHeader(hdr); err != nil {
		return 0, err
	}
	n, err := io.Copy(tw, io.LimitReader(ctxReader{ctx, src}, size))
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return n, cerr
		}
		return n, fmt.Errorf("%s: %s", matcher.Sanitize(path), matcher.Sanitize(unwrapPathError(err)))
	}
	if n < size {
		// The file shrank after it was listed. The header is already written, so
		// the tar must still get its bytes: pad, and say so.
		if _, err := io.CopyN(tw, zeroReader{}, size-n); err != nil {
			return n, err
		}
		*notes = append(*notes, fmt.Sprintf("%s changed while it was packed (shorter than expected); padded with zeros", name))
	}
	return n, nil
}

// zeroReader yields zeros forever.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

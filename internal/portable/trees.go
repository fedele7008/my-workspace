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
	"sync"
	"time"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"

	"my-workspace/internal/bundle"
	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
	"my-workspace/internal/secrets"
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
// found lists the files that look like secrets (D-19: reported, never stripped,
// the bytes in the tar are the file's own): see secrets.ScanTreeFile. Each finding
// names its file relative to root; none carries a value.
//
// progress, when not nil, is called after each file with the content bytes packed
// so far; total is 0 (unknown), the walk does not run twice.
func packTree(ctx context.Context, root, spoolDir string, progress func(done, total int64)) (spool string, te bundle.TreeEntry, notes []string, found []secrets.Finding, err error) {
	f, err := os.CreateTemp(spoolDir, ".mwtree-*.tar") // O_EXCL, mode 0600
	if err != nil {
		return "", te, nil, nil, fmt.Errorf("create a spool file in %s: %w", spoolDir, err)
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
			found = append(found, secrets.ScanTreeFile(name, fi.Size(), func() ([]byte, error) { return readSmall(p) })...)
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
		return "", te, nil, nil, walkErr
	}
	if err = ctx.Err(); err != nil {
		return "", te, nil, nil, err
	}
	if err = tw.Close(); err != nil {
		return "", te, nil, nil, fmt.Errorf("write the spool: %w", err)
	}
	if err = f.Sync(); err != nil {
		return "", te, nil, nil, fmt.Errorf("write the spool: %w", err)
	}
	if err = f.Close(); err != nil {
		return "", te, nil, nil, fmt.Errorf("write the spool: %w", err)
	}
	te = bundle.TreeEntry{
		Size:   counter.n,
		SHA256: hex.EncodeToString(h.Sum(nil)),
		Files:  files,
		Bytes:  content,
	}
	sort.Strings(notes)
	return spoolPath, te, notes, found, nil
}

// readSmall reads a file of a tree for the secret scan, at most one byte past the
// scan limit (the scanner ignores a file that long).
func readSmall(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, secrets.MaxTreeFileScan+1))
}

// maxTreeSecretItems is how many secret-looking files of one tree are listed one
// by one in the manifest and the export summary; the rest are counted in a single
// line, so a tree full of key files cannot bloat the manifest.
const maxTreeSecretItems = 100

// treeSecretItems turns the findings of one tree into manifest items: Subject is
// the tree id, File is trees/<id>/<path>, Where is `file name` for a finding made
// from the name and `line N` for one found in the content. More than
// maxTreeSecretItems are cut, with one item saying how many were left out.
func treeSecretItems(addon, id string, found []secrets.Finding) []bundle.SecretItem {
	var items []bundle.SecretItem
	for i, f := range found {
		if i == maxTreeSecretItems {
			items = append(items, bundle.SecretItem{
				Addon: addon, Subject: id, Kind: secrets.KindSecretFile,
				File: "trees/" + id + "/", Where: fmt.Sprintf("%d more not listed", len(found)-maxTreeSecretItems),
			})
			break
		}
		where := "file name"
		if f.Line > 0 {
			where = fmt.Sprintf("line %d", f.Line)
		}
		items = append(items, bundle.SecretItem{Addon: addon, Subject: id, Kind: f.Kind, File: "trees/" + id + "/" + f.File, Where: where})
	}
	return items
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

// humanSize is n bytes in decimal units with one decimal (999 B, 1.2 kB, 3.4 GB),
// the spelling of the progress line and the checklist (D-20).
func humanSize(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"kB", "MB", "GB", "TB"}
	v, i := float64(n), -1
	for v >= 1000 && i < len(units)-1 {
		v /= 1000
		i++
	}
	// 999.96 kB would print as 1000.0 kB: step up once more.
	if fmt.Sprintf("%.1f", v) == "1000.0" && i < len(units)-1 {
		v /= 1000
		i++
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// measureTree is the sum of the sizes of the regular files below root, symlinks
// not followed: the number packTree reports as content bytes. What cannot be read
// is skipped, the measure only informs the user; the real pack stops on it.
func measureTree(ctx context.Context, root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if fi, ierr := d.Info(); ierr == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	return total
}

// measureTrees walks every declared folder, a few at a time, and returns the
// size of each in the order of decls. A cancelled ctx returns its error.
func measureTrees(ctx context.Context, decls []declared) ([]int64, error) {
	sizes := make([]int64, len(decls))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range decls {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			sizes[i] = measureTree(ctx, decls[i].Decl.Path)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return sizes, nil
}

// checklistTitle heads the trees checklist.
const checklistTitle = "pack these repos (untick to leave out)"

// checklistTheme is the scan form's theme (huh's Charm theme) with the ticked and
// unticked prefixes drawn from the ui.picker.marker setting: `[<marker>] ` for a
// ticked row and brackets around as many blanks for an unticked one, so rows stay
// aligned for a marker of width 2.
func checklistTheme(marker string) huh.Theme {
	return huh.ThemeFunc(func(isDark bool) *huh.Styles {
		t := huh.ThemeCharm(isDark)
		on := "[" + marker + "] "
		off := "[" + strings.Repeat(" ", lipgloss.Width(marker)) + "] "
		t.Focused.SelectedPrefix = t.Focused.SelectedPrefix.SetString(on)
		t.Focused.UnselectedPrefix = t.Focused.UnselectedPrefix.SetString(off)
		t.Blurred.SelectedPrefix = t.Blurred.SelectedPrefix.SetString(on)
		t.Blurred.UnselectedPrefix = t.Blurred.UnselectedPrefix.SetString(off)
		return t
	})
}

// checklistTitleLines is the number of lines huh v2.0.3 draws for the title in a
// MultiSelect width columns wide (the same arithmetic as the scan form in
// internal/repoaddon: it wraps at the width minus the horizontal frame of the
// focused style).
func checklistTitleLines(theme huh.Theme, width int) int {
	limit := width - theme.Theme(false).Focused.Base.GetHorizontalFrameSize()
	if width <= 0 || limit < 1 {
		return lipgloss.Height(checklistTitle)
	}
	return lipgloss.Height(lipgloss.Wrap(checklistTitle, limit, ",.-; "))
}

// totalLine is the live line under the checklist title: the size of the ticked
// rows against the size of all of them.
func totalLine(ticked, all int64) string {
	return fmt.Sprintf("total: %s of %s", humanSize(ticked), humanSize(all))
}

// chooseTrees asks on tty which of decls to pack: a checklist with every repo
// ticked, one row each (`<id>  <~path>  <size>`) and a live total of the ticked
// rows (D-18). It returns the ticked ones in the order of decls. Esc or Ctrl-C is
// formrun.ErrFormCancelled. marker draws the ticked rows (ui.picker.marker, D-22);
// sizes[i] is the size of decls[i].
//
// The field gets an explicit height (options, title lines, the total line), like
// the scan form, because huh v2.0.3 draws one row too few without it.
func chooseTrees(tty *os.File, decls []declared, sizes []int64, marker string) ([]declared, error) {
	home := os.Getenv("HOME")
	var all int64
	size := map[string]int64{}
	opts := make([]huh.Option[string], len(decls))
	chosen := make([]string, len(decls))
	for i, d := range decls {
		var n int64
		if i < len(sizes) {
			n = sizes[i]
		}
		all += n
		size[d.Decl.ID] = n
		chosen[i] = d.Decl.ID
		label := matcher.Sanitize(fmt.Sprintf("%s  %s  %s", d.Decl.ID, collapseHome(d.Decl.Path, home), humanSize(n)))
		opts[i] = huh.NewOption(label, d.Decl.ID).Selected(true)
	}
	theme := checklistTheme(marker)
	field := huh.NewMultiSelect[string]().
		Title(checklistTitle).
		Description(totalLine(all, all)).
		DescriptionFunc(func() string {
			var ticked int64
			for _, id := range chosen {
				ticked += size[id]
			}
			return totalLine(ticked, all)
		}, &chosen).
		Options(opts...).
		Value(&chosen)
	fit := func(width int) { field.Height(len(opts) + checklistTitleLines(theme, width) + 1) }
	fit(0)
	// The wrapper's footer names the keys that act (D-03) and its filter is off;
	// fit keeps sizing the same underlying field.
	form := huh.NewForm(huh.NewGroup(formrun.NewChecklist(field, "export"))).WithTheme(theme)
	if err := formrun.RunForm(tty, form, fit); err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(chosen))
	for _, id := range chosen {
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

// chooseTreesFn is chooseTrees behind a seam, so a test can answer the checklist
// without a terminal.
var chooseTreesFn = chooseTrees

// progressLine tells the user how far one tree's packing is. On a terminal it is a
// single line rewritten in place (`\r` and clear-to-end, at most every 100 ms)
// and ended with a newline; otherwise it is one plain line when packing starts.
type progressLine struct {
	w   io.Writer
	tty bool

	now    func() time.Time // the clock; nil means time.Now
	id     string
	total  int64
	last   time.Time
	active bool
}

// progressEvery is the shortest time between two rewrites of the line.
const progressEvery = 100 * time.Millisecond

func (p *progressLine) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// begin starts the line for tree id of total content bytes.
func (p *progressLine) begin(id string, total int64) {
	p.id, p.total, p.active = matcher.Sanitize(id), total, true
	if !p.tty {
		fmt.Fprintf(p.w, "export: packing %s (%s)\n", p.id, humanSize(total))
		return
	}
	p.draw(0)
	p.last = p.clock()
}

// update shows done bytes packed, when the last rewrite is old enough.
func (p *progressLine) update(done int64) {
	if !p.tty || !p.active {
		return
	}
	if now := p.clock(); now.Sub(p.last) >= progressEvery {
		p.last = now
		p.draw(done)
	}
}

// end closes the line: the final figure and a newline on a terminal.
func (p *progressLine) end(done int64) {
	if p.tty && p.active {
		p.draw(done)
		fmt.Fprint(p.w, "\n")
	}
	p.active = false
}

func (p *progressLine) draw(done int64) {
	fmt.Fprintf(p.w, "\rpacking %s  %s / %s\x1b[K", p.id, humanSize(done), humanSize(p.total))
}

// Free space (T-03.2-48). All selected trees are spooled before the bundle is
// written (the manifest lists every size and hash first), so the spools together
// are the floor: the sum of the selected trees, not the largest one. While the
// last entry is written, its spool still exists next to the bundle bytes already
// written for it, so the comfortable figure adds the largest tree.
const spaceMargin = 64 << 20

type spaceVerdict int

const (
	spaceOK    spaceVerdict = iota // enough for the worst case
	spaceTight                     // above the floor, below the worst case: warn
	spaceShort                     // below the floor: refuse before packing
)

// checkSpace judges free bytes against the sizes of the selected trees: short
// below sum+64 MiB, tight below sum+largest+64 MiB, else ok. need is the figure
// the verdict compared against (the floor for short, the worst case for tight).
func checkSpace(free uint64, sizes []int64) (v spaceVerdict, need uint64) {
	var sum, largest uint64
	for _, s := range sizes {
		if s <= 0 {
			continue
		}
		sum += uint64(s)
		largest = max(largest, uint64(s))
	}
	floor := sum + spaceMargin
	worst := sum + largest + spaceMargin
	switch {
	case free < floor:
		return spaceShort, floor
	case free < worst:
		return spaceTight, worst
	}
	return spaceOK, worst
}

// freeBytes is the space free for this user in dir; ok is false when it cannot be
// told (then no check is made). A variable so tests set it.
var freeBytes = freeBytesOf

// exportInterrupted is the error of an export that a signal or a cancelled context
// stopped: nothing is written.
func exportInterrupted() error {
	return fail(130, "export: interrupted; nothing written")
}

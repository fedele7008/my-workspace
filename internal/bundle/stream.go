package bundle

// Format 2: a bundle that carries working trees (Phase 3.2, D-17).
//
// A tree is a whole folder, so it is neither held in memory nor counted against
// the data caps of format 1. Each tree is one more entry of the same tar, named
// trees/0001.tar, trees/0002.tar ... in manifest order (index names, so a tree's
// alias never reaches an archive path). The entry's bytes are an uncompressed tar
// of the folder, made by the caller; this package treats them as opaque bytes.
//
// manifest.json is still the first entry and lists every tree (Manifest.Trees) with
// its size and sha256, so the writer needs each tree's size and hash before it
// writes the first byte: the caller spools and hashes a tree first. Tree entries
// come after every other entry. The reader trusts only declared sizes: a tree entry
// the manifest does not declare, or whose header size differs, is ErrDamaged, and
// the stream limit is raised by exactly the declared sizes.
//
// A bundle without trees is format 1 with min_reader 1, byte for byte the layout
// Write always made, so a reader that predates trees reads it. A bundle with trees
// is format 2 with min_reader 2: such a reader refuses it with ErrNewerFormat.

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"filippo.io/age"

	"my-workspace/internal/matcher"
)

// The tree format. FormatTrees is the format a bundle with trees gets; ReadFormat
// is the highest format this reader understands. MaxTrees bounds the trees of one
// bundle.
const (
	FormatTrees = 2
	ReadFormat  = 2
	MaxTrees    = 200
)

// readFormat is ReadFormat; a test lowers it to play a reader that predates trees.
var readFormat = ReadFormat

// maxTreeBytes bounds one declared tree size, so the sum of a hostile manifest's
// sizes cannot overflow an int64.
const maxTreeBytes = int64(1) << 60

// treeHeaderSlack is the room the stream limit leaves per tree for its tar header
// and padding.
const treeHeaderSlack = 1024

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// TreeEntry is one working tree in the manifest. Entry is its name inside the
// bundle (trees/NNNN.tar), Size and SHA256 describe that entry's bytes, Files and
// Bytes describe the folder packed in it (entries of the inner tar, and bytes of
// file content). ID, Addon, Label and Portable say what it is and where it came
// from; the reader shows them and never uses them as paths.
type TreeEntry struct {
	ID       string `json:"id"`
	Addon    string `json:"addon"`
	Label    string `json:"label,omitempty"`
	Portable string `json:"portable,omitempty"`
	Entry    string `json:"entry"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
}

// TreeSource is a tree to write: its manifest entry (Entry, Size and SHA256 set by
// the caller) and a way to open its bytes. Open is called once, when the entry is
// written; the reader it returns is closed by WriteStream.
type TreeSource struct {
	Tree TreeEntry
	Open func() (io.ReadCloser, error)
}

// treeName is the entry name of the n-th tree (1-based).
func treeName(n int) string { return fmt.Sprintf("trees/%04d.tar", n) }

// checkTreeDecl checks what the format asks of one declared tree; n is 1-based.
func checkTreeDecl(n int, t TreeEntry) error {
	if t.Entry != treeName(n) {
		return fmt.Errorf("tree %d is named %q, want %q", n, matcher.Sanitize(t.Entry), treeName(n))
	}
	if t.ID == "" {
		return fmt.Errorf("tree %q has no id", t.Entry)
	}
	if t.Size < 0 || t.Size > maxTreeBytes || t.Files < 0 || t.Bytes < 0 {
		return fmt.Errorf("tree %q has a size outside the allowed range", t.Entry)
	}
	if !sha256RE.MatchString(strings.ToLower(t.SHA256)) {
		return fmt.Errorf("tree %q has no valid sha256", t.Entry)
	}
	return nil
}

// WriteStream is Write for a bundle that may carry working trees. Entries are as
// in Write (a trees/ name among them is refused: trees come only through trees).
// The trees, at most MaxTrees, are written after every entry, each streamed from
// its Open and checked against the size and sha256 its TreeEntry declares: a tree
// that yields fewer or more bytes, or other bytes, fails the write. With trees the
// manifest is format FormatTrees with min_reader FormatTrees; without, WriteStream
// is Write.
//
// Everything that can be checked without reading a tree (names, caps, the tree
// declarations) is checked before the first byte reaches w.
func WriteStream(w io.Writer, password string, m Manifest, entries []Entry, trees []TreeSource) error {
	if password == "" {
		return errors.New("bundle password is empty")
	}
	if WorkFactor < 1 || WorkFactor > MaxWorkFactor {
		return fmt.Errorf("bundle work factor %d is outside 1..%d", WorkFactor, MaxWorkFactor)
	}

	sorted := make([]Entry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })

	var c caps
	// manifest.json counts as an entry from the start; its size is added below.
	c.count++
	files := make([]File, 0, len(sorted)+len(trees))
	for i, e := range sorted {
		if e.Path == manifestName || isTree(e.Path) || !validName(e.Path) {
			return fmt.Errorf("bundle entry name %q is not allowed", matcher.Sanitize(e.Path))
		}
		if i > 0 && sorted[i-1].Path == e.Path {
			return fmt.Errorf("bundle entry %q is listed twice", e.Path)
		}
		if err := c.add(e.Path, int64(len(e.Data))); err != nil {
			return err
		}
		sum := sha256.Sum256(e.Data)
		files = append(files, File{Path: e.Path, Size: int64(len(e.Data)), SHA256: hex.EncodeToString(sum[:])})
	}

	if len(trees) > MaxTrees {
		return detailed(ErrTooLarge, "more than %d trees", MaxTrees)
	}
	ids := map[string]bool{}
	m.Trees = nil
	for i, ts := range trees {
		if err := checkTreeDecl(i+1, ts.Tree); err != nil {
			return err
		}
		if ts.Open == nil {
			return fmt.Errorf("tree %q cannot be opened", ts.Tree.Entry)
		}
		if ids[ts.Tree.ID] {
			return fmt.Errorf("tree id %q is listed twice", matcher.Sanitize(ts.Tree.ID))
		}
		ids[ts.Tree.ID] = true
		m.Trees = append(m.Trees, ts.Tree)
		// "trees/" sorts after every other entry class, so appending keeps byte order.
		files = append(files, File{Path: ts.Tree.Entry, Size: ts.Tree.Size, SHA256: strings.ToLower(ts.Tree.SHA256)})
	}

	if m.Format == 0 {
		m.Format = Format
	}
	if m.MinReader == 0 {
		m.MinReader = Format
	}
	if len(trees) > 0 {
		m.Format = max(m.Format, FormatTrees)
		m.MinReader = max(m.MinReader, FormatTrees)
	}
	if m.Created.IsZero() {
		m.Created = time.Now()
	}
	m.Created = m.Created.UTC().Truncate(time.Second)
	m.Files = files
	if m.Secrets.Kinds == nil {
		m.Secrets.Kinds = map[string]int{} // encoded as {}: "no secrets" is a statement, not an absence
	}
	if m.Addons == nil {
		m.Addons = []Addon{}
	}
	mdata, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	mdata = append(mdata, '\n')
	// One entry of count was reserved for the manifest: add only its size here.
	c.count--
	if err := c.add(manifestName, int64(len(mdata))); err != nil {
		return err
	}

	rec, err := age.NewScryptRecipient(password)
	if err != nil {
		return err
	}
	rec.SetWorkFactor(WorkFactor)
	enc, err := age.Encrypt(w, rec)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(enc)
	tw := tar.NewWriter(gz)
	put := func(name string, data []byte) error {
		mode := int64(0o600)
		if isProgram(name) {
			mode = 0o755
		}
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(data)), Mode: mode, ModTime: m.Created}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := put(manifestName, mdata); err != nil {
		return err
	}
	for _, e := range sorted {
		if err := put(e.Path, e.Data); err != nil {
			return err
		}
	}
	for _, ts := range trees {
		if err := putTree(tw, m.Created, ts); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return enc.Close()
}

// putTree streams one tree into tw and checks it against its declaration.
func putTree(tw *tar.Writer, created time.Time, ts TreeSource) error {
	t := ts.Tree
	hdr := &tar.Header{Typeflag: tar.TypeReg, Name: t.Entry, Size: t.Size, Mode: 0o600, ModTime: created}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	rc, err := ts.Open()
	if err != nil {
		return fmt.Errorf("open tree %q: %w", matcher.Sanitize(t.ID), err)
	}
	defer rc.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tw, h), io.LimitReader(rc, t.Size))
	if err != nil {
		return fmt.Errorf("write tree %q: %w", matcher.Sanitize(t.ID), err)
	}
	if n != t.Size {
		return fmt.Errorf("tree %q is %d bytes, its declaration says %d", matcher.Sanitize(t.ID), n, t.Size)
	}
	var one [1]byte
	if extra, _ := rc.Read(one[:]); extra > 0 {
		return fmt.Errorf("tree %q is longer than the %d bytes it declares", matcher.Sanitize(t.ID), t.Size)
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), t.SHA256) {
		return fmt.Errorf("tree %q changed while it was written (sha256 differs from its declaration)", matcher.Sanitize(t.ID))
	}
	return nil
}

// ReadStream is Read for a bundle that may carry working trees. onTree, when not
// nil, is called once per tree, in bundle order, with the tree's manifest entry and
// a reader of its bytes; it must read what it wants and may leave the rest, which
// ReadStream drains and hashes. A tree whose bytes differ from the manifest is named
// in Contents.Bad after the fact, so a caller that restores trees from onTree must
// treat a non-empty Bad as "discard what was written" (verify first, then restore).
// A nil onTree drains and checks every tree. An error from onTree stops the read
// and is returned as it is. Contents.Files never holds tree data.
func ReadStream(r io.Reader, password string, onTree func(t TreeEntry, r io.Reader) error) (*Contents, error) {
	c, err := readStream(r, password, onTree)
	if err != nil && errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrDamaged) {
		// A bundle past the caps cannot be read, which is what ErrDamaged says to a
		// caller that does not care why; ErrTooLarge stays matchable for the one
		// that does.
		return nil, &both{err: err, also: ErrDamaged}
	}
	return c, err
}

// treeReader is what onTree reads: the bytes of one tree entry, hashed, with the
// first error of the stream underneath remembered so a callback's own error cannot
// hide a damaged archive.
type treeReader struct {
	r    io.Reader
	n    int64
	rerr error
}

func (t *treeReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.n += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		t.rerr = err
	}
	return n, err
}

// checkManifestTrees validates the manifest's tree list and returns the number of
// bytes the stream may hold beyond the format-1 bound.
func checkManifestTrees(trees []TreeEntry) (int64, error) {
	if len(trees) > MaxTrees {
		return 0, detailed(ErrTooLarge, "more than %d trees", MaxTrees)
	}
	ids := map[string]bool{}
	var extra int64
	for i, t := range trees {
		if err := checkTreeDecl(i+1, t); err != nil {
			return 0, detailed(ErrDamaged, "manifest: %v", err)
		}
		if ids[t.ID] {
			return 0, detailed(ErrDamaged, "manifest lists tree %q twice", t.ID)
		}
		ids[t.ID] = true
		extra += t.Size + treeHeaderSlack
		if extra > maxTreeBytes {
			return 0, detailed(ErrDamaged, "manifest: the trees add up to an impossible size")
		}
	}
	return extra, nil
}

func readStream(r io.Reader, password string, onTree func(t TreeEntry, r io.Reader) error) (*Contents, error) {
	id, err := age.NewScryptIdentity(password)
	if err != nil {
		return nil, ErrWrongPassword
	}
	id.SetMaxWorkFactor(MaxWorkFactor)
	dec, err := age.Decrypt(r, id)
	if err != nil {
		if errors.Is(err, age.ErrIncorrectIdentity) {
			return nil, ErrWrongPassword
		}
		var nm *age.NoIdentityMatchError
		if errors.As(err, &nm) {
			return nil, ErrWrongPassword
		}
		// age compares the header's work factor with the maximum before it derives
		// any key, so refusing here costs nothing (T-03-12).
		if strings.Contains(err.Error(), "work factor") {
			return nil, detailed(ErrDamaged, "bundle asks for a key-derivation cost above the limit; refused")
		}
		return nil, detailed(ErrDamaged, "cannot decrypt")
	}
	gz, err := gzip.NewReader(dec)
	if err != nil {
		return nil, readFailure(err)
	}
	stream := &capped{r: gz, left: streamBound}
	tr := tar.NewReader(stream)

	out := &Contents{Files: map[string][]byte{}}
	var c caps
	seen := map[string]bool{}
	declared := map[string]TreeEntry{} // entry name -> declaration
	first := true
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, readFailure(err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, detailed(ErrDamaged, "entry %q is not a regular file", hdr.Name)
		}
		if !validName(hdr.Name) {
			return nil, detailed(ErrDamaged, "entry name %q is not allowed", hdr.Name)
		}
		if seen[hdr.Name] {
			return nil, detailed(ErrDamaged, "entry %q appears twice", hdr.Name)
		}
		seen[hdr.Name] = true
		if first != (hdr.Name == manifestName) {
			return nil, detailed(ErrDamaged, "manifest.json is not the first entry")
		}

		if isTree(hdr.Name) {
			te, ok := declared[hdr.Name]
			if !ok {
				return nil, detailed(ErrDamaged, "tree entry %q is not declared in the manifest", hdr.Name)
			}
			if hdr.Size != te.Size {
				return nil, detailed(ErrDamaged, "tree entry %q is %d bytes, the manifest declares %d", hdr.Name, hdr.Size, te.Size)
			}
			bad, err := readTree(tr, te, onTree)
			if err != nil {
				return nil, err
			}
			if bad {
				out.Bad = append(out.Bad, hdr.Name)
			}
			continue
		}

		if err := c.add(hdr.Name, hdr.Size); err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil {
			return nil, readFailure(err)
		}
		if int64(len(data)) != hdr.Size {
			return nil, detailed(ErrDamaged, "entry %q is cut short", hdr.Name)
		}
		if first {
			first = false
			if err := json.Unmarshal(data, &out.Manifest); err != nil {
				return nil, detailed(ErrDamaged, "manifest.json is not valid")
			}
			if err := checkManifest(out.Manifest); err != nil {
				return nil, err
			}
			extra, err := checkManifestTrees(out.Manifest.Trees)
			if err != nil {
				return nil, err
			}
			// The trees are outside the format-1 bound: allow exactly what the
			// manifest declares, and no more.
			stream.left += extra
			for _, t := range out.Manifest.Trees {
				declared[t.Entry] = t
			}
			out.ManifestRaw = data
			continue
		}
		out.Files[hdr.Name] = data
	}
	// Drain what follows the end blocks: the rest of the age stream is
	// authenticated only when it is read to its last chunk.
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return nil, readFailure(err)
	}
	if first {
		return nil, detailed(ErrDamaged, "manifest.json is missing")
	}

	for _, t := range out.Manifest.Trees {
		if !seen[t.Entry] {
			return nil, detailed(ErrDamaged, "manifest lists tree %q, which the bundle does not hold", t.Entry)
		}
	}
	listed := make(map[string]File, len(out.Manifest.Files))
	for _, f := range out.Manifest.Files {
		if !validName(f.Path) || f.Path == manifestName {
			return nil, detailed(ErrDamaged, "manifest lists %q, which is not a bundle file name", f.Path)
		}
		if _, dup := listed[f.Path]; dup {
			return nil, detailed(ErrDamaged, "manifest lists %q twice", f.Path)
		}
		listed[f.Path] = f
		if isTree(f.Path) {
			t, ok := declared[f.Path]
			if !ok {
				return nil, detailed(ErrDamaged, "manifest lists %q, which it does not declare as a tree", f.Path)
			}
			if f.Size != t.Size || !strings.EqualFold(f.SHA256, t.SHA256) {
				return nil, detailed(ErrDamaged, "manifest describes tree %q two ways", f.Path)
			}
			continue
		}
		if _, ok := out.Files[f.Path]; !ok {
			return nil, detailed(ErrDamaged, "manifest lists %q, which the bundle does not hold", f.Path)
		}
	}
	for _, t := range out.Manifest.Trees {
		if _, ok := listed[t.Entry]; !ok {
			return nil, detailed(ErrDamaged, "tree entry %q is not listed in the manifest", t.Entry)
		}
	}
	for name, data := range out.Files {
		f, ok := listed[name]
		if !ok {
			return nil, detailed(ErrDamaged, "entry %q is not listed in the manifest", name)
		}
		sum := sha256.Sum256(data)
		if f.Size != int64(len(data)) || !strings.EqualFold(f.SHA256, hex.EncodeToString(sum[:])) {
			out.Bad = append(out.Bad, name)
		}
	}
	sort.Strings(out.Bad)
	return out, nil
}

// readTree hands one tree entry to onTree (nil drains it), drains whatever the
// callback left, and reports whether the bytes differ from the declaration.
func readTree(tr *tar.Reader, te TreeEntry, onTree func(t TreeEntry, r io.Reader) error) (bad bool, err error) {
	h := sha256.New()
	body := &treeReader{r: io.TeeReader(io.LimitReader(tr, te.Size), h)}
	if onTree != nil {
		if cerr := onTree(te, body); cerr != nil {
			if body.rerr != nil {
				return false, readFailure(body.rerr)
			}
			return false, cerr
		}
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		return false, readFailure(err)
	}
	if body.n != te.Size {
		return false, detailed(ErrDamaged, "tree entry %q is cut short", te.Entry)
	}
	return !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), te.SHA256), nil
}

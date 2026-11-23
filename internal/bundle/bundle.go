// Package bundle is the portable-workspace file format (Phase 3, D-05, D-06): one
// password-encrypted file that carries the core's config.yaml and every add-on's
// exported state.
//
// The envelope is the age scrypt passphrase format (filippo.io/age): an
// authenticated stream, so a truncated or edited bundle fails to decrypt instead
// of yielding partial data. Inside it sits a gzip-compressed tar whose first entry
// is manifest.json (format 1) and whose later entries are the files the manifest
// lists, in byte order of path, each with its sha256 and size.
//
// Write and Read share every limit (MaxEntries, MaxDataFileBytes, MaxProgramBytes,
// MaxTotalBytes), so a bundle Write produces is always one Read accepts.
package bundle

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
	"my-workspace/pkg/protocol"
)

// Format is the manifest format this package writes and reads. Ext is the file
// name extension of a bundle.
const (
	Format = 1
	Ext    = ".mwbundle"
)

// WorkFactor is the scrypt work factor (log2 N) Write uses: 2^18 takes about
// 256 MiB of memory and a second or so, the age default. MaxWorkFactor is the
// highest factor Read accepts, so a hostile file cannot make a read burn minutes
// of CPU and gigabytes of memory. Tests lower WorkFactor to stay fast.
var (
	WorkFactor    = 18
	MaxWorkFactor = 20
)

// The caps shared by Write and Read. MaxEntries counts manifest.json. A bin/
// entry may be a whole program; every other entry (manifest.json included) is
// data. MaxDataFileBytes is the contract's per-file cap, so any file an add-on
// may export fits.
const (
	MaxEntries       = 256
	MaxDataFileBytes = protocol.ExportMaxFileBytes
	MaxProgramBytes  = 128 << 20
	MaxTotalBytes    = 512 << 20
)

// manifestName is the first tar entry.
const manifestName = "manifest.json"

// errors a caller tells apart with errors.Is. Each is the sentinel behind a more
// specific error whose text names the cause.
var (
	ErrWrongPassword = errors.New("wrong password, or not a my-workspace bundle")
	ErrDamaged       = errors.New("bundle is damaged or was changed")
	ErrNewerFormat   = errors.New("created by a newer my-workspace; upgrade to read it")
	ErrTooLarge      = errors.New("bundle too large")
)

// wrapped is an error with its own text that still matches a sentinel.
type wrapped struct {
	sentinel error
	text     string
}

func (e *wrapped) Error() string { return e.text }
func (e *wrapped) Unwrap() error { return e.sentinel }

// detailed makes an error that is Is(sentinel) and reads "<sentinel>: <detail>".
// The detail is sanitised: it may repeat a name from a file nobody vouches for.
func detailed(sentinel error, format string, args ...any) error {
	detail := matcher.Sanitize(fmt.Sprintf(format, args...))
	return &wrapped{sentinel: sentinel, text: sentinel.Error() + ": " + detail}
}

// Manifest is manifest.json. Format is the format of this manifest; MinReader is
// the lowest reader format that still understands it, so a later writer can add
// fields without locking older readers out. Unknown fields are ignored on read.
type Manifest struct {
	Format      int       `json:"format"`
	MinReader   int       `json:"min_reader"`
	Created     time.Time `json:"created"`
	ToolVersion string    `json:"tool_version"`
	Protocol    int       `json:"protocol"`
	Source      Source    `json:"source"`
	Shells      []string  `json:"shells,omitempty"`
	Addons      []Addon   `json:"addons"`
	Files       []File    `json:"files"`
	Secrets     Secrets   `json:"secrets"`
	Binaries    *Binaries `json:"binaries,omitempty"`
}

// Source describes the machine the bundle came from.
type Source struct {
	User string `json:"user"`
	Host string `json:"host"`
	Home string `json:"home"`
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

// Addon is one add-on's part of the bundle. Files are the add-on's own relative
// paths (the paths it exported, in byte order); the entries sit in the bundle as
// addons/<Name>/<path>.
type Addon struct {
	Name          string         `json:"name"`
	Version       string         `json:"version"`
	PayloadSchema int            `json:"payload_schema"`
	Summary       string         `json:"summary"`
	WorkRoot      string         `json:"work_root,omitempty"`
	Files         []string       `json:"files"`
	View          *protocol.View `json:"view,omitempty"`
}

// File is one bundled file (every entry but manifest.json): its path, size in
// bytes and the lower-case hex sha256 of its content.
type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Secrets is the report of where credentials sit in the bundle: how many of each
// kind, and one item per credential. It never holds a secret value.
type Secrets struct {
	Kinds map[string]int `json:"kinds"`
	Items []SecretItem   `json:"items,omitempty"`
}

// SecretItem is one credential: which add-on's file, which subject and kind, and
// where in the file.
type SecretItem struct {
	Addon   string `json:"addon"`
	Subject string `json:"subject"`
	Kind    string `json:"kind"`
	File    string `json:"file"`
	Where   string `json:"where"`
}

// Binaries describes the programs a bundle carries under bin/.
type Binaries struct {
	OS    string   `json:"os"`
	Arch  string   `json:"arch"`
	Files []string `json:"files"`
}

// Entry is one file to bundle: Path is its name inside the archive.
type Entry struct {
	Path string
	Data []byte
}

// Contents is what Read returns: the manifest, every other file by path, and the
// paths whose bytes do not match the manifest's size or sha256. Bad is not an
// error: inspect shows it, import refuses it.
//
// ManifestRaw is manifest.json as it sat in the bundle, so a caller that unpacks
// the bundle (inspect --extract) writes the very bytes that were sealed, unknown
// fields included.
type Contents struct {
	Manifest    Manifest
	ManifestRaw []byte
	Files       map[string][]byte
	Bad         []string
}

// entryRE is the spelling of an entry name; the dot-only components are refused
// separately.
var entryRE = regexp.MustCompile(`^(manifest\.json|core/config\.yaml|addons/[a-z][a-z0-9-]{0,31}/[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*|bin/my-workspace(-[a-z][a-z0-9-]{0,31})?)$`)

func validName(name string) bool {
	if !entryRE.MatchString(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func isProgram(name string) bool { return strings.HasPrefix(name, "bin/") }

// caps applies the shared limits one entry at a time, so Write (before it
// encrypts anything) and Read (while it unpacks) cannot drift apart.
type caps struct {
	count int
	total int64
}

func (c *caps) add(name string, size int64) error {
	c.count++
	if c.count > MaxEntries {
		return detailed(ErrTooLarge, "more than %d entries", MaxEntries)
	}
	limit, what := int64(MaxDataFileBytes), "data file"
	if isProgram(name) {
		limit, what = MaxProgramBytes, "program"
	}
	if size < 0 || size > limit {
		return detailed(ErrTooLarge, "%s %s is larger than %d MiB", what, name, limit>>20)
	}
	c.total += size
	if c.total > MaxTotalBytes {
		return detailed(ErrTooLarge, "more than %d MiB in total", MaxTotalBytes>>20)
	}
	return nil
}

// Write encrypts a bundle of entries to w under password. m supplies everything
// of the manifest except Files, which Write computes (sha256 and size of every
// entry, in byte order of path). Entries may come in any order; manifest.json is
// written first, the rest in byte order of path, every header a regular file with
// a fixed modification time (Created) so two writes of the same state differ only
// in the encryption.
//
// Everything that could make Read refuse the result is checked before the first
// byte reaches w: an empty password, an entry name Read would not accept, a
// duplicate, a work factor above MaxWorkFactor and every cap (the error then
// wraps ErrTooLarge and reads "bundle too large: <rule>").
func Write(w io.Writer, password string, m Manifest, entries []Entry) error {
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
	files := make([]File, 0, len(sorted))
	for i, e := range sorted {
		if e.Path == manifestName || !validName(e.Path) {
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

	if m.Format == 0 {
		m.Format = Format
	}
	if m.MinReader == 0 {
		m.MinReader = Format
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
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return enc.Close()
}

// capped passes through at most left bytes of r and fails with ErrTooLarge when r
// holds more, so a decompression bomb stops at the cap and a stream of exactly
// the cap still ends cleanly.
type capped struct {
	r    io.Reader
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			return 0, detailed(ErrTooLarge, "more than %d MiB in total", MaxTotalBytes>>20)
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// streamBound is how much decompressed tar a valid bundle can hold: the data
// caps plus the headers and padding of every entry and the end blocks.
const streamBound = MaxTotalBytes + MaxEntries*(2048+512) + 4096

// Read decrypts and unpacks a bundle. A wrong password (or a file that is not an
// age passphrase file at all) is ErrWrongPassword, any other decrypt or
// authentication failure and every structural problem is ErrDamaged, a manifest
// from a format this reader cannot read is ErrNewerFormat, and a bundle beyond the
// caps is ErrTooLarge. Entry names, types and counts are checked as they are read,
// so nothing is trusted that was not authenticated and listed in the manifest. A
// file whose bytes differ from the manifest is returned in Contents.Bad.
func Read(r io.Reader, password string) (*Contents, error) {
	c, err := read(r, password)
	if err != nil && errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrDamaged) {
		// A bundle past the caps cannot be read, which is what ErrDamaged says to a
		// caller that does not care why; ErrTooLarge stays matchable for the one
		// that does.
		return nil, &both{err: err, also: ErrDamaged}
	}
	return c, err
}

// both is an error that matches a second sentinel as well as the one it wraps.
type both struct {
	err  error
	also error
}

func (e *both) Error() string   { return e.err.Error() }
func (e *both) Unwrap() []error { return []error{e.err, e.also} }

func read(r io.Reader, password string) (*Contents, error) {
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

	listed := make(map[string]File, len(out.Manifest.Files))
	for _, f := range out.Manifest.Files {
		if !validName(f.Path) || f.Path == manifestName {
			return nil, detailed(ErrDamaged, "manifest lists %q, which is not a bundle file name", f.Path)
		}
		if _, dup := listed[f.Path]; dup {
			return nil, detailed(ErrDamaged, "manifest lists %q twice", f.Path)
		}
		listed[f.Path] = f
		if _, ok := out.Files[f.Path]; !ok {
			return nil, detailed(ErrDamaged, "manifest lists %q, which the bundle does not hold", f.Path)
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

// checkManifest decides whether this reader may use m.
func checkManifest(m Manifest) error {
	if m.Format < 1 {
		return detailed(ErrDamaged, "manifest has no format")
	}
	if m.Format > Format && m.MinReader > Format {
		return &wrapped{
			sentinel: ErrNewerFormat,
			text:     fmt.Sprintf("created by a newer my-workspace (format %d); upgrade to read it", m.Format),
		}
	}
	return nil
}

// readFailure classifies an error met while unpacking an authenticated stream.
func readFailure(err error) error {
	if errors.Is(err, ErrTooLarge) {
		return err
	}
	return detailed(ErrDamaged, "cannot read the archive")
}

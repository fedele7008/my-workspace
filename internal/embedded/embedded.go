// Package embedded gives access to the add-on executables a release core carries
// inside itself (D-02). A release build (tag embedaddons) embeds
// assets/linux_<arch>/: one gzip file per add-on, my-workspace-<name>.gz, and an
// index.json describing them. A dev build (no tag) embeds nothing: Index reports
// ok=false and Open returns ErrNotEmbedded, so a clean checkout builds, vets and
// tests with no staged files.
package embedded

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"

	"my-workspace/internal/config"
)

// MaxAddonBytes caps the uncompressed size of one embedded add-on, both in the
// index and while gunzipping (the same cap as bundle.MaxProgramBytes).
const MaxAddonBytes = 128 << 20

// indexName is the index file inside the per-arch payload directory.
const indexName = "index.json"

// maxIndexBytes caps the index file read.
const maxIndexBytes = 1 << 20

// filePrefix is the add-on executable prefix (addon.Prefix); the payload file of
// add-on n is filePrefix + n + ".gz".
const filePrefix = "my-workspace-"

// ErrNotEmbedded is returned by Open for a name this build does not carry, and
// for every name in a dev build.
var ErrNotEmbedded = errors.New("add-on is not embedded in this build")

// Entry describes one embedded add-on. SHA256 and Size are of the uncompressed
// executable; File is the gzip file's name in the payload directory.
type Entry struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Summary  string   `json:"summary,omitempty"`
	Protocol int      `json:"protocol"`
	Wraps    []string `json:"wraps,omitempty"`
	SHA256   string   `json:"sha256"`
	Size     int64    `json:"size"`
	File     string   `json:"file"`
}

// indexFile is the index.json document.
type indexFile struct {
	Schema  int     `json:"schema"`
	Version string  `json:"version"`
	Addons  []Entry `json:"addons"`
}

var sha256Rule = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Index returns the embedded add-ons and the release version they were staged
// for. ok is false in a dev build and when the embedded index does not validate
// (a release build with a broken payload offers nothing rather than something
// half-checked).
func Index() (entries []Entry, release string, ok bool) {
	idx, err := loadIndex()
	if err != nil {
		return nil, "", false
	}
	return idx.Addons, idx.Version, true
}

// loadIndex reads and validates index.json from the embedded payload.
func loadIndex() (indexFile, error) {
	fsys, ok := fsys()
	if !ok || fsys == nil {
		return indexFile{}, ErrNotEmbedded
	}
	f, err := fsys.Open(indexName)
	if err != nil {
		return indexFile{}, fmt.Errorf("embedded index: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxIndexBytes+1))
	if err != nil {
		return indexFile{}, fmt.Errorf("embedded index: %w", err)
	}
	if len(data) > maxIndexBytes {
		return indexFile{}, errors.New("embedded index is too large")
	}
	var idx indexFile
	if err := json.Unmarshal(data, &idx); err != nil {
		return indexFile{}, fmt.Errorf("embedded index: %w", err)
	}
	if err := validate(idx); err != nil {
		return indexFile{}, err
	}
	return idx, nil
}

// validate checks the index document: schema 1, and per entry a valid unique
// name, a lowercase hex sha256, a size within MaxAddonBytes and the expected file
// name.
func validate(idx indexFile) error {
	if idx.Schema != 1 {
		return fmt.Errorf("embedded index: unsupported schema %d", idx.Schema)
	}
	seen := map[string]bool{}
	for _, e := range idx.Addons {
		if !config.ValidAddonName(e.Name) {
			return fmt.Errorf("embedded index: invalid add-on name %q", e.Name)
		}
		if seen[e.Name] {
			return fmt.Errorf("embedded index: add-on %s listed twice", e.Name)
		}
		seen[e.Name] = true
		if !sha256Rule.MatchString(e.SHA256) {
			return fmt.Errorf("embedded index: add-on %s has an invalid sha256", e.Name)
		}
		if e.Size < 1 || e.Size > MaxAddonBytes {
			return fmt.Errorf("embedded index: add-on %s has an invalid size %d", e.Name, e.Size)
		}
		if e.File != filePrefix+e.Name+".gz" {
			return fmt.Errorf("embedded index: add-on %s has an unexpected file %q", e.Name, e.File)
		}
	}
	return nil
}

// Open returns a reader of the uncompressed executable of the named add-on and
// its index entry. The reader fails once more than MaxAddonBytes come out of the
// gunzip; checking the bytes against Entry.SHA256 is the caller's job. A name
// not in the index (or any name in a dev build) is ErrNotEmbedded.
func Open(name string) (io.ReadCloser, Entry, error) {
	idx, err := loadIndex()
	if err != nil {
		if errors.Is(err, ErrNotEmbedded) {
			return nil, Entry{}, ErrNotEmbedded
		}
		return nil, Entry{}, err
	}
	var entry Entry
	found := false
	for _, e := range idx.Addons {
		if e.Name == name {
			entry, found = e, true
			break
		}
	}
	if !found {
		return nil, Entry{}, ErrNotEmbedded
	}
	fsys, _ := fsys()
	f, err := fsys.Open(entry.File)
	if err != nil {
		return nil, Entry{}, fmt.Errorf("embedded %s: %w", name, err)
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, Entry{}, fmt.Errorf("embedded %s: %w", name, err)
	}
	return &cappedReader{zr: zr, f: f, left: MaxAddonBytes, name: name}, entry, nil
}

// cappedReader gunzips and fails past its byte budget.
type cappedReader struct {
	zr   *gzip.Reader
	f    fs.File
	left int64
	name string
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		// One more byte would exceed the cap: probe for it.
		var one [1]byte
		n, err := c.zr.Read(one[:])
		if n > 0 {
			return 0, fmt.Errorf("embedded %s is larger than %d bytes", c.name, int64(MaxAddonBytes))
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.zr.Read(p)
	c.left -= int64(n)
	return n, err
}

func (c *cappedReader) Close() error {
	zerr := c.zr.Close()
	ferr := c.f.Close()
	if zerr != nil {
		return zerr
	}
	return ferr
}

package install

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
)

// RecordFile is the install record's file name in the state directory.
const RecordFile = "installed.yaml"

// RecordSchema is the install record's schema version.
const RecordSchema = 1

// recordHeader is the first line of every written record.
const recordHeader = "# Written by my-workspace install; do not edit.\n"

// maxRecordBytes caps the record read.
const maxRecordBytes = 1 << 20

// Sources recorded for a component; a downloaded one records CleanSource of
// where it came from.
const (
	SourceSelf     = "self"
	SourceEmbedded = "embedded"
)

// Component is one installed file in the record.
type Component struct {
	Version     string    `yaml:"version"`
	Path        string    `yaml:"path"`
	SHA256      string    `yaml:"sha256"`
	Source      string    `yaml:"source"`
	InstalledAt time.Time `yaml:"installed_at"`
	Protocol    int       `yaml:"protocol"`
	OS          string    `yaml:"os,omitempty"`
	Arch        string    `yaml:"arch,omitempty"`
}

// Record is installed.yaml: the core and every installed add-on by name. It
// lives in the state dir, is machine-local (never exported) and never holds a
// credential (D-18, T-04.2-07).
type Record struct {
	Schema int                  `yaml:"schema"`
	Core   *Component           `yaml:"core,omitempty"`
	Addons map[string]Component `yaml:"addons,omitempty"`
}

// RecordPath is the install record's path in stateDir.
func RecordPath(stateDir string) string {
	return filepath.Join(stateDir, RecordFile)
}

// decodeRecord parses a record body read from path. Unknown fields are
// tolerated; a missing schema or a newer one is refused (D-19). Every error
// names path.
func decodeRecord(path string, b []byte) (Record, error) {
	rec := Record{Schema: RecordSchema}
	if len(b) == 0 {
		return rec, nil
	}
	rec.Schema = 0
	if err := yamlio.Unmarshal(b, &rec); err != nil {
		return Record{}, fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case rec.Schema < 1:
		return Record{}, fmt.Errorf("%s: no schema version", path)
	case rec.Schema > RecordSchema:
		return Record{}, fmt.Errorf("%s: schema %d is newer than this my-workspace understands (%d)", path, rec.Schema, RecordSchema)
	}
	return rec, nil
}

// LoadRecord reads <stateDir>/installed.yaml. A missing file is not an error:
// it reads as Record{Schema: 1} (a hand install has no record). A broken file,
// one with no schema or a newer schema is an error naming the file. Reads need
// no lock: writes are atomic renames.
func LoadRecord(stateDir string) (Record, error) {
	path := RecordPath(stateDir)
	b, err := fsutil.ReadResolved(path, maxRecordBytes)
	if errors.Is(err, os.ErrNotExist) {
		return Record{Schema: RecordSchema}, nil
	}
	if err != nil {
		return Record{}, fmt.Errorf("%s: %w", path, err)
	}
	return decodeRecord(path, b)
}

// UpdateRecord is a locked read-modify-write of <stateDir>/installed.yaml
// through fsutil.UpdatePrivateFile (UpdateFile's variant that writes mode 0600
// every time). A missing file starts as an empty schema-1 record; a broken file
// or a newer schema is refused before fn runs and the file is left as it is.
// The file is replaced atomically. The UpdateFile lock serialises concurrent
// callers, so two commands may both write the record.
func UpdateRecord(stateDir string, fn func(*Record) error) error {
	path := RecordPath(stateDir)
	return fsutil.UpdatePrivateFile(path, maxRecordBytes, func(old []byte) ([]byte, error) {
		rec, err := decodeRecord(path, old)
		if err != nil {
			return nil, err
		}
		if err := fn(&rec); err != nil {
			return nil, err
		}
		rec.Schema = RecordSchema
		body, err := yamlio.Marshal(rec)
		if err != nil {
			return nil, err
		}
		return append([]byte(recordHeader), body...), nil
	})
}

// invalidURL stands in for a source URL that does not parse, so nothing of it
// (a password included) is recorded or printed.
const invalidURL = "(invalid URL)"

// CleanSource is the form of an install source that may be recorded in
// installed.yaml or printed (T-04.2-07). A URL loses its user:password, query
// and fragment, with its path kept byte for byte (a {version} placeholder
// stays); a URL that does not parse becomes "(invalid URL)". A path becomes
// file:<abs> for a .tar.gz or .tgz and dir:<abs> otherwise, made absolute and
// cleaned. self, embedded and values already in dir: or file: form are
// returned unchanged.
func CleanSource(s string) string {
	switch {
	case s == SourceSelf || s == SourceEmbedded:
		return s
	case strings.HasPrefix(s, "dir:") || strings.HasPrefix(s, "file:"):
		return s
	}
	if i := strings.Index(s, "://"); i > 0 {
		return cleanURL(s, i)
	}
	p := s
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if strings.HasSuffix(p, ".tar.gz") || strings.HasSuffix(p, ".tgz") {
		return "file:" + p
	}
	return "dir:" + p
}

// cleanURL strips userinfo, query and fragment from s, whose scheme ends at
// index i. net/url checks the URL; the output is rebuilt from the parsed scheme
// and host plus the original path text (re-encoding would turn {version} into
// %7Bversion%7D). The cuts follow net/url's own order: fragment, query, then the
// authority up to the first slash.
func cleanURL(s string, i int) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return invalidURL
	}
	rest := s[i+3:]
	rest, _, _ = strings.Cut(rest, "#")
	rest, _, _ = strings.Cut(rest, "?")
	path := ""
	if j := strings.IndexByte(rest, '/'); j >= 0 {
		path = rest[j:]
	}
	return u.Scheme + "://" + u.Host + path
}

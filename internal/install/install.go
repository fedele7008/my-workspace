// Package install places the core and its add-ons on disk and keeps the install
// record (D-01, D-06, D-18). The core copies itself into <prefix>/bin; add-ons
// come out of the binary itself (internal/embedded) into the add-on directory.
// Every file is written next to its target and renamed into place, so a running
// copy is never torn and a symlink at the target is replaced, never followed.
package install

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"my-workspace/internal/embedded"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/paths"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/protocol"
)

// RecordFile is the install record's file name in the state directory.
const RecordFile = "installed.yaml"

// RecordSchema is the install record's schema version.
const RecordSchema = 1

// recordHeader is the first line of every written record.
const recordHeader = "# Written by my-workspace install; do not edit.\n"

// maxRecordBytes caps the record read.
const maxRecordBytes = 1 << 20

// Sources recorded for a component.
const (
	SourceSelf     = "self"
	SourceEmbedded = "embedded"
)

// addonPrefix is the add-on executable prefix (addon.Prefix).
const addonPrefix = "my-workspace-"

// Layout is where an install puts things: the core at CorePath (inside BinDir
// under Prefix) and add-ons in AddonDir.
type Layout struct {
	Prefix, BinDir, CorePath, AddonDir string
}

// DefaultLayout is the user-local layout (D-06): prefix $HOME/.local, the core
// at $HOME/.local/bin/my-workspace, add-ons in the directory paths.Resolve
// names (MW_ADDON_DIR when set, else $HOME/.local/lib/my-workspace/addons).
func DefaultLayout(getenv func(string) string) (Layout, error) {
	dirs, _, err := paths.Resolve(getenv)
	if err != nil {
		return Layout{}, err
	}
	prefix := filepath.Join(getenv("HOME"), ".local")
	bin := filepath.Join(prefix, "bin")
	return Layout{
		Prefix:   prefix,
		BinDir:   bin,
		CorePath: filepath.Join(bin, "my-workspace"),
		AddonDir: dirs.Addon,
	}, nil
}

// AddonPath is where add-on name is installed under l.
func (l Layout) AddonPath(name string) string {
	return filepath.Join(l.AddonDir, addonPrefix+name)
}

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

// Record is installed.yaml: the core and every installed add-on by name.
type Record struct {
	Schema int                  `yaml:"schema"`
	Core   *Component           `yaml:"core,omitempty"`
	Addons map[string]Component `yaml:"addons,omitempty"`
}

// InstallCore copies the running core exe to l.CorePath. exe is opened before
// anything is replaced; when exe already is l.CorePath nothing is copied and the
// file is only hashed. Version and InstalledAt are the caller's to fill.
func InstallCore(exe string, l Layout) (Component, error) {
	f, err := os.Open(exe)
	if err != nil {
		return Component{}, fmt.Errorf("open the running core: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	same := false
	if src, serr := f.Stat(); serr == nil {
		if dst, derr := os.Stat(l.CorePath); derr == nil && os.SameFile(src, dst) {
			same = true
		}
	}
	if same {
		if _, err := io.Copy(h, f); err != nil {
			return Component{}, fmt.Errorf("read %s: %w", exe, err)
		}
	} else if err := fsutil.InstallFile(l.CorePath, io.TeeReader(f, h), 0o755); err != nil {
		return Component{}, fmt.Errorf("install core to %s: %w", l.CorePath, err)
	}
	return Component{
		Path:     l.CorePath,
		SHA256:   hex.EncodeToString(h.Sum(nil)),
		Source:   SourceSelf,
		Protocol: protocol.Version,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
	}, nil
}

// PlaceEmbedded writes the embedded add-on name to its path under l, checking
// the uncompressed bytes against the index sha256 while they stream. On a
// mismatch the written file is removed. InstalledAt is the caller's to fill.
func PlaceEmbedded(name string, l Layout) (Component, error) {
	r, entry, err := embedded.Open(name)
	if err != nil {
		return Component{}, err
	}
	defer r.Close()
	dst := l.AddonPath(name)
	h := sha256.New()
	if err := fsutil.InstallFile(dst, io.TeeReader(r, h), 0o755); err != nil {
		return Component{}, fmt.Errorf("install add-on %s to %s: %w", name, dst, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != entry.SHA256 {
		_ = os.Remove(dst)
		return Component{}, fmt.Errorf("checksum mismatch for embedded %s", name)
	}
	return Component{
		Version:  entry.Version,
		Path:     dst,
		SHA256:   entry.SHA256,
		Source:   SourceEmbedded,
		Protocol: entry.Protocol,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
	}, nil
}

// UpdateRecord is a locked read-modify-write of <stateDir>/installed.yaml. A
// missing file starts as an empty schema-1 record; a newer schema is refused.
// The file is written atomically with mode 0600.
func UpdateRecord(stateDir string, fn func(*Record) error) error {
	path := filepath.Join(stateDir, RecordFile)
	return fsutil.UpdatePrivateFile(path, maxRecordBytes, func(old []byte) ([]byte, error) {
		rec := Record{Schema: RecordSchema}
		if len(old) > 0 {
			if err := yamlio.Unmarshal(old, &rec); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			if rec.Schema == 0 {
				return nil, fmt.Errorf("%s: no schema version", path)
			}
			if rec.Schema > RecordSchema {
				return nil, fmt.Errorf("%s: schema %d is newer than this my-workspace understands (%d)", path, rec.Schema, RecordSchema)
			}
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

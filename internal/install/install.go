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
	"runtime"

	"my-workspace/internal/embedded"
	"my-workspace/internal/fsutil"
	"my-workspace/pkg/protocol"
)

// addonPrefix is the add-on executable prefix (addon.Prefix).
const addonPrefix = "my-workspace-"

// Embedded payload access, variables so tests can stand in for a release
// build's payload (a dev build embeds nothing).
var (
	embeddedIndex = embedded.Index
	embeddedOpen  = embedded.Open
)

// embeddedEntry is the index entry of the embedded add-on name, if this build
// carries it.
func embeddedEntry(name string) (embedded.Entry, bool) {
	entries, _, ok := embeddedIndex()
	if !ok {
		return embedded.Entry{}, false
	}
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return embedded.Entry{}, false
}

// embeddedOpener opens the embedded add-on name for PlaceAddon.
func embeddedOpener(name string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) {
		r, _, err := embeddedOpen(name)
		return r, err
	}
}

// PlaceEmbeddedChecked is PlaceAddon for the embedded add-on name: the bytes
// come out of this binary, are checked against the index sha256, run once
// through check and only then renamed into place. InstalledAt is set.
func PlaceEmbeddedChecked(name string, l Layout, check func(path string) (protocol.Manifest, error)) (Component, error) {
	e, ok := embeddedEntry(name)
	if !ok {
		return Component{}, embedded.ErrNotEmbedded
	}
	return PlaceAddon(PlaceRequest{
		Name:        name,
		Open:        embeddedOpener(name),
		WantSHA:     e.SHA256,
		MaxBytes:    embedded.MaxAddonBytes,
		Layout:      l,
		Check:       check,
		WantVersion: e.Version,
		Source:      SourceEmbedded,
	})
}

// PlaceEmbedded writes the embedded add-on name to its path under l, checking
// the uncompressed bytes against the index sha256 while they stream. On a
// mismatch the written file is removed. InstalledAt is the caller's to fill.
// It does not run the add-on; PlaceEmbeddedChecked does, and new callers use
// that.
func PlaceEmbedded(name string, l Layout) (Component, error) {
	r, entry, err := embeddedOpen(name)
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

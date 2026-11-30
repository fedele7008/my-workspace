// Package install places the core and its add-ons on disk and keeps the install
// record (D-01, D-06, D-18). The core copies itself into <prefix>/bin; add-ons
// come out of the binary itself (internal/embedded) into the add-on directory.
// Every file is written next to its target and renamed into place, so a running
// copy is never torn and a symlink at the target is replaced, never followed.
package install

import (
	"io"

	"my-workspace/internal/embedded"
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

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

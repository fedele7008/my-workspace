package addon

import (
	"errors"
	"time"

	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// ErrIncompatible marks a manifest that speaks a protocol the core does not support.
var ErrIncompatible = errors.New("incompatible add-on protocol")

var errNotImplemented = errors.New("not implemented")

// ParseManifest is a RED-phase stub.
func ParseManifest(b []byte, wantName string) (protocol.Manifest, error) {
	return protocol.Manifest{}, errNotImplemented
}

// LoadManifest is a RED-phase stub.
func LoadManifest(name, exe string, dirs paths.Dirs, env []string, timeout time.Duration) (protocol.Manifest, error) {
	return protocol.Manifest{}, errNotImplemented
}

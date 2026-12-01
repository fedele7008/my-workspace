package kubeaddon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"my-workspace/internal/fsutil"
)

// stateMax caps the bytes read from state.json; it holds one cluster name.
const stateMax = 64 << 10

// stateVersion is the state.json schema this add-on reads and writes.
const stateVersion = 1

// State is the add-on's machine-local memory under $MW_STATE_DIR, never in
// kube.yaml: Global is the cluster the last global switch chose, so entries
// that share one kubeconfig file can be told apart when ~/.kube/config points
// at that file. The file is a convenience, not configuration: a missing one is
// an empty state, a bad one is a warning and never a failure, and one written
// by a newer add-on is never overwritten (the shape of the rbt add-on's
// state.json).
type State struct {
	Version int    `json:"version"`
	Global  string `json:"global,omitempty"`
}

// errStateNewer is the sentinel of a state.json written by a newer add-on.
var errStateNewer = errors.New("state.json is from a newer version")

// statePath is <stateDir>/kube/state.json.
func statePath(stateDir string) string { return filepath.Join(stateDir, "kube", "state.json") }

// globalLockPath is the lock every global switch holds: <stateDir>/kube/
// global.lock, outside ~/.kube so the add-on never leaves a file there.
func globalLockPath(stateDir string) string { return filepath.Join(stateDir, "kube", "global.lock") }

func emptyState() State { return State{Version: stateVersion} }

// LoadState reads state.json. A missing file, or an empty stateDir, is an
// empty State with no error. A file that is unreadable, not valid JSON or of a
// newer version returns an empty State and an error, which the caller turns
// into a warning.
func LoadState(stateDir string) (State, error) {
	if stateDir == "" {
		return emptyState(), nil
	}
	data, err := fsutil.ReadResolved(statePath(stateDir), stateMax)
	if errors.Is(err, os.ErrNotExist) {
		return emptyState(), nil
	}
	if err != nil {
		return emptyState(), fmt.Errorf("state.json: %w", err)
	}
	return parseState(data)
}

func parseState(data []byte) (State, error) {
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return emptyState(), fmt.Errorf("state.json: %w", err)
	}
	if s.Version > stateVersion {
		return emptyState(), fmt.Errorf("state.json: version %d is newer than this add-on understands (%d): %w", s.Version, stateVersion, errStateNewer)
	}
	s.Version = stateVersion
	return s, nil
}

// updateState is the locked read-modify-write of state.json (mode 0600). An
// old file that does not parse is replaced by a fresh one, except one of a
// newer version, which is left alone and reported. mutate reports whether it
// changed anything; if not, no byte is written and a missing file is not
// created.
func updateState(stateDir string, mutate func(s *State) bool) error {
	if stateDir == "" {
		return errors.New("MW_STATE_DIR is unset")
	}
	return fsutil.UpdatePrivateFile(statePath(stateDir), stateMax, func(old []byte) ([]byte, error) {
		s, oldOK := emptyState(), false
		if old != nil {
			parsed, err := parseState(old)
			switch {
			case err == nil:
				s, oldOK = parsed, true
			case errors.Is(err, errStateNewer):
				return nil, err
			}
		}
		if !mutate(&s) && (oldOK || old == nil) {
			return old, nil
		}
		out, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(out, '\n'), nil
	})
}

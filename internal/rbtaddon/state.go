package rbtaddon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"my-workspace/internal/fsutil"
)

// stateMax caps the bytes read from state.json; it holds a few repo names.
const stateMax = 64 << 10

// stateVersion is the state.json schema this add-on reads and writes.
const stateVersion = 1

// State is the add-on's machine-local memory (D-16): the repos where the user said
// no to the link offer, keyed by the repo's name (alias, else directory) and
// stamped with when. It lives under $MW_STATE_DIR, never in rbt.yaml: it is a
// convenience, not configuration, and a bad or missing file only means the offer
// is asked again. It does travel with a migration (export.go sends it, and a bad
// one there is a warning too). The shape and the rules follow
// the repo add-on's recent.json: a missing file is an empty state, a bad one is a
// warning and never a failure, a newer one is never overwritten.
type State struct {
	Version       int                  `json:"version"`
	DeclinedLinks map[string]time.Time `json:"declined_links"`
}

// errStateNewer is the sentinel of a state.json written by a newer add-on.
var errStateNewer = errors.New("state.json is from a newer version")

// statePath is <stateDir>/rbt/state.json.
func statePath(stateDir string) string {
	return filepath.Join(stateDir, "rbt", "state.json")
}

func emptyState() State {
	return State{Version: stateVersion, DeclinedLinks: map[string]time.Time{}}
}

// LoadState reads state.json. A missing file, or an empty stateDir, is an empty
// State with no error. A file that is unreadable, not valid JSON or of a newer
// version returns an empty State and an error, which the caller turns into a
// warning: the memory is a convenience, never a reason to fail an rbt call.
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
	if s.DeclinedLinks == nil {
		s.DeclinedLinks = map[string]time.Time{}
	}
	s.Version = stateVersion
	return s, nil
}

// updateState is the locked read-modify-write of state.json. An old file that does
// not parse is replaced by a fresh one, except one of a newer version, which is
// left alone and reported. mutate reports whether it changed anything; if not, no
// byte is written and a missing file is not created.
func updateState(stateDir string, mutate func(s *State) bool) error {
	if stateDir == "" {
		return errors.New("MW_STATE_DIR is unset")
	}
	return fsutil.UpdateFile(statePath(stateDir), 0o600, stateMax, func(old []byte) ([]byte, error) {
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

// DeclineLink records that the link offer for the repo called key was declined at
// now (UTC). A repo already declined keeps its first entry and the file is not
// rewritten.
func DeclineLink(stateDir, key string, now time.Time) error {
	return updateState(stateDir, func(s *State) bool {
		if _, done := s.DeclinedLinks[key]; done {
			return false
		}
		s.DeclinedLinks[key] = now.UTC()
		return true
	})
}

// ForgetDeclines drops the declined offers of keys (a repo was renamed or removed,
// or the user linked it by hand). Keys with no entry, a missing file and an empty
// stateDir change nothing.
func ForgetDeclines(stateDir string, keys []string) error {
	if stateDir == "" {
		return nil
	}
	return updateState(stateDir, func(s *State) bool {
		changed := false
		for _, k := range keys {
			if _, ok := s.DeclinedLinks[k]; ok {
				delete(s.DeclinedLinks, k)
				changed = true
			}
		}
		return changed
	})
}

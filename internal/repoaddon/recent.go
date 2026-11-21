package repoaddon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"my-workspace/internal/fsutil"
)

// recentMax caps the bytes read from recent.json.
const recentMax = 1 << 20

// recentVersion is the recent.json schema this add-on reads and writes.
const recentVersion = 1

// Recent is the last-jump state (D-12): when each checkout was last jumped to,
// keyed by absolute path so renaming an alias keeps the history. It lives under
// $MW_STATE_DIR, never in repo.yaml: it is machine-local and regenerable.
type Recent struct {
	Version  int                  `json:"version"`
	LastUsed map[string]time.Time `json:"last_used"`
}

func recentPath(stateDir string) string {
	return filepath.Join(stateDir, "repo", "recent.json")
}

// LoadRecent reads the last-jump state. A missing file, or an empty stateDir, is
// an empty Recent with no error. A file that is unreadable, not valid JSON or of
// a newer version returns an empty Recent and an error, which the caller turns
// into a warning: the history is a convenience, never a reason to fail a jump.
func LoadRecent(stateDir string) (Recent, error) {
	empty := Recent{Version: recentVersion, LastUsed: map[string]time.Time{}}
	if stateDir == "" {
		return empty, nil
	}
	data, err := fsutil.ReadResolved(recentPath(stateDir), recentMax)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	return parseRecent(data)
}

func parseRecent(data []byte) (Recent, error) {
	empty := Recent{Version: recentVersion, LastUsed: map[string]time.Time{}}
	var r Recent
	if err := json.Unmarshal(data, &r); err != nil {
		return empty, fmt.Errorf("recent.json: %w", err)
	}
	if r.Version > recentVersion {
		return empty, fmt.Errorf("recent.json: version %d is newer than this add-on understands (%d)", r.Version, recentVersion)
	}
	if r.LastUsed == nil {
		r.LastUsed = map[string]time.Time{}
	}
	r.Version = recentVersion
	return r, nil
}

// updateRecent is the locked read-modify-write of recent.json. An old file that
// does not parse is replaced by a fresh one, except one of a newer version,
// which is left alone and reported.
func updateRecent(stateDir string, mutate func(r *Recent) bool) error {
	if stateDir == "" {
		return errors.New("MW_STATE_DIR is unset")
	}
	return fsutil.UpdateFile(recentPath(stateDir), 0o600, recentMax, func(old []byte) ([]byte, error) {
		r := Recent{Version: recentVersion, LastUsed: map[string]time.Time{}}
		oldOK := false
		if old != nil {
			parsed, err := parseRecent(old)
			switch {
			case err == nil:
				r, oldOK = parsed, true
			case isNewerRecent(old):
				return nil, err
			}
		}
		if !mutate(&r) {
			if oldOK || old == nil {
				return old, nil // nothing to change: never create or rewrite the file
			}
		}
		out, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(out, '\n'), nil
	})
}

// isNewerRecent reports whether data is valid JSON declaring a newer version.
func isNewerRecent(data []byte) bool {
	var probe struct {
		Version int `json:"version"`
	}
	return json.Unmarshal(data, &probe) == nil && probe.Version > recentVersion
}

// Touch records that path was jumped to at now (UTC).
func Touch(stateDir, path string, now time.Time) error {
	return updateRecent(stateDir, func(r *Recent) bool {
		r.LastUsed[path] = now.UTC()
		return true
	})
}

// Forget drops path from the history (the profile was removed). A missing file
// or an unknown path changes nothing.
func Forget(stateDir, path string) error {
	if stateDir == "" {
		return nil
	}
	return updateRecent(stateDir, func(r *Recent) bool {
		if _, ok := r.LastUsed[path]; !ok {
			return false
		}
		delete(r.LastUsed, path)
		return true
	})
}

// Rename moves the history of oldPath to newPath (the checkout directory was
// renamed). An unknown oldPath changes nothing.
func Rename(stateDir, oldPath, newPath string) error {
	if stateDir == "" {
		return nil
	}
	return updateRecent(stateDir, func(r *Recent) bool {
		t, ok := r.LastUsed[oldPath]
		if !ok {
			return false
		}
		delete(r.LastUsed, oldPath)
		r.LastUsed[newPath] = t
		return true
	})
}

// Order returns profiles in the D-12 display order: recently used first, newest
// first, then the never-used ones by project ascending (case-insensitive), then
// version in natural descending order (7.10 before 7.9 before 7.2), then path
// ascending. The input slice is not modified.
func Order(profiles []Profile, r Recent, home string) []Profile {
	out := slices.Clone(profiles)
	slices.SortStableFunc(out, func(a, b Profile) int {
		pa, pb := a.Path(home), b.Path(home)
		ta, ua := r.LastUsed[pa]
		tb, ub := r.LastUsed[pb]
		switch {
		case ua && ub:
			if c := tb.Compare(ta); c != 0 {
				return c
			}
			return strings.Compare(pa, pb)
		case ua:
			return -1
		case ub:
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Project), strings.ToLower(b.Project)); c != 0 {
			return c
		}
		if NaturalLess(b.Version, a.Version) {
			return -1
		}
		if NaturalLess(a.Version, b.Version) {
			return 1
		}
		return strings.Compare(pa, pb)
	})
	return out
}

// NaturalLess is the ascending natural order of two strings: they split into
// digit and non-digit runs, digit runs compare as numbers (leading zeros
// stripped), other runs byte-wise, and a string that runs out of runs first is
// the smaller. Strings equal in every run (v007 and v7) fall back to byte order.
func NaturalLess(a, b string) bool {
	ca, cb := naturalChunks(a), naturalChunks(b)
	for i := 0; i < len(ca) && i < len(cb); i++ {
		x, y := ca[i], cb[i]
		xd, yd := isDigit(x[0]), isDigit(y[0])
		switch {
		case xd && yd:
			x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
			if len(x) != len(y) {
				return len(x) < len(y)
			}
			if x != y {
				return x < y
			}
		case xd != yd:
			return !xd // a letter run sorts before a digit run
		default:
			if x != y {
				return x < y
			}
		}
	}
	if len(ca) != len(cb) {
		return len(ca) < len(cb)
	}
	return a < b
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// naturalChunks splits s into maximal runs of digits and of non-digits.
func naturalChunks(s string) []string {
	var out []string
	start := 0
	for i := 1; i <= len(s); i++ {
		if i == len(s) || isDigit(s[i]) != isDigit(s[i-1]) {
			out = append(out, s[start:i])
			start = i
		}
	}
	return out
}

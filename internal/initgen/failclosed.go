package initgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"time"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/fsutil"
	"my-workspace/pkg/protocol"
)

// failClosedFile is the record of fail-closed wraps in the state dir (D-25).
const failClosedFile = "failclosed-wraps.json"

// failClosedMax caps the record a shell start is willing to read.
const failClosedMax = 64 << 10

// failClosedSchema is the record's schema version.
const failClosedSchema = 1

// failClosedEntry is what the record keeps of one add-on: its fail-closed wraps,
// the manifest commands that are their wrappers (a command whose id is the
// wrapped command's name) and the prompt it declares, nothing else. Prompt is
// optional and additive (schema stays 1): a record written before it existed
// reads as no prompt, and an older core ignores it.
type failClosedEntry struct {
	Commands []protocol.Command   `json:"commands"`
	Wraps    []protocol.Wrap      `json:"wraps"`
	Prompt   *protocol.PromptSpec `json:"prompt,omitempty"`
}

// failClosedRecord is <state>/failclosed-wraps.json: per add-on, the fail-closed
// wraps it declared the last time it loaded. It lets a shell start in which the
// add-on cannot load still define a refusing stub for each of them, so a wrapped
// command such as kubectl is never silently left unguarded (WRAP-04, D-25).
type failClosedRecord struct {
	Schema int                        `json:"schema"`
	Addons map[string]failClosedEntry `json:"addons"`
}

func failClosedPath(stateDir string) string { return filepath.Join(stateDir, failClosedFile) }

// failClosedLockPath is the lock every read-modify-write of the record holds.
func failClosedLockPath(stateDir string) string {
	return filepath.Join(stateDir, "failclosed-wraps.lock")
}

// failClosedLockWait bounds how long a shell start waits for the record's
// lock before it skips the update (C-WR-02).
var failClosedLockWait = 300 * time.Millisecond

// failClosedRaceHook, when set, runs between a shell start's first read of
// the record and its update: tests use it to play another shell writing the
// record meanwhile.
var failClosedRaceHook func()

// errNewerRecord marks a record written by a newer core (a higher schema):
// this core never rewrites it (C-WR-01), so a downgrade cannot wipe it.
var errNewerRecord = errors.New("written by a newer my-workspace")

// mayRewrite says whether a generation may replace the record after reading
// it with rerr. A usable record may always be brought up to date. One that
// could not be used may be rebuilt only when every enabled add-on loaded in
// this generation, since only then does the rebuilt record miss no entry
// (C-WR-01), and never when a newer core wrote it.
func mayRewrite(rerr error, allLoaded bool) bool {
	if rerr == nil {
		return true
	}
	return allLoaded && !errors.Is(rerr, errNewerRecord)
}

// readFailClosed reads the record. A missing file is an empty record and no
// error. A file that cannot be used (not a regular file the user owns, larger
// than 64 KiB, bad JSON, another schema) is an empty record plus the error, which
// the caller turns into a warning when the record mattered. raw is the bytes
// read, nil when there were none.
func readFailClosed(stateDir string) (rec failClosedRecord, raw []byte, err error) {
	rec = failClosedRecord{Schema: failClosedSchema, Addons: map[string]failClosedEntry{}}
	path := failClosedPath(stateDir)
	data, rerr := fsutil.ReadOwnedRegular(path, failClosedMax)
	if errors.Is(rerr, fs.ErrNotExist) {
		return rec, nil, nil
	}
	if rerr != nil {
		return rec, nil, rerr
	}
	var got failClosedRecord
	if jerr := json.Unmarshal(data, &got); jerr != nil {
		return rec, data, fmt.Errorf("decode %s: %w", path, jerr)
	}
	if got.Schema > failClosedSchema {
		return rec, data, fmt.Errorf("%s has schema %d, want %d: %w", path, got.Schema, failClosedSchema, errNewerRecord)
	}
	if got.Schema != failClosedSchema {
		return rec, data, fmt.Errorf("%s has schema %d, want %d", path, got.Schema, failClosedSchema)
	}
	if got.Addons != nil {
		rec.Addons = got.Addons
	}
	return rec, data, nil
}

// failClosedEntryOf is the record entry of one loaded add-on: its wraps with
// fail_closed set, the commands whose id equals one of them and its prompt, so
// a shell start where it cannot load still defines the prompt function (as a
// stub showing unknown) for a PS1 that calls it. ok is false when the add-on
// has no fail-closed wrap.
func failClosedEntryOf(m protocol.Manifest) (e failClosedEntry, ok bool) {
	for _, w := range m.Wraps {
		if !w.FailClosed {
			continue
		}
		for _, c := range m.Commands {
			if c.ID == w.Command {
				e.Commands = append(e.Commands, c)
				e.Wraps = append(e.Wraps, w)
				break
			}
		}
	}
	if len(e.Wraps) == 0 {
		return failClosedEntry{}, false
	}
	if m.Prompt != nil {
		p := *m.Prompt
		e.Prompt = &p
	}
	return e, true
}

// updateFailClosed brings the record up to date with config.yaml and the
// add-ons that loaded (nextFailClosed). When that changes the file, it reads
// the record again under <state>/failclosed-wraps.lock and writes the update
// of what it read there, so two shells starting together never lose each
// other's entries (C-WR-02); the record it read again must still be one this
// start may rewrite (mayRewrite with allLoaded). The lock is waited for only
// briefly: a shell start never stalls on it, and when it is held the update
// is skipped until the next start. The caller runs it only for a generation
// that may write (not o.ReadOnly) and whose config.yaml loaded.
func updateFailClosed(stateDir string, cfg config.Config, rec failClosedRecord, raw []byte, loaded []loadedAddon, allLoaded bool) error {
	if !needsWrite(nextFailClosed(cfg, rec, loaded), raw) {
		return nil
	}
	if failClosedRaceHook != nil {
		failClosedRaceHook()
	}
	err := fsutil.WithLockWait(failClosedLockPath(stateDir), failClosedLockWait, func() error {
		fresh, freshRaw, rerr := readFailClosed(stateDir)
		if !mayRewrite(rerr, allLoaded) {
			return nil
		}
		return writeFailClosed(stateDir, nextFailClosed(cfg, fresh, loaded), freshRaw)
	})
	if errors.Is(err, fsutil.ErrLockTimeout) {
		return nil
	}
	return err
}

// nextFailClosed is rec brought up to date: each loaded add-on's entry becomes
// its current fail-closed wraps, or is deleted when it has none; the entry of
// an add-on cfg does not enable is deleted, so the record names only add-ons
// that are on and a replay of a broken config never stubs one the user turned
// off; entries of enabled add-ons that did not load are kept, which is what
// lets the next broken shell start still refuse.
func nextFailClosed(cfg config.Config, rec failClosedRecord, loaded []loadedAddon) failClosedRecord {
	next := failClosedRecord{Schema: failClosedSchema, Addons: map[string]failClosedEntry{}}
	for name, e := range rec.Addons {
		if cfg.Addons[name].Enabled {
			next.Addons[name] = e
		}
	}
	for _, a := range loaded {
		if a.Stub {
			continue
		}
		if e, ok := failClosedEntryOf(a.Manifest); ok {
			next.Addons[a.Name] = e
		} else {
			delete(next.Addons, a.Name)
		}
	}
	return next
}

// failClosedStubs returns a stub add-on for each name in failed that is enabled
// in cfg and has fail-closed wraps in its record entry or marked
// fail_closed: true in cfg (C-CR-03): the entry's commands, wraps and prompt
// as its manifest, plus a wrapper command for each marked wrap the entry
// lacks, no executable and no init directives, flagged Stub so its wrappers
// render as refusing functions (dialect.KindRefuse) and its prompt as the
// unknown-cluster stub (writePrompts). The mark is what stubs an add-on that
// has never loaded here. The result is in name order.
func failClosedStubs(cfg config.Config, rec failClosedRecord, failed []string) []loadedAddon {
	names := append([]string(nil), failed...)
	sort.Strings(names)
	var out []loadedAddon
	for _, name := range names {
		if !cfg.Addons[name].Enabled {
			continue
		}
		e := rec.Addons[name]
		m := protocol.Manifest{
			Name:     name,
			Commands: append([]protocol.Command(nil), e.Commands...),
			Wraps:    append([]protocol.Wrap(nil), e.Wraps...),
		}
		for _, cmd := range markedWraps(cfg, name) {
			if _, ok := wrapOf(m.Wraps, cmd); ok {
				continue
			}
			m.Wraps = append(m.Wraps, protocol.Wrap{Command: cmd, FailClosed: true})
			if !hasCommand(m.Commands, cmd) {
				m.Commands = append(m.Commands, protocol.Command{ID: cmd, DefaultName: cmd})
			}
		}
		if len(m.Wraps) == 0 {
			continue
		}
		if e.Prompt != nil {
			p := *e.Prompt
			m.Prompt = &p
		}
		out = append(out, loadedAddon{Name: name, Stub: true, Manifest: m})
	}
	return out
}

// markedWraps are the wrapped commands of addon that cfg marks
// fail_closed: true, in name order.
func markedWraps(cfg config.Config, addon string) []string {
	var out []string
	for cmd := range cfg.Addons[addon].Wraps {
		if cfg.MarkedFailClosed(addon, cmd) {
			out = append(out, cmd)
		}
	}
	sort.Strings(out)
	return out
}

// failedAddons are the add-ons enabled in cfg that are not in loaded, in name
// order: the ones whose loading failed at this shell start.
func failedAddons(cfg config.Config, loaded []loadedAddon) []string {
	have := make(map[string]bool, len(loaded))
	for _, a := range loaded {
		have[a.Name] = true
	}
	var out []string
	for name, a := range cfg.Addons {
		if a.Enabled && !have[name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// failClosedWarning is the warning about an unusable record, raised only when
// an enabled add-on failed and the record was needed to stub it. Only the
// fail_closed marks in config.yaml then still give refusing stubs.
func failClosedWarning(err error) diag.Warning {
	return diag.Warning{Source: "state", Path: failClosedFile,
		Msg: fmt.Sprintf("cannot be used (%v); stubs only from config.yaml", err)}
}

// SaveFailClosedEntry sets the record entry of add-on name from manifest m:
// its fail-closed wraps, or no entry when m is nil or declares none. The
// enable and disable commands call it, so the record names an add-on before
// its first shell start (C-CR-02). It reads and writes under the record's
// lock (C-WR-02). A record that cannot be used is left as it is and its
// error returned; nothing is created to hold nothing.
func SaveFailClosedEntry(stateDir, name string, m *protocol.Manifest) error {
	return fsutil.WithLock(failClosedLockPath(stateDir), func() error {
		rec, raw, err := readFailClosed(stateDir)
		if err != nil {
			return err
		}
		delete(rec.Addons, name)
		if m != nil {
			if e, ok := failClosedEntryOf(*m); ok {
				rec.Addons[name] = e
			}
		}
		return writeFailClosed(stateDir, rec, raw)
	})
}

// encodeFailClosed is the bytes of rec as written: JSON with sorted keys and
// a final newline.
func encodeFailClosed(rec failClosedRecord) ([]byte, error) {
	data, err := json.Marshal(rec) // map keys come out sorted
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// needsWrite reports whether writing rec over raw changes anything: never to
// create a file that holds nothing, nor to rewrite identical bytes.
func needsWrite(rec failClosedRecord, raw []byte) bool {
	if raw == nil && len(rec.Addons) == 0 {
		return false
	}
	data, err := encodeFailClosed(rec)
	return err != nil || !bytes.Equal(data, raw)
}

// writeFailClosed writes rec (atomically, 0600) when needsWrite says so.
func writeFailClosed(stateDir string, rec failClosedRecord, raw []byte) error {
	if !needsWrite(rec, raw) {
		return nil
	}
	data, err := encodeFailClosed(rec)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(failClosedPath(stateDir), data, 0o600)
}

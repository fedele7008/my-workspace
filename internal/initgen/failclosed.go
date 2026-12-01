package initgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"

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

// updateFailClosed brings the record up to date with the add-ons that loaded:
// each one's entry becomes its current fail-closed wraps, or is deleted when it
// has none; entries of add-ons that did not load are kept, which is what lets
// the next broken shell start still refuse. The file is written (atomically,
// 0600) only when its bytes change, and never created to hold nothing. The
// caller runs it only for a generation that may write (not o.ReadOnly).
func updateFailClosed(stateDir string, rec failClosedRecord, raw []byte, loaded []loadedAddon) error {
	next := failClosedRecord{Schema: failClosedSchema, Addons: map[string]failClosedEntry{}}
	for name, e := range rec.Addons {
		next.Addons[name] = e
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
	if raw == nil && len(next.Addons) == 0 {
		return nil
	}
	data, err := json.Marshal(next) // map keys come out sorted
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if bytes.Equal(data, raw) {
		return nil
	}
	return fsutil.WriteFileAtomic(failClosedPath(stateDir), data, 0o600)
}

// failClosedStubs returns a stub add-on for each name in failed that is enabled
// in cfg and has a record entry: the entry's commands, wraps and prompt as its
// manifest, no executable and no init directives, flagged Stub so its wrappers
// render as refusing functions (dialect.KindRefuse) and its prompt as the
// unknown-cluster stub (writePrompts). The result is in name order.
func failClosedStubs(cfg config.Config, rec failClosedRecord, failed []string) []loadedAddon {
	names := append([]string(nil), failed...)
	sort.Strings(names)
	var out []loadedAddon
	for _, name := range names {
		if !cfg.Addons[name].Enabled {
			continue
		}
		e, ok := rec.Addons[name]
		if !ok || len(e.Wraps) == 0 {
			continue
		}
		m := protocol.Manifest{
			Name:     name,
			Commands: append([]protocol.Command(nil), e.Commands...),
			Wraps:    append([]protocol.Wrap(nil), e.Wraps...),
		}
		if e.Prompt != nil {
			p := *e.Prompt
			m.Prompt = &p
		}
		out = append(out, loadedAddon{Name: name, Stub: true, Manifest: m})
	}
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
// an enabled add-on failed and the record was needed to stub it.
func failClosedWarning(err error) diag.Warning {
	return diag.Warning{Source: "state", Path: failClosedFile,
		Msg: fmt.Sprintf("cannot be used (%v); no refusing stubs", err)}
}

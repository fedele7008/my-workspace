// Package initgen generates the init script for one shell: it resolves the
// directories, loads config.yaml and renders the user's functions. It never
// creates or writes anything in the config dir (D-09).
package initgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"my-workspace/internal/config"
	"my-workspace/internal/diag"
	"my-workspace/internal/dialect"
	"my-workspace/internal/directive"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// lastGoodMax caps the snapshot a shell start (or run) is willing to read.
const lastGoodMax = 1 << 20

// LastGood is the per-shell snapshot of the last init generated from a
// config.yaml that parsed: the script init replays and the effective config it
// was generated from. Both live in one file, written in one atomic write, so
// init's replay and run's enable check can never come from different snapshots
// (D-13).
type LastGood struct {
	Config config.Config `json:"config"`
	Script string        `json:"script"`
}

// lastGoodPath is <cacheDir>/init-last-good-<shell>.json.
func lastGoodPath(cacheDir string, sh dialect.Shell) string {
	return filepath.Join(cacheDir, "init-last-good-"+string(sh)+".json")
}

// ReadLastGood reads the snapshot for sh. Init (to replay) and run (to take the
// config) both call it. The file must be a regular, caller-owned file of at
// most 1 MiB; a decode error or an empty script counts as unusable. It returns
// the snapshot and the path it read.
func ReadLastGood(cacheDir string, sh dialect.Shell) (LastGood, string, error) {
	path := lastGoodPath(cacheDir, sh)
	data, err := fsutil.ReadOwnedRegular(path, lastGoodMax)
	if err != nil {
		return LastGood{}, path, err
	}
	var lg LastGood
	if err := json.Unmarshal(data, &lg); err != nil {
		return LastGood{}, path, fmt.Errorf("decode %s: %w", path, err)
	}
	if lg.Script == "" {
		return LastGood{}, path, fmt.Errorf("%s holds no script", path)
	}
	return lg, path, nil
}

// loadAddonsFn is the add-on loading seam: tests inject add-on sets and panics
// without exec.
var loadAddonsFn = loadAddons

// Options configure Generate. Getenv and Stderr are injected so tests never
// touch the process environment.
type Options struct {
	Shell    dialect.Shell
	CorePath string
	Getenv   func(string) string
	Stderr   io.Writer
}

// Generate returns the init script. Problems become warnings written to
// o.Stderr, one line each; they never reach the returned bytes (stdout carries
// only the script).
func Generate(o Options) []byte {
	// D-11 kill switch: any non-empty value other than "0" turns init into a
	// no-op. Nothing is read, nothing is printed, on either stream.
	if v := o.Getenv(protocol.EnvDisable); v != "" && v != "0" {
		return nil
	}
	var (
		warns  []diag.Warning
		script strings.Builder
	)
	cfg := config.Default()
	loadedOK := false

	dirs, pathWarns, err := paths.Resolve(o.Getenv)
	for _, w := range pathWarns {
		name, msg, _ := strings.Cut(w, ": ")
		warns = append(warns, diag.Warning{Source: "env", Path: name, Msg: msg})
	}
	if err != nil {
		warns = append(warns, diag.Warning{Source: "env", Path: "HOME", Msg: err.Error() + "; using built-in defaults"})
	} else {
		loaded, cw, lerr := config.Load(dirs.Config)
		warns = append(warns, cw...)
		var broken *config.BrokenError
		switch {
		case errors.As(lerr, &broken):
			// D-13: never break the shell. Replay the last good init, or fall
			// back to the entry function alone. Nothing is persisted from here.
			return o.replay(dirs, broken, warns)
		case lerr != nil:
			warns = append(warns, diag.Warning{Source: "config.yaml", Msg: fmt.Sprintf("%v; using built-in defaults", lerr)})
		default:
			cfg = loaded
			loadedOK = true
		}
	}

	// Without a usable HOME there are no dirs and so no add-ons to load.
	var addons []loadedAddon
	if err == nil {
		var aw []diag.Warning
		addons, aw = loadAddons(cfg, dirs, o)
		warns = append(warns, aw...)
	}
	specs, entryName, nw := resolveNames(cfg, addons, o.Shell)
	warns = append(warns, nw...)

	if entryName != "" {
		entry, rerr := o.Shell.RenderEntry(o.CorePath, entryName)
		if rerr != nil {
			warns = append(warns, diag.Warning{
				Source: "config.yaml",
				Path:   "core.entry_name",
				Msg:    fmt.Sprintf("cannot render entry function %q: %v", entryName, rerr),
			})
		} else {
			script.WriteString(entry)
		}
	}
	for _, spec := range specs {
		fn, ferr := o.Shell.RenderFunction(o.CorePath, spec)
		if ferr != nil {
			warns = append(warns, diag.Warning{
				Source: "addons." + spec.Addon,
				Path:   "commands." + spec.CommandID,
				Msg:    fmt.Sprintf("cannot render function %q: %v; function skipped", spec.Name, ferr),
			})
			continue
		}
		script.WriteString(fn)
	}
	for _, a := range addons {
		text, derr := directive.RenderAllFor(o.Shell, a.Name, a.InitDirectives, directive.ContextInit, o.Getenv)
		if derr != nil {
			warns = append(warns, diag.Warning{
				Source: "addons." + a.Name,
				Msg:    fmt.Sprintf("init directives rejected: %v; init directives skipped", derr),
			})
			continue
		}
		script.WriteString(text)
	}

	// Persist the snapshot only from a generation whose config.yaml parsed (never
	// from a broken or defaulted run), and only if there is something to replay.
	if loadedOK && script.Len() > 0 {
		lg := LastGood{Config: cfg, Script: script.String()}
		if data, merr := json.Marshal(lg); merr != nil {
			warns = append(warns, diag.Warning{Source: "cache", Msg: fmt.Sprintf("cannot encode last good init: %v", merr)})
		} else if werr := fsutil.WriteFileAtomic(lastGoodPath(dirs.Cache, o.Shell), data, 0o600); werr != nil {
			warns = append(warns, diag.Warning{Source: "cache", Msg: fmt.Sprintf("cannot save last good init: %v", werr)})
		}
	}

	if o.Stderr != nil {
		diag.Write(o.Stderr, warns)
	}
	return []byte(script.String())
}

// replay is the D-13 path for a config.yaml that does not parse: the last good
// script when a usable snapshot exists, else only the entry function.
func (o Options) replay(dirs paths.Dirs, broken *config.BrokenError, warns []diag.Warning) []byte {
	warn := func(msg string) {
		warns = append(warns, diag.Warning{Source: broken.File, Line: broken.Line, Msg: broken.Msg + "; " + msg})
	}
	var script []byte
	if lg, path, err := ReadLastGood(dirs.Cache, o.Shell); err == nil {
		warn("using last good init from " + path)
		script = []byte(lg.Script)
	} else {
		warn("no cached init, only the entry function was registered")
		def := config.Default()
		entry, rerr := o.Shell.RenderEntry(o.CorePath, def.Core.EntryName)
		if rerr != nil {
			warns = append(warns, diag.Warning{Source: "core", Msg: fmt.Sprintf("cannot render entry function: %v", rerr)})
		}
		script = []byte(entry)
	}
	if o.Stderr != nil {
		diag.Write(o.Stderr, warns)
	}
	return script
}

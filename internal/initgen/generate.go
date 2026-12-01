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
	"regexp"
	"sort"
	"strings"
	"time"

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
	Shell       dialect.Shell
	CorePath    string
	CoreVersion string // MW_CORE_VERSION for add-on calls
	Getenv      func(string) string
	Stderr      io.Writer
	// ReadOnly makes a generation read-only: add-on manifests are neither read
	// from nor written to the cache and no snapshot is persisted. Check sets it:
	// a caller that only measures (doctor) must never heal what it measures.
	ReadOnly bool
}

// warnSet collects the warnings of one generation in groups, so the order they
// reach stderr is a fixed function of their content and never of map iteration
// order or the order add-ons answered in.
type warnSet struct {
	env    []diag.Warning // directory and environment problems, in resolution order
	cfg    []diag.Warning // config.yaml problems, sorted by line
	addons []diag.Warning // add-on loading problems, sorted by add-on name
	names  []diag.Warning // name validation, sorted by config path
	tail   []diag.Warning // snapshot and replay notes, in the order raised
}

// groups returns the warnings in their groups, each in its stable order: config
// by line, add-ons by name, names by config path.
func (w *warnSet) groups() Warnings {
	cfg := append([]diag.Warning(nil), w.cfg...)
	sort.SliceStable(cfg, func(i, j int) bool {
		if cfg[i].Line != cfg[j].Line {
			return cfg[i].Line < cfg[j].Line
		}
		return cfg[i].Path < cfg[j].Path
	})
	adds := append([]diag.Warning(nil), w.addons...)
	sort.SliceStable(adds, func(i, j int) bool { return adds[i].Source < adds[j].Source })
	names := append([]diag.Warning(nil), w.names...)
	sort.SliceStable(names, func(i, j int) bool { return configPath(names[i]) < configPath(names[j]) })
	return Warnings{Env: w.env, Config: cfg, Addons: adds, Names: names, Tail: w.tail}
}

// ordered is the stable order: environment, config by line, add-ons by name,
// names by config path, then the rest as raised.
func (w *warnSet) ordered() []diag.Warning {
	g := w.groups()
	out := make([]diag.Warning, 0, len(g.Env)+len(g.Config)+len(g.Addons)+len(g.Names)+len(g.Tail))
	out = append(out, g.Env...)
	out = append(out, g.Config...)
	out = append(out, g.Addons...)
	out = append(out, g.Names...)
	return append(out, g.Tail...)
}

// configPath is the config.yaml key path a name warning is about: the path
// itself when the warning already carries a full one, else the add-on source
// joined with the command path.
func configPath(w diag.Warning) string {
	if strings.HasPrefix(w.Source, "addons.") && w.Path != "" {
		return w.Source + "." + w.Path
	}
	if w.Path != "" {
		return w.Path
	}
	return w.Source
}

// Generate returns the init script. Problems become warnings written to
// o.Stderr, one line each; they never reach the returned bytes (stdout carries
// only the script).
//
// Generate cannot break a shell start. MW_DISABLE (any non-empty value other
// than "0") makes it a no-op that reads and prints nothing (D-11), and a panic
// anywhere below is recovered into the entry-only script plus a warning.
func Generate(o Options) (out []byte) {
	if v := o.Getenv(protocol.EnvDisable); v != "" && v != "0" {
		return nil
	}
	ws := &warnSet{}
	defer func() {
		if r := recover(); r != nil {
			out = o.recovered(ws, r)
		}
	}()
	out = o.generate(ws)
	if o.Stderr != nil {
		diag.Write(o.Stderr, ws.ordered())
	}
	gcDirectiveTemp(o.Getenv)
	return out
}

// Warnings are the warnings of one generation in the groups Generate orders
// them by: environment and directories, config.yaml (by line), add-on loading
// (by add-on name), name validation (by config path) and the rest as raised.
type Warnings struct{ Env, Config, Addons, Names, Tail []diag.Warning }

// LoadedAddon is an enabled add-on that answered the manifest handshake.
type LoadedAddon struct {
	Name, Exe string
	Manifest  protocol.Manifest
}

// Report is what one read-only generation found: the script init would print
// and everything it was made from.
type Report struct {
	Script    string
	EntryName string // "" when the entry function was dropped
	Specs     []dialect.FunctionSpec
	Addons    []LoadedAddon
	// Stubs are the enabled add-ons that did not load but have a fail-closed
	// record entry: init defines refusing stubs (and a stub prompt) for them
	// (D-25). Exe is empty; the manifest is the record entry.
	Stubs    []LoadedAddon
	Warnings Warnings
	Config   config.Config
	// ConfigLoaded is true when config.yaml parsed (a missing file counts as
	// loaded: it means the defaults); Broken is set when it did not parse, and
	// Script is then the replay init would print.
	ConfigLoaded bool
	Broken       *config.BrokenError
	// Panic is the recovered text of an internal error; the other fields are
	// then empty.
	Panic string
}

// Check generates the init for o.Shell the way Generate does and reports the
// result without changing anything: no snapshot is written, no add-on manifest
// cache is read or written, no temp file is removed and nothing goes to
// o.Stderr. It ignores MW_DISABLE (doctor reports that variable itself). A panic
// is recovered into Report.Panic.
func Check(o Options) (r Report) {
	o.ReadOnly = true
	o.Stderr = nil
	ws := &warnSet{}
	defer func() {
		if rec := recover(); rec != nil {
			r = Report{Panic: fmt.Sprint(rec)}
		}
	}()
	b, _ := o.build(ws)
	r = Report{
		Script:       b.script,
		EntryName:    b.entry,
		Specs:        b.specs,
		Config:       b.cfg,
		ConfigLoaded: b.loadedOK,
		Broken:       b.broken,
		Warnings:     ws.groups(),
	}
	for _, a := range b.addons {
		r.Addons = append(r.Addons, LoadedAddon{Name: a.Name, Exe: a.Exe, Manifest: a.Manifest})
	}
	for _, a := range b.stubs {
		r.Stubs = append(r.Stubs, LoadedAddon{Name: a.Name, Manifest: a.Manifest})
	}
	return r
}

// recovered is the panic path: whatever warnings were gathered before the panic,
// one line naming the internal error, and a script holding only the entry
// function under its default name. It must not panic itself.
func (o Options) recovered(ws *warnSet, r any) (out []byte) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	if o.Stderr != nil {
		diag.Write(o.Stderr, ws.ordered())
		msg := strings.NewReplacer("\r", " ", "\n", " ").Replace(fmt.Sprint(r))
		if len(msg) > 200 {
			msg = msg[:200] + "..."
		}
		fmt.Fprintf(o.Stderr, "my-workspace: internal error while generating init (%s); only the entry function was registered\n", msg)
	}
	entry, err := o.Shell.RenderEntry(o.CorePath, config.Default().Core.EntryName)
	if err != nil {
		return nil
	}
	stubs, sws := o.recoveredStubs()
	if o.Stderr != nil {
		diag.Write(o.Stderr, sws.ordered())
	}
	return []byte(entry + stubs)
}

// recoveredStubs is the panic path's share of fail closed (C-CR-02): the
// refusing stubs of every add-on in the fail-closed record, whose config is
// unknown here, and the warnings they raised. A second panic, or a record
// that cannot be read, gives nothing.
func (o Options) recoveredStubs() (script string, ws *warnSet) {
	ws = &warnSet{}
	defer func() {
		if recover() != nil {
			script, ws = "", &warnSet{}
		}
	}()
	dirs, _, err := paths.Resolve(o.Getenv)
	if err != nil {
		return "", ws
	}
	rec, _, rerr := readFailClosed(dirs.State)
	if rerr != nil || len(rec.Addons) == 0 {
		return "", ws
	}
	names := make([]string, 0, len(rec.Addons))
	for name := range rec.Addons {
		names = append(names, name)
	}
	return o.stubScript(ws, dirs, rec, names), ws
}

// tempGCAge is how old a directive temp file must be before init removes it
// (assumption A8). It is far above any plausible interactive add-on command: a
// live channel (a command still running) must never be swept by another
// terminal's shell start.
const tempGCAge = 7 * 24 * time.Hour

// directiveTempName is the exact shape of the files this tool creates in the
// shared temp dir: mw.XXXXXXXX (8 random alphanumerics, from the function
// templates' mktemp) and mw.addon.<digits> (os.CreateTemp in run.go). The GC
// matches only this shape, never a bare "mw." prefix, so an unrelated user
// file such as mw.log or mw.sock is never deleted.
var directiveTempName = regexp.MustCompile(`^mw\.([A-Za-z0-9]{8}|addon\.[0-9]+)$`)

// directiveTempDirs lists the directories the generated functions try, in
// order, for their directive temp file: XDG_RUNTIME_DIR, TMPDIR, then /tmp (the
// rule of all three function templates). Empty and duplicate entries are
// dropped.
func directiveTempDirs(getenv func(string) string) []string {
	var dirs []string
	seen := map[string]bool{}
	for _, d := range []string{getenv("XDG_RUNTIME_DIR"), getenv("TMPDIR"), "/tmp"} {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	return dirs
}

// gcDirectiveTemp removes the user's own stale directive temp files from every
// directory the generated functions may have put them in (see
// directiveTempDirs). Best effort and silent: a failure here must never reach
// the shell.
func gcDirectiveTemp(getenv func(string) string) {
	defer func() { _ = recover() }()
	for _, dir := range directiveTempDirs(getenv) {
		_, _ = fsutil.GCStaleMatching(dir, directiveTempName, 0o600, tempGCAge)
	}
}

// built is everything one generation decided: the script and the inputs it was
// rendered from. Generate persists it; Check reports it.
type built struct {
	script   string
	cfg      config.Config
	loadedOK bool
	specs    []dialect.FunctionSpec
	entry    string
	addons   []loadedAddon
	stubs    []loadedAddon
	broken   *config.BrokenError
}

// generate renders the script and, unless o.ReadOnly, persists the snapshot.
func (o Options) generate(ws *warnSet) []byte {
	b, dirs := o.build(ws)
	// Persist the snapshot only from a generation whose config.yaml parsed (never
	// from a broken or defaulted run), that has something to replay, and in which
	// every enabled add-on loaded: a transient handshake failure must not replace
	// a good snapshot with one that lacks that add-on's functions.
	if !o.ReadOnly && b.loadedOK && len(b.script) > 0 && len(ws.addons) == 0 {
		lg := LastGood{Config: b.cfg, Script: b.script}
		if data, merr := json.Marshal(lg); merr != nil {
			ws.tail = append(ws.tail, diag.Warning{Source: "cache", Msg: fmt.Sprintf("cannot encode last good init: %v", merr)})
		} else if werr := fsutil.WriteFileAtomic(lastGoodPath(dirs.Cache, o.Shell), data, 0o600); werr != nil {
			ws.tail = append(ws.tail, diag.Warning{Source: "cache", Msg: fmt.Sprintf("cannot save last good init: %v", werr)})
		}
	}
	return []byte(b.script)
}

// build renders the script and persists nothing.
func (o Options) build(ws *warnSet) (b built, dirs paths.Dirs) {
	var script strings.Builder
	cfg := config.Default()
	loadedOK := false
	// cfgKnown is false when config.yaml exists but cannot be used: then
	// nothing says which add-ons are on, and the fail-closed record decides
	// which wrapped commands refuse (C-CR-02).
	cfgKnown := true

	dirs, pathWarns, err := paths.Resolve(o.Getenv)
	for _, w := range pathWarns {
		name, msg, _ := strings.Cut(w, ": ")
		ws.env = append(ws.env, diag.Warning{Source: "env", Path: name, Msg: msg})
	}
	if err != nil {
		ws.env = append(ws.env, diag.Warning{Source: "env", Path: "HOME", Msg: err.Error() + "; using built-in defaults"})
	} else {
		loaded, cw, lerr := config.Load(dirs.Config)
		ws.cfg = append(ws.cfg, cw...)
		var broken *config.BrokenError
		switch {
		case errors.As(lerr, &broken):
			// D-13: never break the shell. Replay the last good init, or fall
			// back to the entry function plus the record's refusing stubs.
			// Nothing is persisted from here.
			b.broken, b.cfg = broken, cfg
			if replayed, ok := o.replay(dirs, broken, ws); ok {
				b.script = replayed
				return b, dirs
			}
			cfgKnown = false
		case lerr != nil:
			ws.cfg = append(ws.cfg, diag.Warning{Source: "config.yaml", Msg: fmt.Sprintf("%v; using built-in defaults", lerr)})
			cfgKnown = false
		default:
			cfg = loaded
			loadedOK = true
		}
	}

	// Without a usable HOME there are no dirs and so no add-ons to load.
	var addons, stubs []loadedAddon
	if err == nil {
		if cfgKnown {
			var aw []diag.Warning
			addons, aw = loadAddonsFn(cfg, dirs, o)
			ws.addons = append(ws.addons, aw...)
			// Add-ons are processed in name order whatever order the loader returned.
			addons = append([]loadedAddon(nil), addons...)
			sort.SliceStable(addons, func(i, j int) bool { return addons[i].Name < addons[j].Name })
		}
		stubs = o.failClosed(ws, cfg, dirs, addons, cfgKnown)
	}
	// The stubs take part in naming like any add-on, so a refusing kubectl claims
	// its name exactly as the real wrapper would; they are not loaded add-ons, so
	// b.addons (what Check reports as loaded) never lists them.
	named := append(append([]loadedAddon(nil), addons...), stubs...)
	specs, entryName, nw := resolveNames(cfg, named, o.Shell)
	ws.names = append(ws.names, nw...)

	if entryName != "" {
		entry, rerr := o.Shell.RenderEntry(o.CorePath, entryName)
		if rerr != nil {
			ws.tail = append(ws.tail, diag.Warning{
				Source: "config.yaml",
				Path:   "core.entry_name",
				Msg:    fmt.Sprintf("cannot render entry function %q: %v", entryName, rerr),
			})
		} else {
			script.WriteString(entry)
		}
	}
	// The shared completer is written once, after the entry function and before
	// the first function that registers it (D-07). A render error only costs the
	// completion: the functions themselves are still written. The entry function
	// completes the core's own commands, so it needs the completer as much as an
	// add-on function does.
	withCompletion := o.Shell.HasCompletion() && (len(specs) > 0 || entryName != "")
	if withCompletion {
		prelude, perr := o.Shell.RenderCompletePrelude()
		if perr != nil {
			ws.tail = append(ws.tail, diag.Warning{Source: "core", Msg: fmt.Sprintf("cannot render the completion helper: %v; completion skipped", perr)})
			withCompletion = false
		} else {
			script.WriteString(prelude)
		}
	}
	if withCompletion && entryName != "" {
		comp, cerr := o.Shell.RenderEntryComplete(o.CorePath, entryName)
		if cerr != nil {
			ws.tail = append(ws.tail, diag.Warning{
				Source: "config.yaml",
				Path:   "core.entry_name",
				Msg:    fmt.Sprintf("cannot render the completer of %q: %v; no completion for it", entryName, cerr),
			})
		} else {
			script.WriteString(comp)
		}
	}
	linkOriginals(specs)
	o.renderSpecs(&script, ws, specs, withCompletion)
	o.writePrompts(&script, ws, dirs, named, specs, entryName)
	for _, a := range addons {
		text, derr := directive.RenderAllFor(o.Shell, a.Name, a.InitDirectives, directive.ContextInit, o.Getenv)
		if derr != nil {
			ws.tail = append(ws.tail, diag.Warning{
				Source: "addons." + a.Name,
				Msg:    fmt.Sprintf("init directives rejected: %v; init directives skipped", derr),
			})
			continue
		}
		script.WriteString(text)
	}

	b.script, b.cfg, b.loadedOK, b.specs, b.entry, b.addons, b.stubs = script.String(), cfg, loadedOK, specs, entryName, addons, stubs
	return b, dirs
}

// renderSpecs writes the function of every spec, and its completer when
// withCompletion is set and the kind has one. A spec that cannot be rendered
// costs a warning and is skipped; a refusing stub costs one line saying so.
func (o Options) renderSpecs(script *strings.Builder, ws *warnSet, specs []dialect.FunctionSpec, withCompletion bool) {
	for _, spec := range specs {
		// A wrapper is the plain function plus the fallback to the real command; the
		// escape hatch is a function that never involves the core, so it has no
		// completer. Should a shell lack the wrap templates, both are skipped with a
		// warning and the add-on's other functions are still defined.
		var fn string
		var ferr error
		wpath := "commands." + spec.CommandID
		switch spec.Kind {
		case dialect.KindWrap:
			fn, ferr = o.Shell.RenderWrap(o.CorePath, spec)
		case dialect.KindRefuse:
			fn, ferr = o.Shell.RenderWrapRefuse(spec)
		case dialect.KindOriginal:
			fn, ferr = o.Shell.RenderWrapOriginal(spec)
			wpath = "wraps." + spec.Wrap + ".original"
		default:
			fn, ferr = o.Shell.RenderFunction(o.CorePath, spec)
		}
		if ferr != nil {
			ws.tail = append(ws.tail, diag.Warning{
				Source: "addons." + spec.Addon,
				Path:   wpath,
				Msg:    fmt.Sprintf("cannot render function %q: %v; function skipped", spec.Name, ferr),
			})
			continue
		}
		script.WriteString(fn)
		if spec.Kind == dialect.KindRefuse {
			// Two short lines per refusing stub, so the user learns at shell
			// start, not at the first kubectl, that the command refuses (D-25);
			// each fits 80 columns for the usual names.
			ws.tail = append(ws.tail, refuseWarnings(spec)...)
		}
		// Neither the escape hatch nor a refusing stub involves the core, so
		// neither gets a completer.
		if !withCompletion || spec.Kind == dialect.KindOriginal || spec.Kind == dialect.KindRefuse {
			continue
		}
		comp, cerr := o.Shell.RenderComplete(o.CorePath, spec)
		if cerr != nil {
			ws.tail = append(ws.tail, diag.Warning{
				Source: "addons." + spec.Addon,
				Path:   wpath,
				Msg:    fmt.Sprintf("cannot render the completer of %q: %v; no completion for it", spec.Name, cerr),
			})
			continue
		}
		script.WriteString(comp)
	}
}

// refuseWarnings are the shell-start lines of one refusing stub: that the
// command refuses until its add-on loads, then where to look. The first line
// drops "(fails closed)" when a long name would push it past 80 columns.
func refuseWarnings(spec dialect.FunctionSpec) []diag.Warning {
	src := "addons." + spec.Addon
	first := diag.Warning{Source: src, Msg: spec.Name + " refuses until it loads (fails closed)"}
	if len(first.String()) > 80 {
		first.Msg = spec.Name + " refuses until it loads"
	}
	return []diag.Warning{first, {Source: src, Msg: "see: my-workspace doctor"}}
}

// promptName is the fixed name of an add-on's prompt function (D-27):
// mw_<add-on name with - as _>_prompt. The user writes it into PS1, PROMPT or
// fish_prompt, so it never depends on config.
func promptName(addon string) string {
	return "mw_" + strings.ReplaceAll(addon, "-", "_") + "_prompt"
}

// writePrompts renders the prompt function of every add-on in addons that
// declares one (KUBE-09): for a loaded add-on the function reading
// <state>/<index>; for the stub of a fail-closed add-on that did not load
// (its prompt comes from the record) the function that shows an unknown
// cluster and reads nothing, so a PS1 calling it keeps working (D-25). A name
// the entry function or another generated function already holds is left to
// it, and like a render error costs one warning naming the add-on; the rest of
// init is unaffected. Init only defines the function: putting it into the
// prompt is the user's choice (D-14).
func (o Options) writePrompts(script *strings.Builder, ws *warnSet, dirs paths.Dirs, addons []loadedAddon, specs []dialect.FunctionSpec, entryName string) {
	taken := map[string]bool{entryName: entryName != ""}
	for _, s := range specs {
		taken[s.Name] = true
	}
	for _, a := range addons {
		p := a.Manifest.Prompt
		if p == nil || (a.Stub && p.Kind != protocol.PromptKubeconfig) {
			continue
		}
		name := promptName(a.Name)
		if taken[name] {
			ws.tail = append(ws.tail, diag.Warning{
				Source: "addons." + a.Name,
				Msg:    name + " not defined: the name is taken",
			})
			continue
		}
		var fn string
		var err error
		if a.Stub {
			fn, err = o.Shell.RenderPromptRefuse(name, a.Name)
		} else {
			fn, err = o.Shell.RenderPrompt(name, filepath.Join(dirs.State, filepath.FromSlash(p.Index)))
		}
		if err != nil {
			ws.tail = append(ws.tail, diag.Warning{
				Source: "addons." + a.Name,
				Msg:    fmt.Sprintf("%s not defined: %v", name, err),
			})
			continue
		}
		taken[name] = true
		script.WriteString(fn)
	}
}

// replay is the D-13 path for a config.yaml that does not parse: the last good
// script when a usable snapshot exists, with ok true. A fail-closed add-on in
// the record that the snapshot's config does not enable (it was enabled after
// the snapshot was taken, and has not loaded since), or whose fail-closed
// wrapper the snapshot's script does not define, gets its refusing stub
// after the replay, so the replay never leaves its command unguarded
// (C-CR-02). Without a usable snapshot ok is false: build then defines the
// entry function and the refusing stubs of every recorded add-on.
func (o Options) replay(dirs paths.Dirs, broken *config.BrokenError, ws *warnSet) (string, bool) {
	warn := func(msg string) {
		ws.tail = append(ws.tail, diag.Warning{Source: broken.File, Line: broken.Line, Msg: broken.Msg + "; " + msg})
	}
	lg, path, err := ReadLastGood(dirs.Cache, o.Shell)
	if err != nil {
		rec, _, rerr := readFailClosed(dirs.State)
		if rerr == nil && len(rec.Addons) > 0 {
			warn("no cached init, only the entry function and refusing stubs")
		} else {
			warn("no cached init, only the entry function was registered")
		}
		return "", false
	}
	warn("using last good init from " + path)
	script := lg.Script
	if rec, _, rerr := readFailClosed(dirs.State); rerr == nil {
		var names []string
		for name := range rec.Addons {
			if !lg.Config.Addons[name].Enabled || !o.guardsIn(lg.Script, name) {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			script += o.stubScript(ws, dirs, rec, names)
		}
	}
	return script, true
}

// guardsIn reports whether script defines a fail-closed wrapper of addon:
// one that calls `run --wrap <cmd> --fail-closed <addon>`. A snapshot whose
// config enables a recorded add-on but whose script lacks its wrapper (an
// older core dropped it) gets the stub as well.
func (o Options) guardsIn(script, addon string) bool {
	q, err := o.Shell.Quote(addon)
	return err == nil && strings.Contains(script, " --fail-closed "+q+" ")
}

// assumedConfig is the config a shell start uses for the record's add-ons
// when config.yaml cannot be used: the defaults with each of names enabled
// and no overrides, so each wrapper takes its wrapped command's name.
func assumedConfig(names []string) config.Config {
	cfg := config.Default()
	cfg.Addons = make(map[string]config.Addon, len(names))
	for _, n := range names {
		cfg.Addons[n] = config.Addon{Enabled: true}
	}
	return cfg
}

// stubScript renders, on its own, the refusing stubs, escape hatches and stub
// prompts of the record entries in names under their default names: what a
// replay or the panic path appends so a recorded fail-closed command never
// runs unguarded. It renders no entry function and no completer.
func (o Options) stubScript(ws *warnSet, dirs paths.Dirs, rec failClosedRecord, names []string) string {
	cfg := assumedConfig(names)
	stubs := failClosedStubs(cfg, rec, names)
	if len(stubs) == 0 {
		return ""
	}
	specs, entry, nw := resolveNames(cfg, stubs, o.Shell)
	ws.names = append(ws.names, nw...)
	var script strings.Builder
	linkOriginals(specs)
	o.renderSpecs(&script, ws, specs, false)
	o.writePrompts(&script, ws, dirs, stubs, specs, entry)
	return script.String()
}

// linkOriginals sets Original on every fail-closed wrapper (and refusing stub)
// in specs to the name
// of the escape hatch of the same add-on and wrapped command, so the wrapper's
// refusal can name it (WRAP-04, KUBE-08). It looks only at the final list: a
// hatch that lost its name to a collision, or side-by-side mode, which has no
// hatch, leaves Original empty and the refusal names none.
func linkOriginals(specs []dialect.FunctionSpec) {
	for i := range specs {
		if (specs[i].Kind != dialect.KindWrap && specs[i].Kind != dialect.KindRefuse) || !specs[i].FailClosed {
			continue
		}
		for _, o := range specs {
			if o.Kind == dialect.KindOriginal && o.Addon == specs[i].Addon && o.Wrap == specs[i].Wrap {
				specs[i].Original = o.Name
				break
			}
		}
	}
}

// failClosed keeps the fail-closed record (D-25) and returns the refusing stubs
// of this generation. A generation that may write (not o.ReadOnly) first brings
// <state>/failclosed-wraps.json up to date with the add-ons that loaded; then
// every enabled add-on that failed to load and has an entry there gets a stub.
// A record that cannot be used costs a warning only when a stub needed it, and
// a write that fails costs a warning; neither breaks the shell start.
//
// cfgKnown is false when config.yaml could not be used (C-CR-02): the record is
// then neither updated nor pruned, and every add-on in it counts as enabled
// and failed, so each of its fail-closed commands refuses.
func (o Options) failClosed(ws *warnSet, cfg config.Config, dirs paths.Dirs, loaded []loadedAddon, cfgKnown bool) []loadedAddon {
	rec, raw, rerr := readFailClosed(dirs.State)
	if !cfgKnown {
		if rerr != nil {
			ws.tail = append(ws.tail, failClosedWarning(rerr))
			return nil
		}
		var names []string
		for name := range rec.Addons {
			names = append(names, name)
		}
		return failClosedStubs(assumedConfig(names), rec, names)
	}
	failed := failedAddons(cfg, loaded)
	if !o.ReadOnly && mayRewrite(rerr, len(failed) == 0) {
		if uerr := updateFailClosed(dirs.State, cfg, rec, raw, loaded, len(failed) == 0); uerr != nil {
			ws.tail = append(ws.tail, diag.Warning{Source: "state", Path: failClosedFile,
				Msg: fmt.Sprintf("cannot save the fail-closed record: %v", uerr)})
		}
	}
	if len(failed) == 0 {
		return nil
	}
	if rerr != nil {
		// The marks in config.yaml still stub what they name (C-CR-03).
		ws.tail = append(ws.tail, failClosedWarning(rerr))
	}
	return failClosedStubs(cfg, rec, failed)
}

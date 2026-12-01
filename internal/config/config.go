// Package config models the core's config.yaml (D-04) and loads it. Plan 01-07
// refines error classification, unknown-key warnings and the schema policy
// behind the same signatures.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"my-workspace/internal/diag"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
)

// FileName is the core's config file inside the config dir.
const FileName = "config.yaml"

// SettingsLimit is the largest add-on settings map, as compact JSON, that the core
// passes on (T-02-08).
const SettingsLimit = 64 << 10

// Config is the whole config.yaml.
type Config struct {
	Schema int              `yaml:"schema" json:"schema"`
	Core   Core             `yaml:"core" json:"core"`
	Addons map[string]Addon `yaml:"addons" json:"addons"`
	// UI is the `ui:` section. It is not decoded with the rest of the file
	// (yaml:"-"): Load reads it key by key from the node tree, so a wrong value
	// under ui can only fall back with a warning and never make the file broken
	// (D-25). It rides along in the last-good snapshot (json:"ui"); a snapshot
	// written before this field existed decodes to a zero UI, so consumers of a
	// snapshot Config call UI.WithDefaults.
	UI UI `yaml:"-" json:"ui"`
}

// Core holds the core's own settings.
type Core struct {
	EntryName    string        `yaml:"entry_name" json:"entry_name"`
	AddonTimeout time.Duration `yaml:"addon_timeout" json:"addon_timeout"`
	// InstallSource is where `addons install` fetches add-ons this core does not
	// carry (D-03): an http(s) URL (may contain {version}) or an absolute path.
	// Empty means the default release site.
	InstallSource string `yaml:"install_source" json:"install_source,omitempty"`
}

// Timeout is the effective timeout of an add-on protocol call: AddonTimeout when
// positive, else the built-in default. It is the one rule shared by init, run
// and `my-workspace addons`, so a value that slipped past Load (for example in a
// hand-built Config) can never produce an already-expired deadline.
func (c Core) Timeout() time.Duration {
	if c.AddonTimeout > 0 {
		return c.AddonTimeout
	}
	return Default().Core.AddonTimeout
}

// Addon holds one add-on's settings: whether it is enabled and the user's
// names for its commands (command id -> function name).
type Addon struct {
	Enabled  bool              `yaml:"enabled" json:"enabled"`
	Commands map[string]string `yaml:"commands" json:"commands"`
	// Wraps is the per-wrapped-command wrap settings (wrapped command -> Wrap).
	// nil when the key is absent: every wrap then takes the override defaults.
	Wraps map[string]Wrap `yaml:"wraps" json:"wraps,omitempty"`
	// Settings is the add-on's own configuration (D-22). The core passes it to
	// the add-on uninterpreted (MW_ADDON_SETTINGS) and never validates inside it.
	Settings map[string]any `yaml:"settings" json:"settings"`
}

// The two wrap modes (D-28). In override mode the wrapper takes the wrapped
// command's own name and an escape hatch keeps the real command reachable; in
// side-by-side mode the real command is untouched and the wrapper is a second
// function named <command>-enhanced.
const (
	WrapOverride   = "override"
	WrapSideBySide = "side-by-side"
)

// Wrap is the config of one wrapped command (addons.<name>.wraps.<cmd>). A nil
// field is an absent key and takes the default; a non-nil empty string is a
// written value and is never read as the default (D-03).
type Wrap struct {
	// Mode is override or side-by-side; any other value skips the wrap.
	Mode *string `yaml:"mode" json:"mode,omitempty"`
	// Original names the escape-hatch function in override mode.
	Original *string `yaml:"original" json:"original,omitempty"`
	// FailClosed true marks the wrap as failing closed (C-CR-03): its wrapper
	// refuses, rather than runs the real command, when the add-on cannot run,
	// and init defines the refusing stub for it even before the add-on has
	// ever loaded. `addons enable` writes it for a wrap whose manifest
	// declares fail_closed, so it travels with config.yaml. false or absent
	// leaves it to the manifest: the mark can only add fail closed, never
	// take away what an add-on declares.
	FailClosed *bool `yaml:"fail_closed" json:"fail_closed,omitempty"`
}

// MarkedFailClosed reports whether config.yaml marks the wrap of command cmd
// of add-on addon fail_closed: true.
func (c Config) MarkedFailClosed(addon, cmd string) bool {
	w, ok := c.Addons[addon].Wraps[cmd]
	return ok && w.FailClosed != nil && *w.FailClosed
}

// Default is the built-in configuration used when config.yaml is missing or
// empty: schema 1, entry function mw, a 2 s add-on timeout and no add-ons.
func Default() Config {
	return Config{
		Schema: 1,
		Core:   Core{EntryName: "mw", AddonTimeout: 2 * time.Second},
		UI:     DefaultUI(),
	}
}

// BrokenError means config.yaml exists but is unusable: it does not parse (and
// after Plan 01-07 Task 2, has a type error, a duplicate key or a newer schema).
// Init replays the last good snapshot for it and run takes its config from the
// same snapshot (D-13, CONF-05). Other failures, such as an unreadable file,
// are plain errors.
type BrokenError struct {
	File string
	Line int
	Msg  string
}

// Error formats as "config.yaml line N: msg", or "config.yaml: msg" when the
// line is unknown.
func (e *BrokenError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s line %d: %s", e.File, e.Line, e.Msg)
	}
	return fmt.Sprintf("%s: %s", e.File, e.Msg)
}

var yamlLine = regexp.MustCompile(`line (\d+)`)

// newBroken classifies a YAML library error. The line number comes from the
// "yaml: line N: ..." text and the "yaml: " prefix is dropped.
func newBroken(err error) *BrokenError {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	b := &BrokenError{File: FileName, Msg: msg}
	if m := yamlLine.FindStringSubmatch(msg); m != nil {
		b.Line, _ = strconv.Atoi(m[1])
		b.Msg = strings.TrimSpace(strings.Replace(msg, m[0]+":", "", 1))
	}
	return b
}

// addonNameRule is the add-on name charset (CONF-02): lower-case, digits and
// hyphens, a letter first. The names Example and example are distinct YAML keys,
// so a capitalised key is rejected rather than folded.
var addonNameRule = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidAddonName reports whether name can be an add-on: it satisfies the naming
// rule and is not the reserved name. Everything that turns a name into a file
// name (the executable my-workspace-<name>, the manifest cache entry, <name>.yaml)
// checks it first, so the rule lives in one place.
func ValidAddonName(name string) bool {
	return name != reservedAddon && addonNameRule.MatchString(name)
}

// reservedAddon is an add-on name the core refuses: its per-add-on YAML would be
// <name>.yaml, which for "config" is the core's own config.yaml.
const reservedAddon = "config"

// MaxFileBytes caps how much of config.yaml is read.
const MaxFileBytes = 1 << 20

// wrapCommandRule is the charset of a wraps key: the wrapped command's name, the
// same rule the add-on manifest check applies to a wrap's command.
var wrapCommandRule = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Declared key sets (D-04).
var (
	topKeys   = map[string]bool{"schema": true, "core": true, "addons": true, "ui": true}
	coreKeys  = map[string]bool{"entry_name": true, "addon_timeout": true, "install_source": true}
	addonKeys = map[string]bool{"enabled": true, "commands": true, "wraps": true, "settings": true}
	wrapKeys  = map[string]bool{"mode": true, "original": true, "fail_closed": true}
)

// Load reads config.yaml from dir. A missing, 0-byte or comment-only file yields
// Default() with no warning, and Load never creates or writes anything (D-09).
//
// A file that does not parse, has a duplicate key, a type mismatch or bad
// duration, or a schema that is not 1..1 comes back as *BrokenError. Every
// other problem is a warning that skips only the offending piece: an unknown
// key (D-08), a missing schema key (read as 1, assumption A7), an add-on name
// outside the naming rule. Warnings and errors carry key paths and line
// numbers, never config values (T-01-15). Any other read failure is a plain
// error.
func Load(dir string) (Config, []diag.Warning, error) {
	// The same guard as every other user file (IN-07): a symlink is followed
	// (the file may live in a dotfiles checkout), then the target must be a
	// regular file owned by the user and at most MaxFileBytes, so a FIFO or a huge
	// file cannot hang every shell start.
	data, err := fsutil.ReadResolved(filepath.Join(dir, FileName), MaxFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), nil, nil
		}
		return Default(), nil, fmt.Errorf("read %s: %w", FileName, err)
	}
	if len(data) == 0 {
		return Default(), nil, nil
	}
	root, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return Default(), nil, newBroken(err)
	}
	doc := root
	if doc.Kind == yamlio.DocumentNode {
		if len(doc.Content) == 0 {
			return Default(), nil, nil
		}
		doc = doc.Content[0]
	}
	if doc.Kind == 0 || (doc.Kind == yamlio.ScalarNode && doc.Tag == "!!null") {
		return Default(), nil, nil
	}
	if doc.Kind != yamlio.MappingNode {
		return Default(), nil, &BrokenError{File: FileName, Line: doc.Line, Msg: "the top level must be a mapping"}
	}

	w := &walker{valueLine: map[int]string{}, nameLine: map[string]int{}, settingsLine: map[string]int{}, ui: DefaultUI()}
	if berr := w.top(doc); berr != nil {
		return Default(), nil, berr
	}

	var cfg Config
	if err := yamlio.Unmarshal(data, &cfg); err != nil {
		return Default(), nil, w.typeBroken(err)
	}
	cfg.UI = w.ui

	hasSchema := w.schemaLine > 0
	switch {
	case !hasSchema:
		cfg.Schema = 1
		w.warn(0, "schema", "missing; assuming schema 1")
	case cfg.Schema > 1:
		return Default(), nil, &BrokenError{File: FileName, Line: w.schemaLine,
			Msg: fmt.Sprintf("config schema %d is newer than this my-workspace supports (max 1)", cfg.Schema)}
	case cfg.Schema < 1:
		return Default(), nil, &BrokenError{File: FileName, Line: w.schemaLine,
			Msg: "config schema must be 1 or greater (this my-workspace supports max 1)"}
	}

	for name := range cfg.Addons {
		if name == reservedAddon {
			w.warn(w.nameLine[name], "addons."+name, "reserved add-on name (its config would be config.yaml); add-on skipped")
			delete(cfg.Addons, name)
		} else if !addonNameRule.MatchString(name) {
			w.warn(w.nameLine[name], "addons."+name, "invalid add-on name (must match "+addonNameRule.String()+"); add-on skipped")
			delete(cfg.Addons, name)
		}
	}

	dropInvalidWraps(&cfg)
	normaliseSettings(&cfg, w)

	def := Default()
	if cfg.Core.EntryName == "" {
		cfg.Core.EntryName = def.Core.EntryName
	}
	if cfg.Core.AddonTimeout < 0 {
		line := 0
		for l, p := range w.valueLine {
			if p == "core.addon_timeout" {
				line = l
			}
		}
		return Default(), nil, &BrokenError{File: FileName, Line: line,
			Msg: "core.addon_timeout must be positive (for example 2s)"}
	}
	if cfg.Core.AddonTimeout == 0 {
		cfg.Core.AddonTimeout = def.Core.AddonTimeout
	}
	if !ValidInstallSource(cfg.Core.InstallSource) {
		line := 0
		for l, p := range w.valueLine {
			if p == "core.install_source" {
				line = l
			}
		}
		w.warn(line, "core.install_source", "must be an https:// URL (or http://localhost) or an absolute path; ignored")
		cfg.Core.InstallSource = ""
	}
	sort.SliceStable(w.warns, func(i, j int) bool { return w.warns[i].Line < w.warns[j].Line })
	return cfg, w.warns, nil
}

// LoopbackHost reports whether host (a URL hostname: no port, no brackets) is
// this machine: "localhost" in any case, or an IP address in 127.0.0.0/8 or ::1.
// Plain http:// is accepted for an install source only on such a host (A-WR-02):
// on any other network a consistent set of checksums and binary is trivially
// forged, and the download is run once it is checked.
func LoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidInstallSource reports whether v may be core.install_source: empty (the
// default), an https URL with a host, an http URL with a loopback host
// (LoopbackHost), or an absolute path. A value with a control character (a
// newline, a tab) is never valid (T-04.2-05).
func ValidInstallSource(v string) bool {
	if v == "" {
		return true
	}
	if strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return false
	}
	if filepath.IsAbs(v) {
		return true
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return LoopbackHost(u.Hostname())
	}
	return false
}

// dropInvalidWraps removes the wraps whose key is not a valid command name; the
// walker has already warned about each of them.
func dropInvalidWraps(cfg *Config) {
	for name, a := range cfg.Addons {
		for cmd := range a.Wraps {
			if !wrapCommandRule.MatchString(cmd) {
				delete(a.Wraps, cmd)
			}
		}
		if len(a.Wraps) == 0 {
			a.Wraps = nil
			cfg.Addons[name] = a
		}
	}
}

// normaliseSettings makes every add-on's settings a value the core can hand on
// as a JSON object (D-22), enabled or not so a later `enabled: true` never meets
// an unconverted map. The YAML decoder yields map[any]any for a nested mapping
// with a non-string key, which json.Marshal cannot encode; such a mapping becomes
// map[string]any with fmt.Sprint keys. One warning per add-on names the settings
// key's path and line, never a key or a value. A map whose compact JSON exceeds
// SettingsLimit, or that JSON cannot encode, is dropped with a warning: the add-on
// then receives {} (T-02-08).
func normaliseSettings(cfg *Config, w *walker) {
	names := make([]string, 0, len(cfg.Addons))
	for name := range cfg.Addons {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		a := cfg.Addons[name]
		if len(a.Settings) == 0 {
			continue
		}
		converted := false
		for k, v := range a.Settings {
			nv, changed := normaliseValue(v)
			if changed {
				a.Settings[k] = nv
				converted = true
			}
		}
		path := "addons." + name + ".settings"
		if converted {
			w.warn(w.settingsLine[name], path, "non-string key converted to a string")
		}
		// The size is measured on exactly what ContractEnv will send: compact JSON.
		// A map JSON cannot encode (YAML .inf or .nan) would also break the
		// last-good snapshot, so it is dropped too. Neither message names a value.
		b, err := json.Marshal(a.Settings)
		switch {
		case err != nil:
			w.warn(w.settingsLine[name], path, "contains a value that cannot be represented as JSON, not passed")
			a.Settings = nil
		case len(b) > SettingsLimit:
			w.warn(w.settingsLine[name], path, "larger than 64 KiB, not passed")
			a.Settings = nil
		}
		cfg.Addons[name] = a
	}
}

// normaliseValue returns v with every map[any]any below it turned into
// map[string]any, and whether anything was converted. Maps and slices that need no
// change are returned as they are.
func normaliseValue(v any) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		changed := false
		for k, e := range t {
			if ne, c := normaliseValue(e); c {
				t[k] = ne
				changed = true
			}
		}
		return t, changed
	case map[any]any:
		keys := make([]any, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		// Sorted, so two keys that print alike (1 and "1") always resolve the same way.
		sort.Slice(keys, func(i, j int) bool {
			si, sj := fmt.Sprint(keys[i]), fmt.Sprint(keys[j])
			if si != sj {
				return si < sj
			}
			return fmt.Sprintf("%T", keys[i]) < fmt.Sprintf("%T", keys[j])
		})
		out := make(map[string]any, len(t))
		for _, k := range keys {
			nv, _ := normaliseValue(t[k])
			out[fmt.Sprint(k)] = nv
		}
		return out, true
	case []any:
		changed := false
		for i, e := range t {
			if ne, c := normaliseValue(e); c {
				t[i] = ne
				changed = true
			}
		}
		return t, changed
	}
	return v, false
}

// walker checks the node tree against the declared key sets. It records, for
// each key, the line its value starts on, so a decode error (which names only a
// line) can be reported by key path instead of by the offending value.
type walker struct {
	warns      []diag.Warning
	valueLine  map[int]string
	nameLine   map[string]int // add-on name -> line of its key
	schemaLine int
	// settingsLine is the line of each add-on's `settings` key, so a warning about
	// the map can name where it is without ever echoing what is in it.
	settingsLine map[string]int
	// ui is the parsed `ui:` section (DefaultUI when the file has none).
	ui UI
}

func (w *walker) warn(line int, path, msg string) {
	w.warns = append(w.warns, diag.Warning{Source: FileName, Path: path, Line: line, Msg: msg})
}

// pairs returns the key/value pairs of a mapping and reports the first
// duplicate key as a *BrokenError.
func (w *walker) pairs(m *yamlio.Node, path string) ([][2]*yamlio.Node, *BrokenError) {
	seen := map[string]int{}
	out := make([][2]*yamlio.Node, 0, len(m.Content)/2)
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if k.Kind == yamlio.ScalarNode {
			if first, dup := seen[k.Value]; dup {
				return nil, &BrokenError{File: FileName, Line: k.Line,
					Msg: fmt.Sprintf("duplicate key %s (first at line %d)", join(path, k.Value), first)}
			}
			seen[k.Value] = k.Line
		}
		out = append(out, [2]*yamlio.Node{k, v})
	}
	return out, nil
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// section walks one mapping whose keys are declared by known. A nil known set
// means every key is a free-form id (add-on commands). It calls child for each
// known key with a mapping value.
func (w *walker) section(n *yamlio.Node, path string, known map[string]bool, child func(key string, k, v *yamlio.Node) *BrokenError) *BrokenError {
	if n.Kind != yamlio.MappingNode {
		return nil // a wrong type is reported by the decode step
	}
	ps, berr := w.pairs(n, path)
	if berr != nil {
		return berr
	}
	for _, kv := range ps {
		k, v := kv[0], kv[1]
		p := join(path, k.Value)
		w.valueLine[v.Line] = p
		if known != nil && !known[k.Value] {
			w.warn(k.Line, p, "unknown key, ignored")
			continue
		}
		if child != nil {
			if berr := child(k.Value, k, v); berr != nil {
				return berr
			}
		}
	}
	return nil
}

func (w *walker) top(doc *yamlio.Node) *BrokenError {
	return w.section(doc, "", topKeys, func(key string, k, v *yamlio.Node) *BrokenError {
		switch key {
		case "schema":
			w.schemaLine = k.Line
		case "core":
			return w.section(v, "core", coreKeys, nil)
		case "addons":
			return w.addons(v)
		case "ui":
			ui, berr := walkUI(v, w)
			if berr != nil {
				return berr
			}
			w.ui = ui
		}
		return nil
	})
}

func (w *walker) addons(n *yamlio.Node) *BrokenError {
	return w.section(n, "addons", nil, func(name string, k, v *yamlio.Node) *BrokenError {
		w.nameLine[name] = k.Line
		path := "addons." + name
		return w.section(v, path, addonKeys, func(key string, sk, cv *yamlio.Node) *BrokenError {
			switch key {
			case "settings":
				// Recorded for warnings only: nothing inside settings is walked (D-22).
				w.settingsLine[name] = sk.Line
			case "commands":
				return w.section(cv, path+".commands", nil, nil)
			case "wraps":
				return w.wraps(cv, path+".wraps")
			}
			return nil
		})
	})
}

// wraps walks addons.<name>.wraps: a mapping of wrapped command to its Wrap. A key
// that is not a valid command name, an unknown key under a wrap and a mode that is
// neither override nor side-by-side each warn at their own key path and line; the
// value is never echoed. Load drops the invalid command names after decoding, and
// names skips a wrap whose mode is unknown (D-28) unless it fails closed,
// which reads as override (C-CR-01).
func (w *walker) wraps(n *yamlio.Node, path string) *BrokenError {
	return w.section(n, path, nil, func(cmd string, ck, wv *yamlio.Node) *BrokenError {
		wp := join(path, cmd)
		if !wrapCommandRule.MatchString(cmd) {
			w.warn(ck.Line, wp, "not a valid command name, ignored")
			return nil
		}
		return w.section(wv, wp, wrapKeys, func(key string, k, v *yamlio.Node) *BrokenError {
			if key == "mode" && v.Kind == yamlio.ScalarNode && v.Tag != "!!null" &&
				v.Value != WrapOverride && v.Value != WrapSideBySide {
				w.warn(k.Line, join(wp, key), "must be "+WrapOverride+" or "+WrapSideBySide+"; this wrap is skipped unless it fails closed")
			}
			return nil
		})
	})
}

// typeBroken turns a decode failure into a *BrokenError. The first error line
// is mapped back to a key path; the YAML library's own text is never relayed
// because it quotes the offending value.
func (w *walker) typeBroken(err error) *BrokenError {
	var te *yamlio.TypeError
	if !errors.As(err, &te) || len(te.Errors) == 0 {
		return newBroken(err)
	}
	line := 0
	if m := yamlLine.FindStringSubmatch(te.Errors[0]); m != nil {
		line, _ = strconv.Atoi(m[1])
	}
	msg := "a value has the wrong type"
	if p, ok := w.valueLine[line]; ok {
		msg = "invalid value for " + p + " (wrong type)"
		if p == "core.addon_timeout" {
			msg = "invalid value for " + p + " (expected a duration such as 2s)"
		}
	}
	return &BrokenError{File: FileName, Line: line, Msg: msg}
}

// StarterYAML is the commented starter config.yaml written by `config init`
// (D-09). It loads with zero warnings. Every key the core knows is in it: the
// ui block is written with empty values, and an empty value means the default
// (it loads exactly like an absent key). KnownKeys lists the same keys with
// their one-line comments; TestKnownKeysMatchStarter keeps the two in step, so a
// key added here must be added there too.
const StarterYAML = `# my-workspace configuration (schema 1).
# Written by "my-workspace config init". Edit freely: unknown keys only warn.

# Config schema version. Do not change it unless a release note says so.
schema: 1

core:
  # Name of the entry function the init line registers: mw <command>.
  entry_name: mw
  # How long add-on protocol calls (manifest, init) may take at shell start.
  addon_timeout: 2s
  # Where "addons install" downloads add-ons this core does not carry: an
  # https:// URL of a release (may contain {version}) or an absolute path to a
  # release folder or .tar.gz. Empty means the default release site.
  install_source: ""

# Add-ons are opt-in: nothing runs unless it is enabled here.
# "my-workspace addons enable <name>" writes the whole entry for you.
addons: {}
#  example:
#    enabled: true
#    # Rename the add-on's commands: <command id>: <function name>.
#    commands: {go: bm}
#    # Add-on specific settings, passed to the add-on as-is. An empty value means
#    # the add-on's default. Do not put secrets here.
#    settings: {label: hi}

# How the core draws its own screens (the picker and its messages). Every value
# may stay empty: an empty value means the default.
ui:
  # Colour theme: default, mono or high-contrast.
  theme: ""
  # Message symbols: auto (follows your locale), unicode or ascii.
  symbols: ""
  # Colour overrides: an ANSI number 0-255 or a quoted "#rrggbb". Empty keeps
  # the theme's own colour.
  colors:
    accent: ""
    match: ""
    selected: ""
  picker:
    # Rows shown at once, a whole number from 1 to 50.
    max_rows: ""
    # inline (below the prompt) or fullscreen.
    layout: ""
    # Where the query line sits: top or bottom.
    prompt: ""
    # One character, 1 or 2 cells wide, for the current row and the marked rows.
    cursor: ""
    marker: ""
`

// WriteStarter writes StarterYAML as dir/config.yaml and returns that path. The
// directory is created 0700 when missing and the file 0600; O_EXCL makes an
// existing file (or a symlink in its place) an error that wraps os.ErrExist, so
// nothing the user wrote is ever overwritten. `config init` and `doctor --fix`
// share it (D-09, D-22).
func WriteStarter(dir string) (string, error) {
	path := filepath.Join(dir, FileName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return path, fmt.Errorf("create config dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return path, fmt.Errorf("create %s: %w", path, err)
	}
	_, werr := f.WriteString(StarterYAML)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return path, fmt.Errorf("write %s: %w", path, werr)
	}
	return path, nil
}

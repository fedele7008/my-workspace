package addon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"my-workspace/internal/config"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// ErrIncompatible marks a manifest whose protocol the core does not support, or
// does not declare at all. The core's reaction is the same as to any other bad
// manifest (skip the add-on with one warning), but callers can tell it apart.
var ErrIncompatible = errors.New("incompatible add-on protocol")

// incompatibleError is an ErrIncompatible failure with its own message, so the
// text reads "protocol 2 not supported (core supports 1)" and errors.Is still
// matches the sentinel.
type incompatibleError string

func (e incompatibleError) Error() string        { return string(e) }
func (e incompatibleError) Is(target error) bool { return target == ErrIncompatible }

var (
	// commandIDRule is the command id charset (ADDON-03).
	commandIDRule = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	// settingKeyRule is what a declared settings key may look like. The key is
	// written into config.yaml as a plain mapping key, so nothing outside this set
	// may reach the file.
	settingKeyRule = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	// wrapCommandRule is what a wrapped command name may look like. A manifest
	// wrap names a command the add-on takes over (the generated wrapper function
	// and its escape hatch, see initgen), so a malformed name is rejected before
	// it can reach a function name or a shell word.
	wrapCommandRule = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	// promptIndexRule is what a prompt index path may look like. The path is
	// joined onto MW_STATE_DIR and spliced, quoted, into the generated prompt
	// function, so it is kept to a plain charset (T-05-23).
	promptIndexRule = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,63}$`)
)

func supportedList() string {
	parts := make([]string, len(protocol.Supported))
	for i, v := range protocol.Supported {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ", ")
}

// ParseManifest decodes and validates an add-on's answer to __manifest. It is
// strict where a mistake would be dangerous and lenient where it would only
// block progress: the protocol must be an integer the core supports
// (ErrIncompatible otherwise), the name must be wantName (the config key; an
// empty wantName skips that check), commands must be non-empty with unique ids
// of the form ^[a-z][a-z0-9_-]{0,31}$ and a non-empty default_name, and each
// wraps entry must be a well-formed, unique command name, and each provides
// entry a capability name (ValidCapability) whose part before the first dot is
// the manifest's own name and which is listed once. A files entry needs an id of
// the command id form, unique, and a path relative to the config dir: clean, not
// absolute, no ".." and not the core's own config.yaml, at most
// protocol.MaxConfigFiles entries (T-03.2-03). A settings entry is a hint, so one
// without a key matching ^[a-z][a-z0-9_]{0,63}$, with a type other than string,
// bool or list, listed twice or beyond protocol.MaxSettings is dropped and the
// manifest stays valid (usableSettings, WR-06). A setting's summary that is
// not one clean line of at most protocol.SettingSummaryMax runes is dropped and
// the setting kept.
// features is kept as given: values
// the core does not know are ignored by whoever reads it. Fields the core does
// not know are ignored: that is the forward-compatibility rule (ADDON-03).
func ParseManifest(b []byte, wantName string) (protocol.Manifest, error) {
	var m protocol.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		var ute *json.UnmarshalTypeError
		var se *json.SyntaxError
		switch {
		case errors.As(err, &ute) && ute.Field == "protocol":
			return protocol.Manifest{}, incompatibleError(fmt.Sprintf("protocol must be an integer (core supports %s)", supportedList()))
		case errors.As(err, &se):
			return protocol.Manifest{}, fmt.Errorf("manifest is not valid JSON: %w", err)
		default:
			return protocol.Manifest{}, fmt.Errorf("manifest has the wrong shape: %w", err)
		}
	}
	switch {
	case m.Protocol == 0:
		return protocol.Manifest{}, incompatibleError(fmt.Sprintf("protocol is missing (core supports %s)", supportedList()))
	case !slices.Contains(protocol.Supported, m.Protocol):
		return protocol.Manifest{}, incompatibleError(fmt.Sprintf("protocol %d not supported (core supports %s)", m.Protocol, supportedList()))
	}
	if wantName != "" && m.Name != wantName {
		return protocol.Manifest{}, fmt.Errorf("manifest names %q, expected %q", m.Name, wantName)
	}
	if len(m.Commands) == 0 {
		return protocol.Manifest{}, errors.New("manifest declares no commands (commands must not be empty)")
	}
	ids := map[string]int{}
	for i, c := range m.Commands {
		if !commandIDRule.MatchString(c.ID) {
			return protocol.Manifest{}, fmt.Errorf("commands[%d].id %q is invalid (must match %s)", i, c.ID, commandIDRule)
		}
		if j, dup := ids[c.ID]; dup {
			return protocol.Manifest{}, fmt.Errorf("commands[%d].id %q is a duplicate of commands[%d].id", i, c.ID, j)
		}
		ids[c.ID] = i
		if c.DefaultName == "" {
			return protocol.Manifest{}, fmt.Errorf("commands[%d].default_name is empty", i)
		}
	}
	wraps := map[string]int{}
	for i, w := range m.Wraps {
		if !wrapCommandRule.MatchString(w.Command) {
			return protocol.Manifest{}, fmt.Errorf("wraps[%d].command %q is invalid (must match %s)", i, w.Command, wrapCommandRule)
		}
		if j, dup := wraps[w.Command]; dup {
			return protocol.Manifest{}, fmt.Errorf("wraps[%d].command %q is a duplicate of wraps[%d].command", i, w.Command, j)
		}
		wraps[w.Command] = i
	}
	provides := map[string]int{}
	for i, c := range m.Provides {
		if !ValidCapability(c) {
			return protocol.Manifest{}, fmt.Errorf("provides[%d] %q is invalid (must match %s)", i, c, capabilityRE)
		}
		// Name-prefix routing: the core sends <name>.<capability> to the add-on
		// named <name>, so a manifest can only claim its own prefix.
		if prefix, _, _ := strings.Cut(c, "."); prefix != m.Name {
			return protocol.Manifest{}, fmt.Errorf("provides[%d] %q must start with %q (the add-on's name)", i, c, m.Name+".")
		}
		if j, dup := provides[c]; dup {
			return protocol.Manifest{}, fmt.Errorf("provides[%d] %q is a duplicate of provides[%d]", i, c, j)
		}
		provides[c] = i
	}
	events := map[string]int{}
	for i, e := range m.Events {
		if !ValidCapability(e) {
			return protocol.Manifest{}, fmt.Errorf("events[%d] %q is invalid (must match %s)", i, e, capabilityRE)
		}
		if j, dup := events[e]; dup {
			return protocol.Manifest{}, fmt.Errorf("events[%d] %q is a duplicate of events[%d]", i, e, j)
		}
		events[e] = i
	}
	if err := checkFiles(m.Files); err != nil {
		return protocol.Manifest{}, err
	}
	if err := checkPrompt(m.Prompt, m.Name); err != nil {
		return protocol.Manifest{}, err
	}
	m.Settings = usableSettings(m.Settings)
	return m, nil
}

// usableSettings is the part of the manifest's settings declaration the core can
// act on. The declaration is only a hint: the keys are written into config.yaml by
// `addons enable`, and nothing is ever validated against it. An entry the core
// cannot safely write (a key that does not match the rule, a type it does not
// know, a key listed before, one past protocol.MaxSettings) is therefore left out
// and the manifest stays valid: a newer add-on that declares a type or a key this
// core predates must keep working (ADDON-03). The strict check that protects
// config.yaml is where the keys are written (yamlio.EnsureKey), not here.
func usableSettings(settings []protocol.Setting) []protocol.Setting {
	var out []protocol.Setting
	keys := map[string]bool{}
	for _, s := range settings {
		if len(out) >= protocol.MaxSettings || !settingKeyRule.MatchString(s.Key) || keys[s.Key] {
			continue
		}
		switch s.Type {
		case protocol.SettingString, protocol.SettingBool, protocol.SettingList:
		default:
			continue
		}
		keys[s.Key] = true
		s.Summary = usableSummary(s.Summary)
		out = append(out, s)
	}
	return out
}

// usableSummary is a setting's summary as the core writes it, as the comment of
// the key's line in config.yaml (D-30): trimmed, and "" when it is longer than
// protocol.SettingSummaryMax runes, is not valid UTF-8 or holds a control
// character, a Unicode line or paragraph separator, a byte order mark or anything
// else matcher.Sanitize would remove. Like the rest of the settings declaration it
// is a hint, so a bad summary is dropped, never an error.
func usableSummary(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > protocol.SettingSummaryMax || matcher.Sanitize(s) != s {
		return ""
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '\ufeff' {
			return ""
		}
	}
	return s
}

// checkFiles validates the manifest's files declaration. The path is later
// joined onto MW_CONFIG_DIR and opened in an editor, so anything that could leave
// the config dir or name the core's own file is refused here, once, at parse.
func checkFiles(files []protocol.ConfigFile) error {
	ids := map[string]int{}
	for i, f := range files {
		if i >= protocol.MaxConfigFiles {
			return fmt.Errorf("files[%d]: more than %d files declared", i, protocol.MaxConfigFiles)
		}
		if !commandIDRule.MatchString(f.ID) {
			return fmt.Errorf("files[%d].id %q is invalid (must match %s)", i, f.ID, commandIDRule)
		}
		if j, dup := ids[f.ID]; dup {
			return fmt.Errorf("files[%d].id %q is a duplicate of files[%d].id", i, f.ID, j)
		}
		ids[f.ID] = i
		if err := checkFilePath(f.Path); err != nil {
			return fmt.Errorf("files[%d].path %q %v", i, f.Path, err)
		}
	}
	return nil
}

// checkPrompt validates the manifest's prompt declaration (T-05-23): the kind
// must be one the core has a template for, and the index a clean relative path
// under the add-on's own state directory, "<name>/...", in promptIndexRule's
// charset and with no ".." element. An absent declaration is valid.
func checkPrompt(p *protocol.PromptSpec, name string) error {
	if p == nil {
		return nil
	}
	if p.Kind != protocol.PromptKubeconfig {
		return fmt.Errorf("prompt.kind %q is invalid (must be %q)", p.Kind, protocol.PromptKubeconfig)
	}
	idx := p.Index
	switch {
	case idx == "":
		return errors.New("prompt.index is empty")
	case !promptIndexRule.MatchString(idx):
		return fmt.Errorf("prompt.index %q is invalid (must match %s)", idx, promptIndexRule)
	case slices.Contains(strings.Split(idx, "/"), ".."):
		return fmt.Errorf("prompt.index %q must not contain ..", idx)
	case path.Clean(idx) != idx:
		return fmt.Errorf("prompt.index %q must be clean (no ./, // or trailing /)", idx)
	case !strings.HasPrefix(idx, name+"/"):
		return fmt.Errorf("prompt.index %q must be under %q (the add-on's own state directory)", idx, name+"/")
	}
	return nil
}

// checkFilePath reports why p is not a usable path relative to the config dir,
// as the tail of a sentence, or nil.
func checkFilePath(p string) error {
	switch {
	case p == "":
		return errors.New("is empty")
	case strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return errors.New("contains a control character")
	case filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`):
		return errors.New("must be relative to the config dir, not absolute")
	case slices.Contains(strings.Split(filepath.ToSlash(p), "/"), ".."):
		return errors.New("must not contain ..")
	case filepath.Clean(p) != p:
		return errors.New("must be clean (no ./, // or trailing /)")
	case p == "config.yaml":
		return errors.New("is the core's own file, not an add-on's")
	}
	return nil
}

// manifestArgs is the argv of the manifest call.
var manifestArgs = []string{protocol.VerbManifest}

// judgeHandshake turns the result of the hardened `__manifest` call into a
// manifest or an error, validating the answer with ParseManifest. The bool
// reports whether a failure is deterministic, meaning the same executable will
// fail the same way next time and the failure may be cached: an oversize or
// invalid manifest is, a timeout or an exec failure (the add-on may only be slow
// or busy right now) is not.
func judgeHandshake(out []byte, runErr error, name string) (protocol.Manifest, bool, error) {
	if runErr != nil {
		var oe *overflowError
		if errors.As(runErr, &oe) {
			return protocol.Manifest{}, true, fmt.Errorf("manifest larger than %d KiB", ManifestLimit>>10)
		}
		return protocol.Manifest{}, false, runErr
	}
	m, err := ParseManifest(out, name)
	if err != nil {
		return protocol.Manifest{}, true, err
	}
	return m, true, nil
}

// cacheKey identifies one build of one add-on executable. Replacing the file
// changes at least one of size, mtime and inode; the protocol keeps an entry
// from an older core from being trusted by a newer one (D-12, T-01-27).
type cacheKey struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	MtimeNs  int64  `json:"mtime_ns"`
	Inode    uint64 `json:"inode"`
	Protocol int    `json:"protocol"`
	// Cache is the generation of the manifest shape the entry was written under.
	// It is bumped when a Manifest field is added, so an entry cached by a core
	// that predates the field (it has no cache key, which reads 0) is a miss and
	// the handshake runs again: the add-on may declare the new field now.
	Cache int `json:"cache"`
}

// manifestCacheGen is the current cacheKey.Cache: 1 was the shape without
// Manifest.Lifecycle (no cache key in the entry), 2 adds it, 3 adds features and
// files, 4 adds settings, so an entry cached before Phase 03.2 (or before the
// settings declaration) is a miss and an add-on that now declares them is read
// again. 5 adds events, so an entry cached before Phase 4 is a miss and a
// listener that now declares events is read again. 6 adds the settings'
// summary, so an entry cached before Phase 04.4 is read again and the summary
// reaches the comments the core writes into config.yaml. 7 adds the prompt
// declaration (and covers the wraps' fail_closed), so an entry cached before
// Phase 5 is read again and an add-on's prompt function reaches init.
const manifestCacheGen = 7

// cacheEntry is $MW_CACHE_DIR/manifests/<name>.json. Manifest holds the validated
// manifest as compact JSON; a hit parses it again, so an entry written under
// older rules is re-checked by the running core. Incompatible records that a
// cached failure was an ErrIncompatible one.
type cacheEntry struct {
	Key          cacheKey        `json:"key"`
	OK           bool            `json:"ok"`
	Manifest     json.RawMessage `json:"manifest,omitempty"`
	Error        string          `json:"error,omitempty"`
	Incompatible bool            `json:"incompatible,omitempty"`
}

// cacheMax caps the cache file the core is willing to read: a 64 KiB manifest
// plus the entry's own fields.
const cacheMax = 128 << 10

func keyOf(exe string, fi os.FileInfo) (cacheKey, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return cacheKey{}, false
	}
	return cacheKey{
		Path:     exe,
		Size:     fi.Size(),
		MtimeNs:  fi.ModTime().UnixNano(),
		Inode:    uint64(st.Ino),
		Protocol: protocol.Version,
		Cache:    manifestCacheGen,
	}, true
}

// LoadManifest returns name's manifest, from the cache when the executable is
// unchanged and by handshake (exe __manifest under the hardened runner) when it
// is not. A hit executes nothing. Successes and deterministic failures (an
// invalid, oversize, misnamed or incompatible manifest) are cached; timeouts and
// exec failures never are, so a slow or broken add-on is retried at every shell
// start. A cached failure is returned again, marked "(cached)". The cache is an
// optimisation only: an unreadable, foreign or corrupt entry is a miss, and a
// failure to write it is ignored.
func LoadManifest(name, exe string, dirs paths.Dirs, env []string, timeout time.Duration) (protocol.Manifest, error) {
	fi, err := os.Stat(exe)
	if err != nil {
		return protocol.Manifest{}, err
	}
	key, keyed := keyOf(exe, fi)
	cachePath := ""
	if keyed && dirs.Cache != "" && config.ValidAddonName(name) {
		cachePath = filepath.Join(dirs.Cache, "manifests", name+".json")
		if m, hit, err := readCache(cachePath, key, name); hit {
			return m, err
		}
	}
	out, runErr := runHardened(exe, manifestArgs, env, timeout, ManifestLimit)
	m, deterministic, err := judgeHandshake(out, runErr, name)
	if cachePath != "" && deterministic {
		writeCache(cachePath, key, m, err)
	}
	return m, err
}

// CachedManifest returns name's manifest only when the manifest cache holds a
// valid entry for the executable as it is now; it never runs the add-on. ok is
// false for a miss, a stale or foreign entry and a cached failure. `config edit`
// uses it to fill the settings keys of the enabled add-ons without starting
// them (D-32).
func CachedManifest(name, exe string, dirs paths.Dirs) (m protocol.Manifest, ok bool) {
	fi, err := os.Stat(exe)
	if err != nil || dirs.Cache == "" || !config.ValidAddonName(name) {
		return protocol.Manifest{}, false
	}
	key, keyed := keyOf(exe, fi)
	if !keyed {
		return protocol.Manifest{}, false
	}
	m, hit, err := readCache(filepath.Join(dirs.Cache, "manifests", name+".json"), key, name)
	if !hit || err != nil {
		return protocol.Manifest{}, false
	}
	return m, true
}

func readCache(path string, key cacheKey, name string) (m protocol.Manifest, hit bool, err error) {
	data, rerr := fsutil.ReadOwnedRegular(path, cacheMax)
	if rerr != nil {
		return m, false, nil
	}
	var e cacheEntry
	if json.Unmarshal(data, &e) != nil || e.Key != key {
		return m, false, nil
	}
	if !e.OK {
		if e.Error == "" {
			return m, false, nil
		}
		msg := e.Error + " (cached)"
		if e.Incompatible {
			return m, true, incompatibleError(msg)
		}
		return m, true, errors.New(msg)
	}
	pm, perr := ParseManifest(e.Manifest, name)
	if perr != nil {
		return m, false, nil // stale under this core's rules: ask again
	}
	return pm, true, nil
}

func writeCache(path string, key cacheKey, m protocol.Manifest, herr error) {
	e := cacheEntry{Key: key, OK: herr == nil}
	if herr != nil {
		e.Error = herr.Error()
		e.Incompatible = errors.Is(herr, ErrIncompatible)
	} else {
		raw, err := json.Marshal(m)
		if err != nil {
			return
		}
		var buf bytes.Buffer
		if json.Compact(&buf, raw) != nil {
			return
		}
		e.Manifest = buf.Bytes()
	}
	data, err := json.Marshal(e)
	if err != nil {
		return
	}
	_ = fsutil.WriteFileAtomic(path, data, 0o600)
}

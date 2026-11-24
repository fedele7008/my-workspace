package config

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"my-workspace/internal/diag"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
)

// UI is the `ui:` section of config.yaml (D-23): how the core draws its own
// screens. Every field has a default, so a missing or partly valid section is
// always usable (D-25).
type UI struct {
	Theme   string   `json:"theme"`
	Colors  UIColors `json:"colors"`
	Symbols string   `json:"symbols"`
	Picker  PickerUI `json:"picker"`
}

// UIColors are the optional colour overrides: an ANSI number 0-255 or #rrggbb.
// An empty string means the theme's own colour.
type UIColors struct {
	Accent   string `json:"accent"`
	Match    string `json:"match"`
	Selected string `json:"selected"`
}

// PickerUI is the `ui.picker` section.
type PickerUI struct {
	MaxRows int    `json:"max_rows"`
	Layout  string `json:"layout"`
	Prompt  string `json:"prompt"`
	Cursor  string `json:"cursor"`
	Marker  string `json:"marker"`
}

// Symbols are the message marks of one symbol set.
type Symbols struct {
	Arrow, OK, Warn, Error string
}

// IsASCII reports whether s is the ASCII set.
func (s Symbols) IsASCII() bool { return s == asciiSymbols }

var (
	unicodeSymbols = Symbols{Arrow: "→", OK: "✓", Warn: "!", Error: "✗"}
	asciiSymbols   = Symbols{Arrow: "->", OK: "ok", Warn: "!", Error: "x"}
)

// Theme, symbols, layout and prompt values a user may write.
const (
	ThemeDefault      = "default"
	ThemeMono         = "mono"
	ThemeHighContrast = "high-contrast"

	SymbolsAuto    = "auto"
	SymbolsUnicode = "unicode"
	SymbolsASCII   = "ascii"

	LayoutInline     = "inline"
	LayoutFullscreen = "fullscreen"

	PromptTop    = "top"
	PromptBottom = "bottom"

	// DefaultCursor and DefaultMarker are the built-in glyphs.
	DefaultCursor = "▸"
	DefaultMarker = "•"

	// MaxPickerRows bounds ui.picker.max_rows (T-03.2-11).
	MaxPickerRows = 50
)

// DefaultUI is what every option falls back to.
func DefaultUI() UI {
	return UI{
		Theme:   ThemeDefault,
		Symbols: SymbolsAuto,
		Picker:  PickerUI{MaxRows: 10, Layout: LayoutInline, Prompt: PromptTop, Cursor: DefaultCursor, Marker: DefaultMarker},
	}
}

// WithDefaults fills every zero field with its default. A Config decoded from an
// older last-good snapshot has no "ui" key and so a zero UI; consumers call
// WithDefaults on it before use. Colours stay empty (the theme's own).
func (u UI) WithDefaults() UI {
	d := DefaultUI()
	if u.Theme == "" {
		u.Theme = d.Theme
	}
	if u.Symbols == "" {
		u.Symbols = d.Symbols
	}
	if u.Picker.MaxRows == 0 {
		u.Picker.MaxRows = d.Picker.MaxRows
	}
	if u.Picker.Layout == "" {
		u.Picker.Layout = d.Picker.Layout
	}
	if u.Picker.Prompt == "" {
		u.Picker.Prompt = d.Picker.Prompt
	}
	if u.Picker.Cursor == "" {
		u.Picker.Cursor = d.Picker.Cursor
	}
	if u.Picker.Marker == "" {
		u.Picker.Marker = d.Picker.Marker
	}
	return u
}

// ResolveSymbols returns the symbol set for the ui.symbols setting. unicode and
// ascii are taken as they are; auto (or anything else) follows the locale: the
// first non-empty of LC_ALL, LC_CTYPE and LANG decides, UTF-8 when it names
// utf-8 or utf8 (any case), otherwise ASCII. With none set the locale is POSIX
// and the answer is ASCII (D-24).
func ResolveSymbols(setting string, getenv func(string) string) Symbols {
	switch setting {
	case SymbolsUnicode:
		return unicodeSymbols
	case SymbolsASCII:
		return asciiSymbols
	}
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := getenv(name); v != "" {
			low := strings.ToLower(v)
			if strings.Contains(low, "utf-8") || strings.Contains(low, "utf8") {
				return unicodeSymbols
			}
			return asciiSymbols
		}
	}
	return asciiSymbols
}

var (
	uiKeys     = map[string]bool{"theme": true, "colors": true, "symbols": true, "picker": true}
	colorKeys  = map[string]bool{"accent": true, "match": true, "selected": true}
	pickerKeys = map[string]bool{"max_rows": true, "layout": true, "prompt": true, "cursor": true, "marker": true}

	ansiNumber = regexp.MustCompile(`^[0-9]{1,3}$`)
	hexColor   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// parseUI reads the ui mapping n key by key. Each invalid value keeps that one
// option's default and warns with the key path and line, never the value (D-25);
// nothing here can make config.yaml broken. A duplicate key inside ui is the one
// structural problem walkUI reports to its caller; parseUI ignores it.
func parseUI(n *yamlio.Node, w *walker) UI {
	u, _ := walkUI(n, w)
	return u
}

// walkUI is parseUI plus the duplicate-key error the whole-file walk passes on
// as *BrokenError, like a duplicate key in any other section.
func walkUI(n *yamlio.Node, w *walker) (UI, *BrokenError) {
	u := DefaultUI()
	if n.Kind == yamlio.ScalarNode && n.Tag == "!!null" {
		return u, nil // `ui:` with nothing after it
	}
	if n.Kind != yamlio.MappingNode {
		w.warn(n.Line, "ui", "must be a mapping; using defaults")
		return u, nil
	}

	// mapping descends into a nested mapping, warning once when it is another type.
	mapping := func(path string, known map[string]bool, v *yamlio.Node, child func(key string, k, v *yamlio.Node) *BrokenError) *BrokenError {
		if v.Kind == yamlio.ScalarNode && v.Tag == "!!null" {
			return nil
		}
		if v.Kind != yamlio.MappingNode {
			w.warn(v.Line, path, "must be a mapping; using defaults")
			return nil
		}
		return w.section(v, path, known, child)
	}

	berr := w.section(n, "ui", uiKeys, func(key string, k, v *yamlio.Node) *BrokenError {
		switch key {
		case "theme":
			if emptyScalar(v) {
				return nil
			}
			u.Theme = enumValue(w, v, "ui.theme", u.Theme, ThemeDefault, ThemeMono, ThemeHighContrast)
		case "symbols":
			if emptyScalar(v) {
				return nil
			}
			u.Symbols = enumValue(w, v, "ui.symbols", u.Symbols, SymbolsAuto, SymbolsUnicode, SymbolsASCII)
		case "colors":
			return mapping("ui.colors", colorKeys, v, func(ck string, kn, cv *yamlio.Node) *BrokenError {
				path := "ui.colors." + ck
				// `match: #ff00aa` is a null whose "comment" is the colour (it sits on
				// the key): the common mistake of an unquoted colour keeps its warning.
				if emptyScalar(cv) && !hexColor.MatchString(strings.TrimSpace(kn.LineComment)) && !hexColor.MatchString(strings.TrimSpace(cv.LineComment)) {
					return nil
				}
				c, ok := colorValue(cv)
				if !ok {
					w.warn(cv.Line, path, "must be an ANSI number 0-255 or a quoted \"#rrggbb\" colour; using the theme's colour")
					return nil
				}
				switch ck {
				case "accent":
					u.Colors.Accent = c
				case "match":
					u.Colors.Match = c
				case "selected":
					u.Colors.Selected = c
				}
				return nil
			})
		case "picker":
			return mapping("ui.picker", pickerKeys, v, func(pk string, _, pv *yamlio.Node) *BrokenError {
				path := "ui.picker." + pk
				if emptyScalar(pv) {
					return nil
				}
				switch pk {
				case "max_rows":
					if rows, ok := rowsValue(pv); ok {
						u.Picker.MaxRows = rows
					} else {
						w.warn(pv.Line, path, fmt.Sprintf("must be a whole number from 1 to %d; using %d", MaxPickerRows, u.Picker.MaxRows))
					}
				case "layout":
					u.Picker.Layout = enumValue(w, pv, path, u.Picker.Layout, LayoutInline, LayoutFullscreen)
				case "prompt":
					u.Picker.Prompt = enumValue(w, pv, path, u.Picker.Prompt, PromptTop, PromptBottom)
				case "cursor":
					u.Picker.Cursor = glyphValue(w, pv, path, u.Picker.Cursor)
				case "marker":
					u.Picker.Marker = glyphValue(w, pv, path, u.Picker.Marker)
				}
				return nil
			})
		}
		return nil
	})
	if berr != nil {
		return DefaultUI(), berr
	}
	return u, nil
}

// emptyScalar reports a scalar that is an empty string or null. A ui value like
// that is the same as no key at all: the default, no warning. The tool writes
// every ui key with an empty value so the user can see what exists.
func emptyScalar(v *yamlio.Node) bool {
	return v.Kind == yamlio.ScalarNode && (v.Tag == "!!null" || (v.Tag == "!!str" && v.Value == ""))
}

// enumValue returns the scalar v when it is one of allowed, else def with a
// warning that lists the allowed words (never the rejected value).
func enumValue(w *walker, v *yamlio.Node, path, def string, allowed ...string) string {
	if v.Kind == yamlio.ScalarNode {
		for _, a := range allowed {
			if v.Value == a && v.Tag != "!!null" {
				return a
			}
		}
	}
	w.warn(v.Line, path, fmt.Sprintf("must be one of %s; using %s", strings.Join(allowed, ", "), def))
	return def
}

// colorValue accepts an ANSI number 0-255 or #rrggbb (T-03.2-10): nothing else
// reaches a terminal as a colour.
func colorValue(v *yamlio.Node) (string, bool) {
	if v.Kind != yamlio.ScalarNode || v.Tag == "!!null" {
		return "", false
	}
	switch {
	case ansiNumber.MatchString(v.Value):
		if n, err := strconv.Atoi(v.Value); err == nil && n <= 255 {
			return strconv.Itoa(n), true
		}
	case hexColor.MatchString(v.Value):
		return strings.ToLower(v.Value), true
	}
	return "", false
}

func rowsValue(v *yamlio.Node) (int, bool) {
	if v.Kind != yamlio.ScalarNode || v.Tag != "!!int" {
		return 0, false
	}
	n, err := strconv.Atoi(v.Value)
	if err != nil || n < 1 || n > MaxPickerRows {
		return 0, false
	}
	return n, true
}

// glyphValue accepts exactly one grapheme of display width 1 or 2 with no
// control character, so a cursor or marker can never emit an escape sequence or
// misalign the rows (T-03.2-10).
func glyphValue(w *walker, v *yamlio.Node, path, def string) string {
	if v.Kind == yamlio.ScalarNode && v.Tag != "!!null" && validGlyph(v.Value) {
		return v.Value
	}
	w.warn(v.Line, path, "must be one character, 1 or 2 cells wide, without control characters; using the default")
	return def
}

func validGlyph(s string) bool {
	if s == "" || matcher.Sanitize(s) != s {
		return false
	}
	cluster, width := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
	return cluster == s && width >= 1 && width <= 2
}

// LoadUI reads only the ui section of config.yaml in dir and never fails: a
// missing, unreadable or unparsable file, or a ui problem, yields defaults for
// what could not be read. The warnings name each invalid ui value. Reporting a
// broken file is init's job (D-25), so LoadUI stays silent about it.
func LoadUI(dir string) (UI, []diag.Warning) {
	data, err := fsutil.ReadResolved(filepath.Join(dir, FileName), MaxFileBytes)
	if err != nil || len(data) == 0 {
		return DefaultUI(), nil
	}
	root, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return DefaultUI(), nil
	}
	doc := root
	if doc.Kind == yamlio.DocumentNode {
		if len(doc.Content) == 0 {
			return DefaultUI(), nil
		}
		doc = doc.Content[0]
	}
	if doc.Kind != yamlio.MappingNode {
		return DefaultUI(), nil
	}
	w := &walker{valueLine: map[int]string{}, nameLine: map[string]int{}, settingsLine: map[string]int{}}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if k := doc.Content[i]; k.Kind == yamlio.ScalarNode && k.Value == "ui" {
			u, berr := walkUI(doc.Content[i+1], w)
			if berr != nil {
				return DefaultUI(), nil
			}
			sort.SliceStable(w.warns, func(a, b int) bool { return w.warns[a].Line < w.warns[b].Line })
			return u, w.warns
		}
	}
	return DefaultUI(), nil
}

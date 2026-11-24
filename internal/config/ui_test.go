package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"my-workspace/internal/diag"
)

func env(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func TestResolveSymbols(t *testing.T) {
	uni := Symbols{Arrow: "→", OK: "✓", Warn: "!", Error: "✗"}
	asc := Symbols{Arrow: "->", OK: "ok", Warn: "!", Error: "x"}
	for _, tc := range []struct {
		name, setting string
		env           map[string]string
		want          Symbols
	}{
		{"unicode forced", "unicode", map[string]string{"LC_ALL": "C"}, uni},
		{"ascii forced", "ascii", map[string]string{"LANG": "en_US.UTF-8"}, asc},
		{"auto LC_ALL=C beats LANG utf-8", "auto", map[string]string{"LC_ALL": "C", "LANG": "en_US.UTF-8"}, asc},
		{"auto LC_ALL empty, LC_CTYPE utf8", "auto", map[string]string{"LC_ALL": "", "LC_CTYPE": "ko_KR.utf8", "LANG": "C"}, uni},
		{"auto LANG utf-8 upper case", "auto", map[string]string{"LANG": "EN_US.UTF-8"}, uni},
		{"auto LANG latin1", "auto", map[string]string{"LANG": "en_US.ISO-8859-1"}, asc},
		{"auto nothing set is POSIX", "auto", nil, asc},
		{"empty setting is auto", "", map[string]string{"LANG": "C.UTF-8"}, uni},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveSymbols(tc.setting, env(tc.env)); got != tc.want {
				t.Errorf("ResolveSymbols(%q) = %+v, want %+v", tc.setting, got, tc.want)
			}
		})
	}
	if !asc.IsASCII() || uni.IsASCII() {
		t.Error("IsASCII does not tell the sets apart")
	}
}

// uiOf loads a config.yaml that holds the ui section body (already indented as
// a top-level ui: mapping) and returns the parsed ui and its warnings.
func uiOf(t *testing.T, body string) (UI, []diag.Warning) {
	t.Helper()
	content := "schema: 1\n" + body
	_, cfg, warns, err := load(t, &content)
	if err != nil {
		t.Fatalf("Load error for a ui section: %v (a ui value must never break the file)", err)
	}
	// LoadUI must agree with Load.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if u, w := LoadUI(dir); !reflect.DeepEqual(u, cfg.UI) || len(w) != len(warns) {
		t.Errorf("LoadUI = %+v (%d warnings), Load = %+v (%d warnings)", u, len(w), cfg.UI, len(warns))
	}
	return cfg.UI, warns
}

func TestParseUI(t *testing.T) {
	def := DefaultUI()

	t.Run("valid values apply", func(t *testing.T) {
		u, warns := uiOf(t, `ui:
  theme: high-contrast
  symbols: ascii
  colors:
    accent: 33
    match: "#FF00aa"
    selected: 0
  picker:
    max_rows: 50
    layout: fullscreen
    prompt: bottom
    cursor: ">"
    marker: "★"
`)
		if len(warns) != 0 {
			t.Fatalf("warnings = %v", warns)
		}
		want := UI{Theme: "high-contrast", Symbols: "ascii",
			Colors: UIColors{Accent: "33", Match: "#ff00aa", Selected: "0"},
			Picker: PickerUI{MaxRows: 50, Layout: "fullscreen", Prompt: "bottom", Cursor: ">", Marker: "★"}}
		if !reflect.DeepEqual(u, want) {
			t.Errorf("ui = %+v, want %+v", u, want)
		}
	})

	t.Run("no ui section is the default and does not warn as unknown", func(t *testing.T) {
		u, warns := uiOf(t, "")
		if len(warns) != 0 || !reflect.DeepEqual(u, def) {
			t.Errorf("ui = %+v, warnings = %v", u, warns)
		}
		u, warns = uiOf(t, "ui:\n")
		if len(warns) != 0 || !reflect.DeepEqual(u, def) {
			t.Errorf("empty ui: %+v, warnings = %v", u, warns)
		}
	})

	// Each invalid value warns once with its key path and its line and keeps that
	// option's default; the valid sibling still applies.
	for _, tc := range []struct {
		name, body, path string
		line             int
	}{
		{"theme", "ui:\n  symbols: ascii\n  theme: neon\n", "ui.theme", 3},
		{"accent name", "ui:\n  symbols: ascii\n  colors:\n    accent: red\n", "ui.colors.accent", 4},
		{"accent too big", "ui:\n  symbols: ascii\n  colors:\n    accent: 256\n", "ui.colors.accent", 4},
		{"unquoted hash is a comment", "ui:\n  symbols: ascii\n  colors:\n    match: #ff00aa\n", "ui.colors.match", 4},
		{"short hex", "ui:\n  symbols: ascii\n  colors:\n    selected: \"#fff\"\n", "ui.colors.selected", 4},
		{"symbols", "ui:\n  theme: mono\n  symbols: emoji\n", "ui.symbols", 3},
		{"max_rows too big", "ui:\n  theme: mono\n  picker:\n    max_rows: 51\n", "ui.picker.max_rows", 4},
		{"max_rows zero", "ui:\n  theme: mono\n  picker:\n    max_rows: 0\n", "ui.picker.max_rows", 4},
		{"max_rows text", "ui:\n  theme: mono\n  picker:\n    max_rows: abc\n", "ui.picker.max_rows", 4},
		{"max_rows float", "ui:\n  theme: mono\n  picker:\n    max_rows: 2.5\n", "ui.picker.max_rows", 4},
		{"layout", "ui:\n  theme: mono\n  picker:\n    layout: popup\n", "ui.picker.layout", 4},
		{"prompt", "ui:\n  theme: mono\n  picker:\n    prompt: left\n", "ui.picker.prompt", 4},
		{"cursor two characters", "ui:\n  theme: mono\n  picker:\n    cursor: \"ab\"\n", "ui.picker.cursor", 4},
		{"cursor escape byte", "ui:\n  theme: mono\n  picker:\n    cursor: \"\\e[31m\"\n", "ui.picker.cursor", 4},
		{"cursor lone escape", "ui:\n  theme: mono\n  picker:\n    cursor: \"\\e\"\n", "ui.picker.cursor", 4},
		{"marker three cells", "ui:\n  theme: mono\n  picker:\n    marker: \"古古\"\n", "ui.picker.marker", 4},
		{"cursor list", "ui:\n  theme: mono\n  picker:\n    cursor: [a]\n", "ui.picker.cursor", 4},
		{"colors not a mapping", "ui:\n  theme: mono\n  colors: 5\n", "ui.colors", 3},
		{"picker not a mapping", "ui:\n  theme: mono\n  picker: [1]\n", "ui.picker", 3},
		{"ui not a mapping", "ui: [1, 2]\n", "ui", 1},
		{"ui a scalar", "ui: fast\n", "ui", 1},
		{"unknown key", "ui:\n  theme: mono\n  picker:\n    color: red\n", "ui.picker.color", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, warns := uiOf(t, tc.body)
			if len(warns) != 1 {
				t.Fatalf("warnings = %v, want exactly one", warns)
			}
			w := warns[0]
			if w.Path != tc.path || w.Line != tc.line+1 { // uiOf puts "schema: 1" first
				t.Errorf("warning path %q line %d, want %q line %d", w.Path, w.Line, tc.path, tc.line+1)
			}
			// The value is never echoed.
			for _, leak := range []string{"neon", "emoji", "popup", "abc", "\x1b", "[31m", "ff00aa"} {
				if strings.Contains(w.String(), leak) {
					t.Errorf("warning %q echoes the value %q", w.String(), leak)
				}
			}
			// Only that one option fell back.
			want := def
			if strings.Contains(tc.body, "theme: mono") {
				want.Theme = "mono"
			}
			if strings.Contains(tc.body, "symbols: ascii") {
				want.Symbols = "ascii"
			}
			if !reflect.DeepEqual(u, want) {
				t.Errorf("ui = %+v, want %+v", u, want)
			}
		})
	}

	t.Run("a wrong-type ui is not a broken config", func(t *testing.T) {
		// The typed decode never sees ui (yaml:"-"), so no type can break the file.
		for _, body := range []string{"ui: 5\n", "ui: [a]\n", "ui:\n  picker: {max_rows: [1]}\n", "ui:\n  theme: [x]\n"} {
			uiOf(t, body) // fails the test on any Load error
		}
	})

	t.Run("a duplicate key under ui breaks the file like anywhere else", func(t *testing.T) {
		content := "schema: 1\nui:\n  theme: mono\n  theme: default\n"
		_, _, _, err := load(t, &content)
		if b := mustBroken(t, err); b.Line != 4 {
			t.Errorf("line = %d, want 4", b.Line)
		}
	})
}

func TestLoadUI(t *testing.T) {
	def := DefaultUI()
	t.Run("missing file", func(t *testing.T) {
		if u, w := LoadUI(t.TempDir()); !reflect.DeepEqual(u, def) || w != nil {
			t.Errorf("ui = %+v, warnings = %v", u, w)
		}
	})
	t.Run("broken yaml is init's to report", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte("ui: {theme: mono\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if u, w := LoadUI(dir); !reflect.DeepEqual(u, def) || w != nil {
			t.Errorf("ui = %+v, warnings = %v", u, w)
		}
	})
	t.Run("ui is read even when the rest of the file is broken", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte("schema: 9\ncore: {addon_timeout: abc}\nui: {theme: mono}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		want := def
		want.Theme = "mono"
		if u, _ := LoadUI(dir); !reflect.DeepEqual(u, want) {
			t.Errorf("ui = %+v, want %+v", u, want)
		}
	})
	t.Run("not a mapping", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte("- a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if u, w := LoadUI(dir); !reflect.DeepEqual(u, def) || w != nil {
			t.Errorf("ui = %+v, warnings = %v", u, w)
		}
	})
}

// TestUISnapshot: the last-good snapshot carries ui additively. A snapshot
// written before the field existed decodes to a zero UI whose WithDefaults is
// DefaultUI, and a ui round-trips through JSON.
func TestUISnapshot(t *testing.T) {
	var old Config
	if err := json.Unmarshal([]byte(`{"schema":1,"core":{"entry_name":"mw","addon_timeout":2000000000},"addons":{}}`), &old); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(old.UI, UI{}) {
		t.Fatalf("old snapshot ui = %+v, want zero", old.UI)
	}
	if got := old.UI.WithDefaults(); !reflect.DeepEqual(got, DefaultUI()) {
		t.Errorf("WithDefaults = %+v, want %+v", got, DefaultUI())
	}

	content := "schema: 1\nui:\n  theme: mono\n  picker: {max_rows: 4}\n"
	_, cfg, _, err := load(t, &content)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var back Config
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.UI, cfg.UI) || back.UI.Theme != "mono" || back.UI.Picker.MaxRows != 4 {
		t.Errorf("round trip ui = %+v, want %+v", back.UI, cfg.UI)
	}
	// WithDefaults keeps what is set and fills the rest.
	part := UI{Theme: "mono"}.WithDefaults()
	if part.Theme != "mono" || part.Picker.MaxRows != 10 || part.Picker.Cursor != "▸" {
		t.Errorf("partial WithDefaults = %+v", part)
	}
}

// TestUIEmptyIsAbsent: every ui leaf written as "" or null is the default with no
// warning, exactly as if the key were not there. The tool writes the starter's ui
// block with empty values.
func TestUIEmptyIsAbsent(t *testing.T) {
	leaves := []struct{ path, body string }{
		{"theme", "ui:\n  theme: %s\n"},
		{"symbols", "ui:\n  symbols: %s\n"},
		{"colors.accent", "ui:\n  colors:\n    accent: %s\n"},
		{"colors.match", "ui:\n  colors:\n    match: %s\n"},
		{"colors.selected", "ui:\n  colors:\n    selected: %s\n"},
		{"picker.max_rows", "ui:\n  picker:\n    max_rows: %s\n"},
		{"picker.layout", "ui:\n  picker:\n    layout: %s\n"},
		{"picker.prompt", "ui:\n  picker:\n    prompt: %s\n"},
		{"picker.cursor", "ui:\n  picker:\n    cursor: %s\n"},
		{"picker.marker", "ui:\n  picker:\n    marker: %s\n"},
	}
	for _, l := range leaves {
		for _, v := range []string{`""`, `''`, "null", "~", ""} {
			u, warns := uiOf(t, strings.Replace(l.body, "%s", v, 1))
			if len(warns) != 0 || !reflect.DeepEqual(u, DefaultUI()) {
				t.Errorf("ui.%s: %s: ui = %+v, warnings = %v; want the defaults and no warning", l.path, v, u, warns)
			}
		}
	}
	// A sibling that is set still applies next to an empty one.
	u, warns := uiOf(t, "ui:\n  theme: \"\"\n  symbols: ascii\n  picker:\n    max_rows: \"\"\n    layout: fullscreen\n")
	if len(warns) != 0 || u.Theme != ThemeDefault || u.Symbols != "ascii" || u.Picker.MaxRows != 10 || u.Picker.Layout != "fullscreen" {
		t.Errorf("mixed: %+v, warnings %v", u, warns)
	}
	// A wrong value still warns: only empty is exempt.
	if _, warns := uiOf(t, "ui:\n  theme: neon\n"); len(warns) != 1 {
		t.Errorf("a wrong theme gave %v warnings", warns)
	}
}

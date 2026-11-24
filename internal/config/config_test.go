package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"my-workspace/internal/diag"
)

// load writes content (when not nil) as config.yaml in a fresh dir and loads it.
func load(t *testing.T, content *string) (dir string, cfg Config, warns []diag.Warning, err error) {
	t.Helper()
	dir = t.TempDir()
	if content != nil {
		if werr := os.WriteFile(filepath.Join(dir, FileName), []byte(*content), 0o600); werr != nil {
			t.Fatal(werr)
		}
	}
	cfg, warns, err = Load(dir)
	return dir, cfg, warns, err
}

func str(s string) *string { return &s }

func mustBroken(t *testing.T, err error) *BrokenError {
	t.Helper()
	var b *BrokenError
	if !errors.As(err, &b) {
		t.Fatalf("err = %v (%T), want *BrokenError", err, err)
	}
	return b
}

func TestLoadEmptyAndMissing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content *string
	}{
		{"missing", nil},
		{"empty", str("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, cfg, warns, err := load(t, tc.content)
			if err != nil || len(warns) != 0 {
				t.Fatalf("err = %v, warnings = %v", err, warns)
			}
			if !reflect.DeepEqual(cfg, Default()) {
				t.Fatalf("cfg = %+v, want Default()", cfg)
			}
			ents, _ := os.ReadDir(dir)
			want := 0
			if tc.content != nil {
				want = 1
			}
			if len(ents) != want {
				t.Fatalf("Load changed the directory: %d entries, want %d", len(ents), want)
			}
		})
	}
}

func TestSchemaPolicy(t *testing.T) {
	t.Run("newer", func(t *testing.T) {
		_, _, _, err := load(t, str("schema: 2\n"))
		b := mustBroken(t, err)
		if !strings.Contains(b.Msg, "newer than this my-workspace supports") || b.Line != 1 {
			t.Fatalf("broken = %+v", b)
		}
	})
	t.Run("not a number", func(t *testing.T) {
		_, _, _, err := load(t, str("schema: \"x\"\n"))
		mustBroken(t, err)
	})
	t.Run("below one", func(t *testing.T) {
		_, _, _, err := load(t, str("schema: 0\n"))
		mustBroken(t, err)
	})
	t.Run("missing reads as 1 with one warning", func(t *testing.T) {
		_, cfg, warns, err := load(t, str("core:\n  entry_name: ws\n"))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Schema != 1 || cfg.Core.EntryName != "ws" {
			t.Fatalf("cfg = %+v", cfg)
		}
		if len(warns) != 1 || warns[0].Path != "schema" || warns[0].Source != FileName {
			t.Fatalf("warnings = %+v", warns)
		}
	})
	t.Run("one is clean", func(t *testing.T) {
		_, cfg, warns, err := load(t, str("schema: 1\n"))
		if err != nil || len(warns) != 0 || cfg.Schema != 1 {
			t.Fatalf("cfg %+v warns %v err %v", cfg, warns, err)
		}
	})
}

func TestBrokenTypes(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		line       int
	}{
		{"bad bool", "schema: 1\naddons:\n  example:\n    enabled: maybe\n", 4},
		{"bad duration", "schema: 1\ncore:\n  addon_timeout: soon\n", 3},
		{"negative duration", "schema: 1\ncore:\n  addon_timeout: -1s\n", 3},
		{"duplicate key", "schema: 1\ncore:\n  entry_name: a\ncore:\n  entry_name: b\n", 4},
		{"top level not a mapping", "- a\n- b\n", 1},
		{"syntax", "schema: 1\naddons: [\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := load(t, str(tc.yaml))
			b := mustBroken(t, err)
			if b.Line <= 0 || (tc.line != 0 && b.Line != tc.line) {
				t.Fatalf("line = %d, want %d (broken %+v)", b.Line, tc.line, b)
			}
			if b.File != FileName || !strings.HasPrefix(b.Error(), "config.yaml line ") {
				t.Fatalf("Error() = %q", b.Error())
			}
		})
	}
}

func TestUnknownKeys(t *testing.T) {
	yaml := "schema: 1\n" + // 1
		"core:\n" + // 2
		"  entry_name: mw\n" + // 3
		"addons:\n" + // 4
		"  example:\n" + // 5
		"    enabled: true\n" + // 6
		"    commands: {go: bm}\n" + // 7
		"    colour: red\n" // 8
	_, cfg, warns, err := load(t, &yaml)
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 {
		t.Fatalf("warnings = %+v, want exactly one", warns)
	}
	w := warns[0]
	if w.Source != "config.yaml" || w.Path != "addons.example.colour" || w.Line != 8 || !strings.Contains(w.Msg, "unknown key") {
		t.Fatalf("warning = %+v", w)
	}
	if !cfg.Addons["example"].Enabled || cfg.Addons["example"].Commands["go"] != "bm" {
		t.Fatalf("known keys lost: %+v", cfg)
	}

	t.Run("other levels", func(t *testing.T) {
		_, _, warns, err := load(t, str("schema: 1\nfoo: 1\ncore:\n  nope: 2\n"))
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, w := range warns {
			paths = append(paths, w.Path)
		}
		if !reflect.DeepEqual(paths, []string{"foo", "core.nope"}) {
			t.Fatalf("paths = %v", paths)
		}
	})
	t.Run("wraps is reserved", func(t *testing.T) {
		_, _, warns, err := load(t, str("schema: 1\naddons:\n  example:\n    enabled: true\n    wraps: [rbt]\n"))
		if err != nil {
			t.Fatal(err)
		}
		if len(warns) != 1 || warns[0].Path != "addons.example.wraps" || !strings.Contains(warns[0].Msg, "Phase 4") || warns[0].Line != 5 {
			t.Fatalf("warnings = %+v", warns)
		}
	})
}

func TestAddonNameRule(t *testing.T) {
	long := strings.Repeat("a", 33)
	yaml := "schema: 1\naddons:\n" +
		"  Example: {enabled: true}\n" +
		"  example: {enabled: true}\n" +
		"  my_tool: {enabled: true}\n" +
		"  config: {enabled: true}\n" +
		"  " + long + ": {enabled: true}\n" +
		"  my-tool: {enabled: true}\n"
	_, cfg, warns, err := load(t, &yaml)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for name := range cfg.Addons {
		got = append(got, name)
	}
	if len(got) != 2 || !cfg.Addons["example"].Enabled || !cfg.Addons["my-tool"].Enabled {
		t.Fatalf("add-ons kept = %v, want example and my-tool", got)
	}
	want := map[string]bool{"addons.Example": true, "addons.my_tool": true, "addons.config": true, "addons." + long: true}
	if len(warns) != len(want) {
		t.Fatalf("warnings = %+v", warns)
	}
	for _, w := range warns {
		if !want[w.Path] || w.Line == 0 {
			t.Fatalf("unexpected warning %+v", w)
		}
	}
}

func TestWarningsNoValues(t *testing.T) {
	const secret = "s3cr3t"
	for name, yaml := range map[string]string{
		"unknown key":   "schema: 1\ncolour: " + secret + "\n",
		"wraps":         "schema: 1\naddons:\n  example:\n    wraps: " + secret + "\n",
		"bad bool":      "schema: 1\naddons:\n  example:\n    enabled: " + secret + "\n",
		"bad duration":  "schema: 1\ncore:\n  addon_timeout: " + secret + "\n",
		"bad schema":    "schema: " + secret + "\n",
		"bad name":      "schema: 1\naddons:\n  Bad_Name:\n    enabled: " + secret + "\n",
		"nested object": "schema: 1\ncore: " + secret + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, warns, err := load(t, &yaml)
			var texts []string
			for _, w := range warns {
				texts = append(texts, w.String())
			}
			if err != nil {
				texts = append(texts, err.Error())
			}
			if len(texts) == 0 {
				t.Fatal("expected a warning or error")
			}
			for _, text := range texts {
				if strings.Contains(text, secret) {
					t.Fatalf("output leaks a config value: %q", text)
				}
			}
		})
	}
}

func TestStarterYAML(t *testing.T) {
	if !strings.Contains("\n"+StarterYAML, "\nschema: 1\n") {
		t.Fatalf("StarterYAML lacks the line \"schema: 1\":\n%s", StarterYAML)
	}
	_, cfg, warns, err := load(t, str(StarterYAML))
	if err != nil || len(warns) != 0 {
		t.Fatalf("err = %v, warnings = %+v", err, warns)
	}
	if cfg.Core.EntryName != "mw" || cfg.Core.AddonTimeout != 2*time.Second || cfg.Schema != 1 || len(cfg.Addons) != 0 {
		t.Fatalf("cfg = %+v", cfg)
	}
	// The ui block is there with empty values, and empty means the default.
	if !reflect.DeepEqual(cfg.UI, DefaultUI()) {
		t.Fatalf("UI = %+v, want DefaultUI() %+v", cfg.UI, DefaultUI())
	}
	for _, key := range []string{"\nui:\n", "  theme: \"\"\n", "  symbols: \"\"\n", "    accent: \"\"\n", "    match: \"\"\n",
		"    selected: \"\"\n", "    max_rows: \"\"\n", "    layout: \"\"\n", "    prompt: \"\"\n", "    cursor: \"\"\n", "    marker: \"\"\n"} {
		if !strings.Contains(StarterYAML, key) {
			t.Errorf("StarterYAML lacks %q", key)
		}
	}
}

func TestCoreTimeout(t *testing.T) {
	for _, tc := range []struct {
		in, want time.Duration
	}{
		{5 * time.Second, 5 * time.Second},
		{0, 2 * time.Second},
		{-time.Second, 2 * time.Second},
	} {
		if got := (Core{AddonTimeout: tc.in}).Timeout(); got != tc.want {
			t.Errorf("Core{%s}.Timeout() = %s, want %s", tc.in, got, tc.want)
		}
	}
}

// TestSettingsKnownKey: settings is a known add-on key whose contents are never
// walked (D-22), so nested unknown keys produce no core warning and the values
// arrive as written.
func TestSettingsKnownKey(t *testing.T) {
	yaml := "schema: 1\n" +
		"addons:\n" +
		"  example:\n" +
		"    enabled: true\n" +
		"    settings:\n" +
		"      label: hi\n" +
		"      colour: red\n" +
		"      nested: {deep: {deeper: 1}}\n"
	_, cfg, warns, err := load(t, &yaml)
	if err != nil || len(warns) != 0 {
		t.Fatalf("err = %v, warnings = %v", err, warns)
	}
	got := cfg.Addons["example"].Settings
	want := map[string]any{
		"label":  "hi",
		"colour": "red",
		"nested": map[string]any{"deep": map[string]any{"deeper": 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Settings = %#v, want %#v", got, want)
	}
}

// TestSettingsNormalised: a nested mapping with a non-string key (the YAML decoder
// yields map[any]any for it) reaches the add-on as map[string]any, with one
// warning that carries the settings key's path and line and no value.
func TestSettingsNormalised(t *testing.T) {
	t.Run("nested integer key", func(t *testing.T) {
		yaml := "schema: 1\n" + // 1
			"addons:\n" + // 2
			"  example:\n" + // 3
			"    enabled: true\n" + // 4
			"    settings:\n" + // 5
			"      nested: {1: a}\n"
		_, cfg, warns, err := load(t, &yaml)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"nested": map[string]any{"1": "a"}}
		if got := cfg.Addons["example"].Settings; !reflect.DeepEqual(got, want) {
			t.Fatalf("Settings = %#v, want %#v", got, want)
		}
		if len(warns) != 1 {
			t.Fatalf("warnings = %+v, want exactly one", warns)
		}
		w := warns[0]
		if w.Path != "addons.example.settings" || w.Line != 5 || w.Source != FileName {
			t.Errorf("warning = %+v, want path addons.example.settings line 5", w)
		}
		// The whole text is fixed: no key and no value can be in it.
		if w.Msg != "non-string key converted to a string" {
			t.Errorf("Msg = %q", w.Msg)
		}
		if _, err := json.Marshal(cfg.Addons["example"].Settings); err != nil {
			t.Errorf("normalised settings do not marshal: %v", err)
		}
	})
	t.Run("inside a list and for a disabled add-on", func(t *testing.T) {
		yaml := "schema: 1\n" +
			"addons:\n" +
			"  example:\n" +
			"    settings:\n" +
			"      items: [{2: x}, {y: z}]\n"
		_, cfg, warns, err := load(t, &yaml)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"items": []any{map[string]any{"2": "x"}, map[string]any{"y": "z"}}}
		if got := cfg.Addons["example"].Settings; !reflect.DeepEqual(got, want) {
			t.Fatalf("Settings = %#v, want %#v", got, want)
		}
		if len(warns) != 1 || warns[0].Line != 4 {
			t.Fatalf("warnings = %+v, want one at line 4", warns)
		}
	})
	t.Run("values never appear in the warning", func(t *testing.T) {
		const secret = "s3cr3t-value"
		yaml := "schema: 1\naddons:\n  example:\n    settings: {nested: {7: " + secret + "}}\n"
		_, _, warns, err := load(t, &yaml)
		if err != nil || len(warns) != 1 {
			t.Fatalf("err = %v, warnings = %+v", err, warns)
		}
		if strings.Contains(warns[0].String(), secret) {
			t.Fatalf("warning leaks a settings value: %q", warns[0].String())
		}
	})
	t.Run("string keys need no conversion and no warning", func(t *testing.T) {
		yaml := "schema: 1\naddons:\n  example:\n    settings: {top: 1, nested: {a: [1, 2]}}\n"
		_, cfg, warns, err := load(t, &yaml)
		if err != nil || len(warns) != 0 {
			t.Fatalf("err = %v, warnings = %v", err, warns)
		}
		if len(cfg.Addons["example"].Settings) != 2 {
			t.Fatalf("Settings = %#v", cfg.Addons["example"].Settings)
		}
	})
}

// TestSettingsTooLarge: settings whose JSON exceeds SettingsLimit are dropped with
// a warning (the add-on then receives {}); settings at the limit pass.
func TestSettingsTooLarge(t *testing.T) {
	yamlWith := func(n int) string {
		return "schema: 1\naddons:\n  example:\n    enabled: true\n    settings: {blob: " + strings.Repeat("x", n) + "}\n"
	}
	// {"blob":"<n x>"} is n+11 bytes of JSON.
	const overhead = len(`{"blob":""}`)
	t.Run("over the limit", func(t *testing.T) {
		yaml := yamlWith(SettingsLimit - overhead + 1)
		_, cfg, warns, err := load(t, &yaml)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Addons["example"].Settings != nil {
			t.Errorf("Settings kept: %d keys", len(cfg.Addons["example"].Settings))
		}
		if !cfg.Addons["example"].Enabled {
			t.Error("dropping the settings must not disable the add-on")
		}
		if len(warns) != 1 {
			t.Fatalf("warnings = %+v, want exactly one", warns)
		}
		w := warns[0]
		if w.Path != "addons.example.settings" || w.Line != 5 || !strings.Contains(w.Msg, "larger than 64 KiB, not passed") {
			t.Errorf("warning = %+v", w)
		}
		if strings.Contains(w.String(), "xxxx") {
			t.Errorf("warning leaks the value")
		}
	})
	t.Run("exactly at the limit", func(t *testing.T) {
		yaml := yamlWith(SettingsLimit - overhead)
		_, cfg, warns, err := load(t, &yaml)
		if err != nil || len(warns) != 0 {
			t.Fatalf("err = %v, warnings = %v", err, warns)
		}
		if cfg.Addons["example"].Settings == nil {
			t.Error("settings at the limit were dropped")
		}
	})
}

// TestSettingsNotRepresentable: a value JSON cannot encode (YAML .inf) is dropped
// with a warning instead of reaching the snapshot or the add-on environment.
func TestSettingsNotRepresentable(t *testing.T) {
	yaml := "schema: 1\naddons:\n  example:\n    settings: {ratio: .inf}\n"
	_, cfg, warns, err := load(t, &yaml)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addons["example"].Settings != nil {
		t.Errorf("Settings = %#v, want nil", cfg.Addons["example"].Settings)
	}
	if len(warns) != 1 || warns[0].Path != "addons.example.settings" || warns[0].Line != 4 ||
		!strings.Contains(warns[0].Msg, "cannot be represented as JSON, not passed") {
		t.Fatalf("warnings = %+v", warns)
	}
}

// TestSettingsSnapshotRoundTrip: the last-good snapshot is JSON, so loaded
// settings must come back from json.Marshal then json.Unmarshal equal, and must
// encode to the same bytes the add-on would have received from the live config.
func TestSettingsSnapshotRoundTrip(t *testing.T) {
	yaml := "schema: 1\naddons:\n  example:\n    enabled: true\n    settings:\n" +
		"      label: hi\n      on: true\n      ratio: 1.5\n      count: 3\n" +
		"      list: [a, b]\n      nested: {k: v, odd: {7: s}}\n"
	_, cfg, _, err := load(t, &yaml)
	if err != nil {
		t.Fatal(err)
	}
	live, err := json.Marshal(cfg.Addons["example"].Settings)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var back Config
	if err := json.Unmarshal(snap, &back); err != nil {
		t.Fatal(err)
	}
	replayed, err := json.Marshal(back.Addons["example"].Settings)
	if err != nil {
		t.Fatal(err)
	}
	if string(live) != string(replayed) {
		t.Fatalf("settings changed across the snapshot:\n live     %s\n replayed %s", live, replayed)
	}
	var a, b any
	_ = json.Unmarshal(live, &a)
	if err := json.Unmarshal(replayed, &b); err != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("decoded settings differ: %#v vs %#v", a, b)
	}
}

// IN-07: config.yaml is read through the same guard as every other user file: a
// size cap, a regular file owned by the user, and no hang on a FIFO. A symlink
// (a dotfiles checkout) still works.
func TestLoadGuardsTheFile(t *testing.T) {
	t.Run("oversized file is refused", func(t *testing.T) {
		dir := t.TempDir()
		big := "schema: 1\n# " + strings.Repeat("x", MaxFileBytes) + "\n"
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(big), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "larger than") {
			t.Errorf("err = %v, want a size refusal", err)
		}
	})
	t.Run("fifo does not hang", func(t *testing.T) {
		dir := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(dir, FileName), 0o600); err != nil {
			t.Skipf("no mkfifo: %v", err)
		}
		done := make(chan error, 1)
		go func() { _, _, err := Load(dir); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Error("Load of a FIFO succeeded")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Load blocked on a FIFO")
		}
	})
	t.Run("symlinked file is followed", func(t *testing.T) {
		dir, target := t.TempDir(), t.TempDir()
		real := filepath.Join(target, "dotfiles-config.yaml")
		if err := os.WriteFile(real, []byte("schema: 1\ncore:\n  entry_name: mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(dir, FileName)); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := Load(dir)
		if err != nil || cfg.Core.EntryName != "mine" {
			t.Errorf("cfg.Core.EntryName = %q, err = %v, want mine", cfg.Core.EntryName, err)
		}
	})
}

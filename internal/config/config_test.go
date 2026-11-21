package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

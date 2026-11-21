package initgen

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func gen(t *testing.T, cfg *string) (script, stderr string) {
	t.Helper()
	home := t.TempDir()
	conf := filepath.Join(home, "conf")
	if err := os.MkdirAll(conf, 0o700); err != nil {
		t.Fatal(err)
	}
	if cfg != nil {
		if err := os.WriteFile(filepath.Join(conf, "config.yaml"), []byte(*cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var errb bytes.Buffer
	out := Generate(Options{
		Shell:    dialect.Bash,
		CorePath: "/opt/mw/bin/my-workspace",
		Getenv:   env(map[string]string{"HOME": home, "MW_CONFIG_DIR": conf}),
		Stderr:   &errb,
	})
	return string(out), errb.String()
}

func TestGenerateDefaultEntry(t *testing.T) {
	script, stderr := gen(t, nil)
	if !strings.Contains(script, "function mw {") || stderr != "" {
		t.Fatalf("script %q stderr %q", script, stderr)
	}
}

func TestGenerateRenamedEntry(t *testing.T) {
	cfg := "schema: 1\ncore:\n  entry_name: ws\n"
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function ws {") || strings.Contains(script, "function mw {") || stderr != "" {
		t.Fatalf("script %q stderr %q", script, stderr)
	}
}

func TestGenerateEmptyConfigIsDefaults(t *testing.T) {
	cfg := ""
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function mw {") || stderr != "" {
		t.Fatalf("script %q stderr %q", script, stderr)
	}
}

// TestGenerateWarnsOnUnknownKeysAndMissingSchema: config problems that are not
// breakage reach stderr, one line each, and init still emits the script.
func TestGenerateWarnsOnUnknownKeysAndMissingSchema(t *testing.T) {
	cfg := "core:\n  colour: red\n"
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function mw {") {
		t.Fatalf("script %q", script)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 2 ||
		lines[0] != "my-workspace: config.yaml: schema: missing; assuming schema 1" ||
		lines[1] != "my-workspace: config.yaml line 2: core.colour: unknown key, ignored" {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestGenerateInvalidEntrySkipsFunctionAndWarnsOnce(t *testing.T) {
	cfg := "schema: 1\ncore:\n  entry_name: 1ws\n"
	script, stderr := gen(t, &cfg)
	if script != "" {
		t.Fatalf("script not empty: %q", script)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "my-workspace: config.yaml: core.entry_name: ") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestGenerateBrokenConfigNoCacheEmitsEntryOnly(t *testing.T) {
	cfg := "core: [\n"
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function mw {") {
		t.Fatalf("script %q", script)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "my-workspace: config.yaml line ") ||
		!strings.Contains(stderr, "no cached init, only the entry function was registered") {
		t.Fatalf("stderr = %q", stderr)
	}
}

// TestGenerateReplaysLastGood: a good generation writes the per-shell snapshot;
// after config.yaml breaks, the same script is replayed with one line-numbered
// warning, ReadLastGood returns the effective config, and the broken run writes
// nothing.
func TestGenerateReplaysLastGood(t *testing.T) {
	home := t.TempDir()
	conf := filepath.Join(home, "conf")
	if err := os.MkdirAll(conf, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(cfg string) (string, string) {
		if err := os.WriteFile(filepath.Join(conf, "config.yaml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		var errb bytes.Buffer
		out := Generate(Options{
			Shell:    dialect.Bash,
			CorePath: "/opt/mw/bin/my-workspace",
			Getenv:   env(map[string]string{"HOME": home, "MW_CONFIG_DIR": conf}),
			Stderr:   &errb,
		})
		return string(out), errb.String()
	}
	good, stderr := run("schema: 1\ncore:\n  entry_name: ws\n")
	if stderr != "" || !strings.Contains(good, "function ws {") {
		t.Fatalf("good run: script %q stderr %q", good, stderr)
	}
	cache := filepath.Join(home, ".cache", "my-workspace")
	lg, path, err := ReadLastGood(cache, dialect.Bash)
	if err != nil {
		t.Fatalf("ReadLastGood: %v", err)
	}
	if lg.Script != good || lg.Config.Core.EntryName != "ws" || path != filepath.Join(cache, "init-last-good-bash.json") {
		t.Fatalf("snapshot = %+v at %s", lg, path)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode: %v, %v", fi, err)
	}
	// Another shell has no snapshot.
	if _, _, err := ReadLastGood(cache, dialect.Fish); err == nil {
		t.Fatal("fish snapshot exists")
	}

	before, _ := os.ReadFile(path)
	replayed, stderr := run("core: [\n")
	if replayed != good {
		t.Fatalf("replayed script %q, want %q", replayed, good)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.Contains(stderr, "config.yaml line ") ||
		!strings.Contains(stderr, "using last good init from "+path) {
		t.Fatalf("stderr = %q", stderr)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("a broken run rewrote the snapshot")
	}
}

func TestReadLastGoodRejectsUnusable(t *testing.T) {
	cache := t.TempDir()
	path := filepath.Join(cache, "init-last-good-bash.json")
	for name, body := range map[string]string{
		"garbage":      "not json",
		"empty script": `{"config":{},"script":""}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReadLastGood(cache, dialect.Bash); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestGenerateNoHomeStillEmitsEntry(t *testing.T) {
	var errb bytes.Buffer
	out := Generate(Options{Shell: dialect.Bash, CorePath: "/c", Getenv: env(nil), Stderr: &errb})
	if !strings.Contains(string(out), "function mw {") {
		t.Fatalf("script %q", out)
	}
	if strings.Count(errb.String(), "\n") != 1 || !strings.Contains(errb.String(), "HOME") {
		t.Fatalf("stderr = %q", errb.String())
	}
}

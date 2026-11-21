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
	cfg := "core:\n  entry_name: ws\n"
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

func TestGenerateInvalidEntrySkipsFunctionAndWarnsOnce(t *testing.T) {
	cfg := "core:\n  entry_name: 1ws\n"
	script, stderr := gen(t, &cfg)
	if script != "" {
		t.Fatalf("script not empty: %q", script)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "my-workspace: config.yaml: core.entry_name: ") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestGenerateBrokenConfigFallsBackToDefaults(t *testing.T) {
	cfg := "core: [\n"
	script, stderr := gen(t, &cfg)
	if !strings.Contains(script, "function mw {") {
		t.Fatalf("script %q", script)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.Contains(stderr, "using built-in defaults") {
		t.Fatalf("stderr = %q", stderr)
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

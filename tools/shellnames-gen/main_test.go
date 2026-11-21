package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fullInput has every one of the 18 lists, each with the names b and a (and a
// duplicate a), surrounded by go test -v noise.
func fullInput() string {
	var b strings.Builder
	b.WriteString("=== RUN   TestDumpShellNames\n")
	for _, l := range lanes {
		for _, s := range shells {
			for _, k := range kinds {
				for _, n := range []string{"b", "a", "a"} {
					b.WriteString("MWNAMES " + l + " " + s + " " + k + " " + n + "\n")
				}
			}
		}
	}
	b.WriteString("--- PASS: TestDumpShellNames (0.10s)\nPASS\n")
	return b.String()
}

func TestRunWritesSortedUniqueLists(t *testing.T) {
	dir := t.TempDir()
	if err := run(strings.NewReader(fullInput()), dir); err != nil {
		t.Fatalf("run: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.txt"))
	if len(files) != 18 {
		t.Fatalf("wrote %d files, want 18", len(files))
	}
	got, err := os.ReadFile(filepath.Join(dir, "min-zsh-builtins.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "a\nb\n" {
		t.Errorf("min-zsh-builtins.txt = %q, want sorted unique %q", got, "a\nb\n")
	}
}

func TestRunRefusesIncompleteInput(t *testing.T) {
	var kept []string
	for _, l := range strings.Split(fullInput(), "\n") {
		if !strings.HasPrefix(l, "MWNAMES latest fish reserved ") {
			kept = append(kept, l)
		}
	}
	dir := t.TempDir()
	err := run(strings.NewReader(strings.Join(kept, "\n")), dir)
	if err == nil || !strings.Contains(err.Error(), "latest-fish-reserved") {
		t.Fatalf("err = %v, want an error naming latest-fish-reserved", err)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(files) != 0 {
		t.Errorf("wrote %v despite incomplete input", files)
	}
}

func TestRunRejectsMalformedLine(t *testing.T) {
	for _, bad := range []string{
		"MWNAMES min bash builtins\n",
		"MWNAMES min bash builtins a b\n",
		"MWNAMES nolane bash builtins a\n",
		"MWNAMES min csh builtins a\n",
		"MWNAMES min bash other a\n",
	} {
		if err := run(strings.NewReader(bad), t.TempDir()); err == nil {
			t.Errorf("run accepted %q", bad)
		}
	}
}

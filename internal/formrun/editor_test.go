package formrun

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ed.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLineArg(t *testing.T) {
	for _, c := range []struct {
		editor string
		line   int
		want   string
	}{
		{"vim", 12, "+12"},
		{"/usr/bin/nvim", 12, "+12"},
		{"nano", 12, "+12"},
		{"emacs", 12, "+12"},
		{"vi", 3, "+3"},
		{"code", 12, ""},
		{"vim", 0, ""},
		{"vim", -4, ""},
	} {
		if got := strings.Join(lineArg(c.editor, c.line), " "); got != c.want {
			t.Errorf("lineArg(%q, %d) = %q, want %q", c.editor, c.line, got, c.want)
		}
	}
}

func TestEditorArgv(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Editor")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	spaced := filepath.Join(dir, "ed")
	if err := os.WriteFile(spaced, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := EditorArgv(spaced); len(got) != 1 || got[0] != spaced {
		t.Errorf("EditorArgv(%q) = %q, want the whole path as one program", spaced, got)
	}
	for in, want := range map[string]string{
		"vim -f":                    "vim|-f",
		"  code --wait  ":           "code|--wait",
		"/nope/My Editor/ed --wait": "/nope/My|Editor/ed|--wait",
		"":                          "",
	} {
		if got := strings.Join(EditorArgv(in), "|"); got != want {
			t.Errorf("EditorArgv(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChooseEditor(t *testing.T) {
	for _, c := range []struct {
		name     string
		env      map[string]string
		fallback string
		want     string
	}{
		{"visual wins", map[string]string{"VISUAL": "vim -f", "EDITOR": "nano"}, "vi", "vim|-f"},
		{"editor when visual is blank", map[string]string{"VISUAL": "  ", "EDITOR": "nano"}, "vi", "nano"},
		{"fallback", nil, "vi", "vi"},
		{"no fallback", nil, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := strings.Join(ChooseEditor(env(c.env), c.fallback), "|"); got != c.want {
				t.Errorf("ChooseEditor = %q, want %q", got, c.want)
			}
		})
	}
}

// TestRunEditor: the program gets its own arguments, then +N, then the file
// last; a shell never sees the setting (the `;` is a plain argument).
func TestRunEditor(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "rec")
	mark := filepath.Join(dir, "MARK")
	sc := writeScript(t, "for a; do printf '%s\\n' \"$a\"; done > '"+rec+"'\n")
	// The editor is named "vim" through a symlink so the line rule applies.
	vim := filepath.Join(t.TempDir(), "vim")
	if err := os.Symlink(sc, vim); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "f.yaml")
	if err := RunEditor([]string{vim, "--flag;", "touch", mark}, file, 7, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the editor setting was run by a shell")
	}
	out, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(out)), strings.Join([]string{"--flag;", "touch", mark, "+7", file}, "\n"); got != want {
		t.Errorf("argv = %q, want %q", got, want)
	}

	// Line 0: the file only, whatever the editor.
	if err := RunEditor([]string{vim}, file, 0, nil); err != nil {
		t.Fatal(err)
	}
	out, _ = os.ReadFile(rec)
	if got := strings.TrimSpace(string(out)); got != file {
		t.Errorf("argv with no line = %q, want just the file", got)
	}
}

func TestRunEditorErrors(t *testing.T) {
	if err := RunEditor(nil, "f", 0, nil); !errors.Is(err, ErrNoEditor) {
		t.Errorf("empty argv: %v, want ErrNoEditor", err)
	}
	sc := writeScript(t, "exit 3\n")
	if err := RunEditor([]string{sc}, "f", 0, nil); err == nil || !strings.Contains(err.Error(), "exited with status 3") {
		t.Errorf("failing editor: %v, want `exited with status 3`", err)
	}
	if err := RunEditor([]string{"/nonexistent/editor"}, "f", 0, nil); err == nil || !strings.Contains(err.Error(), "cannot run editor") {
		t.Errorf("missing editor: %v, want `cannot run editor`", err)
	}
	// SIGTERM to this process while the editor runs: ErrInterrupted.
	sc = writeScript(t, "kill -TERM $PPID\nsleep 0.3\n")
	if err := RunEditor([]string{sc}, "f", 0, nil); !errors.Is(err, ErrInterrupted) {
		t.Errorf("interrupted editor: %v, want ErrInterrupted", err)
	}
}

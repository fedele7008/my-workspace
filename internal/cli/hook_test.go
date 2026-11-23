package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/rchook"
)

// hookHome points HOME and the state dir at a temp dir and clears the variables
// that move rc files, so a hook command can only touch that home.
func hookHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, v := range []string{"ZDOTDIR", "XDG_CONFIG_HOME", "MW_SHELL", "MW_STATE_DIR"} {
		t.Setenv(v, "")
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("SHELL", "")
	return home
}

func runHookCmd(t *testing.T, args ...string) (rc int, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	rc = Run(append([]string{"hook"}, args...), &out, &errb)
	if out.Len() != 0 {
		t.Errorf("hook wrote to stdout: %q", out.String())
	}
	return rc, errb.String()
}

func TestHookNeedsAShell(t *testing.T) {
	hookHome(t)
	rc, stderr := runHookCmd(t, "install")
	if rc != 2 || !strings.Contains(stderr, "name the shell: hook install bash|zsh|fish") {
		t.Errorf("rc = %d, stderr:\n%s", rc, stderr)
	}
	if rc, _ := runHookCmd(t, "install", "tcsh"); rc != 2 {
		t.Errorf("unknown shell: rc = %d, want 2", rc)
	}
	if rc, _ := runHookCmd(t); rc != 2 {
		t.Errorf("no subcommand: rc = %d, want 2", rc)
	}
}

func TestHookShellFromEnvironment(t *testing.T) {
	home := hookHome(t)
	t.Setenv("SHELL", "/usr/bin/zsh")
	if rc, stderr := runHookCmd(t, "install", "--yes"); rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); err != nil {
		t.Errorf("$SHELL=zsh did not write .zshrc: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".bashrc")); err == nil {
		t.Errorf(".bashrc was written for $SHELL=zsh")
	}
	t.Setenv("MW_SHELL", "fish")
	if rc, stderr := runHookCmd(t, "install", "--yes"); rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "fish", "config.fish")); err != nil {
		t.Errorf("MW_SHELL=fish (wins over $SHELL) did not write config.fish: %v", err)
	}
}

// TestHookCommand drives install, the no-terminal refusals and remove through the
// command with the terminal seam answering as the test says.
func TestHookCommand(t *testing.T) {
	home := hookHome(t)
	rc := filepath.Join(home, ".bashrc")
	const orig = "export A=1\n"
	if err := os.WriteFile(rc, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		b, err := os.ReadFile(rc)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// No terminal, no --yes: the preview, exit 75, nothing written.
	if code, stderr := runHookCmd(t, "install", "bash"); code != 75 ||
		!strings.Contains(stderr, "+ "+rchook.BeginMarker) || !strings.Contains(stderr, "run again with --yes") {
		t.Errorf("no terminal: rc = %d\n%s", code, stderr)
	}
	if read() != orig {
		t.Fatalf("the file changed without --yes or a terminal")
	}

	// A terminal that says no: exit 1, nothing written.
	confirmApply = func(string) (bool, bool) { return false, true }
	t.Cleanup(func() { confirmApply = func(string) (bool, bool) { return false, false } })
	if code, stderr := runHookCmd(t, "install", "bash"); code != 1 || !strings.Contains(stderr, "nothing was changed") {
		t.Errorf("declined: rc = %d\n%s", code, stderr)
	}
	if read() != orig {
		t.Fatalf("the file changed after n")
	}

	// A terminal that says yes: applied, backed up.
	asked := ""
	confirmApply = func(p string) (bool, bool) { asked = p; return true, true }
	code, stderr := runHookCmd(t, "install", "bash")
	if code != 0 || !strings.Contains(stderr, "hook: installed in "+rc) || !strings.Contains(stderr, "hook: backup in ") {
		t.Fatalf("confirmed: rc = %d\n%s", code, stderr)
	}
	if asked != "Apply these changes? [y/N] " {
		t.Errorf("prompt = %q", asked)
	}
	if !strings.HasPrefix(read(), orig+"\n"+rchook.BeginMarker+"\n") {
		t.Errorf("rc = %q", read())
	}

	// Nothing to change: no question at all.
	confirmApply = func(string) (bool, bool) { t.Error("asked although nothing changes"); return false, true }
	if code, stderr := runHookCmd(t, "install", "bash"); code != 0 || !strings.Contains(stderr, "already up to date") {
		t.Errorf("again: rc = %d\n%s", code, stderr)
	}

	// Remove restores the original.
	if code, stderr := runHookCmd(t, "remove", "bash", "--yes"); code != 0 || !strings.Contains(stderr, "hook: removed from "+rc) {
		t.Errorf("remove: rc = %d\n%s", code, stderr)
	}
	if read() != orig {
		t.Errorf("after remove: %q, want %q", read(), orig)
	}
}

// TestHookRefusesBeforeWriting: with two shells named, one damaged rc file stops
// both (every plan is computed before anything is written).
func TestHookRefusesBeforeWriting(t *testing.T) {
	home := hookHome(t)
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(rchook.BeginMarker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stderr := runHookCmd(t, "install", "bash", "zsh", "--yes")
	if code != 1 || !strings.Contains(stderr, "unterminated my-workspace block in "+filepath.Join(home, ".zshrc")) {
		t.Errorf("rc = %d\n%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".bashrc")); err == nil {
		t.Errorf(".bashrc was written although .zshrc was refused")
	}
}

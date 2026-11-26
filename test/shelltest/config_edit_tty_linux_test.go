//go:build linux

package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// editorScript writes an executable sh editor into the home and returns its
// path. The script gets the file to edit as its last argument.
func editorScript(t *testing.T, h *Home, name, body string) string {
	t.Helper()
	rel := "bin/" + name
	h.WriteFile(rel, "#!/bin/sh\n"+body)
	if err := os.Chmod(h.Path(rel), 0o755); err != nil {
		t.Fatal(err)
	}
	return h.Path(rel)
}

// editBackups lists the backup session folders under the home's state dir.
func editBackups(t *testing.T, h *Home) []string {
	t.Helper()
	ents, err := os.ReadDir(h.Path(".local/state/my-workspace/backups"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

const editStart = "schema: 1\ncore:\n  entry_name: mw\n"

// TestConfigEditTTY (FB-08, D-15, D-16): `config edit` on a real terminal opens
// config.yaml in $EDITOR, checks it afterwards and, for a broken edit, lets the
// user choose.
func TestConfigEditTTY(t *testing.T) {
	RequireContainer(t)

	t.Run("saved", func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig(editStart)
		ed := editorScript(t, h, "append", "for f; do :; done\nprintf '# edited\\n' >> \"$f\"\n")
		code, tr := ptyRun(t, h, []string{"EDITOR=" + ed}, []string{"config", "edit"}, nil)
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, tr)
		}
		got, err := os.ReadFile(h.Path(".config/my-workspace/config.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(string(got), "# edited\n") {
			t.Errorf("config.yaml = %q, want it to end with the edit", got)
		}
		if !strings.Contains(tr, "checked: ok") {
			t.Errorf("transcript lacks `checked: ok`:\n%s", tr)
		}
	})

	t.Run("unchanged", func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig(editStart)
		code, tr := ptyRun(t, h, []string{"EDITOR=true"}, []string{"config", "edit"}, nil)
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, tr)
		}
		if !strings.Contains(tr, "no changes") {
			t.Errorf("transcript lacks `no changes`:\n%s", tr)
		}
		if b := editBackups(t, h); len(b) != 0 {
			t.Errorf("backup folders left behind: %v", b)
		}
	})

	t.Run("broken-restore", func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig(editStart)
		ed := editorScript(t, h, "break", "for f; do :; done\nprintf 'schema: [\\n' > \"$f\"\n")
		code, tr := ptyRun(t, h, []string{"EDITOR=" + ed}, []string{"config", "edit"}, []Key{
			{WaitFor: "[e]dit again", Send: "r\r"},
		})
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, tr)
		}
		got, err := os.ReadFile(filepath.Join(h.Dir, ".config/my-workspace/config.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		// Restore puts back the file as the editor opened it: the original with the
		// missing known keys added blank, each with its comment (D-32).
		if !strings.HasPrefix(string(got), editStart) || !strings.Contains(string(got), "\n  theme: \"\" # colour theme") {
			t.Errorf("config.yaml = %q, want the original %q with the known keys filled", got, editStart)
		}
		if !strings.Contains(tr, "restored config.yaml from") {
			t.Errorf("transcript lacks the restore message:\n%s", tr)
		}
	})

	// FB-08 D-15, D-16 (add-on target): `config edit repo --file profiles` opens
	// repo.yaml, the repo add-on checks it, names the line of the mistake and the
	// user restores the backup.
	t.Run("repo-profiles-broken", func(t *testing.T) {
		h := passwordHome(t)
		repoYAML := h.Path(".config/my-workspace/repo.yaml")
		original, err := os.ReadFile(repoYAML)
		if err != nil {
			t.Fatal(err)
		}
		ed := editorScript(t, h, "break-profiles", "for f; do :; done\nprintf 'profiles: [\\n' > \"$f\"\n")
		code, tr := ptyRun(t, h, []string{"EDITOR=" + ed}, []string{"config", "edit", "repo", "--file", "profiles"}, []Key{
			{WaitFor: "repo.yaml line"},
			{WaitFor: "[e]dit again", Send: "r\r"},
		})
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, tr)
		}
		got, err := os.ReadFile(repoYAML)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(original) {
			t.Errorf("repo.yaml = %q, want the original %q", got, original)
		}
		if !strings.Contains(tr, "restored repo.yaml from") {
			t.Errorf("transcript lacks the restore message:\n%s", tr)
		}
	})

	// FB-08 D-15: with two files to choose from `config edit repo` opens the core
	// picker with the settings block first; Enter takes it and opens config.yaml at
	// the line of addons.repo.settings (the editor is named vi, a name that takes
	// +N).
	t.Run("which-file", func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig("schema: 1\naddons:\n  repo:\n    enabled: true\n    settings:\n      quiet_jump: false\n")
		log := h.Path("editor-args")
		ed := editorScript(t, h, "vi", "printf '%s\\n' \"$@\" > '"+log+"'\n")
		code, tr := ptyRun(t, h, []string{"EDITOR=" + ed}, []string{"config", "edit", "repo"}, []Key{
			{WaitFor: "2/2", Send: "\r"},
		})
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, tr)
		}
		got, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if want := "+5\n" + h.Path(".config/my-workspace/config.yaml") + "\n"; string(got) != want {
			t.Errorf("editor arguments = %q, want %q\n%s", got, want, tr)
		}
		for _, want := range []string{"which file of add-on repo?", "settings in config.yaml (addons.repo.settings)", "repo profiles (repo.yaml)"} {
			if !strings.Contains(tr, want) {
				t.Errorf("transcript lacks %q:\n%s", want, tr)
			}
		}
	})

	// Esc in the picker edits nothing: exit 1, "no file chosen", the editor never runs.
	t.Run("which-file-cancel", func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig("schema: 1\naddons:\n  repo:\n    enabled: true\n    settings:\n      quiet_jump: false\n")
		log := h.Path("editor-args")
		ed := editorScript(t, h, "vi", "printf '%s\\n' \"$@\" > '"+log+"'\n")
		code, tr := ptyRun(t, h, []string{"EDITOR=" + ed}, []string{"config", "edit", "repo"}, []Key{
			{WaitFor: "2/2", Send: "\x1b"},
		})
		if code != 1 {
			t.Fatalf("rc = %d, want 1\n%s", code, tr)
		}
		if !strings.Contains(tr, "no file chosen") {
			t.Errorf("transcript lacks %q:\n%s", "no file chosen", tr)
		}
		if _, err := os.Stat(log); !os.IsNotExist(err) {
			t.Errorf("the editor ran: err = %v", err)
		}
	})
}

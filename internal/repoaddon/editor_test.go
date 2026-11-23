package repoaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// editorEnv returns a getenv that reads from the given map only.
func editorEnv(env map[string]string) func(string) string {
	return func(k string) string { return env[k] }
}

// script writes an executable-by-sh editor script under a temp dir and returns
// its path. The script gets the file to edit as its last argument.
func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ed.sh")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// recordTo is a script prologue that saves the edited file's path to rec.
func recordTo(rec string) string {
	return "for f; do :; done\nprintf '%s' \"$f\" > '" + rec + "'\n"
}

func TestEditProfileValid(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "path")
	sc := script(t, recordTo(rec)+
		"sed 's/^version:.*/version: \"7.20\"/' \"$f\" > \"$f.new\" && cat \"$f.new\" > \"$f\" && rm \"$f.new\"\n")
	// VISUAL wins over EDITOR.
	env := editorEnv(map[string]string{"VISUAL": "sh " + sc, "EDITOR": "false"})
	got, changed, err := editProfile(fullProfile(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || got.Version != "7.20" {
		t.Errorf("changed = %v, version = %q, want true and 7.20", changed, got.Version)
	}
	want := fullProfile()
	want.Version = "7.20"
	if got != want {
		t.Errorf("profile = %+v, want %+v", got, want)
	}
	path, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(string(path))); !os.IsNotExist(err) {
		t.Errorf("temporary directory %s still exists (stat err %v)", filepath.Dir(string(path)), err)
	}
}

// An entry whose remote is empty is accepted (D-02): the checkout was never pushed.
func TestEditProfileEmptyRemote(t *testing.T) {
	sc := script(t, "for f; do :; done\nsed 's/^remote:.*/remote: \"\"/' \"$f\" > \"$f.new\" && cat \"$f.new\" > \"$f\" && rm \"$f.new\"\n")
	got, changed, err := editProfile(fullProfile(), editorEnv(map[string]string{"VISUAL": "sh " + sc}), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := fullProfile()
	want.Remote = ""
	if !changed || got != want {
		t.Errorf("got %+v changed %v, want %+v and changed", got, changed, want)
	}
}

func TestEditProfileEditorOnly(t *testing.T) {
	sc := script(t, "exit 0\n")
	got, changed, err := editProfile(fullProfile(), editorEnv(map[string]string{"EDITOR": "sh " + sc}), nil)
	if err != nil || changed || got != fullProfile() {
		t.Errorf("EDITOR fallback: got %+v changed %v err %v", got, changed, err)
	}
}

func TestEditProfileUnchanged(t *testing.T) {
	sc := script(t, "exit 0\n")
	_, changed, err := editProfile(fullProfile(), editorEnv(map[string]string{"VISUAL": "sh " + sc}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Error("an editor that changed nothing reported changed = true")
	}
}

func TestEditProfileInvalid(t *testing.T) {
	for _, c := range []struct{ name, content, want string }{
		{"reserved alias", "alias: ls\nproject: prod\nremote: x\nref: r\nref_type: branch\n", "reserved"},
		{"bad ref type", "alias: a\nproject: prod\nremote: x\nref: r\nref_type: svn\n", "ref_type"},
		{"not yaml", "alias: [unclosed\n", "yaml"},
		{"unknown key", "alias: a\nproject: prod\nremote: x\nref: r\nref_type: branch\nversoin: 7\n", "versoin"},
		{"empty project", "alias: a\nproject: \"\"\nremote: x\nref: r\nref_type: branch\n", "project"},
		{"empty ref", "alias: a\nproject: prod\nremote: x\nref: \"\"\nref_type: branch\n", "ref"},
		{"control character in remote", "alias: a\nproject: prod\nremote: \"a\\u001bb\"\nref: r\nref_type: branch\n", "remote"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "content")
			if err := os.WriteFile(src, []byte(c.content), 0o644); err != nil {
				t.Fatal(err)
			}
			sc := script(t, "for f; do :; done\ncat '"+src+"' > \"$f\"\n")
			_, changed, err := editProfile(fullProfile(), editorEnv(map[string]string{"VISUAL": "sh " + sc}), nil)
			if err == nil {
				t.Fatal("invalid content was accepted")
			}
			if changed {
				t.Error("changed = true on an error")
			}
			if !strings.Contains(strings.ToLower(err.Error()), c.want) {
				t.Errorf("error %q does not mention %q", err, c.want)
			}
		})
	}
}

func TestEditProfileEditorFails(t *testing.T) {
	sc := script(t, "for f; do :; done\necho 'version: 9' > \"$f\"\nexit 3\n")
	_, changed, err := editProfile(fullProfile(), editorEnv(map[string]string{"VISUAL": "sh " + sc}), nil)
	if err == nil || !strings.Contains(err.Error(), "status 3") {
		t.Fatalf("err = %v, want one with `status 3`", err)
	}
	if changed {
		t.Error("changed = true after a failing editor")
	}
}

func TestEditProfileNoEditor(t *testing.T) {
	_, _, err := editProfile(fullProfile(), editorEnv(nil), nil)
	if err == nil || !strings.Contains(err.Error(), "VISUAL") || !strings.Contains(err.Error(), "EDITOR") {
		t.Fatalf("err = %v, want one naming both variables", err)
	}
}

func TestEditProfileArgv(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "rec")
	mark := filepath.Join(dir, "MARK")
	sc := script(t, "{ printf 'argc=%s\\n' \"$#\"; for a; do printf 'arg=%s\\n' \"$a\"; done\n"+
		"for f; do :; done\nls -ld \"$(dirname \"$f\")\" \"$f\"; } > '"+rec+"'\n")
	// The editor value is split on whitespace and run without a shell: the `;`
	// and what follows are plain arguments, so MARK is never created.
	env := editorEnv(map[string]string{"VISUAL": "sh " + sc + " --flag; touch " + mark})
	if _, _, err := editProfile(fullProfile(), env, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the editor value was parsed by a shell")
	}
	out, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 7 || lines[0] != "argc=4" || lines[1] != "arg=--flag;" || lines[2] != "arg=touch" || lines[3] != "arg="+mark {
		t.Fatalf("argv = %q", lines)
	}
	if !strings.HasSuffix(lines[4], "/profile.yaml") {
		t.Errorf("edited file = %q, want profile.yaml", lines[4])
	}
	if !strings.HasPrefix(lines[5], "drwx------") {
		t.Errorf("temp directory mode: %q", lines[5])
	}
	if !strings.HasPrefix(lines[6], "-rw-------") {
		t.Errorf("temp file mode: %q", lines[6])
	}
}

func TestEditProfileMasksPassword(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "seen")
	sc := script(t, "for f; do :; done\ncat \"$f\" > '"+rec+"'\n")
	p := fullProfile()
	p.Remote = "https://dev:s3cr3t@example.com/team/prod.git"
	got, changed, err := editProfile(p, editorEnv(map[string]string{"VISUAL": "sh " + sc}), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen, _ := os.ReadFile(rec)
	if strings.Contains(string(seen), "s3cr3t") || !strings.Contains(string(seen), "dev:***@") {
		t.Errorf("the editor buffer shows the password or not the mask:\n%s", seen)
	}
	if changed || got.Remote != p.Remote {
		t.Errorf("keeping the masked remote lost the secret: changed %v, remote %q", changed, got.Remote)
	}
}

// IN-05: an editor setting is split on whitespace, except that a setting naming
// one executable whose path contains a space is that one program.
func TestEditorArgv(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Editor")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	spaced := filepath.Join(dir, "ed")
	if err := os.WriteFile(spaced, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := editorArgv(spaced); len(got) != 1 || got[0] != spaced {
		t.Errorf("editorArgv(%q) = %q, want the whole path as one program", spaced, got)
	}
	for in, want := range map[string]string{
		"vim -f":                    "vim|-f",
		"  code --wait  ":           "code|--wait",
		"/nope/My Editor/ed --wait": "/nope/My|Editor/ed|--wait",
		"/no such/ed":               "/no|such/ed",
		"":                          "",
		spaced + " --wait":          strings.ReplaceAll(spaced+" --wait", " ", "|"),
		"emacsclient -c -a ''":      "emacsclient|-c|-a|''",
	} {
		if got := strings.Join(editorArgv(in), "|"); got != want {
			t.Errorf("editorArgv(%q) = %q, want %q", in, got, want)
		}
	}
	// End to end: the spaced program really runs.
	if _, changed, err := editProfile(fullProfile(), editorEnv(map[string]string{"VISUAL": spaced}), nil); err != nil || changed {
		t.Errorf("editProfile with a spaced editor path: changed %v, err %v", changed, err)
	}
}

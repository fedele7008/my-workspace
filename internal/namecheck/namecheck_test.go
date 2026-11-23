package namecheck

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"my-workspace/internal/dialect"
)

func TestAliasLine(t *testing.T) {
	for _, tc := range []struct {
		sh   dialect.Shell
		line string
		want bool
	}{
		{dialect.Bash, "alias rj='cd x'", true},
		{dialect.Bash, "  alias rj=\"cd x\"", true},
		{dialect.Zsh, "alias -g rj=foo", true},
		{dialect.Zsh, "alias -s -g rj=foo", true},
		{dialect.Bash, "alias rjx='cd x'", false},
		{dialect.Bash, "# alias rj='cd x'", false},
		{dialect.Bash, "xalias rj=1", false},
		{dialect.Bash, "alias rj", false},
		{dialect.Fish, "alias rj 'cd x'", true},
		{dialect.Fish, "alias rj='cd x'", true},
		{dialect.Fish, "abbr -a rj cd", true},
		{dialect.Fish, "abbr --add rj cd", true},
		{dialect.Fish, "abbr rj cd", true},
		{dialect.Fish, "alias rjx 'cd x'", false},
		{dialect.Fish, "abbr -a rjx cd", false},
	} {
		if got := AliasLine(tc.sh, "rj").MatchString(tc.line); got != tc.want {
			t.Errorf("AliasLine(%s, rj) on %q = %v, want %v", tc.sh, tc.line, got, tc.want)
		}
	}
	// A name with regexp characters is matched literally.
	if AliasLine(dialect.Bash, "a.b").MatchString("alias axb=1") {
		t.Error("the dot in the name matched any character")
	}
}

func TestRCAliasFiles(t *testing.T) {
	env := map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "", "ZDOTDIR": ""}
	get := func(k string) string { return env[k] }

	all := []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish}
	want := []AliasFile{
		{"/h/.bashrc", dialect.Bash}, {"/h/.bash_aliases", dialect.Bash},
		{"/h/.zshrc", dialect.Zsh}, {"/h/.config/fish/config.fish", dialect.Fish},
	}
	if got := RCAliasFiles(get, all); !reflect.DeepEqual(got, want) {
		t.Errorf("all shells: %v, want %v", got, want)
	}
	if got := RCAliasFiles(get, []dialect.Shell{dialect.Zsh}); !reflect.DeepEqual(got, want[2:3]) {
		t.Errorf("zsh only: %v", got)
	}
	env["ZDOTDIR"] = "/z"
	env["XDG_CONFIG_HOME"] = "/x"
	got := RCAliasFiles(get, []dialect.Shell{dialect.Zsh, dialect.Fish})
	want = []AliasFile{{"/z/.zshrc", dialect.Zsh}, {"/x/fish/config.fish", dialect.Fish}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ZDOTDIR and XDG_CONFIG_HOME: %v, want %v", got, want)
	}
	if got := RCAliasFiles(get, nil); len(got) != 0 {
		t.Errorf("no shells: %v", got)
	}
}

func TestFindAlias(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".bashrc")
	if err := os.WriteFile(p, []byte("export A=1\n# note\nalias rp='cd /x'\nalias rp2=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := AliasFile{p, dialect.Bash}
	if line, ok := FindAlias(f, "rp", MaxRCRead); !ok || line != 3 {
		t.Errorf("FindAlias rp = %d, %v, want 3, true", line, ok)
	}
	if _, ok := FindAlias(f, "r", MaxRCRead); ok {
		t.Error("alias r found")
	}
	if _, ok := FindAlias(AliasFile{filepath.Join(dir, "missing"), dialect.Bash}, "rp", MaxRCRead); ok {
		t.Error("alias found in a missing file")
	}
}

func TestFishFunctionFile(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	get := func(k string) string { return env[k] }
	dir := filepath.Join(home, ".config", "fish", "functions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rj.fish"), []byte("function rj; end\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, ok := FishFunctionFile(get, "rj"); !ok || p != filepath.Join(dir, "rj.fish") {
		t.Errorf("rj = %q, %v", p, ok)
	}
	if _, ok := FishFunctionFile(get, "rp"); ok {
		t.Error("rp found")
	}
	// A directory of that name is not a function file.
	if err := os.Mkdir(filepath.Join(dir, "d.fish"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok := FishFunctionFile(get, "d"); ok {
		t.Error("a directory counted as a function file")
	}
	// XDG_CONFIG_HOME moves the directory.
	xdg := t.TempDir()
	env["XDG_CONFIG_HOME"] = xdg
	if _, ok := FishFunctionFile(get, "rj"); ok {
		t.Error("rj found outside XDG_CONFIG_HOME")
	}
	if err := os.MkdirAll(filepath.Join(xdg, "fish", "functions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "fish", "functions", "rj.fish"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := FishFunctionFile(get, "rj"); !ok {
		t.Error("rj not found under XDG_CONFIG_HOME")
	}
}

func writeCmd(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPathCommand(t *testing.T) {
	root := t.TempDir()
	a, b, c := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")
	writeCmd(t, a, "plain", 0o644) // not executable
	second := writeCmd(t, b, "tool", 0o755)
	writeCmd(t, c, "tool", 0o755)
	if err := os.MkdirAll(filepath.Join(a, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	pathEnv := a + ":" + b + ":" + c + ":relative/bin::" + b

	if p, ok := PathCommand(pathEnv, "tool", time.Second); !ok || p != second {
		t.Errorf("tool = %q, %v, want %q (first in PATH order)", p, ok, second)
	}
	for _, name := range []string{"plain", "dir", "missing"} {
		if p, ok := PathCommand(pathEnv, name, time.Second); ok {
			t.Errorf("%s found at %q", name, p)
		}
	}
	if _, ok := PathCommand("", "tool", time.Second); ok {
		t.Error("found on an empty PATH")
	}
}

// TestPathCommandSkipsDeadDirectory: a directory that does not answer costs the
// shared deadline, not a hang, and a later directory that does answer still counts.
func TestPathCommandSkipsDeadDirectory(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	old := statExec
	t.Cleanup(func() { statExec = old })
	statExec = func(dir, name string) (string, bool) {
		if dir == "/dead" {
			<-release
			return "", false
		}
		if dir == "/live" {
			return "/live/" + name, true
		}
		return "", false
	}
	begin := time.Now()
	p, ok := PathCommand("/dead:/live", "tool", 150*time.Millisecond)
	if took := time.Since(begin); took > 2*time.Second {
		t.Errorf("took %s, want about the 150ms deadline", took)
	}
	if !ok || p != "/live/tool" {
		t.Errorf("= %q, %v, want /live/tool, true", p, ok)
	}
	// Only dead directories: not found, still bounded.
	begin = time.Now()
	if _, ok := PathCommand("/dead", "tool", 100*time.Millisecond); ok {
		t.Error("found in a dead directory")
	}
	if took := time.Since(begin); took > 2*time.Second {
		t.Errorf("only dead: took %s", took)
	}
}

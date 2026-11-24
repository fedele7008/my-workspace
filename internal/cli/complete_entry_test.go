package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// entryAnswer runs cobra's hidden `__complete` with words and returns the
// candidate values (descriptions cut off), the descriptions by value, and the
// directive of the last line.
func entryAnswer(t *testing.T, words ...string) (values []string, descs map[string]string, directive int) {
	t.Helper()
	var out, errb bytes.Buffer
	if rc := runWithStdin(append([]string{"__complete"}, words...), nil, &out, &errb); rc != 0 {
		t.Fatalf("__complete %q: rc = %d, stderr = %q", words, rc, errb.String())
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, ":") {
		t.Fatalf("__complete %q: last line %q is not a directive\n%s", words, last, out.String())
	}
	directive, err := strconv.Atoi(last[1:])
	if err != nil {
		t.Fatalf("__complete %q: bad directive %q", words, last)
	}
	descs = map[string]string{}
	for _, l := range lines[:len(lines)-1] {
		v, d, _ := strings.Cut(l, "\t")
		values = append(values, v)
		descs[v] = d
	}
	return values, descs, directive
}

const repoManifest = `{"protocol":1,"name":"repo","version":"1.0","commands":[` +
	`{"id":"repo","default_name":"repo"},{"id":"jump","default_name":"rj"}],` +
	`"files":[{"id":"profiles","path":"repo.yaml","summary":"profiles"}]}`

// completionHome is an isolated home with an enabled add-on repo that answers its
// manifest, and two add-ons that are discovered but not enabled and log every call:
// off (disabled in config.yaml, with a command renamed) and other (unknown to it).
// It returns the log of each logged add-on.
func completionHome(t *testing.T) (offLog, otherLog string) {
	t.Helper()
	isolateEnv(t)
	home := os.Getenv("HOME")
	addons := os.Getenv("MW_ADDON_DIR")
	writeExe(t, addons, "my-workspace-repo", "#!/bin/sh\nif [ \"$1\" = __manifest ]; then printf '%s\\n' '"+repoManifest+"'; fi\n")
	offLog, otherLog = filepath.Join(home, "off.log"), filepath.Join(home, "other.log")
	writeExe(t, addons, "my-workspace-off", loggedAddonScript("off", offLog))
	writeExe(t, addons, "my-workspace-other", loggedAddonScript("other", otherLog))
	cfg := "schema: 1\naddons:\n  repo:\n    enabled: true\n  off:\n    enabled: false\n    commands:\n      main: offgo\n"
	if err := os.MkdirAll(os.Getenv("MW_CONFIG_DIR"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return offLog, otherLog
}

func assertValues(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("candidates = %q, want %q", got, want)
	}
}

// TestRegisterCompletions: the values each command completes, the directive that
// goes with them, and that only add-ons the user enabled are ever run for it.
func TestRegisterCompletions(t *testing.T) {
	offLog, otherLog := completionHome(t)

	t.Run("addons enable lists discovered add-ons that are not enabled", func(t *testing.T) {
		v, d, dir := entryAnswer(t, "addons", "enable", "")
		assertValues(t, v, "off", "other")
		if !strings.HasSuffix(d["off"], "my-workspace-off") {
			t.Errorf("description of off = %q, want the path of its executable", d["off"])
		}
		if dir&int(cobra.ShellCompDirectiveNoFileComp) == 0 {
			t.Errorf("directive %d lets the shell offer files", dir)
		}
	})
	t.Run("a typed prefix filters", func(t *testing.T) {
		v, _, _ := entryAnswer(t, "addons", "enable", "ot")
		assertValues(t, v, "other")
	})
	t.Run("only one name is taken", func(t *testing.T) {
		v, _, dir := entryAnswer(t, "addons", "enable", "off", "")
		assertValues(t, v)
		if dir&int(cobra.ShellCompDirectiveNoFileComp) == 0 {
			t.Errorf("directive %d lets the shell offer files", dir)
		}
	})
	t.Run("addons disable lists enabled add-ons", func(t *testing.T) {
		v, _, _ := entryAnswer(t, "addons", "disable", "")
		assertValues(t, v, "repo")
	})
	t.Run("addons rename names add-ons first", func(t *testing.T) {
		v, _, _ := entryAnswer(t, "addons", "rename", "")
		assertValues(t, v, "off", "other", "repo")
	})
	t.Run("addons rename of an enabled add-on lists its command ids with no_space", func(t *testing.T) {
		v, d, dir := entryAnswer(t, "addons", "rename", "repo", "")
		assertValues(t, v, "repo=", "jump=")
		if dir&int(cobra.ShellCompDirectiveNoSpace) == 0 || dir&int(cobra.ShellCompDirectiveNoFileComp) == 0 {
			t.Errorf("directive = %d, want NoSpace and NoFileComp", dir)
		}
		if d["jump="] != "default name rj" {
			t.Errorf("description of jump= = %q", d["jump="])
		}
	})
	t.Run("addons rename of a disabled add-on lists only the ids already in config", func(t *testing.T) {
		v, _, _ := entryAnswer(t, "addons", "rename", "off", "")
		assertValues(t, v, "main=")
		v, _, _ = entryAnswer(t, "addons", "rename", "other", "")
		assertValues(t, v)
	})
	t.Run("config edit lists add-on names", func(t *testing.T) {
		v, d, _ := entryAnswer(t, "config", "edit", "")
		assertValues(t, v, "off", "other", "repo")
		if d["repo"] != "edit repo's files" {
			t.Errorf("description of repo = %q", d["repo"])
		}
	})
	t.Run("config edit --file lists the declared ids and settings", func(t *testing.T) {
		v, _, _ := entryAnswer(t, "config", "edit", "repo", "--file", "")
		assertValues(t, v, "settings", "profiles")
	})
	t.Run("config edit --file of a disabled add-on lists only settings", func(t *testing.T) {
		v, _, _ := entryAnswer(t, "config", "edit", "off", "--file", "")
		assertValues(t, v, "settings")
	})
	t.Run("init lists the shells", func(t *testing.T) {
		v, _, dir := entryAnswer(t, "init", "")
		assertValues(t, v, "bash", "zsh", "fish")
		if dir&int(cobra.ShellCompDirectiveNoFileComp) == 0 {
			t.Errorf("directive %d lets the shell offer files", dir)
		}
	})
	t.Run("import --shell lists the shells, after a comma only the others", func(t *testing.T) {
		v, _, _ := entryAnswer(t, "import", "--shell", "")
		assertValues(t, v, "bash", "zsh", "fish")
		v, _, _ = entryAnswer(t, "import", "--shell", "bash,")
		assertValues(t, v, "bash,zsh", "bash,fish")
		v, _, _ = entryAnswer(t, "import", "--shell", "bash,z")
		assertValues(t, v, "bash,zsh")
	})
	t.Run("import --work-root asks for folders", func(t *testing.T) {
		v, _, dir := entryAnswer(t, "import", "--work-root", "")
		assertValues(t, v)
		if dir != int(cobra.ShellCompDirectiveFilterDirs) {
			t.Errorf("directive = %d, want FilterDirs", dir)
		}
	})
	t.Run("a command without arguments offers no file", func(t *testing.T) {
		v, _, dir := entryAnswer(t, "doctor", "")
		assertValues(t, v)
		if dir&int(cobra.ShellCompDirectiveNoFileComp) == 0 {
			t.Errorf("directive %d lets the shell offer files", dir)
		}
	})
	t.Run("a command that takes a file keeps the default", func(t *testing.T) {
		for _, c := range []string{"import", "inspect", "export"} {
			v, _, dir := entryAnswer(t, c, "")
			assertValues(t, v)
			if dir != int(cobra.ShellCompDirectiveDefault) {
				t.Errorf("%s: directive = %d, want the default (files)", c, dir)
			}
		}
	})
	t.Run("the root lists its commands and no completion command", func(t *testing.T) {
		v, _, _ := entryAnswer(t, "")
		for _, want := range []string{"addons", "config", "import", "init", "doctor"} {
			found := false
			for _, c := range v {
				found = found || c == want
			}
			if !found {
				t.Errorf("root completion lacks %q: %q", want, v)
			}
		}
		for _, c := range v {
			if c == "completion" || strings.HasPrefix(c, "__") {
				t.Errorf("root completion offers %q", c)
			}
		}
	})

	for _, l := range []string{offLog, otherLog} {
		if _, err := os.Stat(l); err == nil {
			b, _ := os.ReadFile(l)
			t.Errorf("an add-on that is not enabled was executed by a completion: %s", b)
		}
	}
}

// TestCompleteEntryCobra (T-03.2-56): completing add-on names and ids never runs an
// add-on that is not enabled. The logged fixtures record every call, so a single
// handshake would show.
func TestCompleteEntryCobra(t *testing.T) {
	offLog, otherLog := completionHome(t)
	for _, words := range [][]string{
		{"addons", "enable", ""},
		{"addons", "disable", ""},
		{"addons", "rename", ""},
		{"addons", "rename", "off", ""},
		{"addons", "rename", "other", ""},
		{"config", "edit", ""},
		{"config", "edit", "off", "--file", ""},
		{"config", "edit", "other", "--file", ""},
	} {
		entryAnswer(t, words...)
	}
	for _, l := range []string{offLog, otherLog} {
		if _, err := os.Stat(l); err == nil {
			b, _ := os.ReadFile(l)
			t.Errorf("%s was executed:\n%s", filepath.Base(l), b)
		}
	}
}

// TestCompleteEntryBroken: a config.yaml that does not parse completes nothing
// from it and never fails.
func TestCompleteEntryBroken(t *testing.T) {
	completionHome(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml"), []byte("core: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v, _, dir := entryAnswer(t, "addons", "enable", "")
	assertValues(t, v)
	if dir&int(cobra.ShellCompDirectiveNoFileComp) == 0 {
		t.Errorf("directive %d lets the shell offer files", dir)
	}
}

// TestNoDefaultCompletionCmd: cobra's `completion` command would complete the
// binary's name, not the user's, so it is gone.
func TestNoDefaultCompletionCmd(t *testing.T) {
	isolateEnv(t)
	var out, errb bytes.Buffer
	if rc := Run([]string{"completion", "bash"}, &out, &errb); rc != 2 {
		t.Errorf("rc = %d, want 2 (usage error)\nstderr: %s", rc, errb.String())
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", out.String())
	}
	if !strings.Contains(errb.String(), "unknown command") {
		t.Errorf("stderr = %q, want an unknown command message", errb.String())
	}
	for _, c := range NewRoot().Commands() {
		if c.Name() == "completion" {
			t.Errorf("the root has a completion command")
		}
	}
}

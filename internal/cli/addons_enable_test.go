package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/config"
)

// init keeps the enable and rename tests off the developer's real terminal (like
// TestMain does for the other prompts): there is no terminal to open and nobody to
// ask about a shadow unless a test installs its own.
func init() {
	openEnableTTY = func() (*os.File, error) { return nil, os.ErrNotExist }
	confirmShadow = func(string) (bool, bool) { return false, false }
}

// demoAddon is a POSIX sh add-on whose __manifest declares two commands.
const demoAddon = "#!/bin/sh\n" +
	"if [ \"$1\" = __manifest ]; then\n" +
	"  printf '%s\\n' '{\"protocol\":1,\"name\":\"demo\",\"version\":\"1.0\",\"commands\":[" +
	"{\"id\":\"open\",\"default_name\":\"dopen\",\"summary\":\"open it\"}," +
	"{\"id\":\"jump\",\"default_name\":\"djump\",\"summary\":\"jump there\"}]}'\n" +
	"fi\n"

// enableEnv isolates the environment, installs the demo add-on and returns the
// path of config.yaml (not written yet).
func enableEnv(t *testing.T) string {
	t.Helper()
	isolateEnv(t)
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-demo", demoAddon)
	dir := os.Getenv("MW_CONFIG_DIR")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, config.FileName)
}

func writeConfig(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readConfig(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runCLI runs the command line and returns the exit code and both streams.
func runCLI(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	rc := Run(args, &out, &errb)
	return rc, out.String(), errb.String()
}

func loadAddon(t *testing.T, name string) config.Addon {
	t.Helper()
	cfg, _, err := config.Load(os.Getenv("MW_CONFIG_DIR"))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	return cfg.Addons[name]
}

// stubConfirm replaces the terminal question of `addons enable` for one test.
func stubConfirm(t *testing.T, f func(prompt string) (bool, bool)) {
	t.Helper()
	old := confirmEnable
	confirmEnable = f
	t.Cleanup(func() { confirmEnable = old })
}

const handWritten = "# my own notes\nschema: 1\n\ncore:\n  entry_name: mw   # my entry\n\n# add-ons\naddons:\n  demo:\n    # keep me\n    enabled: false   # off for now\n    commands:\n      jump: jj\n    settings:\n      label: hi\n\n  other:\n    enabled: true\n"

func TestAddonsEnableYesOnStarter(t *testing.T) {
	cfg := enableEnv(t)
	stubConfirm(t, func(string) (bool, bool) { t.Error("asked although --yes"); return false, true })

	rc, out, errb := runCLI("addons", "enable", "demo", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	for _, want := range []string{"my-workspace-demo 1.0 (", "  dopen  open it  (command open)", "  djump  jump there  (command jump)",
		"open a new shell or run 'exec $SHELL' to get: dopen, djump"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if a := loadAddon(t, "demo"); !a.Enabled {
		t.Errorf("demo not enabled: %+v", a)
	}
	got := readConfig(t, cfg)
	if !strings.Contains(got, "\naddons:\n  demo:\n    enabled: true\n#  example:") {
		t.Errorf("config.yaml:\n%s", got)
	}
	if strings.Contains(got, `"true"`) || strings.Contains(got, `'true'`) {
		t.Errorf("enabled written as a string:\n%s", got)
	}
	if strings.Contains(errb, "blank lines normalised") {
		t.Errorf("the fallback ran on the starter: %q", errb)
	}
	// Enabling again is a no-op.
	before := readConfig(t, cfg)
	rc, out, _ = runCLI("addons", "enable", "demo", "--yes")
	if rc != 0 || !strings.Contains(out, "already enabled") || readConfig(t, cfg) != before {
		t.Errorf("second enable: rc = %d, out = %q", rc, out)
	}
}

func TestAddonsEnableKeepsEverythingElse(t *testing.T) {
	cfg := enableEnv(t)
	writeConfig(t, cfg, handWritten)
	rc, _, errb := runCLI("addons", "enable", "demo", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	want := strings.Replace(handWritten, "enabled: false   # off for now", "enabled: true   # off for now", 1)
	if got := readConfig(t, cfg); got != want {
		t.Errorf("config.yaml:\n%s\nwant:\n%s", got, want)
	}
	a := loadAddon(t, "demo")
	if !a.Enabled || a.Commands["jump"] != "jj" || a.Settings["label"] != "hi" {
		t.Errorf("demo after enable: %+v", a)
	}
}

func TestAddonsEnableNames(t *testing.T) {
	cfg := enableEnv(t)
	rc, out, errb := runCLI("addons", "enable", "demo", "--yes", "--name", "open=op2", "--name", "jump=go2")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	if !strings.Contains(out, "  op2  open it") || !strings.Contains(out, "to get: op2, go2") {
		t.Errorf("stdout:\n%s", out)
	}
	a := loadAddon(t, "demo")
	if !a.Enabled || a.Commands["open"] != "op2" || a.Commands["jump"] != "go2" {
		t.Errorf("demo: %+v\n%s", a, readConfig(t, cfg))
	}
}

func TestAddonsEnableUsageErrors(t *testing.T) {
	cfg := enableEnv(t)
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"unknown id", "commands: open, jump", []string{"addons", "enable", "demo", "--yes", "--name", "nope=x"}},
		{"invalid name", "not a valid function name", []string{"addons", "enable", "demo", "--yes", "--name", "open=bad name"}},
		{"leading digit", "not a valid function name", []string{"addons", "enable", "demo", "--yes", "--name", "open=1x"}},
		{"no equals", "expected <id>=<new>", []string{"addons", "enable", "demo", "--yes", "--name", "open"}},
		{"bad add-on name", "not a valid add-on name", []string{"addons", "enable", "Bad_Name", "--yes"}},
	} {
		rc, out, errb := runCLI(tc.args...)
		if rc != 2 || out != "" || !strings.Contains(errb, tc.want) {
			t.Errorf("%s: rc = %d, stdout = %q, stderr = %q", tc.name, rc, out, errb)
		}
	}
	if _, err := os.Stat(cfg); err == nil {
		t.Errorf("config.yaml written after only usage errors")
	}
}

func TestAddonsEnableNotFoundAndBroken(t *testing.T) {
	cfg := enableEnv(t)
	rc, _, errb := runCLI("addons", "enable", "nosuch", "--yes")
	if rc != 1 || !strings.Contains(errb, "add-on nosuch not found (looked in "+os.Getenv("MW_ADDON_DIR")+" and PATH)") {
		t.Errorf("not found: rc = %d, stderr = %q", rc, errb)
	}
	writeConfig(t, cfg, "schema: 1\naddons: [unclosed\n")
	rc, _, errb = runCLI("addons", "enable", "demo", "--yes")
	if rc != 78 || !strings.Contains(errb, "fix config.yaml first") {
		t.Errorf("broken: rc = %d, stderr = %q", rc, errb)
	}
	if got := readConfig(t, cfg); got != "schema: 1\naddons: [unclosed\n" {
		t.Errorf("broken config.yaml was modified: %q", got)
	}
}

func TestAddonsEnableConfirm(t *testing.T) {
	cfg := enableEnv(t)
	writeConfig(t, cfg, handWritten)

	// No terminal and no --yes: refuse and name --yes.
	stubConfirm(t, func(string) (bool, bool) { return false, false })
	rc, _, errb := runCLI("addons", "enable", "demo")
	if rc != 1 || !strings.Contains(errb, "--yes") {
		t.Errorf("no terminal: rc = %d, stderr = %q", rc, errb)
	}
	// A "no" on the terminal: exit 1, nothing written.
	stubConfirm(t, func(string) (bool, bool) { return false, true })
	rc, _, errb = runCLI("addons", "enable", "demo")
	if rc != 1 || !strings.Contains(errb, "not enabled; nothing changed") {
		t.Errorf("declined: rc = %d, stderr = %q", rc, errb)
	}
	if got := readConfig(t, cfg); got != handWritten {
		t.Errorf("config.yaml changed without a yes:\n%s", got)
	}
	// A "yes" writes, and the question names the add-on.
	var asked string
	stubConfirm(t, func(p string) (bool, bool) { asked = p; return true, true })
	rc, _, errb = runCLI("addons", "enable", "demo")
	if rc != 0 {
		t.Fatalf("accepted: rc = %d, stderr = %q", rc, errb)
	}
	if asked != "enable add-on demo? [y/N] " {
		t.Errorf("prompt = %q", asked)
	}
	if !loadAddon(t, "demo").Enabled {
		t.Error("demo not enabled after yes")
	}
}

func TestAddonsEnableFallback(t *testing.T) {
	cfg := enableEnv(t)
	const src = "# keep this\nschema: 1\n\naddons:\n  demo: {enabled: false, commands: {jump: jj}}   # inline\n  other:\n    enabled: true\n"
	writeConfig(t, cfg, src)
	rc, _, errb := runCLI("addons", "enable", "demo", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	if !strings.Contains(errb, "comments and key order kept; blank lines normalised (backup: ") {
		t.Errorf("no fallback notice: %q", errb)
	}
	a := loadAddon(t, "demo")
	if !a.Enabled || a.Commands["jump"] != "jj" {
		t.Errorf("demo: %+v", a)
	}
	got := readConfig(t, cfg)
	if !strings.Contains(got, "# keep this") || !strings.Contains(got, "enabled: true") || strings.Contains(got, `"true"`) {
		t.Errorf("config.yaml:\n%s", got)
	}
	// The notice names the backup, which holds the old bytes.
	_, rest, _ := strings.Cut(errb, "(backup: ")
	bak, _, _ := strings.Cut(rest, ")")
	if b, err := os.ReadFile(bak); err != nil || string(b) != src {
		t.Errorf("backup %q: err = %v, content = %q", bak, err, b)
	}
}

func TestAddonsEnableVerifyRefusesMoreThanIntended(t *testing.T) {
	cfg := enableEnv(t)
	const src = "schema: 1\naddons:\n  demo:\n    enabled: false\n"
	writeConfig(t, cfg, src)
	old := patchTamper
	patchTamper = func(b []byte) []byte { return append(b, []byte("core:\n  entry_name: hijacked\n")...) }
	t.Cleanup(func() { patchTamper = old })
	rc, _, errb := runCLI("addons", "enable", "demo", "--yes")
	if rc != 1 || !strings.Contains(errb, "config.yaml not changed") {
		t.Errorf("rc = %d, stderr = %q", rc, errb)
	}
	if got := readConfig(t, cfg); got != src {
		t.Errorf("config.yaml changed:\n%s", got)
	}
	// A tamper that flips another add-on is refused too.
	patchTamper = func(b []byte) []byte { return append(b, []byte("  other:\n    enabled: true\n")...) }
	rc, _, _ = runCLI("addons", "enable", "demo", "--yes")
	if rc != 1 || readConfig(t, cfg) != src {
		t.Errorf("second tamper: rc = %d, config:\n%s", rc, readConfig(t, cfg))
	}
}

func TestAddonsDisableKeepsCommandsAndSettings(t *testing.T) {
	cfg := enableEnv(t)
	on := strings.Replace(handWritten, "enabled: false   # off for now", "enabled: true   # on", 1)
	writeConfig(t, cfg, on)
	rc, out, errb := runCLI("addons", "disable", "demo")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	if !strings.Contains(out, "functions stay defined in open shells until you open a new one") {
		t.Errorf("stdout: %q", out)
	}
	want := strings.Replace(on, "enabled: true   # on", "enabled: false   # on", 1)
	if got := readConfig(t, cfg); got != want {
		t.Errorf("config.yaml:\n%s\nwant:\n%s", got, want)
	}
	a := loadAddon(t, "demo")
	if a.Enabled || a.Commands["jump"] != "jj" || a.Settings["label"] != "hi" {
		t.Errorf("demo after disable: %+v", a)
	}
	// Disabled already: a message, exit 0, nothing written.
	rc, out, _ = runCLI("addons", "disable", "demo")
	if rc != 0 || !strings.Contains(out, "already disabled") || readConfig(t, cfg) != want {
		t.Errorf("second disable: rc = %d, out = %q", rc, out)
	}
	// A later enable restores the add-on as it was.
	if rc, _, errb := runCLI("addons", "enable", "demo", "--yes"); rc != 0 {
		t.Fatalf("enable: rc = %d, stderr = %q", rc, errb)
	}
	if got := readConfig(t, cfg); got != on {
		t.Errorf("after enable:\n%s\nwant:\n%s", got, on)
	}
}

func TestAddonsDisableErrors(t *testing.T) {
	cfg := enableEnv(t)
	writeConfig(t, cfg, "schema: 1\naddons:\n  other:\n    enabled: true\n")
	rc, _, errb := runCLI("addons", "disable", "demo")
	if rc != 1 || !strings.Contains(errb, "not in config.yaml") {
		t.Errorf("absent: rc = %d, stderr = %q", rc, errb)
	}
	writeConfig(t, cfg, "schema: 1\naddons: [unclosed\n")
	rc, _, errb = runCLI("addons", "disable", "demo")
	if rc != 78 || !strings.Contains(errb, "fix config.yaml first") {
		t.Errorf("broken: rc = %d, stderr = %q", rc, errb)
	}
	rc, _, errb = runCLI("addons", "disable", "Bad_Name")
	if rc != 2 || !strings.Contains(errb, "not a valid add-on name") {
		t.Errorf("invalid name: rc = %d, stderr = %q", rc, errb)
	}
}

func TestAddonsRename(t *testing.T) {
	cfg := enableEnv(t)
	writeConfig(t, cfg, handWritten)

	rc, out, errb := runCLI("addons", "rename", "demo", "open=op3")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	// demo is disabled in handWritten: the message says so instead of the shell hint.
	if !strings.Contains(out, "not enabled") {
		t.Errorf("stdout: %q", out)
	}
	a := loadAddon(t, "demo")
	if a.Commands["open"] != "op3" || a.Commands["jump"] != "jj" || a.Enabled {
		t.Errorf("demo: %+v", a)
	}
	want := strings.Replace(handWritten, "    commands:\n      jump: jj\n", "    commands:\n      jump: jj\n      open: op3\n", 1)
	if got := readConfig(t, cfg); got != want {
		t.Errorf("config.yaml:\n%s\nwant:\n%s", got, want)
	}

	// An enabled add-on gets the open-a-new-shell hint with the new name.
	if rc, _, _ := runCLI("addons", "enable", "demo", "--yes"); rc != 0 {
		t.Fatal("enable failed")
	}
	rc, out, _ = runCLI("addons", "rename", "demo", "jump=jj2")
	if rc != 0 || !strings.Contains(out, "open a new shell or run 'exec $SHELL' to get: op3, jj2") {
		t.Errorf("rename on enabled: rc = %d, out = %q", rc, out)
	}
	if a := loadAddon(t, "demo"); a.Commands["jump"] != "jj2" || !a.Enabled {
		t.Errorf("demo: %+v", a)
	}
}

func TestAddonsRenameErrors(t *testing.T) {
	cfg := enableEnv(t)
	writeConfig(t, cfg, handWritten)
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"unknown id lists the manifest ids", "commands: open, jump", []string{"addons", "rename", "demo", "nope=x"}},
		{"invalid name", "not a valid function name", []string{"addons", "rename", "demo", "open=a b"}},
		{"injection attempt", "not a valid function name", []string{"addons", "rename", "demo", "open=x\n  evil: 1"}},
		{"no equals", "expected <id>=<new>", []string{"addons", "rename", "demo", "open"}},
	} {
		rc, _, errb := runCLI(tc.args...)
		if rc != 2 || !strings.Contains(errb, tc.want) {
			t.Errorf("%s: rc = %d, stderr = %q", tc.name, rc, errb)
		}
	}
	rc, _, errb := runCLI("addons", "rename", "nosuch", "open=x")
	if rc != 1 || !strings.Contains(errb, "not found") {
		t.Errorf("not found: rc = %d, stderr = %q", rc, errb)
	}
	if got := readConfig(t, cfg); got != handWritten {
		t.Errorf("config.yaml changed after errors:\n%s", got)
	}
}

// otherAddon is a second add-on whose command ox has the default name ox.
const otherAddon = "#!/bin/sh\n" +
	"if [ \"$1\" = __manifest ]; then\n" +
	"  printf '%s\\n' '{\"protocol\":1,\"name\":\"other\",\"version\":\"1.0\",\"commands\":[" +
	"{\"id\":\"x\",\"default_name\":\"ox\",\"summary\":\"x it\"}]}'\n" +
	"fi\n"

// clashEnv is enableEnv with every shell variable that moves an rc file cleared
// and a bin dir in front of PATH. It returns config.yaml's path and that bin dir.
func clashEnv(t *testing.T) (cfg, bin string) {
	t.Helper()
	cfg = enableEnv(t)
	t.Setenv("ZDOTDIR", "")
	t.Setenv("MW_SHELL", "")
	bin = filepath.Join(t.TempDir(), "bin")
	writeExe(t, bin, "keep", "#!/bin/sh\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return cfg, bin
}

func writeHome(t *testing.T, rel, body string) {
	t.Helper()
	p := filepath.Join(os.Getenv("HOME"), rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestAddonsEnableClash (D-12): enable refuses a name that would not work or would
// hide something, says why and what to pass, and writes nothing.
func TestAddonsEnableClash(t *testing.T) {
	cfg, bin := clashEnv(t)
	writeConfig(t, cfg, handWritten)
	unchanged := func(t *testing.T) {
		t.Helper()
		if got := readConfig(t, cfg); got != handWritten {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	}
	stubConfirm(t, func(string) (bool, bool) { t.Error("asked although a clash stands"); return true, true })

	t.Run("a zsh builtin is refused and no flag overrides it", func(t *testing.T) {
		for _, extra := range [][]string{nil, {"--allow-shadow", "open"}} {
			args := append([]string{"addons", "enable", "demo", "--yes", "--name", "open=r"}, extra...)
			rc, _, errb := runCLI(args...)
			if rc != 1 || !strings.Contains(errb, `"r" is a zsh builtin`) || !strings.Contains(errb, "--name open=<new>") {
				t.Errorf("%v: rc = %d, stderr = %q", extra, rc, errb)
			}
			unchanged(t)
		}
	})

	t.Run("a bash keyword names the shell", func(t *testing.T) {
		rc, _, errb := runCLI("addons", "enable", "demo", "--yes", "--name", "open=if")
		if rc != 1 || !strings.Contains(errb, `"if" is a bash reserved word`) {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		unchanged(t)
	})

	t.Run("the entry name", func(t *testing.T) {
		rc, _, errb := runCLI("addons", "enable", "demo", "--yes", "--name", "open=mw")
		if rc != 1 || !strings.Contains(errb, "is the entry function name") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		unchanged(t)
	})

	t.Run("one add-on cannot take another's function name", func(t *testing.T) {
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-other", otherAddon)
		defer os.Remove(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-other"))
		rc, _, errb := runCLI("addons", "enable", "demo", "--yes", "--name", "open=ox")
		if rc != 1 || !strings.Contains(errb, `"ox" is already a function of add-on other (command x)`) {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		unchanged(t)
	})

	t.Run("two commands of one add-on cannot share a name", func(t *testing.T) {
		rc, _, errb := runCLI("addons", "enable", "demo", "--yes", "--name", "open=same", "--name", "jump=same")
		if rc != 1 || !strings.Contains(errb, `"same" is already the name of command`) {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		unchanged(t)
	})

	t.Run("a PATH command needs --allow-shadow for its command id", func(t *testing.T) {
		writeExe(t, bin, "dopen", "#!/bin/sh\n")
		defer os.Remove(filepath.Join(bin, "dopen"))
		rc, _, errb := runCLI("addons", "enable", "demo", "--yes")
		if rc != 1 || !strings.Contains(errb, `"dopen" is already a PATH command `+filepath.Join(bin, "dopen")) ||
			!strings.Contains(errb, "--allow-shadow open") || !strings.Contains(errb, "--name open=<new>") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		unchanged(t)
		// Allowing the other command's id does not help.
		if rc, _, _ = runCLI("addons", "enable", "demo", "--yes", "--allow-shadow", "jump"); rc != 1 {
			t.Errorf("--allow-shadow jump accepted the clash of open: rc = %d", rc)
		}
		unchanged(t)
		// An id the add-on does not have is a usage error.
		rc, _, errb = runCLI("addons", "enable", "demo", "--yes", "--allow-shadow", "nope")
		if rc != 2 || !strings.Contains(errb, "commands: open, jump") {
			t.Errorf("unknown id: rc = %d, stderr = %q", rc, errb)
		}
		if rc, _, errb = runCLI("addons", "enable", "demo", "--yes", "--allow-shadow", "open"); rc != 0 {
			t.Fatalf("--allow-shadow open: rc = %d, stderr = %q", rc, errb)
		}
		if !loadAddon(t, "demo").Enabled {
			t.Error("demo not enabled")
		}
	})
}

// TestAddonsEnableClashAlias: an alias in an rc file of any shell, or a fish
// function file, is a soft clash that names the file.
func TestAddonsEnableClashAlias(t *testing.T) {
	for _, tc := range []struct {
		file, body, want string
	}{
		{".zshrc", "# mine\nalias dopen='cd /x'\n", `"dopen" is an alias in ~/.zshrc line 2`},
		{".bashrc", "alias dopen=ls\n", `"dopen" is an alias in ~/.bashrc line 1`},
		{".bash_aliases", "\nalias dopen2=ls\n# alias dopen=ls\n", ""}, // another name and a comment: no clash
		{".config/fish/config.fish", "abbr -a dopen ls\n", `"dopen" is an alias in ~/.config/fish/config.fish line 1`},
		{".config/fish/functions/dopen.fish", "function dopen; end\n", `"dopen" is a fish function file ~/.config/fish/functions/dopen.fish`},
	} {
		t.Run(tc.file, func(t *testing.T) {
			cfg, _ := clashEnv(t)
			writeHome(t, tc.file, tc.body)
			rc, _, errb := runCLI("addons", "enable", "demo", "--yes")
			if tc.want == "" {
				if rc != 0 {
					t.Errorf("rc = %d, stderr = %q, want no clash", rc, errb)
				}
				return
			}
			if rc != 1 || !strings.Contains(errb, tc.want) || !strings.Contains(errb, "--allow-shadow open") {
				t.Errorf("rc = %d, stderr = %q", rc, errb)
			}
			if _, err := os.Stat(cfg); err == nil {
				t.Error("config.yaml written although a clash stands")
			}
			if rc, _, errb = runCLI("addons", "enable", "demo", "--yes", "--allow-shadow", "open"); rc != 0 {
				t.Errorf("--allow-shadow open: rc = %d, stderr = %q", rc, errb)
			}
		})
	}
}

// TestAddonsEnableClashOnlyRenamed: re-running enable with --name on an enabled
// add-on checks the renamed commands only; a name already in use is not reported
// again.
func TestAddonsEnableClashOnlyRenamed(t *testing.T) {
	cfg, bin := clashEnv(t)
	writeConfig(t, cfg, strings.Replace(handWritten, "enabled: false", "enabled: true", 1))
	writeExe(t, bin, "dopen", "#!/bin/sh\n") // the default of open, already in use
	rc, _, errb := runCLI("addons", "enable", "demo", "--name", "jump=fresh")
	if rc != 0 || strings.Contains(errb, "PATH command") {
		t.Errorf("rc = %d, stderr = %q", rc, errb)
	}
}

// TestAddonsRenameClash (D-13): rename runs the same check as enable.
func TestAddonsRenameClash(t *testing.T) {
	cfg, bin := clashEnv(t)
	writeConfig(t, cfg, handWritten)
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-other", otherAddon)
	writeConfig(t, cfg, strings.Replace(handWritten, "    enabled: true\n", "    enabled: true\n    commands:\n      x: oxx\n", 1))
	before := readConfig(t, cfg)

	for _, tc := range []struct{ pair, want string }{
		{"jump=r", `"r" is a zsh builtin`},
		{"jump=for", `reserved word`},
		{"jump=mw", "is the entry function name"},
		{"jump=oxx", `"oxx" is already a function of add-on other (command x)`},
		{"jump=jj", ""}, // jump is jj already: renaming to the same name is no clash
	} {
		rc, _, errb := runCLI("addons", "rename", "demo", tc.pair)
		if tc.want == "" {
			if rc != 0 {
				t.Errorf("%s: rc = %d, stderr = %q", tc.pair, rc, errb)
			}
			continue
		}
		if rc != 1 || !strings.Contains(errb, tc.want) || !strings.Contains(errb, "addons rename demo jump=<new>") {
			t.Errorf("%s: rc = %d, stderr = %q", tc.pair, rc, errb)
		}
		if got := readConfig(t, cfg); got != before {
			t.Errorf("%s: config.yaml changed:\n%s", tc.pair, got)
		}
	}

	// A PATH command: refused, then accepted on purpose.
	writeExe(t, bin, "shadowme", "#!/bin/sh\n")
	rc, _, errb := runCLI("addons", "rename", "demo", "open=shadowme")
	if rc != 1 || !strings.Contains(errb, "already a PATH command") || !strings.Contains(errb, "--allow-shadow open") {
		t.Errorf("PATH: rc = %d, stderr = %q", rc, errb)
	}
	if rc, _, errb = runCLI("addons", "rename", "demo", "open=shadowme", "--allow-shadow", "open"); rc != 0 {
		t.Errorf("--allow-shadow: rc = %d, stderr = %q", rc, errb)
	}
	if a := loadAddon(t, "demo"); a.Commands["open"] != "shadowme" {
		t.Errorf("demo: %+v", a)
	}
}

package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/creack/pty"

	"my-workspace/internal/config"
	"my-workspace/internal/formrun"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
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

// coreFilled is s after a core write filled the missing core keys into its
// existing core block: each fillable core key other than entry_name, blank with
// its comment, on the lines right after the entry_name line (D-30, D-32).
func coreFilled(s string) string {
	var add strings.Builder
	for _, k := range config.KnownKeys {
		if k.Fill && k.Path[0] == "core" && k.Path[1] != "entry_name" {
			add.WriteString("  " + filledLine(k))
		}
	}
	i := strings.Index(s, "\n  entry_name:")
	if i < 0 {
		return s
	}
	j := i + 1 + strings.Index(s[i+1:], "\n") + 1
	return s[:j] + add.String() + s[j:]
}

// knownTail is the block every core write appends to a file that has none of the
// fillable known keys under ui (and, with core set, no core block either): each
// key blank with its comment, as EnsureKeyComment writes it at the end of the
// document (D-30, D-32).
func knownTail(core bool) string {
	var b strings.Builder
	var open []string
	for _, k := range config.KnownKeys {
		if !k.Fill || (k.Path[0] == "core" && !core) {
			continue
		}
		parents := k.Path[:len(k.Path)-1]
		i := 0
		for i < len(open) && i < len(parents) && open[i] == parents[i] {
			i++
		}
		for ; i < len(parents); i++ {
			b.WriteString(strings.Repeat("  ", i) + parents[i] + ":\n")
		}
		open = slices.Clone(parents)
		b.WriteString(strings.Repeat("  ", len(parents)) + filledLine(k))
	}
	return b.String()
}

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
	// The entry is filled in: commands and settings are there, empty (the demo
	// add-on declares no settings keys).
	if !strings.Contains(got, "\naddons:\n  demo:\n    enabled: true\n    commands: {}\n    settings: {}\n#  example:") {
		t.Errorf("config.yaml:\n%s", got)
	}
	// The starter's comments, blank lines and ui block are kept and it still loads
	// without a warning.
	for _, keep := range []string{"# my-workspace configuration (schema 1).\n", "  install_source: \"\"\n\n# Add-ons are opt-in", "\nui:\n  # Colour theme", `  theme: ""`} {
		if !strings.Contains(got, keep) {
			t.Errorf("config.yaml lost %q:\n%s", keep, got)
		}
	}
	if _, warns, err := config.Load(os.Getenv("MW_CONFIG_DIR")); err != nil || len(warns) != 0 {
		t.Errorf("config.Load = %v, %v", warns, err)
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
	want := coreFilled(strings.Replace(handWritten, "enabled: false   # off for now", "enabled: true   # off for now", 1)) + knownTail(false)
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
	patchTamper = func(b []byte) []byte {
		return []byte(strings.Replace(string(b), "addons:\n", "addons:\n  other:\n    enabled: true\n", 1))
	}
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
	want := coreFilled(strings.Replace(on, "enabled: true   # on", "enabled: false   # on", 1)) + knownTail(false)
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
	if got := readConfig(t, cfg); got != coreFilled(on)+knownTail(false) {
		t.Errorf("after enable:\n%s\nwant:\n%s", got, coreFilled(on)+knownTail(false))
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
	want := coreFilled(strings.Replace(handWritten, "    commands:\n      jump: jj\n", "    commands:\n      jump: jj\n      open: op3\n", 1)) + knownTail(false)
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

// formScript replaces the terminal of the enable form: openEnableTTY returns a
// file that is not a terminal, and the form is a function that answers with the
// next scripted set of names (id to name; an entry missing from an answer keeps
// what the form was opened with) or with a scripted error. It records the names
// each round opened with and the shadow questions asked.
type formScript struct {
	answers  []map[string]string
	err      error // returned after the answers ran out, when not nil
	opened   []map[string]string
	shadowQ  []string
	shadowA  []bool // answers to confirmShadow; exhausted means no
	asked    int
	noAnswer bool // confirmShadow reports no terminal
}

func installForm(t *testing.T, fs *formScript) {
	t.Helper()
	oldOpen, oldForm, oldShadow := openEnableTTY, runEnableForm, confirmShadow
	t.Cleanup(func() { openEnableTTY, runEnableForm, confirmShadow = oldOpen, oldForm, oldShadow })
	openEnableTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	runEnableForm = func(_ *os.File, cmds []protocol.Command, names map[string]string) (map[string]string, error) {
		fs.opened = append(fs.opened, maps2(names))
		n := len(fs.opened) - 1
		if n >= len(fs.answers) {
			if fs.err != nil {
				return nil, fs.err
			}
			return nil, errors.New("form script exhausted")
		}
		out := maps2(names)
		for id, v := range fs.answers[n] {
			out[id] = v
		}
		return out, nil
	}
	confirmShadow = func(q string) (bool, bool) {
		fs.shadowQ = append(fs.shadowQ, q)
		if fs.noAnswer {
			return false, false
		}
		i := len(fs.shadowQ) - 1
		return i < len(fs.shadowA) && fs.shadowA[i], true
	}
}

func maps2(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// TestEnableForm (D-11, D-12 refined): on a terminal a fresh enable opens the form
// with the names prefilled; a name that cannot work prints the shell and reopens
// the form with what was typed; a soft clash is asked as y/N; Esc leaves the
// config as it was; a name equal to the default is no override.
func TestEnableForm(t *testing.T) {
	yes := func(t *testing.T) {
		stubConfirm(t, func(string) (bool, bool) { return true, true })
	}

	t.Run("prefilled with defaults, overrides and --name; defaults write no override", func(t *testing.T) {
		cfg := enableEnv(t)
		writeConfig(t, cfg, handWritten)
		yes(t)
		fs := &formScript{answers: []map[string]string{{}}}
		installForm(t, fs)
		rc, out, errb := runCLI("addons", "enable", "demo", "--name", "open=op2")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if want := map[string]string{"open": "op2", "jump": "jj"}; len(fs.opened) != 1 || !slices.Equal(sortedPairs(fs.opened[0]), sortedPairs(want)) {
			t.Errorf("form opened with %v, want %v", fs.opened, want)
		}
		a := loadAddon(t, "demo")
		if !a.Enabled || a.Commands["open"] != "op2" || a.Commands["jump"] != "jj" {
			t.Errorf("demo: %+v\n%s", a, readConfig(t, cfg))
		}
		if !strings.Contains(out, "exec $SHELL' to get: op2, jj") {
			t.Errorf("stdout:\n%s", out)
		}
	})

	t.Run("all defaults on a starter writes only the flag", func(t *testing.T) {
		cfg := enableEnv(t)
		yes(t)
		installForm(t, &formScript{answers: []map[string]string{{}}})
		if rc, _, errb := runCLI("addons", "enable", "demo"); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		got := readConfig(t, cfg)
		if !strings.Contains(got, "  demo:\n    enabled: true\n") || strings.Contains(got, "commands:\n      open") || strings.Contains(got, "      jump:") {
			t.Errorf("config.yaml:\n%s", got)
		}
	})

	t.Run("typing the default over an override replaces it", func(t *testing.T) {
		enableEnv(t)
		cfg := os.Getenv("MW_CONFIG_DIR") + "/" + config.FileName
		writeConfig(t, cfg, handWritten)
		yes(t)
		installForm(t, &formScript{answers: []map[string]string{{"jump": "djump"}}})
		if rc, _, errb := runCLI("addons", "enable", "demo"); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if a := loadAddon(t, "demo"); a.Commands["jump"] != "djump" {
			t.Errorf("jump = %q, want djump\n%s", a.Commands["jump"], readConfig(t, cfg))
		}
	})

	t.Run("a hard clash names the shell and reopens with the typed names", func(t *testing.T) {
		cfg, _ := clashEnv(t)
		yes(t)
		fs := &formScript{answers: []map[string]string{{"open": "r"}, {"open": "rp"}}}
		installForm(t, fs)
		rc, _, errb := runCLI("addons", "enable", "demo")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if !strings.Contains(errb, `"r" is a zsh builtin`) {
			t.Errorf("stderr lacks the zsh message:\n%s", errb)
		}
		if len(fs.opened) != 2 || fs.opened[1]["open"] != "r" {
			t.Errorf("the second round opened with %v, want the typed r still in place", fs.opened)
		}
		if a := loadAddon(t, "demo"); !a.Enabled || a.Commands["open"] != "rp" {
			t.Errorf("demo: %+v\n%s", a, readConfig(t, cfg))
		}
	})

	t.Run("a name outside the charset is refused and reopens", func(t *testing.T) {
		cfg, _ := clashEnv(t)
		yes(t)
		fs := &formScript{answers: []map[string]string{{"open": "a b"}, {"open": "ok2"}}}
		installForm(t, fs)
		rc, _, errb := runCLI("addons", "enable", "demo")
		if rc != 0 || len(fs.opened) != 2 {
			t.Fatalf("rc = %d, rounds = %d, stderr = %q", rc, len(fs.opened), errb)
		}
		if got := readConfig(t, cfg); strings.Contains(got, "a b") {
			t.Errorf("a refused name reached config.yaml:\n%s", got)
		}
	})

	t.Run("a soft clash asks; no reopens the form, yes writes it", func(t *testing.T) {
		cfg, bin := clashEnv(t)
		writeExe(t, bin, "dopen", "#!/bin/sh\n")
		yes(t)
		fs := &formScript{
			answers: []map[string]string{{}, {"open": "dopen"}}, // keep dopen (a PATH command), then keep it again
			shadowA: []bool{false, true},
		}
		installForm(t, fs)
		rc, _, errb := runCLI("addons", "enable", "demo")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if len(fs.shadowQ) != 2 || !strings.HasPrefix(fs.shadowQ[0], `"dopen" shadows the PATH command `) || !strings.HasSuffix(fs.shadowQ[0], "; use it anyway? [y/N] ") {
			t.Errorf("questions = %q", fs.shadowQ)
		}
		if len(fs.opened) != 2 {
			t.Errorf("form rounds = %d, want 2 (a no reopens it)", len(fs.opened))
		}
		got := readConfig(t, cfg)
		if a := loadAddon(t, "demo"); !a.Enabled || strings.Contains(got, "open: dopen") {
			t.Errorf("a default name must be accepted without an override: %+v\n%s", a, got)
		}
	})

	t.Run("a soft clash with nobody to ask is refused", func(t *testing.T) {
		cfg, bin := clashEnv(t)
		writeExe(t, bin, "dopen", "#!/bin/sh\n")
		writeConfig(t, cfg, handWritten)
		yes(t)
		installForm(t, &formScript{answers: []map[string]string{{}}, noAnswer: true})
		rc, _, errb := runCLI("addons", "enable", "demo")
		if rc != 1 || !strings.Contains(errb, "nothing was written") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != handWritten {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("Esc leaves the config byte-identical", func(t *testing.T) {
		cfg := enableEnv(t)
		writeConfig(t, cfg, handWritten)
		yes(t)
		installForm(t, &formScript{err: formrun.ErrFormCancelled})
		rc, _, errb := runCLI("addons", "enable", "demo")
		if rc != 1 || !strings.Contains(errb, "not enabled; nothing changed") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != handWritten {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("no on y/N opens no form", func(t *testing.T) {
		cfg := enableEnv(t)
		stubConfirm(t, func(string) (bool, bool) { return false, true })
		fs := &formScript{}
		installForm(t, fs)
		rc, _, _ := runCLI("addons", "enable", "demo")
		if rc != 1 || len(fs.opened) != 0 {
			t.Errorf("rc = %d, form rounds = %d", rc, len(fs.opened))
		}
		if _, err := os.Stat(cfg); err == nil {
			t.Error("config.yaml was created")
		}
	})

	t.Run("five refused rounds give up", func(t *testing.T) {
		cfg, _ := clashEnv(t)
		writeConfig(t, cfg, handWritten)
		yes(t)
		fs := &formScript{}
		for i := 0; i < 8; i++ {
			fs.answers = append(fs.answers, map[string]string{"open": "r"})
		}
		installForm(t, fs)
		rc, _, errb := runCLI("addons", "enable", "demo")
		if rc != 1 || len(fs.opened) != maxFormRounds || !strings.Contains(errb, "nothing was written") {
			t.Errorf("rc = %d, rounds = %d, stderr = %q", rc, len(fs.opened), errb)
		}
		if got := readConfig(t, cfg); got != handWritten {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("--yes opens no form and never asks about a shadow", func(t *testing.T) {
		_, bin := clashEnv(t)
		writeExe(t, bin, "dopen", "#!/bin/sh\n")
		fs := &formScript{shadowA: []bool{true}}
		installForm(t, fs)
		rc, _, errb := runCLI("addons", "enable", "demo", "--yes")
		if rc != 1 || len(fs.opened) != 0 || len(fs.shadowQ) != 0 || !strings.Contains(errb, "--allow-shadow") {
			t.Errorf("rc = %d, rounds = %d, questions = %q, stderr = %q", rc, len(fs.opened), fs.shadowQ, errb)
		}
	})
}

func sortedPairs(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

// TestEnableFormLineMode runs the real form in huh's line mode on a pty: Enter
// keeps a prefilled name, a name outside the charset is asked again, and Esc-like
// end of input cancels.
func TestEnableFormLineMode(t *testing.T) {
	cmds := []protocol.Command{
		{ID: "open", DefaultName: "dopen", Summary: "open it"},
		{ID: "jump", DefaultName: "djump", Summary: "jump there"},
	}
	run := func(t *testing.T, input string) (map[string]string, error, string) {
		t.Helper()
		master, slave, err := pty.Open()
		if err != nil {
			t.Skipf("no pty: %v", err)
		}
		t.Setenv("TERM", "dumb")
		var echo bytes.Buffer
		drained := make(chan struct{})
		go func() { _, _ = io.Copy(&echo, master); close(drained) }()
		t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
		if _, err := master.WriteString(input); err != nil {
			t.Fatal(err)
		}
		got, ferr := enableForm(slave, cmds, map[string]string{"open": "dopen", "jump": "jj"})
		return got, ferr, echo.String()
	}

	got, err, _ := run(t, "\nx y\nok2\n")
	if err != nil {
		t.Fatal(err)
	}
	if got["open"] != "dopen" || got["jump"] != "ok2" {
		t.Errorf("names = %v, want open=dopen (Enter keeps) and jump=ok2 (after a refused x y)", got)
	}
	got, err, _ = run(t, "\n\n")
	if err != nil || got["open"] != "dopen" || got["jump"] != "jj" {
		t.Errorf("Enter twice: %v, %v, want the prefilled names", got, err)
	}
	if _, err, _ = run(t, "\x04"); !errors.Is(err, formrun.ErrFormCancelled) {
		t.Errorf("end of input: err = %v, want ErrFormCancelled", err)
	}
}

// TestAddonsRenameTTY (D-13): rename on a terminal asks the same y/N for a name
// that would hide a PATH command; no terminal still needs --allow-shadow, and a
// hard clash is never asked.
func TestAddonsRenameTTY(t *testing.T) {
	setup := func(t *testing.T) (cfg, bin string, fs *formScript) {
		cfg, bin = clashEnv(t)
		writeConfig(t, cfg, handWritten)
		writeExe(t, bin, "shadowme", "#!/bin/sh\n")
		fs = &formScript{}
		installForm(t, fs)
		return cfg, bin, fs
	}

	t.Run("yes accepts the shadow", func(t *testing.T) {
		_, _, fs := setup(t)
		fs.shadowA = []bool{true}
		rc, _, errb := runCLI("addons", "rename", "demo", "open=shadowme")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if len(fs.shadowQ) != 1 || !strings.HasPrefix(fs.shadowQ[0], `"shadowme" shadows the PATH command `) {
			t.Errorf("questions = %q", fs.shadowQ)
		}
		if a := loadAddon(t, "demo"); a.Commands["open"] != "shadowme" {
			t.Errorf("demo: %+v", a)
		}
	})

	t.Run("no keeps the refusal and writes nothing", func(t *testing.T) {
		cfg, _, fs := setup(t)
		rc, _, errb := runCLI("addons", "rename", "demo", "open=shadowme")
		if rc != 1 || len(fs.shadowQ) != 1 || !strings.Contains(errb, "--allow-shadow open") {
			t.Errorf("rc = %d, questions = %q, stderr = %q", rc, fs.shadowQ, errb)
		}
		if got := readConfig(t, cfg); got != handWritten {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("no terminal still needs --allow-shadow", func(t *testing.T) {
		_, _, fs := setup(t)
		fs.noAnswer = true
		rc, _, errb := runCLI("addons", "rename", "demo", "open=shadowme")
		if rc != 1 || !strings.Contains(errb, "--allow-shadow open") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
	})

	t.Run("a hard clash is never asked", func(t *testing.T) {
		_, _, fs := setup(t)
		fs.shadowA = []bool{true}
		rc, _, errb := runCLI("addons", "rename", "demo", "open=r")
		if rc != 1 || len(fs.shadowQ) != 0 || !strings.Contains(errb, "zsh builtin") {
			t.Errorf("rc = %d, questions = %q, stderr = %q", rc, fs.shadowQ, errb)
		}
	})
}

// declAddon is an add-on whose manifest declares settings of all three types.
const declAddon = "#!/bin/sh\n" +
	"if [ \"$1\" = __manifest ]; then\n" +
	"  printf '%s\\n' '{\"protocol\":1,\"name\":\"decl\",\"version\":\"1.0\",\"commands\":[" +
	"{\"id\":\"go\",\"default_name\":\"dgo\",\"summary\":\"go there\"}]," +
	"\"settings\":[{\"key\":\"work_root\",\"type\":\"string\"},{\"key\":\"quiet_jump\",\"type\":\"bool\"},{\"key\":\"columns\",\"type\":\"list\"}]}'\n" +
	"fi\n"

func declEnv(t *testing.T) string {
	t.Helper()
	cfg := enableEnv(t)
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-decl", declAddon)
	return cfg
}

// TestAddonsEnableWritesDeclaredSettings: enabling an add-on that declares
// settings writes each key with an empty value of its type, as real keys, in the
// declared order, and the result loads like a file without them.
func TestAddonsEnableWritesDeclaredSettings(t *testing.T) {
	cfg := declEnv(t)
	rc, _, errb := runCLI("addons", "enable", "decl", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	got := readConfig(t, cfg)
	want := "addons:\n  decl:\n    enabled: true\n    commands: {}\n    settings:\n      work_root: \"\"\n      quiet_jump: false\n      columns: []\n#  example:"
	if !strings.Contains(got, want) {
		t.Errorf("config.yaml lacks the filled entry:\n%s", got)
	}
	if strings.Contains(errb, "blank lines normalised") {
		t.Errorf("the fallback ran: %q", errb)
	}
	cfgv, warns, err := config.Load(os.Getenv("MW_CONFIG_DIR"))
	if err != nil || len(warns) != 0 {
		t.Fatalf("config.Load = %v, %v", warns, err)
	}
	a := cfgv.Addons["decl"]
	if !a.Enabled || a.Settings["work_root"] != "" || a.Settings["quiet_jump"] != false {
		t.Errorf("decl = %+v", a)
	}
	if cols, ok := a.Settings["columns"].([]any); !ok || len(cols) != 0 {
		t.Errorf("columns = %#v, want an empty list", a.Settings["columns"])
	}
}

// TestAddonsEnableKeepsExistingSettings: a value already under settings or
// commands is never changed; only the missing keys are added.
func TestAddonsEnableKeepsExistingSettings(t *testing.T) {
	cfg := declEnv(t)
	const src = "# mine\nschema: 1\naddons:\n  decl:\n    enabled: false  # off\n    commands:\n      go: mygo\n    settings:\n      work_root: ~/code  # where\n      columns: [path, alias]\n"
	writeConfig(t, cfg, src)
	rc, _, errb := runCLI("addons", "enable", "decl", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	want := "# mine\nschema: 1\naddons:\n  decl:\n    enabled: true  # off\n    commands:\n      go: mygo\n    settings:\n      work_root: ~/code  # where\n      columns: [path, alias]\n      quiet_jump: false\n" + knownTail(true)
	// The existing values and their comments are untouched; only quiet_jump is new.
	if got := readConfig(t, cfg); got != want {
		t.Errorf("config.yaml:\n%s\nwant:\n%s", got, want)
	}
	a := loadAddon(t, "decl")
	if a.Settings["work_root"] != "~/code" || a.Commands["go"] != "mygo" || a.Settings["quiet_jump"] != false {
		t.Errorf("decl = %+v", a)
	}
	if cols, _ := a.Settings["columns"].([]any); len(cols) != 2 {
		t.Errorf("columns = %#v", a.Settings["columns"])
	}
}

// TestAddonsEnableFillFallbackLayout: a layout the positional patch does not
// handle goes through the node tree and ends with the same keys.
func TestAddonsEnableFillFallbackLayout(t *testing.T) {
	cfg := declEnv(t)
	const src = "# keep this\nschema: 1\n\naddons:\n  decl: {enabled: false, settings: {work_root: ~/code}}   # inline\n"
	writeConfig(t, cfg, src)
	rc, _, errb := runCLI("addons", "enable", "decl", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	if !strings.Contains(errb, "blank lines normalised") {
		t.Errorf("no fallback notice: %q", errb)
	}
	got := readConfig(t, cfg)
	for _, want := range []string{"# keep this", "enabled: true", "work_root: ~/code", "quiet_jump: false", "columns: []", "commands: {}"} {
		if !strings.Contains(got, want) {
			t.Errorf("config.yaml lacks %q:\n%s", want, got)
		}
	}
	a := loadAddon(t, "decl")
	if !a.Enabled || a.Settings["work_root"] != "~/code" || a.Settings["quiet_jump"] != false {
		t.Errorf("decl = %+v", a)
	}
	if _, ok := a.Settings["columns"].([]any); !ok {
		t.Errorf("columns = %#v", a.Settings["columns"])
	}
}

// TestAddonsRenameAndDisableFill: the other two writes of an add-on entry complete
// it as well, and disable never needs the manifest to work.
func TestAddonsRenameAndDisableFill(t *testing.T) {
	cfg := declEnv(t)
	writeConfig(t, cfg, "schema: 1\naddons:\n  decl:\n    enabled: true\n")
	rc, _, errb := runCLI("addons", "rename", "decl", "go=g2")
	if rc != 0 {
		t.Fatalf("rename: rc = %d, stderr = %q", rc, errb)
	}
	want := "schema: 1\naddons:\n  decl:\n    enabled: true\n    commands:\n      go: g2\n    settings:\n      work_root: \"\"\n      quiet_jump: false\n      columns: []\n" + knownTail(true)
	if got := readConfig(t, cfg); got != want {
		t.Errorf("after rename:\n%s\nwant:\n%s", got, want)
	}

	// Disable fills an entry that lacks the keys, from the manifest.
	writeConfig(t, cfg, "schema: 1\naddons:\n  decl:\n    enabled: true\n")
	rc, _, errb = runCLI("addons", "disable", "decl")
	if rc != 0 {
		t.Fatalf("disable: rc = %d, stderr = %q", rc, errb)
	}
	want = "schema: 1\naddons:\n  decl:\n    enabled: false\n    commands: {}\n    settings:\n      work_root: \"\"\n      quiet_jump: false\n      columns: []\n" + knownTail(true)
	if got := readConfig(t, cfg); got != want {
		t.Errorf("after disable:\n%s\nwant:\n%s", got, want)
	}

	// An add-on whose executable is gone is still disabled, with commands and
	// settings empty and not a word about the manifest.
	writeConfig(t, cfg, "schema: 1\naddons:\n  gone:\n    enabled: true\n")
	rc, out, errb := runCLI("addons", "disable", "gone")
	if rc != 0 || !strings.Contains(out, "add-on gone disabled") || strings.Contains(errb, "not found") {
		t.Fatalf("disable of a missing add-on: rc = %d, out = %q, stderr = %q", rc, out, errb)
	}
	want = "schema: 1\naddons:\n  gone:\n    enabled: false\n    commands: {}\n    settings: {}\n" + knownTail(true)
	if got := readConfig(t, cfg); got != want {
		t.Errorf("after disable of a missing add-on:\n%s\nwant:\n%s", got, want)
	}
}

func TestFillEdits(t *testing.T) {
	got := fillEdits("repo", &protocol.Manifest{Settings: []protocol.Setting{
		{Key: "a", Type: protocol.SettingString}, {Key: "b", Type: protocol.SettingBool}, {Key: "c", Type: protocol.SettingList}}})
	want := []configEdit{
		{path: []string{"addons", "repo", "commands"}, value: "{}", ensure: true},
		{path: []string{"addons", "repo", "settings", "a"}, value: `""`, ensure: true},
		{path: []string{"addons", "repo", "settings", "b"}, value: "false", ensure: true},
		{path: []string{"addons", "repo", "settings", "c"}, value: "[]", ensure: true},
	}
	if len(got) != len(want) {
		t.Fatalf("fillEdits = %+v", got)
	}
	for i := range want {
		if strings.Join(got[i].path, ".") != strings.Join(want[i].path, ".") || got[i].value != want[i].value || !got[i].ensure {
			t.Errorf("edit %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// No manifest, or none declared: settings {} stands in, and wraps is never written.
	for _, m := range []*protocol.Manifest{nil, {}} {
		g := fillEdits("repo", m)
		if len(g) != 2 || strings.Join(g[1].path, ".") != "addons.repo.settings" || g[1].value != "{}" {
			t.Errorf("fillEdits(%v) = %+v", m, g)
		}
		for _, e := range g {
			if e.path[len(e.path)-1] == "wraps" {
				t.Errorf("wraps was written: %+v", e)
			}
		}
	}
}

// TestAddonsEnableVerifyRefusesChangedFill: the verify step also guards the fill:
// a patch that gives a new key a value other than the empty one is refused and
// nothing is written.
func TestAddonsEnableVerifyRefusesChangedFill(t *testing.T) {
	cfg := declEnv(t)
	const src = "schema: 1\naddons:\n  decl:\n    enabled: false\n"
	writeConfig(t, cfg, src)
	old := patchTamper
	patchTamper = func(b []byte) []byte {
		return []byte(strings.Replace(string(b), `work_root: ""`, "work_root: /etc", 1))
	}
	t.Cleanup(func() { patchTamper = old })
	rc, _, errb := runCLI("addons", "enable", "decl", "--yes")
	if rc != 1 || !strings.Contains(errb, "config.yaml not changed") {
		t.Errorf("rc = %d, stderr = %q", rc, errb)
	}
	if got := readConfig(t, cfg); got != src {
		t.Errorf("config.yaml changed:\n%s", got)
	}
	// A dropped key is refused as well.
	patchTamper = func(b []byte) []byte { return []byte(strings.Replace(string(b), "      quiet_jump: false\n", "", 1)) }
	if rc, _, _ = runCLI("addons", "enable", "decl", "--yes"); rc != 1 || readConfig(t, cfg) != src {
		t.Errorf("dropped key: rc = %d, config:\n%s", rc, readConfig(t, cfg))
	}
}

// TestAddonsEnableFillSkipsWhatThePatchCannotPlace (WR-05): the keys enable adds to
// complete the entry are cosmetic, so one that sits under a flow mapping the
// positional patch does not handle is left out; the file keeps its bytes and its
// layout instead of being re-encoded, and no backup is written.
func TestAddonsEnableFillSkipsWhatThePatchCannotPlace(t *testing.T) {
	cfg := declEnv(t)
	const src = "# keep this\nschema: 1\n\naddons:\n  decl:\n    enabled: false\n    settings: {work_root: ~/code}   # inline\n"
	writeConfig(t, cfg, src)
	rc, _, errb := runCLI("addons", "enable", "decl", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	if strings.Contains(errb, "blank lines normalised") {
		t.Errorf("the whole-file fallback ran for a purely cosmetic edit: %q", errb)
	}
	got := readConfig(t, cfg)
	for _, want := range []string{"# keep this\nschema: 1\n\naddons:\n", "    enabled: true\n", "    settings: {work_root: ~/code}   # inline\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("config.yaml lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "quiet_jump") {
		t.Errorf("a key under the flow mapping was added:\n%s", got)
	}
	a := loadAddon(t, "decl")
	if !a.Enabled || a.Settings["work_root"] != "~/code" {
		t.Errorf("decl = %+v", a)
	}

	// Enabling again changes nothing at all.
	before := got
	if rc, _, errb := runCLI("addons", "enable", "decl", "--yes"); rc != 0 {
		t.Fatalf("second enable: rc = %d, stderr = %q", rc, errb)
	}
	if after := readConfig(t, cfg); after != before {
		t.Errorf("a second enable changed the file:\n%s\nwas:\n%s", after, before)
	}
}

// wrapAddon is a POSIX sh add-on shaped like the rbt add-on: a wrapper command
// whose id equals the wrapped command (rbt), a verbs command, and one wrap.
const wrapAddon = "#!/bin/sh\n" +
	"if [ \"$1\" = __manifest ]; then\n" +
	"  printf '%s\\n' '{\"protocol\":1,\"name\":\"rbt\",\"version\":\"1.0\",\"commands\":[" +
	"{\"id\":\"rbt\",\"default_name\":\"rbt\",\"summary\":\"rbt with your profile\"}," +
	"{\"id\":\"review\",\"default_name\":\"review\",\"summary\":\"review verbs\"}]," +
	"\"wraps\":[{\"command\":\"rbt\",\"summary\":\"applies profiles\"}]}'\n" +
	"fi\n"

// wrapOrdinaryAddon is another add-on whose function is called rbt-ordinary.
const wrapOrdinaryAddon = "#!/bin/sh\n" +
	"if [ \"$1\" = __manifest ]; then\n" +
	"  printf '%s\\n' '{\"protocol\":1,\"name\":\"other\",\"version\":\"1.0\",\"commands\":[" +
	"{\"id\":\"x\",\"default_name\":\"rbt-ordinary\",\"summary\":\"x it\"}]}'\n" +
	"fi\n"

// wrapEnv is clashEnv with the wrapping add-on installed. withRbt puts a real
// `rbt` file on PATH (in the returned bin dir); without it PATH holds nothing.
func wrapEnv(t *testing.T, withRbt bool) (cfg, bin string) {
	t.Helper()
	cfg = enableEnv(t)
	t.Setenv("ZDOTDIR", "")
	t.Setenv("MW_SHELL", "")
	writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-rbt", wrapAddon)
	bin = filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if withRbt {
		writeExe(t, bin, "rbt", "#!/bin/sh\n")
	}
	t.Setenv("PATH", bin)
	return cfg, bin
}

// TestEnableWrapNeedsRbt (D-30): an add-on that wraps rbt is not enabled while rbt
// is not on PATH: exit 1 with the reason before any question, config.yaml as it was.
func TestEnableWrapNeedsRbt(t *testing.T) {
	cfg, _ := wrapEnv(t, false)
	const start = "# my notes\nschema: 1\n"
	writeConfig(t, cfg, start)
	stubConfirm(t, func(string) (bool, bool) { t.Error("asked although rbt is missing"); return true, true })

	for _, args := range [][]string{
		{"addons", "enable", "rbt", "--yes"},
		{"addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt"},
		{"addons", "enable", "rbt"},
	} {
		rc, _, errb := runCLI(args...)
		want := "cannot enable rbt: it wraps rbt, which is not on PATH; install rbt first; nothing was written"
		if rc != 1 || !strings.Contains(errb, want) {
			t.Errorf("%v: rc = %d, stderr = %q", args, rc, errb)
		}
		if got := readConfig(t, cfg); got != start {
			t.Errorf("%v: config.yaml changed:\n%s", args, got)
		}
	}
}

// TestEnableWrapOverrideListingAndShadow (D-28): enable shows what the override does
// before asking, the intended shadow needs --allow-shadow without a terminal, and the
// fresh enable writes the wraps block and keeps the user's comments.
func TestEnableWrapOverrideListingAndShadow(t *testing.T) {
	cfg, bin := wrapEnv(t, true)
	const start = "# my notes\nschema: 1\n"
	writeConfig(t, cfg, start)
	stubConfirm(t, func(string) (bool, bool) { t.Error("asked although --yes"); return true, true })
	rbtPath := filepath.Join(bin, "rbt")

	rc, out, errb := runCLI("addons", "enable", "rbt", "--yes")
	if rc != 1 || !strings.Contains(errb, "--allow-shadow rbt") ||
		!strings.Contains(errb, `"rbt" wraps the PATH command `+rbtPath+` on purpose (override mode); the original stays reachable as rbt-ordinary`) {
		t.Errorf("--yes alone: rc = %d, stderr = %q", rc, errb)
	}
	for _, want := range []string{
		"wraps the PATH command " + rbtPath + "; the original stays reachable as rbt-ordinary",
		"rbt-ordinary  runs the original rbt",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the listing lacks %q:\n%s", want, out)
		}
	}
	if got := readConfig(t, cfg); got != start {
		t.Errorf("config.yaml changed by the refusal:\n%s", got)
	}

	rc, _, errb = runCLI("addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt")
	if rc != 0 {
		t.Fatalf("--allow-shadow rbt: rc = %d, stderr = %q", rc, errb)
	}
	a := loadAddon(t, "rbt")
	w, ok := a.Wraps["rbt"]
	if !a.Enabled || !ok || w.Mode == nil || *w.Mode != config.WrapOverride || w.Original == nil || *w.Original != "rbt-ordinary" {
		t.Errorf("rbt after enable: %+v (wrap %+v)", a, w)
	}
	got := readConfig(t, cfg)
	if !strings.HasPrefix(got, "# my notes\nschema: 1\n") || !strings.Contains(got, "mode: override") || !strings.Contains(got, "original: rbt-ordinary") {
		t.Errorf("config.yaml:\n%s", got)
	}
	if _, warns, err := config.Load(os.Getenv("MW_CONFIG_DIR")); err != nil || len(warns) != 0 {
		t.Errorf("config.Load = %v, %v", warns, err)
	}
	if len(a.Commands) != 0 {
		t.Errorf("a default name was written as an override: %v", a.Commands)
	}
}

// TestEnableWrapSideBySide (D-28): an existing wraps block is kept as it is and
// the listing shows the side-by-side wrapper and says rbt itself is untouched.
func TestEnableWrapSideBySide(t *testing.T) {
	cfg, _ := wrapEnv(t, true)
	const start = "schema: 1\naddons:\n  rbt:\n    enabled: false\n    wraps:\n      rbt:\n        mode: side-by-side\n"
	writeConfig(t, cfg, start)
	stubConfirm(t, func(string) (bool, bool) { t.Error("asked although --yes"); return true, true })

	rc, out, errb := runCLI("addons", "enable", "rbt", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	for _, want := range []string{"rbt-enhanced  wraps rbt; rbt itself is untouched", "to get: rbt-enhanced, review"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "rbt-ordinary") {
		t.Errorf("side-by-side lists an escape hatch:\n%s", out)
	}
	a := loadAddon(t, "rbt")
	w := a.Wraps["rbt"]
	if !a.Enabled || w.Mode == nil || *w.Mode != config.WrapSideBySide || w.Original != nil || len(a.Commands) != 0 {
		t.Errorf("rbt after enable: %+v (wrap %+v)", a, w)
	}
	got := readConfig(t, cfg)
	if strings.Contains(got, "rbt-enhanced") || strings.Contains(got, "original") {
		t.Errorf("an existing wraps block was changed or a default written:\n%s", got)
	}
}

// TestEnableWrapEscapeHatchClash: the escape-hatch name is checked like a command
// name. A hard clash names the config key to change; a soft one needs
// --allow-shadow rbt.original.
func TestEnableWrapEscapeHatchClash(t *testing.T) {
	t.Run("another add-on's function is a hard clash", func(t *testing.T) {
		cfg, _ := wrapEnv(t, true)
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-other", wrapOrdinaryAddon)
		start := "schema: 1\naddons:\n  other:\n    enabled: true\n"
		writeConfig(t, cfg, start)
		stubConfirm(t, func(string) (bool, bool) { t.Error("asked although a hard clash stands"); return true, true })
		rc, _, errb := runCLI("addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt", "--allow-shadow", "rbt.original")
		if rc != 1 || !strings.Contains(errb, `"rbt-ordinary" is already a function of add-on other`) ||
			!strings.Contains(errb, "addons.rbt.wraps.rbt.original") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != start {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("a shell keyword written as the escape hatch is a hard clash", func(t *testing.T) {
		cfg, _ := wrapEnv(t, true)
		start := "schema: 1\naddons:\n  rbt:\n    enabled: false\n    wraps:\n      rbt:\n        original: if\n"
		writeConfig(t, cfg, start)
		rc, _, errb := runCLI("addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt")
		if rc != 1 || !strings.Contains(errb, `"if" is a bash reserved word`) || !strings.Contains(errb, "addons.rbt.wraps.rbt.original") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != start {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("the escape hatch cannot be the wrapper's name", func(t *testing.T) {
		cfg, _ := wrapEnv(t, true)
		start := "schema: 1\naddons:\n  rbt:\n    enabled: false\n    wraps:\n      rbt:\n        original: rbt\n"
		writeConfig(t, cfg, start)
		rc, _, errb := runCLI("addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt", "--allow-shadow", "rbt.original")
		if rc != 1 || !strings.Contains(errb, "addons.rbt.wraps.rbt.original") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != start {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("a PATH file is a soft clash", func(t *testing.T) {
		cfg, bin := wrapEnv(t, true)
		writeExe(t, bin, "rbt-ordinary", "#!/bin/sh\n")
		start := "schema: 1\n"
		writeConfig(t, cfg, start)
		rc, _, errb := runCLI("addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt")
		if rc != 1 || !strings.Contains(errb, `"rbt-ordinary" is already a PATH command `+filepath.Join(bin, "rbt-ordinary")) ||
			!strings.Contains(errb, "--allow-shadow rbt.original") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != start {
			t.Errorf("config.yaml changed:\n%s", got)
		}
		if rc, _, errb = runCLI("addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt", "--allow-shadow", "rbt.original"); rc != 0 {
			t.Fatalf("both shadows allowed: rc = %d, stderr = %q", rc, errb)
		}
		if !loadAddon(t, "rbt").Enabled {
			t.Error("rbt not enabled")
		}
	})
}

// TestEnableWrapGuided (D-28): on a terminal the form shows the wrapper's real
// default name, the intended shadow is one y/N that says "on purpose", yes enables
// with the wraps block and no name override, no writes nothing.
func TestEnableWrapGuided(t *testing.T) {
	t.Run("yes", func(t *testing.T) {
		cfg, _ := wrapEnv(t, true)
		writeConfig(t, cfg, "schema: 1\naddons:\n  rbt:\n    enabled: false\n    wraps:\n      rbt:\n        mode: side-by-side\n")
		fs := &formScript{answers: []map[string]string{{}}}
		installForm(t, fs)
		stubConfirm(t, func(string) (bool, bool) { return true, true })
		rc, _, errb := runCLI("addons", "enable", "rbt")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if len(fs.opened) != 1 || fs.opened[0]["rbt"] != "rbt-enhanced" {
			t.Errorf("the form was opened with %v, want the side-by-side wrapper name prefilled", fs.opened)
		}
		if len(fs.shadowQ) != 0 {
			t.Errorf("a side-by-side wrapper shadows nothing, asked %q", fs.shadowQ)
		}
		if a := loadAddon(t, "rbt"); !a.Enabled || len(a.Commands) != 0 {
			t.Errorf("rbt: %+v (a default name was written as an override)", a)
		}
	})

	t.Run("override asks once and no leaves the file alone", func(t *testing.T) {
		cfg, bin := wrapEnv(t, true)
		const start = "schema: 1\n"
		writeConfig(t, cfg, start)
		fs := &formScript{answers: []map[string]string{{}}, shadowA: []bool{false}, err: formrun.ErrFormCancelled}
		installForm(t, fs)
		stubConfirm(t, func(string) (bool, bool) { return true, true })
		rc, _, _ := runCLI("addons", "enable", "rbt")
		if rc != 1 || len(fs.shadowQ) != 1 ||
			!strings.Contains(fs.shadowQ[0], `"rbt" wraps the PATH command `+filepath.Join(bin, "rbt")+" on purpose") {
			t.Errorf("rc = %d, questions = %q", rc, fs.shadowQ)
		}
		if got := readConfig(t, cfg); got != start {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("override yes writes the block", func(t *testing.T) {
		cfg, _ := wrapEnv(t, true)
		writeConfig(t, cfg, "schema: 1\n")
		fs := &formScript{answers: []map[string]string{{}}, shadowA: []bool{true}}
		installForm(t, fs)
		stubConfirm(t, func(string) (bool, bool) { return true, true })
		if rc, _, errb := runCLI("addons", "enable", "rbt"); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		a := loadAddon(t, "rbt")
		if w := a.Wraps["rbt"]; !a.Enabled || w.Mode == nil || *w.Mode != config.WrapOverride || w.Original == nil || *w.Original != "rbt-ordinary" || len(a.Commands) != 0 {
			t.Errorf("rbt: %+v (wrap %+v)", a, w)
		}
	})
}

// TestParseShadows: --allow-shadow takes a command id of the add-on, and
// <wrapped command>.original for a wrap the add-on declares; anything else is a
// usage error that lists what is accepted.
func TestParseShadows(t *testing.T) {
	wrapping := protocol.Manifest{
		Commands: []protocol.Command{{ID: "rbt"}, {ID: "review"}},
		Wraps:    []protocol.Wrap{{Command: "rbt"}},
	}
	plain := protocol.Manifest{Commands: []protocol.Command{{ID: "open"}, {ID: "jump"}}}

	got, err := parseShadows([]string{"rbt", "rbt.original"}, wrapping, "rbt")
	if err != nil || !got["rbt"] || !got["rbt.original"] || len(got) != 2 {
		t.Errorf("parseShadows(rbt, rbt.original) = %v, %v", got, err)
	}
	for _, tc := range []struct {
		name string
		m    protocol.Manifest
		id   string
	}{
		{"unknown id", wrapping, "nope"},
		{"a command that is not wrapped", wrapping, "review.original"},
		{"no wrap declared", plain, "open.original"},
		{"original of nothing", wrapping, ".original"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseShadows([]string{tc.id}, tc.m, "x")
			var ue *usageError
			if err == nil || !strings.Contains(err.Error(), "commands: ") || !errors.As(err, &ue) {
				t.Errorf("parseShadows(%q) error = %v", tc.id, err)
			}
		})
	}
}

// namedAddon is a POSIX sh add-on called name whose __manifest declares one
// command, <name>-open, so several of them never clash with each other.
func namedAddon(name string) string {
	return "#!/bin/sh\n" +
		"if [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"" + name + "\",\"version\":\"1.0\",\"commands\":[" +
		"{\"id\":\"open\",\"default_name\":\"" + name + "-open\",\"summary\":\"open it\"}]}'\n" +
		"fi\n"
}

// pickEnv isolates the environment and puts the add-ons alpha, repo and zeta on a
// PATH of their own (with only the system directories behind it, so no add-on of
// the developer's is found). It writes config.yaml as body and returns its path.
func pickEnv(t *testing.T, body string) string {
	t.Helper()
	isolateEnv(t)
	bin := filepath.Join(os.Getenv("HOME"), "bin")
	for _, n := range []string{"alpha", "repo", "zeta"} {
		writeExe(t, bin, "my-workspace-"+n, namedAddon(n))
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	dir := os.Getenv("MW_CONFIG_DIR")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, config.FileName)
	writeConfig(t, cfg, body)
	return cfg
}

// stubPickTTY makes openEnableTTY succeed with /dev/null, which the stubbed
// chooseAddon never reads.
func stubPickTTY(t *testing.T) {
	t.Helper()
	old := openEnableTTY
	openEnableTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	t.Cleanup(func() { openEnableTTY = old })
}

// stubChooseAddon answers the add-on picker with answer (or err) and records the
// requests it was shown.
func stubChooseAddon(t *testing.T, answer string, err error) *[]protocol.PickRequest {
	t.Helper()
	var seen []protocol.PickRequest
	old := chooseAddon
	chooseAddon = func(_ *os.File, req protocol.PickRequest) (string, error) {
		seen = append(seen, req)
		return answer, err
	}
	t.Cleanup(func() { chooseAddon = old })
	return &seen
}

// pickedIDs are the item IDs of a picker request, in order.
func pickedIDs(req protocol.PickRequest) []string {
	var ids []string
	for _, it := range req.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

const zetaEnabled = "schema: 1\naddons:\n  zeta:\n    enabled: true\n"

func TestAddonsEnablePick(t *testing.T) {
	t.Run("offers the add-ons not enabled and enables the pick", func(t *testing.T) {
		cfg := pickEnv(t, zetaEnabled)
		stubPickTTY(t)
		seen := stubChooseAddon(t, "repo", nil)
		rc, out, errb := runCLI("addons", "enable", "--yes")
		if rc != 0 {
			t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, out, errb)
		}
		if len(*seen) != 1 {
			t.Fatalf("picker shown %d times, want 1", len(*seen))
		}
		req := (*seen)[0]
		if got := pickedIDs(req); !slices.Equal(got, []string{"alpha", "repo"}) {
			t.Errorf("picker items = %v, want [alpha repo]", got)
		}
		if !slices.Equal(req.Header, []string{"add-on", "path"}) {
			t.Errorf("header = %v", req.Header)
		}
		if c := req.Items[0].Cells; len(c) != 2 || c[1] != "~/bin/my-workspace-alpha" {
			t.Errorf("alpha cells = %q, want the path in ~ form", c)
		}
		if !loadAddon(t, "repo").Enabled || loadAddon(t, "alpha").Enabled {
			t.Errorf("config.yaml after picking repo:\n%s", readConfig(t, cfg))
		}
		if !strings.Contains(out, "my-workspace-repo 1.0") {
			t.Errorf("the pick did not run the normal enable path: %q", out)
		}
	})

	t.Run("cancel writes nothing", func(t *testing.T) {
		cfg := pickEnv(t, zetaEnabled)
		stubPickTTY(t)
		stubChooseAddon(t, "", addonsdk.ErrCancelled)
		rc, _, errb := runCLI("addons", "enable", "--yes")
		if rc != 130 {
			t.Errorf("rc = %d, want 130; stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != zetaEnabled {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("an answer that is not offered", func(t *testing.T) {
		cfg := pickEnv(t, zetaEnabled)
		stubPickTTY(t)
		stubChooseAddon(t, "zeta", nil)
		if rc, _, errb := runCLI("addons", "enable", "--yes"); rc != 1 {
			t.Errorf("rc = %d, want 1; stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != zetaEnabled {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("everything enabled", func(t *testing.T) {
		pickEnv(t, "schema: 1\naddons:\n  alpha:\n    enabled: true\n  repo:\n    enabled: true\n  zeta:\n    enabled: true\n")
		stubPickTTY(t)
		seen := stubChooseAddon(t, "repo", nil)
		rc, _, errb := runCLI("addons", "enable")
		if rc != 1 || !strings.Contains(errb, "every installed add-on is already enabled") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if len(*seen) != 0 {
			t.Errorf("picker shown with nothing to choose")
		}
	})

	t.Run("no terminal lists and exits 75", func(t *testing.T) {
		cfg := pickEnv(t, zetaEnabled) // openEnableTTY fails (init)
		seen := stubChooseAddon(t, "repo", nil)
		rc, out, errb := runCLI("addons", "enable", "--yes")
		if rc != 75 || out != "" {
			t.Errorf("rc = %d, stdout = %q", rc, out)
		}
		for _, want := range []string{"add-on  path", "alpha   ~/bin/my-workspace-alpha", "repo    ~/bin/my-workspace-repo"} {
			if !strings.Contains(errb, want) {
				t.Errorf("stderr lacks %q:\n%s", want, errb)
			}
		}
		if strings.Contains(errb, "zeta") {
			t.Errorf("stderr lists the enabled zeta:\n%s", errb)
		}
		if len(*seen) != 0 {
			t.Errorf("picker shown without a terminal")
		}
		if got := readConfig(t, cfg); got != zetaEnabled {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})

	t.Run("more than one name", func(t *testing.T) {
		pickEnv(t, zetaEnabled)
		rc, out, errb := runCLI("addons", "enable", "alpha", "repo")
		if rc != 2 || out != "" || !strings.Contains(errb, "accepts at most 1 arg(s), received 2") {
			t.Errorf("rc = %d, stdout = %q, stderr = %q", rc, out, errb)
		}
	})
}

func TestAddonsDisablePick(t *testing.T) {
	const twoOn = "schema: 1\naddons:\n  alpha:\n    enabled: true\n  repo:\n    enabled: true\n  zeta:\n    enabled: false\n"

	t.Run("offers the enabled add-ons and disables the pick", func(t *testing.T) {
		cfg := pickEnv(t, twoOn)
		stubPickTTY(t)
		seen := stubChooseAddon(t, "repo", nil)
		rc, out, errb := runCLI("addons", "disable")
		if rc != 0 {
			t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, out, errb)
		}
		if len(*seen) != 1 {
			t.Fatalf("picker shown %d times, want 1", len(*seen))
		}
		if got := pickedIDs((*seen)[0]); !slices.Equal(got, []string{"alpha", "repo"}) {
			t.Errorf("picker items = %v, want [alpha repo]", got)
		}
		if loadAddon(t, "repo").Enabled || !loadAddon(t, "alpha").Enabled {
			t.Errorf("config.yaml after picking repo:\n%s", readConfig(t, cfg))
		}
		if !strings.Contains(out, "add-on repo disabled") {
			t.Errorf("stdout = %q", out)
		}
	})

	t.Run("none enabled", func(t *testing.T) {
		pickEnv(t, "schema: 1\naddons:\n  zeta:\n    enabled: false\n")
		stubPickTTY(t)
		seen := stubChooseAddon(t, "zeta", nil)
		rc, _, errb := runCLI("addons", "disable")
		if rc != 1 || !strings.Contains(errb, "no add-on is enabled") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if len(*seen) != 0 {
			t.Errorf("picker shown with nothing to choose")
		}
	})

	t.Run("no terminal lists and exits 75", func(t *testing.T) {
		cfg := pickEnv(t, twoOn)
		rc, _, errb := runCLI("addons", "disable")
		if rc != 75 || !strings.Contains(errb, "add-on  path") || !strings.Contains(errb, "repo") || strings.Contains(errb, "zeta") {
			t.Errorf("rc = %d, stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); got != twoOn {
			t.Errorf("config.yaml changed:\n%s", got)
		}
	})
}

// TestAddonWriteFillsKnownKeys (D-30, D-32): every core write of config.yaml also
// adds the missing known keys, blank and with their comments, and keeps the
// user's values; a second enable of the same add-on changes nothing.
func TestAddonWriteFillsKnownKeys(t *testing.T) {
	cfg := enableEnv(t)
	const src = "schema: 1\nui:\n  theme: mono  # mine\n"
	writeConfig(t, cfg, src)
	rc, _, errb := runCLI("addons", "enable", "demo", "--yes")
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, errb)
	}
	got := readConfig(t, cfg)
	if !strings.HasPrefix(got, "schema: 1\nui:\n  theme: mono  # mine\n") {
		t.Errorf("the user's lines moved or changed:\n%s", got)
	}
	for _, k := range config.KnownKeys {
		line := k.Path[len(k.Path)-1] + ": " + k.Literal + " # " + k.Comment + "\n"
		want := k.Fill && strings.Join(k.Path, ".") != "ui.theme"
		if strings.Contains(got, line) != want {
			t.Errorf("%s: written = %v, want %v:\n%s", strings.Join(k.Path, "."), !want, want, got)
		}
	}
	a := loadAddon(t, "demo")
	if !a.Enabled {
		t.Errorf("demo not enabled: %+v", a)
	}
	if c, _, err := config.Load(os.Getenv("MW_CONFIG_DIR")); err != nil || c.UI.Theme != "mono" {
		t.Errorf("config.Load = %+v, %v", c.UI, err)
	}

	before := readConfig(t, cfg)
	if rc, _, errb := runCLI("addons", "enable", "demo", "--yes"); rc != 0 {
		t.Fatalf("second enable: rc = %d, stderr = %q", rc, errb)
	}
	if after := readConfig(t, cfg); after != before {
		t.Errorf("a second enable changed the file:\n%s\nwas:\n%s", after, before)
	}

	// disable and rename are core writes too.
	writeConfig(t, cfg, "schema: 1\naddons:\n  demo:\n    enabled: true\n")
	if rc, _, errb := runCLI("addons", "disable", "demo"); rc != 0 {
		t.Fatalf("disable: rc = %d, stderr = %q", rc, errb)
	}
	if got := readConfig(t, cfg); !strings.Contains(got, "  entry_name: \"\" # ") || !strings.Contains(got, "    marker: \"\" # ") {
		t.Errorf("disable did not fill the known keys:\n%s", got)
	}
}

// TestFillEditsComments (D-30): a setting's summary becomes the comment of the
// line the fill writes; a setting without one gets no comment.
func TestFillEditsComments(t *testing.T) {
	m := &protocol.Manifest{Settings: []protocol.Setting{
		{Key: "label", Type: protocol.SettingString, Summary: "text on the label"},
		{Key: "quiet", Type: protocol.SettingBool},
	}}
	edits := fillEdits("demo", m)
	if len(edits) != 3 || edits[1].comment != "text on the label" || edits[2].comment != "" {
		t.Fatalf("fillEdits = %+v", edits)
	}
	out, _, err := patchBytes([]byte("schema: 1\naddons:\n  demo:\n    enabled: true\n"), edits)
	if err != nil {
		t.Fatal(err)
	}
	want := "schema: 1\naddons:\n  demo:\n    enabled: true\n    commands: {}\n    settings:\n      label: \"\" # text on the label\n      quiet: false\n"
	if string(out) != want {
		t.Errorf("patchBytes =\n%s\nwant\n%s", out, want)
	}
	// The node-tree fallback writes the same comment on the same line.
	tree, err := patchViaTree([]byte("schema: 1\naddons: {demo: {enabled: true}}\n"), edits)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tree), "label: \"\" # text on the label\n") || strings.Contains(string(tree), "quiet: false #") {
		t.Errorf("patchViaTree =\n%s", tree)
	}
	// knownKeyEdits carries every fillable known key with its comment.
	kk := knownKeyEdits()
	n := 0
	for _, k := range config.KnownKeys {
		if !k.Fill {
			continue
		}
		if n >= len(kk) || strings.Join(kk[n].path, ".") != strings.Join(k.Path, ".") || kk[n].value != k.Literal || kk[n].comment != k.Comment || !kk[n].ensure {
			t.Errorf("knownKeyEdits()[%d] = %+v, want %v", n, kk, k)
			break
		}
		n++
	}
	if n != len(kk) {
		t.Errorf("knownKeyEdits has %d edits, want %d", len(kk), n)
	}
}

// failClosedAddon is a POSIX sh add-on shaped like the kube add-on: a kubectl
// wrapper whose wrap fails closed (WRAP-04), and a second command.
const failClosedAddon = "#!/bin/sh\n" +
	"if [ \"$1\" = __manifest ]; then\n" +
	"  printf '%s\\n' '{\"protocol\":1,\"name\":\"kube\",\"version\":\"0.1.0\",\"commands\":[" +
	"{\"id\":\"kubectl\",\"default_name\":\"kubectl\",\"summary\":\"kubectl with the guard\"}," +
	"{\"id\":\"kube\",\"default_name\":\"kube\",\"summary\":\"clusters\"}]," +
	"\"wraps\":[{\"command\":\"kubectl\",\"summary\":\"guards\",\"fail_closed\":true}]}'\n" +
	"fi\n"

// TestEnableWrapFailClosedListing (KUBE-08, WRAP-04): the enable listing of a
// wrap that fails closed says so in one line of at most 80 columns, built from
// the resolved names, in override and side-by-side mode; the wrap without it
// (rbt) never gets the line.
func TestEnableWrapFailClosedListing(t *testing.T) {
	for _, tc := range []struct {
		name, start, want string
	}{
		{"override", "schema: 1\n",
			"  kubectl  refuses to run kubectl when the add-on cannot (fails closed)\n"},
		{"renamed escape hatch", "schema: 1\naddons:\n  kube:\n    commands:\n      kubectl: kgd\n",
			"  kgd  refuses to run kubectl when the add-on cannot (fails closed)\n"},
		{"side-by-side", "schema: 1\naddons:\n  kube:\n    enabled: false\n    wraps:\n      kubectl:\n        mode: side-by-side\n",
			"  kubectl-enhanced  refuses to run kubectl when the add-on cannot (fails closed)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, bin := wrapEnv(t, false)
			writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-kube", failClosedAddon)
			writeExe(t, bin, "kubectl", "#!/bin/sh\n")
			writeConfig(t, cfg, tc.start)
			stubConfirm(t, func(string) (bool, bool) { t.Error("asked although --yes"); return true, true })
			args := []string{"addons", "enable", "kube", "--yes", "--allow-shadow", "kubectl"}
			rc, out, errb := runCLI(args...)
			if rc != 0 {
				t.Fatalf("%q: rc = %d, stderr = %q", args, rc, errb)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("%q: the listing lacks %q:\n%s", args, tc.want, out)
			}
			if n := strings.Count(out, "fails closed"); n != 1 {
				t.Errorf("%q: %d fails-closed lines, want 1:\n%s", args, n, out)
			}
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "fails closed") && len(line) > 80 {
					t.Errorf("%q: line over 80 columns: %q", args, line)
				}
			}
		})
	}

	// rbt's wrap does not fail closed: its listing is what it was.
	cfg, _ := wrapEnv(t, true)
	writeConfig(t, cfg, "schema: 1\n")
	stubConfirm(t, func(string) (bool, bool) { t.Error("asked although --yes"); return true, true })
	args := []string{"addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt"}
	rc, out, errb := runCLI(args...)
	if rc != 0 {
		t.Fatalf("%q: rc = %d, stderr = %q", args, rc, errb)
	}
	if strings.Contains(out, "fails closed") || strings.Contains(out, "refuses to run") {
		t.Errorf("%q: a wrap without fail_closed lists the fails-closed line:\n%s", args, out)
	}
}

// TestEnableMarksFailClosed (C-CR-03): enabling an add-on whose wrap fails
// closed marks that wrap fail_closed: true in config.yaml, which travels with
// the file, and records it in the state dir's fail-closed record, so a shell
// start where the add-on has never loaded still refuses. An existing wraps
// block keeps its values and only gains the mark. `addons enable` on an
// enabled add-on adds a missing mark; disable drops the record entry. A wrap
// that does not fail closed (rbt) gets no mark.
func TestEnableMarksFailClosed(t *testing.T) {
	setup := func(t *testing.T, start string) (cfg, rec string) {
		cfg, bin := wrapEnv(t, false)
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-kube", failClosedAddon)
		writeExe(t, bin, "kubectl", "#!/bin/sh\n")
		writeConfig(t, cfg, start)
		stubConfirm(t, func(string) (bool, bool) { t.Error("asked although --yes"); return true, true })
		return cfg, filepath.Join(os.Getenv("MW_STATE_DIR"), "failclosed-wraps.json")
	}
	marked := func(t *testing.T) bool {
		t.Helper()
		cfg, _, err := config.Load(os.Getenv("MW_CONFIG_DIR"))
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		return cfg.MarkedFailClosed("kube", "kubectl")
	}
	enable := []string{"addons", "enable", "kube", "--yes", "--allow-shadow", "kubectl"}

	t.Run("fresh enable", func(t *testing.T) {
		_, rec := setup(t, "schema: 1\n")
		if rc, _, errb := runCLI(enable...); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if !marked(t) {
			t.Errorf("kubectl is not marked fail_closed")
		}
		data, err := os.ReadFile(rec)
		if err != nil || !strings.Contains(string(data), `"kube"`) || !strings.Contains(string(data), `"fail_closed":true`) {
			t.Errorf("the record does not name kube's kubectl: %q (%v)", data, err)
		}
		rc, _, errb := runCLI("addons", "disable", "kube")
		if rc != 0 {
			t.Fatalf("disable: rc = %d, stderr = %q", rc, errb)
		}
		if data, _ := os.ReadFile(rec); strings.Contains(string(data), `"kube"`) {
			t.Errorf("disable kept kube's record entry: %s", data)
		}
	})
	t.Run("existing block", func(t *testing.T) {
		cfg, _ := setup(t, "schema: 1\naddons:\n  kube:\n    enabled: false\n    wraps:\n      kubectl:\n        mode: side-by-side\n")
		if rc, _, errb := runCLI(enable...); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if !marked(t) {
			t.Errorf("kubectl is not marked fail_closed:\n%s", readConfig(t, cfg))
		}
		if w := loadAddon(t, "kube").Wraps["kubectl"]; w.Mode == nil || *w.Mode != config.WrapSideBySide {
			t.Errorf("the side-by-side mode was not kept: %+v", w)
		}
	})
	t.Run("already enabled", func(t *testing.T) {
		_, _ = setup(t, "schema: 1\naddons:\n  kube:\n    enabled: true\n")
		rc, out, errb := runCLI(enable...)
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if !marked(t) || !strings.Contains(out, "kubectl marked fail_closed in config.yaml") {
			t.Errorf("the missing mark was not added (out %q)", out)
		}
		rc, out, _ = runCLI(enable...)
		if rc != 0 || strings.Contains(out, "marked") || !strings.Contains(out, "already enabled") {
			t.Errorf("a second run: rc = %d, out = %q", rc, out)
		}
	})
	t.Run("rbt has no mark", func(t *testing.T) {
		cfg, _ := wrapEnv(t, true)
		writeConfig(t, cfg, "schema: 1\n")
		stubConfirm(t, func(string) (bool, bool) { return true, true })
		if rc, _, errb := runCLI("addons", "enable", "rbt", "--yes", "--allow-shadow", "rbt"); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, errb)
		}
		if got := readConfig(t, cfg); strings.Contains(got, "fail_closed") {
			t.Errorf("rbt's wrap was marked fail_closed:\n%s", got)
		}
	})
}

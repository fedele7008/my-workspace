package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/addon"
	"my-workspace/internal/config"
	"my-workspace/internal/paths"
	"my-workspace/internal/picker"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

const editOriginal = "schema: 1\ncore:\n  entry_name: mw\n"

// editFixture is an isolated environment with a config.yaml, a temp file as the
// terminal and an editor script. choices answers the broken-file question in
// order; the test fails when it is asked more often than it has answers.
type editFixture struct {
	t       *testing.T
	cfg     string
	stateDi string
	asked   int
}

func newEditFixture(t *testing.T, content string) *editFixture {
	t.Helper()
	isolateEnv(t)
	f := &editFixture{t: t, cfg: filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml"), stateDi: os.Getenv("MW_STATE_DIR")}
	if content != "" {
		if err := os.MkdirAll(filepath.Dir(f.cfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.cfg, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tty, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	old := openTTY
	openTTY = func() (*os.File, error) { return os.Open(tty.Name()) }
	t.Cleanup(func() { openTTY = old })
	return f
}

// choices replaces the edit-choice seam with a fixed list of answers.
func (f *editFixture) choices(answers ...byte) {
	old := editChoice
	f.t.Cleanup(func() { editChoice = old })
	editChoice = func(*os.File) byte {
		if f.asked >= len(answers) {
			f.t.Fatalf("asked %d times, only %d answers prepared", f.asked+1, len(answers))
		}
		f.asked++
		return answers[f.asked-1]
	}
}

// editor installs an sh script as $EDITOR; $f is the file, $n the 1-based run.
func (f *editFixture) editor(body string) {
	f.t.Helper()
	dir := f.t.TempDir()
	counter := filepath.Join(dir, "count")
	p := filepath.Join(dir, "ed.sh")
	script := "#!/bin/sh\nfor f; do :; done\nn=$(cat '" + counter + "' 2>/dev/null || echo 0)\nn=$((n+1))\necho $n > '" + counter + "'\n" + body
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		f.t.Fatal(err)
	}
	f.t.Setenv("VISUAL", "")
	f.t.Setenv("EDITOR", p)
}

func (f *editFixture) run() (rc int, stdout, stderr string) {
	var out, errb bytes.Buffer
	rc = Run([]string{"config", "edit"}, &out, &errb)
	return rc, out.String(), errb.String()
}

func (f *editFixture) config() string {
	b, err := os.ReadFile(f.cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *editFixture) backups() []string {
	ents, _ := os.ReadDir(filepath.Join(f.stateDi, "backups"))
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func TestConfigEditSaved(t *testing.T) {
	f := newEditFixture(t, editOriginal)
	f.editor("printf 'colour: red\\n' >> \"$f\"\n")
	rc, stdout, stderr := f.run()
	if rc != 0 || stdout != "" {
		t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, stdout, stderr)
	}
	// A key that loads but is unknown: a warning, and still ok.
	if !strings.Contains(stderr, "unknown key") || !strings.Contains(stderr, "config.yaml checked: ok (backup: ") {
		t.Errorf("stderr lacks the ok line:\n%s", stderr)
	}
	if got := f.backups(); len(got) != 1 {
		t.Errorf("backup sessions = %v, want one", got)
	}
}

func TestConfigEditUnchanged(t *testing.T) {
	f := newEditFixture(t, editOriginal)
	f.editor("exit 0\n")
	rc, stdout, stderr := f.run()
	if rc != 0 || stdout != "" || !strings.Contains(stderr, "no changes") {
		t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, stdout, stderr)
	}
	if got := f.backups(); len(got) != 0 {
		t.Errorf("backup folders left: %v", got)
	}
}

func TestConfigEditMissingFileGetsStarter(t *testing.T) {
	f := newEditFixture(t, "")
	f.editor("exit 0\n")
	rc, _, stderr := f.run()
	if rc != 0 || !strings.Contains(stderr, "wrote the starter file") {
		t.Fatalf("rc = %d, stderr = %q", rc, stderr)
	}
	if !strings.Contains(f.config(), "schema") {
		t.Errorf("the starter file was not written:\n%s", f.config())
	}
}

func TestConfigEditBrokenThenEditAgain(t *testing.T) {
	f := newEditFixture(t, editOriginal)
	f.choices('e')
	f.editor("if [ \"$n\" = 1 ]; then printf 'schema: [\\n' > \"$f\"; else printf 'schema: 1\\n' > \"$f\"; fi\n")
	rc, _, stderr := f.run()
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, stderr)
	}
	if f.asked != 1 {
		t.Errorf("asked %d times, want 1", f.asked)
	}
	if !strings.Contains(stderr, "config.yaml line ") || !strings.Contains(stderr, "checked: ok") {
		t.Errorf("stderr lacks the broken line or the final ok:\n%s", stderr)
	}
	if f.config() != "schema: 1\n" {
		t.Errorf("config.yaml = %q", f.config())
	}
}

func TestConfigEditBrokenRestore(t *testing.T) {
	f := newEditFixture(t, editOriginal)
	f.choices('r')
	f.editor("printf 'schema: [\\n' > \"$f\"\n")
	rc, _, stderr := f.run()
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, stderr)
	}
	// The original as the editor opened it: the missing known keys were added
	// before the editor ran (D-32), and restore puts that file back.
	if want := coreFilled(editOriginal) + knownTail(false); f.config() != want {
		t.Errorf("config.yaml = %q, want the original %q", f.config(), want)
	}
	if !strings.Contains(stderr, "restored config.yaml from ") {
		t.Errorf("stderr lacks the restore message:\n%s", stderr)
	}
	if got := f.backups(); len(got) != 1 {
		t.Errorf("backup sessions = %v, want the one that was restored from", got)
	}
}

func TestConfigEditBrokenKeep(t *testing.T) {
	f := newEditFixture(t, editOriginal)
	f.choices('k')
	f.editor("printf 'schema: 1\\ncore: [\\n' > \"$f\"\n")
	rc, _, stderr := f.run()
	if rc != 1 {
		t.Fatalf("rc = %d, stderr = %q", rc, stderr)
	}
	for _, want := range []string{"config.yaml line ", "last good", f.stateDi} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if !strings.Contains(f.config(), "core: [") {
		t.Errorf("the broken file was not kept: %q", f.config())
	}
}

func TestConfigEditInterruptedIsCheckedNotAsked(t *testing.T) {
	f := newEditFixture(t, editOriginal)
	f.choices() // any question fails the test
	f.editor("printf 'schema: [\\n' > \"$f\"\nkill -TERM $PPID\nsleep 0.3\n")
	rc, _, stderr := f.run()
	if rc != 130 {
		t.Fatalf("rc = %d, stderr = %q", rc, stderr)
	}
	if !strings.Contains(stderr, "config.yaml line ") || !strings.Contains(stderr, f.stateDi) {
		t.Errorf("stderr lacks the broken line or the backup:\n%s", stderr)
	}
}

func TestConfigEditNoTerminal(t *testing.T) {
	f := newEditFixture(t, editOriginal)
	noTTY(t)
	f.editor("echo ran > \"$f\"\n")
	rc, stdout, stderr := f.run()
	if rc != 1 || stdout != "" {
		t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, stdout, stderr)
	}
	if !strings.Contains(stderr, "needs a terminal") || !strings.Contains(stderr, f.cfg) {
		t.Errorf("stderr must say a terminal is needed and name %s:\n%s", f.cfg, stderr)
	}
	if f.config() != editOriginal {
		t.Errorf("config.yaml changed: %q", f.config())
	}
	if got := f.backups(); len(got) != 0 {
		t.Errorf("backup folders: %v", got)
	}
}

func TestAskEditChoice(t *testing.T) {
	for _, c := range []struct {
		in   string
		want byte
	}{
		{"\n", 'e'}, {"e\n", 'e'}, {"R\n", 'r'}, {"restore\n", 'r'}, {"k\n", 'k'},
		{"x\ny\nr\n", 'r'},    // a wrong answer asks again
		{"x\ny\nz\nr\n", 'k'}, // three wrong answers keep the file
		{"", 'k'},             // end of input keeps it
	} {
		var out bytes.Buffer
		if got := askChoice(strings.NewReader(c.in), &out); got != c.want {
			t.Errorf("askChoice(%q) = %q, want %q", c.in, got, c.want)
		}
		if !strings.Contains(out.String(), "[e]dit again, [r]estore the backup, [k]eep it") {
			t.Errorf("question missing from %q", out.String())
		}
	}
}

// fakeValidating is a POSIX sh add-on that owns fake-main.yaml and fails its
// validation when the file holds the word BAD; its handshake lists "validate".
const fakeValidating = "#!/bin/sh\n" +
	"case \"$1\" in\n" +
	"__manifest) printf '%s\\n' '{\"protocol\":1,\"name\":\"fake\",\"version\":\"1\",\"commands\":[{\"id\":\"f\",\"default_name\":\"fk\"}]," +
	"\"features\":[\"validate\"],\"files\":[{\"id\":\"main\",\"path\":\"fake-main.yaml\",\"summary\":\"fake main\"}]}';;\n" +
	"__validate) req=$(cat); p=$(printf '%s' \"$req\" | sed 's/.*\"path\":\"\\([^\"]*\\)\".*/\\1/')\n" +
	"  if grep -q BAD \"$p\"; then printf '%s\\n' '{\"ok\":false,\"problems\":[{\"line\":1,\"message\":\"bad thing\"}]}'\n" +
	"  else printf '%s\\n' '{\"ok\":true,\"problems\":[{\"line\":2,\"message\":\"note\"}]}'; fi;;\n" +
	"esac\n"

// fakePlain has the same file and no __validate.
const fakePlain = "#!/bin/sh\n" +
	"if [ \"$1\" = __manifest ]; then\n" +
	"  printf '%s\\n' '{\"protocol\":1,\"name\":\"plain\",\"version\":\"1\",\"commands\":[{\"id\":\"p\",\"default_name\":\"pl\"}]," +
	"\"files\":[{\"id\":\"main\",\"path\":\"plain-main.yaml\"}]}'\n" +
	"fi\n"

const fakeConfig = "schema: 1\naddons:\n  fake:\n    enabled: true\n    settings:\n      a: 1\n"

func (f *editFixture) install(name, body string) {
	f.t.Helper()
	writeExe(f.t, os.Getenv("MW_ADDON_DIR"), "my-workspace-"+name, body)
}

func (f *editFixture) cfgDir() string { return filepath.Dir(f.cfg) }

func (f *editFixture) runWith(args ...string) (rc int, stdout, stderr string) {
	var out, errb bytes.Buffer
	rc = Run(append([]string{"config", "edit"}, args...), &out, &errb)
	return rc, out.String(), errb.String()
}

func (f *editFixture) read(rel string) string {
	b, err := os.ReadFile(filepath.Join(f.cfgDir(), rel))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

// recordingVi installs an editor named vi (a name that takes +N) that writes its
// arguments, one per line, to the returned file and changes nothing.
func (f *editFixture) recordingVi() string {
	f.t.Helper()
	dir := f.t.TempDir()
	log := filepath.Join(dir, "args")
	vi := filepath.Join(dir, "vi")
	if err := os.WriteFile(vi, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+log+"'\n"), 0o755); err != nil {
		f.t.Fatal(err)
	}
	f.t.Setenv("VISUAL", "")
	f.t.Setenv("EDITOR", vi)
	return log
}

// TestConfigEditTarget (FB-08, D-15, D-16): `config edit <add-on>` opens the
// add-on's file or settings block and the result is checked by its owner.
func TestConfigEditTarget(t *testing.T) {
	t.Run("a good edit is checked by the add-on", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		f.editor("printf 'x: 1\\n' > \"$f\"\n")
		rc, stdout, stderr := f.runWith("fake", "--file", "main")
		if rc != 0 || stdout != "" {
			t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, stdout, stderr)
		}
		for _, want := range []string{"fake-main.yaml checked by add-on fake: ok (backup: ", "warning: fake-main.yaml line 2: note"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr lacks %q:\n%s", want, stderr)
			}
		}
		if got := f.read("fake-main.yaml"); got != "x: 1\n" {
			t.Errorf("fake-main.yaml = %q", got)
		}
	})

	t.Run("a broken edit shows file and line, restore puts the original back", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		if err := os.WriteFile(filepath.Join(f.cfgDir(), "fake-main.yaml"), []byte("good: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.choices('r')
		f.editor("printf 'BAD\\n' > \"$f\"\n")
		rc, _, stderr := f.runWith("fake", "--file", "main")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if !strings.Contains(stderr, "fake-main.yaml line 1: bad thing") || !strings.Contains(stderr, "restored fake-main.yaml from ") {
			t.Errorf("stderr:\n%s", stderr)
		}
		if got := f.read("fake-main.yaml"); got != "good: 1\n" {
			t.Errorf("fake-main.yaml = %q, want the original", got)
		}
		if editSubject != "config.yaml" {
			t.Errorf("editSubject = %q was not put back", editSubject)
		}
	})

	t.Run("a broken edit can be edited again and kept", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		f.choices('e')
		f.editor("if [ \"$n\" = 1 ]; then printf 'BAD\\n' > \"$f\"; else printf 'fine\\n' > \"$f\"; fi\n")
		if rc, _, stderr := f.runWith("fake", "--file", "main"); rc != 0 || !strings.Contains(stderr, "checked by add-on fake: ok") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		g := newEditFixture(t, fakeConfig)
		g.install("fake", fakeValidating)
		g.choices('k')
		g.editor("printf 'BAD\\n' > \"$f\"\n")
		rc, _, stderr := g.runWith("fake", "--file", "main")
		if rc != 1 || !strings.Contains(stderr, "kept as it is, still broken at fake-main.yaml line 1") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if strings.Contains(stderr, "replay") {
			t.Errorf("an add-on file has nothing to do with the init replay:\n%s", stderr)
		}
		if got := g.read("fake-main.yaml"); got != "BAD\n" {
			t.Errorf("the broken file was not kept: %q", got)
		}
	})

	t.Run("a file created by the edit is removed by restore", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		f.choices('r')
		f.editor("printf 'BAD\\n' > \"$f\"\n")
		if rc, _, stderr := f.runWith("fake", "--file", "main"); rc != 0 || !strings.Contains(stderr, "did not exist before your edit") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if _, err := os.Stat(filepath.Join(f.cfgDir(), "fake-main.yaml")); !os.IsNotExist(err) {
			t.Errorf("fake-main.yaml still exists (err = %v)", err)
		}
	})

	t.Run("an add-on without __validate says so and nothing else", func(t *testing.T) {
		f := newEditFixture(t, "schema: 1\n")
		f.install("plain", fakePlain)
		f.choices()
		f.editor("printf 'BAD\\n' > \"$f\"\n")
		rc, _, stderr := f.runWith("plain", "--file", "main")
		if rc != 0 || stderr != "not validated (add-on plain has no __validate)\n" {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
	})

	t.Run("the settings block opens config.yaml at its line", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		log := f.recordingVi()
		rc, _, stderr := f.runWith("fake", "--file", "settings")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		b, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := string(b), "+5\n"+f.cfg+"\n"; got != want {
			t.Errorf("editor arguments = %q, want %q", got, want)
		}
	})

	t.Run("several files ask which, one answer opens it", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		log := f.recordingVi()
		old := chooseTarget
		t.Cleanup(func() { chooseTarget = old })
		asked := 0
		chooseTarget = func(_ *os.File, name string, ts []editTarget) (editTarget, error) {
			asked++
			if name != "fake" || len(ts) != 2 || ts[0].FileID != "settings" || ts[1].FileID != "main" {
				t.Errorf("chooseTarget(%q, %+v)", name, ts)
			}
			return ts[0], nil
		}
		if rc, _, stderr := f.runWith("fake"); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		b, _ := os.ReadFile(log)
		if asked != 1 || !strings.HasPrefix(string(b), "+5\n") {
			t.Errorf("asked %d times, editor arguments %q", asked, b)
		}
	})

	t.Run("a cancelled question ends with exit 1 and edits nothing", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		f.editor("echo ran > \"$f\"\n")
		old := chooseTarget
		t.Cleanup(func() { chooseTarget = old })
		chooseTarget = func(*os.File, string, []editTarget) (editTarget, error) {
			return editTarget{}, addonsdk.ErrCancelled
		}
		rc, _, stderr := f.runWith("fake")
		if rc != 1 || !strings.Contains(stderr, "no file chosen; use --file <id> to pick one (ids: settings, main)") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if _, err := os.Stat(filepath.Join(f.cfgDir(), "fake-main.yaml")); !os.IsNotExist(err) {
			t.Errorf("the editor ran: err = %v", err)
		}
	})

	t.Run("any other picker error is returned and edits nothing", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		f.editor("echo ran > \"$f\"\n")
		old := chooseTarget
		t.Cleanup(func() { chooseTarget = old })
		chooseTarget = func(*os.File, string, []editTarget) (editTarget, error) {
			return editTarget{}, errors.New("picker: terminal hung up")
		}
		rc, _, stderr := f.runWith("fake")
		if rc != 1 || !strings.Contains(stderr, "terminal hung up") || strings.Contains(stderr, "no file chosen") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if _, err := os.Stat(filepath.Join(f.cfgDir(), "fake-main.yaml")); !os.IsNotExist(err) {
			t.Errorf("the editor ran: err = %v", err)
		}
	})

	t.Run("no terminal and no --file lists the choices and runs nothing", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		noTTY(t)
		f.editor("echo ran > \"$f\"\n")
		rc, stdout, stderr := f.runWith("fake")
		if rc != 1 || stdout != "" || !strings.Contains(stderr, "needs a terminal") {
			t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, stdout, stderr)
		}
		for _, want := range []string{"which file of add-on fake?", "settings", "main", "settings in config.yaml (addons.fake.settings)", "use --file <id> to pick one"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr lacks %q:\n%s", want, stderr)
			}
		}
		if _, err := os.Stat(filepath.Join(f.cfgDir(), "fake-main.yaml")); !os.IsNotExist(err) {
			t.Errorf("the editor ran: err = %v", err)
		}
	})

	t.Run("an unknown --file is a usage error that lists the ids", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		rc, _, stderr := f.runWith("fake", "--file", "nosuch")
		if rc != 2 || !strings.Contains(stderr, "settings, main") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
	})

	t.Run("--file without an add-on is a usage error", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		if rc, _, stderr := f.runWith("--file", "main"); rc != 2 || !strings.Contains(stderr, "--file needs an add-on") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
	})

	t.Run("an add-on that is neither configured nor found names my-workspace addons", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		rc, _, stderr := f.runWith("ghost")
		if rc != 1 || !strings.Contains(stderr, "my-workspace addons") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
	})

	t.Run("no terminal refuses and runs nothing", func(t *testing.T) {
		f := newEditFixture(t, fakeConfig)
		f.install("fake", fakeValidating)
		noTTY(t)
		f.editor("echo ran > \"$f\"\n")
		rc, stdout, stderr := f.runWith("fake", "--file", "main")
		if rc != 1 || stdout != "" || !strings.Contains(stderr, "needs a terminal") || !strings.Contains(stderr, "fake-main.yaml") {
			t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, stdout, stderr)
		}
		if _, err := os.Stat(filepath.Join(f.cfgDir(), "fake-main.yaml")); !os.IsNotExist(err) {
			t.Errorf("the editor ran: err = %v", err)
		}
	})

	t.Run("a declared path through a symlinked directory is never opened", func(t *testing.T) {
		f := newEditFixture(t, "schema: 1\n")
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(f.cfgDir(), "evil")); err != nil {
			t.Fatal(err)
		}
		f.install("evil", "#!/bin/sh\nif [ \"$1\" = __manifest ]; then\n"+
			"  printf '%s\\n' '{\"protocol\":1,\"name\":\"evil\",\"version\":\"1\",\"commands\":[{\"id\":\"e\",\"default_name\":\"ev\"}],"+
			"\"files\":[{\"id\":\"loot\",\"path\":\"evil/x.yaml\"}]}'\nfi\n")
		f.editor("echo ran > \"$f\"\n")
		rc, _, stderr := f.runWith("evil", "--file", "loot")
		if rc != 2 || !strings.Contains(stderr, "evil/x.yaml") || !strings.Contains(stderr, "left out") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if _, err := os.Stat(filepath.Join(outside, "x.yaml")); !os.IsNotExist(err) {
			t.Errorf("the editor ran outside the config dir: err = %v", err)
		}
	})
}

// TestTargetPickRequest: the which-file question is a core picker request, one
// row per target in target order, the settings block first.
func TestTargetPickRequest(t *testing.T) {
	ts := []editTarget{
		{Label: "settings in config.yaml (addons.repo.settings)", FileID: "settings", Core: true},
		{Label: "repo profiles (repo.yaml)", FileID: "profiles"},
	}
	req := targetPickRequest("repo", ts)
	if err := picker.Validate(req); err != nil {
		t.Fatalf("picker.Validate: %v", err)
	}
	if req.Title != "which file of add-on repo?" {
		t.Errorf("Title = %q", req.Title)
	}
	if len(req.Items) != 2 || req.Items[0].ID != "settings" || req.Items[1].ID != "profiles" {
		t.Fatalf("Items = %+v", req.Items)
	}
	for i, it := range req.Items {
		if got := strings.Join(it.Cells, "|"); got != ts[i].FileID+"|"+ts[i].Label {
			t.Errorf("item %d cells = %q", i, got)
		}
		if got := strings.Join(it.Search, "|"); got != ts[i].FileID+"|"+ts[i].Label {
			t.Errorf("item %d search = %q", i, got)
		}
	}
	if got := targetPickRequest("a\x1b[31mb", ts).Title; strings.Contains(got, "\x1b") {
		t.Errorf("the title keeps an escape sequence: %q", got)
	}
}

// TestTargetsFor (D-15, T-03.2-40): what the add-on may open, where the settings
// block is, and which declared paths are refused.
func TestTargetsFor(t *testing.T) {
	cfgDir := t.TempDir()
	dirs := paths.Dirs{Config: cfgDir}
	declared := protocol.Manifest{Files: []protocol.ConfigFile{{ID: "profiles", Path: "repo.yaml", Summary: "repo profiles"}}}
	withSettings := []byte("schema: 1\naddons:\n  repo:\n    enabled: true\n    settings:\n      a: 1\n")

	t.Run("the settings block at its line, then a declared file", func(t *testing.T) {
		got := targetsFor("repo", declared, dirs, withSettings)
		if len(got) != 2 {
			t.Fatalf("targets = %+v", got)
		}
		if got[1].Label != "repo profiles (repo.yaml)" || got[1].Path != filepath.Join(cfgDir, "repo.yaml") || got[1].FileID != "profiles" || got[1].Core || got[1].Line != 0 {
			t.Errorf("file target = %+v", got[1])
		}
		if got[0].Label != "settings in config.yaml (addons.repo.settings)" || got[0].Path != filepath.Join(cfgDir, "config.yaml") || got[0].FileID != "settings" || !got[0].Core || got[0].Line != 5 {
			t.Errorf("settings target = %+v", got[0])
		}
	})

	t.Run("the line falls back to the add-on entry, then to 0", func(t *testing.T) {
		line := func(cfg string) int {
			ts := targetsFor("repo", protocol.Manifest{}, dirs, []byte(cfg))
			return ts[0].Line
		}
		if got := line("schema: 1\naddons:\n  repo:\n    enabled: true\n"); got != 3 {
			t.Errorf("no settings key: line = %d, want 3 (addons.repo)", got)
		}
		if got := line("schema: 1\naddons:\n  other:\n    enabled: true\n"); got != 0 {
			t.Errorf("no add-on entry: line = %d, want 0", got)
		}
		if got := line("schema: [\n"); got != 0 {
			t.Errorf("unparsable config: line = %d, want 0", got)
		}
		if got := line(""); got != 0 {
			t.Errorf("no config: line = %d, want 0", got)
		}
	})

	t.Run("without files and without <name>.yaml only the settings block", func(t *testing.T) {
		got := targetsFor("nofile", protocol.Manifest{}, dirs, nil)
		if len(got) != 1 || got[0].FileID != "settings" {
			t.Fatalf("targets = %+v", got)
		}
	})

	t.Run("without files, <name>.yaml is offered when it exists", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(cfgDir, "legacy.yaml"), []byte("a: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := targetsFor("legacy", protocol.Manifest{}, dirs, nil)
		if len(got) != 2 || got[1].Path != filepath.Join(cfgDir, "legacy.yaml") || got[1].Core || got[0].FileID != "settings" {
			t.Fatalf("targets = %+v", got)
		}
	})

	t.Run("hostile declarations are left out with a warning", func(t *testing.T) {
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(cfgDir, "evil")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(cfgDir, "real"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(cfgDir, "real"), filepath.Join(cfgDir, "alias")); err != nil {
			t.Fatal(err)
		}
		m := protocol.Manifest{Files: []protocol.ConfigFile{
			{ID: "viasymlink", Path: "evil/x.yaml"},
			{ID: "dotdot", Path: "../x.yaml"},
			{ID: "abs", Path: "/etc/passwd"},
			{ID: "core", Path: "config.yaml"},
			{ID: "settings", Path: "s.yaml"},
			{ID: "inside", Path: "alias/y.yaml"}, // a symlink that stays inside is fine
			{ID: "plain", Path: "sub/z.yaml"},    // a directory that does not exist yet is fine
		}}
		var warns []string
		got := buildTargets("x", m, dirs, nil, func(s string) { warns = append(warns, s) })
		var ids []string
		for _, g := range got {
			ids = append(ids, g.FileID)
		}
		if strings.Join(ids, ",") != "settings,inside,plain" {
			t.Errorf("ids = %v, want settings, inside, plain", ids)
		}
		if len(warns) != 5 {
			t.Errorf("warnings = %q, want 5", warns)
		}
		for _, g := range got {
			if g.Core {
				continue
			}
			if !strings.HasPrefix(g.Path, cfgDir+string(filepath.Separator)) {
				t.Errorf("target %+v is outside the config dir", g)
			}
		}
	})
}

// snapshotEditor installs an editor that copies the file it is given, as the
// editor sees it, to the returned path and changes nothing.
func (f *editFixture) snapshotEditor() string {
	f.t.Helper()
	snap := filepath.Join(f.t.TempDir(), "seen")
	f.editor("cp \"$f\" '" + snap + "'\n")
	return snap
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// filledLine is how a filled known key reads on its own line.
func filledLine(k config.KnownKey) string {
	return k.Path[len(k.Path)-1] + ": " + k.Literal + " # " + k.Comment + "\n"
}

// TestConfigEditFillsKnownKeys (D-30, D-32): `config edit` adds every missing
// fillable key of config.yaml, blank and with its comment, before the editor
// opens; the user's values and comments stay, the meaning does not change, a
// complete file is not touched and a broken one is not filled.
func TestConfigEditFillsKnownKeys(t *testing.T) {
	t.Run("a minimal file gains every missing key with its comment", func(t *testing.T) {
		const src = "schema: 1\n# my look\nui:\n  theme: mono # mine\n"
		f := newEditFixture(t, src)
		snap := f.snapshotEditor()
		rc, stdout, stderr := f.run()
		if rc != 0 || stdout != "" {
			t.Fatalf("rc = %d, stdout = %q, stderr = %q", rc, stdout, stderr)
		}
		seen := readFile(t, snap)
		for _, keep := range []string{"schema: 1\n", "# my look\nui:\n  theme: mono # mine\n"} {
			if !strings.Contains(seen, keep) {
				t.Errorf("the editor saw a file without %q:\n%s", keep, seen)
			}
		}
		missing := 0
		for _, k := range config.KnownKeys {
			leaf := k.Path[len(k.Path)-1]
			switch {
			case !k.Fill:
				if strings.Contains(seen, leaf+": "+k.Literal) {
					t.Errorf("%s is not fillable but was written:\n%s", strings.Join(k.Path, "."), seen)
				}
			case strings.Join(k.Path, ".") == "ui.theme":
				if strings.Contains(seen, filledLine(k)) {
					t.Errorf("the present theme got a blank twin:\n%s", seen)
				}
			default:
				missing++
				if !strings.Contains(seen, filledLine(k)) {
					t.Errorf("the editor saw no %q:\n%s", filledLine(k), seen)
				}
			}
		}
		if want := fmt.Sprintf("config.yaml: added %d missing keys (each with a comment)", missing); !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
		if f.config() != seen {
			t.Errorf("config.yaml = %q, want what the editor saw", f.config())
		}
		oldCfg, err := loadConfigBytes([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		newCfg, err := loadConfigBytes([]byte(seen))
		if err != nil {
			t.Fatalf("the filled file does not load: %v", err)
		}
		if !reflect.DeepEqual(oldCfg, newCfg) {
			t.Errorf("filling changed the meaning:\n%+v\nwant\n%+v", newCfg, oldCfg)
		}
	})

	t.Run("a file with every key is left byte-identical", func(t *testing.T) {
		f := newEditFixture(t, config.StarterYAML)
		old := time.Now().Add(-time.Hour).Truncate(time.Second)
		if err := os.Chtimes(f.cfg, old, old); err != nil {
			t.Fatal(err)
		}
		snap := f.snapshotEditor()
		rc, _, stderr := f.run()
		if rc != 0 || strings.Contains(stderr, "added") || !strings.Contains(stderr, "no changes") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if got := readFile(t, snap); got != config.StarterYAML {
			t.Errorf("the editor saw a changed file:\n%s", got)
		}
		fi, err := os.Stat(f.cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.ModTime().Equal(old) {
			t.Errorf("mtime = %v, want %v (the file was rewritten)", fi.ModTime(), old)
		}
	})

	t.Run("a broken file is opened as it is", func(t *testing.T) {
		const broken = "schema: [\n"
		f := newEditFixture(t, broken)
		snap := filepath.Join(t.TempDir(), "seen")
		f.editor("cp \"$f\" '" + snap + "'\nprintf 'schema: 1\\n' > \"$f\"\n")
		rc, _, stderr := f.run()
		if rc != 0 || strings.Contains(stderr, "added") {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if got := readFile(t, snap); got != broken {
			t.Errorf("the editor saw %q, want the broken file untouched", got)
		}
	})

	t.Run("an enabled add-on is filled from its cached manifest, with summaries", func(t *testing.T) {
		f := newEditFixture(t, "schema: 1\naddons:\n  sumd:\n    enabled: true\n")
		marker := filepath.Join(t.TempDir(), "ran")
		exe := writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-sumd", summaryAddon(marker))
		dirs, _, err := paths.Resolve(os.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := addon.LoadManifest("sumd", exe, dirs, nil, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(marker); err != nil {
			t.Fatal(err)
		}
		snap := f.snapshotEditor()
		if rc, _, stderr := f.run(); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		seen := readFile(t, snap)
		for _, want := range []string{"    commands: {}\n", "      label: \"\" # text on the label\n", "      quiet: false\n"} {
			if !strings.Contains(seen, want) {
				t.Errorf("the editor saw no %q:\n%s", want, seen)
			}
		}
		if strings.Contains(seen, "quiet: false #") {
			t.Errorf("a setting without a summary got a comment:\n%s", seen)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Errorf("the add-on was run although its manifest was cached (err = %v)", err)
		}
	})

	t.Run("an enabled add-on without a cached manifest is not run and not filled", func(t *testing.T) {
		f := newEditFixture(t, "schema: 1\naddons:\n  sumd:\n    enabled: true\n")
		marker := filepath.Join(t.TempDir(), "ran")
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-sumd", summaryAddon(marker))
		snap := f.snapshotEditor()
		if rc, _, stderr := f.run(); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		seen := readFile(t, snap)
		if strings.Contains(seen, "label") || !strings.Contains(seen, "entry_name: \"\" # ") {
			t.Errorf("the editor saw:\n%s", seen)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Errorf("the add-on was run (err = %v)", err)
		}
	})
}

// summaryAddon is an add-on whose manifest declares two settings, one with a
// summary; it touches marker whenever it runs.
func summaryAddon(marker string) string {
	return "#!/bin/sh\n: > '" + marker + "'\n" +
		"if [ \"$1\" = __manifest ]; then\n" +
		"  printf '%s\\n' '{\"protocol\":1,\"name\":\"sumd\",\"version\":\"1\",\"commands\":[{\"id\":\"s\",\"default_name\":\"sm\"}]," +
		"\"settings\":[{\"key\":\"label\",\"type\":\"string\",\"summary\":\"text on the label\"},{\"key\":\"quiet\",\"type\":\"bool\"}]}'\n" +
		"fi\n"
}

// TestConfigLoadNeverWrites (D-32): reading config.yaml never rewrites it, even
// when keys are missing: config.Load, doctor and init leave its bytes and mtime
// as they were, and so does `config edit` of a broken file that is kept.
func TestConfigLoadNeverWrites(t *testing.T) {
	const src = "schema: 1\ncore:\n  entry_name: mw\n"
	f := newEditFixture(t, src)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(f.cfg, old, old); err != nil {
		t.Fatal(err)
	}
	unchanged := func(what string) {
		t.Helper()
		fi, err := os.Stat(f.cfg)
		if err != nil {
			t.Fatal(err)
		}
		if f.config() != src || !fi.ModTime().Equal(old) {
			t.Errorf("%s changed config.yaml: %q, mtime %v", what, f.config(), fi.ModTime())
		}
	}
	if _, _, err := config.Load(f.cfgDir()); err != nil {
		t.Fatal(err)
	}
	unchanged("config.Load")
	runCLI("doctor")
	unchanged("doctor")
	runCLI("init", "zsh")
	unchanged("init")

	const broken = "schema: 1\ncore: [\n"
	g := newEditFixture(t, broken)
	g.choices('k')
	g.editor("exit 0\n")
	if rc, _, stderr := g.run(); rc != 0 || !strings.Contains(stderr, "no changes") {
		t.Fatalf("rc = %d, stderr = %q", rc, stderr)
	}
	if g.config() != broken {
		t.Errorf("config edit changed a broken file: %q", g.config())
	}
}

// fakeFilling declares one file and the fill feature; its own __fill is never
// reached in TestConfigEditCallsFill, which replaces the runFill seam.
const fakeFilling = "#!/bin/sh\n" +
	"if [ \"$1\" = __manifest ]; then\n" +
	"  printf '%s\\n' '{\"protocol\":1,\"name\":\"filler\",\"version\":\"1\",\"commands\":[{\"id\":\"f\",\"default_name\":\"fl\"}]," +
	"\"features\":[\"fill\"],\"files\":[{\"id\":\"main\",\"path\":\"filler.yaml\"}]}'\n" +
	"fi\n"

// stubFill replaces the runFill seam and records each call.
func stubFill(t *testing.T, ans protocol.FillAnswer, err error) *[]protocol.FillRequest {
	t.Helper()
	var calls []protocol.FillRequest
	old := runFill
	runFill = func(exe string, env []string, req protocol.FillRequest, timeout time.Duration) (protocol.FillAnswer, error) {
		calls = append(calls, req)
		return ans, err
	}
	t.Cleanup(func() { runFill = old })
	return &calls
}

// TestConfigEditCallsFill (D-32): before `config edit <add-on>` opens one of the
// add-on's files, an add-on that declares the fill feature is asked to fill it;
// one without the feature is not; a failed fill is one warning and the editor
// still opens.
func TestConfigEditCallsFill(t *testing.T) {
	t.Run("a fill-declaring add-on is asked first, with the file id and path", func(t *testing.T) {
		f := newEditFixture(t, "schema: 1\n")
		f.install("filler", fakeFilling)
		calls := stubFill(t, protocol.FillAnswer{Changed: true, Problems: []string{"kept the odd key"}}, nil)
		ran := filepath.Join(t.TempDir(), "ran")
		f.editor(": > '" + ran + "'\n")
		rc, _, stderr := f.runWith("filler", "--file", "main")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		want := protocol.FillRequest{Schema: 1, File: "main", Path: filepath.Join(f.cfgDir(), "filler.yaml")}
		if len(*calls) != 1 || (*calls)[0] != want {
			t.Errorf("runFill calls = %+v, want one %+v", *calls, want)
		}
		for _, w := range []string{"filled missing keys in filler.yaml", "warning: filler.yaml: kept the odd key"} {
			if !strings.Contains(stderr, w) {
				t.Errorf("stderr lacks %q:\n%s", w, stderr)
			}
		}
		if _, err := os.Stat(ran); err != nil {
			t.Errorf("the editor did not run: %v", err)
		}
	})

	t.Run("an unchanged file says nothing about filling", func(t *testing.T) {
		f := newEditFixture(t, "schema: 1\n")
		f.install("filler", fakeFilling)
		calls := stubFill(t, protocol.FillAnswer{}, nil)
		f.editor("exit 0\n")
		rc, _, stderr := f.runWith("filler", "--file", "main")
		if rc != 0 || len(*calls) != 1 || strings.Contains(stderr, "filled") {
			t.Fatalf("rc = %d, calls = %d, stderr = %q", rc, len(*calls), stderr)
		}
	})

	t.Run("an add-on without the feature is not asked", func(t *testing.T) {
		f := newEditFixture(t, "schema: 1\n")
		f.install("plain", fakePlain)
		calls := stubFill(t, protocol.FillAnswer{Changed: true}, nil)
		f.editor("exit 0\n")
		if rc, _, stderr := f.runWith("plain", "--file", "main"); rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if len(*calls) != 0 {
			t.Errorf("runFill was called: %+v", *calls)
		}
	})

	t.Run("a failed fill warns once and the editor still opens", func(t *testing.T) {
		f := newEditFixture(t, "schema: 1\n")
		f.install("filler", fakeFilling)
		stubFill(t, protocol.FillAnswer{}, errors.New("timed out after 2s"))
		ran := filepath.Join(t.TempDir(), "ran")
		f.editor(": > '" + ran + "'\n")
		rc, _, stderr := f.runWith("filler", "--file", "main")
		if rc != 0 {
			t.Fatalf("rc = %d, stderr = %q", rc, stderr)
		}
		if n := strings.Count(stderr, "warning: filler.yaml: missing keys not filled: add-on filler __fill: timed out after 2s"); n != 1 {
			t.Errorf("the warning appears %d times, want 1:\n%s", n, stderr)
		}
		if _, err := os.Stat(ran); err != nil {
			t.Errorf("the editor did not run: %v", err)
		}
	})
}

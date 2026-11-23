package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if f.config() != editOriginal {
		t.Errorf("config.yaml = %q, want the original", f.config())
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

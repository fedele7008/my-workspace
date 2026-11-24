package repoaddon

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"

	"my-workspace/pkg/addonsdk"
)

// fakeTTY makes openTTY return the slave side of a fresh pty and returns the
// master, which the test writes the user's keystrokes to. TERM=dumb puts huh in
// line mode, which reads whole lines in the pty's canonical mode, so every answer
// can be written up front. The master is drained so echo never blocks the form.
func fakeTTY(t *testing.T) *os.File {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Setenv("TERM", "dumb")
	old := openTTY
	openTTY = func() (*os.File, error) { return slave, nil }
	go func() { _, _ = io.Copy(io.Discard, master) }()
	t.Cleanup(func() {
		openTTY = old
		_ = master.Close()
		_ = slave.Close()
	})
	return master
}

func noTTY(t *testing.T) {
	t.Helper()
	old := openTTY
	openTTY = func() (*os.File, error) { return nil, os.ErrNotExist }
	t.Cleanup(func() { openTTY = old })
}

func stubInspect(t *testing.T, co Checkout, err error) {
	t.Helper()
	old := inspectFn
	inspectFn = func(dir string) (Checkout, error) { co.Path = dir; return co, err }
	t.Cleanup(func() { inspectFn = old })
}

var prodCheckout = Checkout{Remote: "git@example.com:team/prod.git", Ref: "release/7.2", RefType: "branch"}

func TestAddNoFlagsNoTerminal(t *testing.T) {
	a, _, errb, file := manageApp(t, "", "work/prod-7.2")
	noTTY(t)
	if code := a.add(nil); code != 2 {
		t.Errorf("rc = %d, want 2", code)
	}
	if !strings.Contains(errb.String(), "--path, --project and --ref (optionally --remote") {
		t.Errorf("stderr = %q", errb.String())
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("repo.yaml was created")
	}
}

func TestAddFlagModeInfers(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
	stubInspect(t, prodCheckout, nil)
	dir := filepath.Join(a.Home, "work/prod-7.2")
	if code := a.add([]string{"--path", dir, "--alias", "p72"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	ps, _, _ := a.Store.Load()
	want := Profile{Alias: "p72", Parent: "~/work", Dir: "prod-7.2", Project: "prod", Version: "7.2",
		Remote: prodCheckout.Remote, Ref: "release/7.2", RefType: "branch"}
	if len(ps) != 1 {
		t.Fatalf("registered %+v", ps)
	}
	ps[0].Line = 0
	if ps[0] != want {
		t.Errorf("registered %+v, want %+v", ps, want)
	}
}

func TestAddFlagsBeatInference(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
	stubInspect(t, prodCheckout, nil)
	dir := filepath.Join(a.Home, "work/prod-7.2")
	code := a.add([]string{"--path", dir, "--project", "mine", "--version", "9", "--ref", "v1", "--ref-type", "tag", "--remote", "x"})
	if code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	ps, _, _ := a.Store.Load()
	if len(ps) != 1 || ps[0].Project != "mine" || ps[0].Version != "9" || ps[0].Ref != "v1" || ps[0].RefType != "tag" || ps[0].Remote != "x" {
		t.Errorf("given flags were replaced: %+v", ps)
	}
}

// TestAddNoRemote (FB-01, D-01, D-02): a checkout git reads but that has no
// remote registers with an empty remote, the ref git reports, and the note.
func TestAddNoRemote(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/solo")
	stubInspect(t, Checkout{Ref: "main", RefType: "branch"}, nil)
	dir := filepath.Join(a.Home, "work/solo")
	if code := a.add([]string{"--path", dir}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	ps, _, _ := a.Store.Load()
	if len(ps) != 1 {
		t.Fatalf("registered %+v", ps)
	}
	if p := ps[0]; p.Remote != "" || p.Ref != "main" || p.RefType != "branch" || p.Project != "solo" {
		t.Errorf("registered %+v, want empty remote, ref main, ref_type branch, project solo", p)
	}
	if !strings.Contains(errb.String(), "repo: note: solo has no remote; it cannot be re-cloned after a move") {
		t.Errorf("stderr %q lacks the no-remote note", errb.String())
	}

	// Version inference from the ref still applies.
	a, _, errb, _ = manageApp(t, "", "work/solo")
	stubInspect(t, Checkout{Ref: "release/1.0", RefType: "branch"}, nil)
	if code := a.add([]string{"--path", filepath.Join(a.Home, "work/solo")}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	ps, _, _ = a.Store.Load()
	if len(ps) != 1 || ps[0].Version != "1.0" || ps[0].Remote != "" {
		t.Errorf("registered %+v, want version 1.0 and empty remote", ps)
	}
}

func TestAddMissingFieldNamesFlag(t *testing.T) {
	a, _, errb, file := manageApp(t, "", "work/prod-7.2")
	stubInspect(t, Checkout{}, io.ErrUnexpectedEOF)
	dir := filepath.Join(a.Home, "work/prod-7.2")
	if code := a.add([]string{"--path", dir, "--alias", "p72"}); code != 2 {
		t.Errorf("rc = %d, want 2", code)
	}
	for _, w := range []string{"--project", "--ref"} {
		if !strings.Contains(errb.String(), w) {
			t.Errorf("stderr %q does not name %s", errb.String(), w)
		}
	}
	if strings.Contains(errb.String(), "--remote") {
		t.Errorf("stderr %q names --remote, which is optional", errb.String())
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("repo.yaml was created")
	}
}

func TestAddFormRegisters(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
	stubInspect(t, prodCheckout, nil)
	master := fakeTTY(t)
	t.Chdir(filepath.Join(a.Home, "work/prod-7.2"))
	// Alias typed, Enter keeps every prefilled field.
	if _, err := master.WriteString("p72\n\n\n\n\n\n"); err != nil {
		t.Fatal(err)
	}
	if code := a.add(nil); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	ps, _, _ := a.Store.Load()
	if len(ps) != 1 || ps[0].Alias != "p72" || ps[0].Project != "prod" || ps[0].Version != "7.2" ||
		ps[0].Ref != "release/7.2" || ps[0].RefType != "branch" || ps[0].Remote != prodCheckout.Remote {
		t.Errorf("registered %+v", ps)
	}
}

func TestAddFormRejectsThenAccepts(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
	stubInspect(t, prodCheckout, nil)
	master := fakeTTY(t)
	t.Chdir(filepath.Join(a.Home, "work/prod-7.2"))
	// "ls" is reserved and is asked again; then the real alias.
	if _, err := master.WriteString("ls\nq72\n\n\n\n\n\n"); err != nil {
		t.Fatal(err)
	}
	if code := a.add(nil); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	ps, _, _ := a.Store.Load()
	if len(ps) != 1 || ps[0].Alias != "q72" {
		t.Errorf("registered %+v", ps)
	}
}

func TestAddFormCancelWritesNothing(t *testing.T) {
	a, _, errb, file := manageApp(t, "", "work/prod-7.2")
	stubInspect(t, prodCheckout, nil)
	master := fakeTTY(t)
	t.Chdir(filepath.Join(a.Home, "work/prod-7.2"))
	// End of input at the first prompt: huh would keep the defaults and carry on.
	if _, err := master.WriteString("\x04"); err != nil {
		t.Fatal(err)
	}
	if code := a.add(nil); code != 130 {
		t.Fatalf("rc = %d, want 130; stderr %q", code, errb.String())
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("a cancelled form created repo.yaml")
	}
}

const editYAML = `schema: 1
profiles:
  # the production line
  - alias: q72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
    remote: git@example.com:team/prod.git
    ref: release/7.2
    ref_type: branch
    notes: keep me
`

func TestEditFormChangesOnlyTheChangedField(t *testing.T) {
	a, _, errb, file := manageApp(t, editYAML, "work/prod-7.2")
	master := fakeTTY(t)
	if _, err := master.WriteString("\n\n7.20\n\n\n\n\n"); err != nil { // seven answers: six fields and Folder
		t.Fatal(err)
	}
	if code := runEdit(a, []string{"q72"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	yaml := fileText(t, file)
	for _, w := range []string{`version: "7.20"`, "# the production line", "notes: keep me", "alias: q72", "ref: release/7.2"} {
		if !strings.Contains(yaml, w) {
			t.Errorf("repo.yaml lacks %q:\n%s", w, yaml)
		}
	}
}

func TestEditFormUnchangedWritesNothing(t *testing.T) {
	a, _, errb, file := manageApp(t, editYAML, "work/prod-7.2")
	before := fileText(t, file)
	master := fakeTTY(t)
	if _, err := master.WriteString("\n\n\n\n\n\n\n"); err != nil { // seven answers: six fields and Folder
		t.Fatal(err)
	}
	if code := runEdit(a, []string{"q72"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "no changes") {
		t.Errorf("stderr = %q", errb.String())
	}
	if fileText(t, file) != before {
		t.Error("an unchanged form rewrote repo.yaml")
	}
}

func TestEditFormCancelWritesNothing(t *testing.T) {
	a, _, errb, file := manageApp(t, editYAML, "work/prod-7.2")
	before := fileText(t, file)
	master := fakeTTY(t)
	if _, err := master.WriteString("other\n\x04"); err != nil { // Alias typed, then end of input
		t.Fatal(err)
	}
	if code := runEdit(a, []string{"q72"}); code != 130 {
		t.Fatalf("rc = %d, want 130; stderr %q", code, errb.String())
	}
	if fileText(t, file) != before {
		t.Error("a cancelled form changed repo.yaml")
	}
}

// editorScript sets VISUAL to a script that runs body with the edited file in $f.
func editorScript(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ed.sh")
	if err := os.WriteFile(p, []byte("for f; do :; done\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", "sh "+p)
}

func TestEditEditorFlag(t *testing.T) {
	a, _, errb, file := manageApp(t, editYAML, "work/prod-7.2")
	noTTY(t) // the editor runs on the process's own streams
	editorScript(t, `sed 's/^version:.*/version: "7.30"/' "$f" > "$f.n" && cat "$f.n" > "$f"`)
	if code := runEdit(a, []string{"q72", "--editor"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	yaml := fileText(t, file)
	if !strings.Contains(yaml, `version: "7.30"`) || !strings.Contains(yaml, "notes: keep me") || !strings.Contains(yaml, "# the production line") {
		t.Errorf("repo.yaml:\n%s", yaml)
	}
}

func TestEditEditorRefusals(t *testing.T) {
	for _, c := range []struct {
		name, body, want string
		rc               int
	}{
		{"invalid", `printf 'alias: ls\nproject: p\nremote: r\nref: x\nref_type: branch\n' > "$f"`,
			"repo: edited entry rejected: ", 1},
		{"unchanged", `exit 0`, "repo: no changes", 0},
		{"editor fails", `echo 'version: 1' > "$f"; exit 4`, "status 4", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _, errb, file := manageApp(t, editYAML, "work/prod-7.2")
			before := fileText(t, file)
			noTTY(t)
			editorScript(t, c.body)
			if code := runEdit(a, []string{"q72", "--editor"}); code != c.rc {
				t.Errorf("rc = %d, want %d; stderr %q", code, c.rc, errb.String())
			}
			if !strings.Contains(errb.String(), c.want) {
				t.Errorf("stderr %q lacks %q", errb.String(), c.want)
			}
			if c.rc == 1 && !strings.Contains(errb.String(), "nothing written") {
				t.Errorf("stderr %q lacks `nothing written`", errb.String())
			}
			if fileText(t, file) != before {
				t.Error("repo.yaml changed")
			}
		})
	}
}

func TestEditorNeitherVariable(t *testing.T) {
	a, _, errb, file := manageApp(t, editYAML, "work/prod-7.2")
	noTTY(t)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	before := fileText(t, file)
	if code := runEdit(a, []string{"q72", "--editor"}); code != 2 {
		t.Errorf("edit rc = %d, want 2; stderr %q", code, errb.String())
	}
	errb.Reset()
	stubInspect(t, prodCheckout, nil)
	t.Chdir(filepath.Join(a.Home, "work/prod-7.2"))
	if code := a.add([]string{"--editor"}); code != 2 {
		t.Errorf("add rc = %d, want 2; stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "VISUAL") {
		t.Errorf("stderr = %q", errb.String())
	}
	if fileText(t, file) != before {
		t.Error("repo.yaml changed")
	}
}

func TestAddEditorFlag(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/prod-7.2")
	noTTY(t)
	stubInspect(t, prodCheckout, nil)
	editorScript(t, `sed 's/^alias:.*/alias: e72/' "$f" > "$f.n" && cat "$f.n" > "$f"`)
	dir := filepath.Join(a.Home, "work/prod-7.2")
	if code := a.add([]string{"--editor", "--path", dir}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	ps, _, _ := a.Store.Load()
	if len(ps) != 1 || ps[0].Alias != "e72" || ps[0].Project != "prod" || ps[0].Version != "7.2" || ps[0].Ref != "release/7.2" {
		t.Errorf("registered %+v", ps)
	}
}

// WR-05: the flag paths refuse what the form and the editor refuse.
func TestFlagPathsRejectControlCharacters(t *testing.T) {
	a, _, errb, file := manageApp(t, "", "r1")
	dir := filepath.Join(a.Home, "r1")
	for name, args := range map[string][]string{
		"project": {"--path", dir, "--project", "p\nq", "--remote", "r", "--ref", "main"},
		"version": {"--path", dir, "--project", "p", "--version", "1\x1b[31m", "--remote", "r", "--ref", "main"},
		"remote":  {"--path", dir, "--project", "p", "--remote", "r\x07", "--ref", "main"},
		"ref":     {"--path", dir, "--project", "p", "--remote", "r", "--ref", "ma\x1bin"},
	} {
		errb.Reset()
		if code := a.add(args); code == 0 {
			t.Errorf("add with a control character in %s: rc = 0, want a refusal (stderr %q)", name, errb.String())
		}
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("a refused add must not create repo.yaml")
	}

	if code := a.add([]string{"--path", dir, "--project", "p", "--remote", "r", "--ref", "main", "--ref-type", "branch"}); code != 0 {
		t.Fatalf("valid add rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	if code := runEdit(a, []string{"p", "--project", "q\nr"}); code == 0 {
		t.Errorf("edit --project with a newline: rc = 0, stderr %q", errb.String())
	}
}

func TestCloneRejectsControlInProjectAndVersion(t *testing.T) {
	a, _, errb, _ := manageApp(t, "")
	for _, flag := range []string{"--project", "--version"} {
		errb.Reset()
		code := a.clone([]string{"https://h.example/t/p.git", "main", flag, "a\x1b[31mb", "--parent", filepath.Join(a.Home, "work")})
		if code != 2 || !strings.Contains(errb.String(), "control characters") {
			t.Errorf("%s: rc = %d, stderr %q, want exit 2 naming control characters", flag, code, errb.String())
		}
		if _, err := os.Stat(filepath.Join(a.Home, "work")); err == nil {
			t.Errorf("%s: a refused clone must create nothing", flag)
		}
	}
}

// renameCtx gives a the names a user who renamed the repo command to rp and the
// jump command to go2 has: MW_COMMAND_NAMES is what the core hands the add-on.
func renameCtx(t *testing.T, a *App) {
	t.Helper()
	t.Setenv("MW_COMMAND_NAMES", `{"repo":"rp","jump":"go2"}`)
	ctx := addonsdk.FromEnv()
	ctx.StateDir = a.Ctx.StateDir
	a.Ctx = ctx
}

// TestAddHelpAndUsageErrors pins D-01 and D-02 for add: -h, --help and help print
// the help on stdout (exit 0, nothing on stderr); a mistake prints three lines on
// stderr (exit 2, nothing on stdout); and the text uses the default names without
// a names map and the user's names with one.
func TestAddHelpAndUsageErrors(t *testing.T) {
	for _, tc := range []struct{ name, cmd string }{{"default", "repo"}, {"renamed", "rp"}} {
		t.Run(tc.name, func(t *testing.T) {
			a, out, errb, file := manageApp(t, "", "work/prod-7.2")
			if tc.cmd == "rp" {
				renameCtx(t, a)
			}
			for _, arg := range []string{"-h", "--help", "help"} {
				out.Reset()
				errb.Reset()
				if code := a.add([]string{arg}); code != 0 {
					t.Fatalf("add %s rc = %d, want 0", arg, code)
				}
				for _, want := range []string{"usage: " + tc.cmd + " add ", "--alias", "examples:", tc.cmd + " add --path"} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("add %s: stdout lacks %q:\n%s", arg, want, out.String())
					}
				}
				if errb.Len() != 0 {
					t.Errorf("add %s wrote stderr: %q", arg, errb.String())
				}
			}
			if _, err := os.Stat(file); err == nil {
				t.Error("help wrote repo.yaml")
			}

			out.Reset()
			errb.Reset()
			if code := a.add([]string{"--nope"}); code != 2 {
				t.Errorf("add --nope rc = %d, want 2", code)
			}
			lines := strings.Split(strings.TrimSuffix(errb.String(), "\n"), "\n")
			if len(lines) != 3 ||
				lines[0] != tc.cmd+" add: unknown flag: --nope" ||
				!strings.HasPrefix(lines[1], "usage: "+tc.cmd+" add ") ||
				lines[2] != "run '"+tc.cmd+" add -h' for help" {
				t.Errorf("usage error = %q", errb.String())
			}
			if out.Len() != 0 {
				t.Errorf("a usage error wrote stdout: %q", out.String())
			}

			errb.Reset()
			if code := a.add([]string{"extra"}); code != 2 || !strings.Contains(errb.String(), tc.cmd+" add: takes at most 0 arguments, received 1") {
				t.Errorf("add extra rc = %d, stderr %q", code, errb.String())
			}
		})
	}
}

// TestAddMessagesUseNames pins D-04 for add: the no-terminal refusal, the
// not-a-clone refusal, the no-remote note and the --editor refusal name the
// user's commands.
func TestAddMessagesUseNames(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/solo")
	renameCtx(t, a)
	noTTY(t)
	if code := a.add(nil); code != 2 || !strings.Contains(errb.String(), "rp add: no flags given and no terminal") {
		t.Errorf("no flags rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	if code := a.add([]string{"--path", filepath.Join(a.Home, "work")}); code != 1 || !strings.Contains(errb.String(), "rp: ") || !strings.Contains(errb.String(), "is not a git clone") {
		t.Errorf("not a clone rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	stubInspect(t, Checkout{Ref: "main", RefType: "branch"}, nil)
	if code := a.add([]string{"--path", filepath.Join(a.Home, "work/solo"), "--project", "solo"}); code != 0 || !strings.Contains(errb.String(), "rp: note: solo has no remote") {
		t.Errorf("no remote rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	if code := a.add([]string{"--editor", "--path", filepath.Join(a.Home, "work/solo")}); code != 2 || !strings.Contains(errb.String(), "rp add: --editor: ") {
		t.Errorf("no editor rc = %d, stderr %q", code, errb.String())
	}
	if strings.Contains(errb.String(), "repo add") || strings.Contains(errb.String(), "repo:") {
		t.Errorf("a message names the default command: %q", errb.String())
	}
}

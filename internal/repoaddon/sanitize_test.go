package repoaddon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
)

// T-02-13 and T-02-34: text read from repo.yaml, config.yaml or the file system
// must never reach the terminal with a control character in it. assertClean
// fails on ESC and BEL, the two bytes that start a title or colour sequence.
func assertClean(t *testing.T, what, got string) {
	t.Helper()
	if strings.ContainsAny(got, "\x1b\x07") {
		t.Errorf("%s carries a raw control byte: %q", what, got)
	}
}

// escYAML is a repo.yaml whose unknown key, parent and dir all carry terminal
// escapes (YAML double-quoted \e is ESC, \a is BEL).
const escYAML = `schema: 1
profiles:
  - alias: dup
    parent: "~/w\e]0;PWNED\a\e[31mx"
    dir: "d\e[31mred"
    project: p
    ref: main
    "\e]0;PWNED\a\e[31mevil": 1
`

func TestStoredKeyWarningHasNoControlBytes(t *testing.T) {
	a, out, errb, _ := manageApp(t, escYAML)
	if code := runLs(a, nil); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "unknown key") || !strings.Contains(errb.String(), "evil") {
		t.Errorf("the warning must still name the key:\n%q", errb.String())
	}
	assertClean(t, "stderr", errb.String())
	assertClean(t, "stdout", out.String())

	// Every other command that loads the store prints the same warnings.
	errb.Reset()
	if _, err := a.load(); err != nil {
		t.Fatal(err)
	}
	assertClean(t, "load warnings", errb.String())
}

func TestStoreCollisionErrorsHaveNoControlBytes(t *testing.T) {
	a, _, _, _ := manageApp(t, escYAML)

	// Same alias, another directory: the error names the stored path.
	_, err := a.Store.Add([]Profile{{Alias: "dup", Parent: "~/other", Dir: "o", Project: "o", Ref: "main", RefType: "branch"}}, AddOptions{})
	if err == nil {
		t.Fatal("want an alias collision")
	}
	if !strings.Contains(err.Error(), "already used") {
		t.Errorf("error = %q", err)
	}
	assertClean(t, "alias error", err.Error())

	// Same directory: the error names the stored path and name.
	_, err = a.Store.Add([]Profile{{Parent: "~/w\x1b]0;PWNED\x07\x1b[31mx", Dir: "d\x1b[31mred", Project: "p", Ref: "main", RefType: "branch"}}, AddOptions{})
	var re *registeredError
	if !errors.As(err, &re) {
		t.Fatalf("want a registeredError, got %v", err)
	}
	if !strings.Contains(err.Error(), "already registered") {
		t.Errorf("error = %q", err)
	}
	assertClean(t, "registered error", err.Error())
}

func TestCloneAliasCollisionHasNoControlBytes(t *testing.T) {
	a, _, errb, _ := manageApp(t, escYAML)
	if code := a.clone([]string{"https://h.example/t/p.git", "main", "--alias", "dup"}); code != 1 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "is already used by") {
		t.Fatalf("stderr = %q", errb.String())
	}
	assertClean(t, "stderr", errb.String())
}

func TestScanPasswordWarningHasNoControlBytes(t *testing.T) {
	// The ref is fixed: a ref with a control byte is refused as a profile (WR-05),
	// and this test is about the directory names in the password warning.
	facts := func(dir string) (Checkout, error) {
		return Checkout{Path: dir, Remote: "https://u:hunter2@h/t/p.git", Ref: "main", RefType: "branch"}, nil
	}
	a, _, errs, _ := scanApp(t, facts, "x\x1b[31mred", "y\x07bell")
	if code := runScan(a, []string{filepath.Join(a.Home, "work"), "--yes"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if !strings.Contains(errs(), "contains a password") || !strings.Contains(errs(), "red") {
		t.Fatalf("want the password warning naming the clone:\n%q", errs())
	}
	assertClean(t, "stderr", errs())
}

func TestWalkWarningHasNoControlBytes(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	locked := "locked\x1b]0;PWNED\x07\x1b[31m"
	mkTree(t, root, "ok/.git", locked+"/inner")
	if err := os.Chmod(filepath.Join(root, locked), 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(root, locked), 0o755)

	_, warns := walkClones(root, 3)
	if len(warns) != 1 || !strings.Contains(warns[0], "locked") {
		t.Fatalf("warnings = %q, want one naming the locked directory", warns)
	}
	assertClean(t, "walk warning", warns[0])

	a, _, errs, _ := scanApp(t, branchFacts("git@h:t/p.git"), "ok")
	if code := runScan(a, []string{root}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if !strings.Contains(errs(), "cannot read") {
		t.Fatalf("stderr = %q, want the walk warning", errs())
	}
	assertClean(t, "stderr", errs())
}

func TestSettingsWarningsHaveNoControlBytes(t *testing.T) {
	ctx := addonsdk.Context{Settings: []byte(`{"dir_template": "{\u001b]0;PWNED\u0007\u001b[31m}", "\u001b]0;PWNED\u0007evil": 1}`)}
	_, warns := LoadSettings(ctx, t.TempDir())
	if len(warns) < 2 {
		t.Fatal("want warnings for the unknown placeholder and the unknown key")
	}
	for _, w := range warns {
		assertClean(t, "settings warning", w)
	}
}

// WR-04: add, clone and scan name directories in their own messages; a directory
// called "x\e[31m..." must reach stderr without the escape.
const escName = "x\x1b]0;PWNED\x07\x1b[31mred"

func TestAddMessagesHaveNoControlBytes(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", escName)
	dir := filepath.Join(a.Home, escName)

	if code := a.add([]string{"--path", filepath.Join(a.Home, "nope"+escName)}); code != 1 {
		t.Fatalf("not-a-directory rc = %d, stderr %q", code, errb.String())
	}
	assertClean(t, "not a directory", errb.String())

	errb.Reset()
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if code := a.add([]string{"--path", dir}); code != 1 || !strings.Contains(errb.String(), "not a git clone") {
		t.Fatalf("not-a-clone rc = %d, stderr %q", code, errb.String())
	}
	assertClean(t, "not a git clone", errb.String())

	errb.Reset()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := a.add([]string{"--path", dir, "--project", "p", "--remote", "r", "--ref", "main", "--ref-type", "branch"}); code != 0 {
		t.Fatalf("add rc = %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "registered") {
		t.Fatalf("stderr = %q", errb.String())
	}
	assertClean(t, "registered", errb.String())
}

func TestCloneTargetExistsHasNoControlBytes(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", filepath.Join("work", escName))
	code := a.clone([]string{"https://h.example/t/p.git", "main", "--dir", escName, "--parent", filepath.Join(a.Home, "work")})
	if code != 1 || !strings.Contains(errb.String(), "already exists") {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	assertClean(t, "stderr", errb.String())
}

func TestScanMessagesHaveNoControlBytes(t *testing.T) {
	a, _, errb, _ := manageApp(t, "")
	empty := filepath.Join(a.Home, "e"+escName)
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if code := runScan(a, []string{empty}); code != 0 || !strings.Contains(errb.String(), "no git clones found") {
		t.Fatalf("empty rc = %d, stderr %q", code, errb.String())
	}
	assertClean(t, "no clones", errb.String())

	errb.Reset()
	file := filepath.Join(a.Home, "f"+escName)
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runScan(a, []string{file}); code != 1 || !strings.Contains(errb.String(), "not a directory") {
		t.Fatalf("file rc = %d, stderr %q", code, errb.String())
	}
	assertClean(t, "not a directory", errb.String())
}

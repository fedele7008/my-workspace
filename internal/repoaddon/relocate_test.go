package repoaddon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// relocateYAML: a and b live under ~/work, c too (never cloned below ~/code), d
// outside it. Comments, an unknown key and an unquoted 7.10 must survive.
const relocateYAML = `# head
schema: 1
profiles:
  - alias: a # line comment
    parent: ~/work
    dir: a
    project: prod
    version: 7.10
    remote: r
    ref: main
    notes: keep me
  - alias: b
    parent: ~/work/team
    dir: b
    project: prod
    remote: r
    ref: main
  - alias: c
    parent: ~/work
    dir: c
    project: prod
    remote: r
    ref: main
  - alias: d
    parent: ~/other
    dir: d
    project: prod
    remote: r
    ref: main
`

// relocateEnv is manageApp over relocateYAML after a hand rename ~/work to ~/code:
// the clones code/a and code/team/b exist, code/c does not. The recent-use history
// has an entry for a, and work_root points elsewhere.
func relocateEnv(t *testing.T) (a *App, errb *bytes.Buffer, file string) {
	t.Helper()
	app, _, e, f := manageApp(t, relocateYAML, "code/a", "code/team/b")
	if err := Touch(app.Ctx.StateDir, filepath.Join(app.Home, "work", "a"), time.Now()); err != nil {
		t.Fatal(err)
	}
	app.Ctx.Settings = json.RawMessage(`{"work_root":"~/src"}`) // outside ~/work: no hint
	return app, e, f
}

func TestRelocateRepointsAndSkips(t *testing.T) {
	a, errb, file := relocateEnv(t)
	if code := runRelocate(a, []string{"~/work", "~/code"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	want := "repointed a: ~/work/a → ~/code/a\n" +
		"repointed b: ~/work/team/b → ~/code/team/b\n" +
		"skipped c: ~/code/c does not exist (--include-missing repoints it anyway)\n" +
		"relocated 2 profiles, skipped 1\n"
	if !strings.HasSuffix(errb.String(), want) {
		t.Errorf("stderr = %q, want suffix %q", errb.String(), want)
	}
	y := readFile(t, file)
	for _, w := range []string{"# head", "# line comment", "version: 7.10 # project version\n", "notes: keep me", "parent: ~/code # folder that holds the checkout\n", "parent: ~/code/team # folder that holds the checkout\n", "parent: ~/work\n", "parent: ~/other\n"} {
		if !strings.Contains(y, w) {
			t.Errorf("repo.yaml lacks %q:\n%s", w, y)
		}
	}
	if n := strings.Count(y, "parent: ~/work\n"); n != 1 { // only c is left
		t.Errorf("%d profiles still under ~/work, want 1:\n%s", n, y)
	}
	rec, err := LoadRecent(a.Ctx.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.LastUsed[filepath.Join(a.Home, "code", "a")]; !ok || len(rec.LastUsed) != 1 {
		t.Errorf("recent = %v, want only the new path of a", rec.LastUsed)
	}
}

func TestRelocateDryRun(t *testing.T) {
	a, errb, file := relocateEnv(t)
	before := readFile(t, file)
	rec0, _ := LoadRecent(a.Ctx.StateDir)
	if code := runRelocate(a, []string{"~/work", "~/code", "--dry-run"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	want := "would repoint a: ~/work/a → ~/code/a\n" +
		"would repoint b: ~/work/team/b → ~/code/team/b\n" +
		"would skip c: ~/code/c does not exist (--include-missing repoints it anyway)\n" +
		"dry run: 2 profiles would be repointed, 1 skipped; nothing written\n"
	if !strings.HasSuffix(errb.String(), want) {
		t.Errorf("stderr = %q, want suffix %q", errb.String(), want)
	}
	if got := readFile(t, file); got != before {
		t.Errorf("a dry run changed repo.yaml:\n%s", got)
	}
	if exists(filepath.Join(filepath.Dir(file), ".repo.yaml.lock")) {
		t.Error("a dry run left a lock file")
	}
	if rec, _ := LoadRecent(a.Ctx.StateDir); len(rec.LastUsed) != len(rec0.LastUsed) {
		t.Errorf("a dry run moved recent entries: %v", rec.LastUsed)
	} else if _, ok := rec.LastUsed[filepath.Join(a.Home, "work", "a")]; !ok {
		t.Errorf("recent = %v, want the old path kept", rec.LastUsed)
	}
}

// TestRelocateDryRunExitStatus: a dry run exits as a real run would, also when
// everything is skipped.
func TestRelocateDryRunExitStatus(t *testing.T) {
	a, errb, _ := relocateEnv(t)
	if err := os.RemoveAll(filepath.Join(a.Home, "code", "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(a.Home, "code", "team")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"~/work", "~/code", "--dry-run"}, {"~/work", "~/code"}} {
		errb.Reset()
		if code := runRelocate(a, args); code != 1 {
			t.Errorf("%v: rc = %d, want 1; stderr %q", args, code, errb.String())
		}
	}
}

func TestRelocateIncludeMissing(t *testing.T) {
	a, errb, file := relocateEnv(t)
	if code := runRelocate(a, []string{"~/work", "~/code", "--include-missing"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if !strings.HasSuffix(errb.String(), "repointed c: ~/work/c → ~/code/c\nrelocated 3 profiles\n") {
		t.Errorf("stderr = %q", errb.String())
	}
	if y := readFile(t, file); strings.Contains(y, "parent: ~/work\n") {
		t.Errorf("c is still under ~/work:\n%s", y)
	}
}

// TestRelocateNotAClone: a new place that exists without a .git is skipped, with
// or without --include-missing.
func TestRelocateNotAClone(t *testing.T) {
	a, errb, file := relocateEnv(t)
	if err := os.RemoveAll(filepath.Join(a.Home, "code", "a", ".git")); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, file)
	for _, args := range [][]string{{"~/work", "~/code"}, {"~/work", "~/code", "--include-missing"}} {
		errb.Reset()
		runRelocate(a, args)
		if !strings.Contains(errb.String(), "skipped a: ~/code/a is not a git clone (no .git)\n") {
			t.Errorf("%v: stderr = %q", args, errb.String())
		}
		// Undo b and c so the next run starts from the same file.
		if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRelocateRefusals(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"new missing", []string{"~/work", "~/nope"}, "~/nope does not exist; rename the folder first, then run relocate"},
		{"new a file", []string{"~/work", "~/file.txt"}, "~/file.txt is not a directory"},
		{"same folder", []string{"~/code", "~/code/"}, "are the same folder"},
		{"nothing under old", []string{"~/elsewhere", "~/code"}, "no profile lives in or under ~/elsewhere"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, errb, file := relocateEnv(t)
			if err := os.WriteFile(filepath.Join(a.Home, "file.txt"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			before := readFile(t, file)
			if code := runRelocate(a, c.args); code != 1 {
				t.Errorf("rc = %d, want 1; stderr %q", code, errb.String())
			}
			if !strings.Contains(errb.String(), "repo relocate: ") || !strings.Contains(errb.String(), c.want) {
				t.Errorf("stderr = %q, want %q", errb.String(), c.want)
			}
			if got := readFile(t, file); got != before {
				t.Errorf("a refusal changed repo.yaml:\n%s", got)
			}
		})
	}
}

// TestRelocateOwnCheckout: old-dir is the checkout of a profile, not a folder of
// them: the refusal names edit --path.
func TestRelocateOwnCheckout(t *testing.T) {
	a, errb, _ := relocateEnv(t)
	if code := runRelocate(a, []string{"~/work/a", "~/code/a"}); code != 1 {
		t.Fatalf("rc = %d", code)
	}
	want := "no profile lives in or under ~/work/a; ~/work/a is the folder of a itself: use repo edit a --path <new-folder>\n"
	if !strings.HasSuffix(errb.String(), want) {
		t.Errorf("stderr = %q, want suffix %q", errb.String(), want)
	}
}

// TestRelocateParentOutside: a profile whose parent only shares a name prefix
// with old-dir is not under it.
func TestRelocateSiblingPrefix(t *testing.T) {
	a, errb, _ := relocateEnv(t)
	addProfiles(t, a, Profile{Alias: "e", Parent: "~/workshop", Dir: "e", Project: "prod", Remote: "r", Ref: "main"})
	if err := os.MkdirAll(filepath.Join(a.Home, "code", "shop", "e", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := runRelocate(a, []string{"~/work", "~/code"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if strings.Contains(errb.String(), " e:") {
		t.Errorf("e is not under ~/work but was reported: %q", errb.String())
	}
}

// TestRelocateWorkRoot: config.yaml is never written; the hint names the new value
// and the core's command, also in a dry run.
func TestRelocateWorkRoot(t *testing.T) {
	set := func(a *App, settings string) { a.Ctx.Settings = json.RawMessage(settings) }
	t.Run("under old-dir", func(t *testing.T) {
		for _, dry := range []bool{false, true} {
			a, errb, _ := relocateEnv(t)
			set(a, `{"work_root":"~/work/clones"}`)
			args := []string{"~/work", "~/code"}
			if dry {
				args = append(args, "--dry-run")
			}
			runRelocate(a, args)
			want := "work_root (~/work/clones) is under ~/work; new clones still go there. Change it to ~/code/clones with: my-workspace config edit repo --file settings\n"
			if !strings.HasSuffix(errb.String(), want) {
				t.Errorf("dry=%v: stderr = %q, want suffix %q", dry, errb.String(), want)
			}
		}
	})
	t.Run("equal to old-dir", func(t *testing.T) {
		a, errb, _ := relocateEnv(t)
		set(a, `{"work_root":"~/work"}`)
		runRelocate(a, []string{"~/work", "~/code"})
		want := "work_root is ~/work; new clones still go there. Change it to ~/code with: my-workspace config edit repo --file settings\n"
		if !strings.HasSuffix(errb.String(), want) {
			t.Errorf("stderr = %q, want suffix %q", errb.String(), want)
		}
	})
	for _, settings := range []string{`{}`, `{"work_root":""}`} {
		t.Run("unset "+settings, func(t *testing.T) {
			a, errb, _ := relocateEnv(t)
			set(a, settings)
			runRelocate(a, []string{"~/work", "~/code"})
			want := "work_root is not set, so new clones go to ~/work (the default); to clone into ~/code instead, set work_root with: my-workspace config edit repo --file settings\n"
			if !strings.HasSuffix(errb.String(), want) {
				t.Errorf("stderr = %q, want suffix %q", errb.String(), want)
			}
		})
	}
	t.Run("outside old-dir", func(t *testing.T) {
		a, errb, _ := relocateEnv(t)
		set(a, `{"work_root":"~/src"}`)
		runRelocate(a, []string{"~/work", "~/code"})
		if strings.Contains(errb.String(), "work_root") {
			t.Errorf("stderr mentions work_root: %q", errb.String())
		}
	})
}

func TestRelocateUsageAndHelp(t *testing.T) {
	a, errb, _ := relocateEnv(t)
	if code := runRelocate(a, []string{"~/work"}); code != 2 || !strings.Contains(errb.String(), "repo relocate: missing <new-dir>") {
		t.Errorf("one argument: rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	if code := runRelocate(a, []string{"a", "b", "c"}); code != 2 || !strings.Contains(errb.String(), "takes at most 2 arguments") {
		t.Errorf("three arguments: rc = %d, stderr %q", code, errb.String())
	}
	var out bytes.Buffer
	a.Stdout = &out
	if code := runRelocate(a, []string{"-h"}); code != 0 {
		t.Fatalf("-h rc = %d", code)
	}
	for _, w := range []string{"repo relocate <old-dir> <new-dir> [--dry-run] [--include-missing]", "files are not moved", "--dry-run", "--include-missing"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("help lacks %q:\n%s", w, out.String())
		}
	}
}

func TestRelocateReserved(t *testing.T) {
	if err := ValidateAlias("relocate"); err == nil {
		t.Error("relocate is not a reserved alias")
	}
}

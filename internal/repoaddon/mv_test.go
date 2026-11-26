package repoaddon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
)

// mvEnv is a manageApp over manageYAML (profile q72 at ~/work/prod-7.2, profile
// other at ~/work/other), with a kept file in the q72 checkout and a recent-use
// entry for it.
func mvEnv(t *testing.T, dirs ...string) (a *App, out, errb *bytes.Buffer, home, file string) {
	t.Helper()
	app, o, e, f := manageApp(t, manageYAML, append([]string{"work/prod-7.2", "work/other"}, dirs...)...)
	if err := os.WriteFile(filepath.Join(app.Home, "work", "prod-7.2", "kept.txt"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Touch(app.Ctx.StateDir, filepath.Join(app.Home, "work", "prod-7.2"), time.Now()); err != nil {
		t.Fatal(err)
	}
	return app, o, e, app.Home, f
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestMvRenamesInPlace(t *testing.T) {
	a, _, errb, home, file := mvEnv(t)
	if code := runMv(a, []string{"q72", "prod-old"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if exists(filepath.Join(home, "work", "prod-7.2")) {
		t.Error("the old folder is still there")
	}
	if got := readFile(t, filepath.Join(home, "work", "prod-old", "kept.txt")); got != "kept" {
		t.Errorf("kept file = %q", got)
	}
	y := readFile(t, file)
	for _, want := range []string{"dir: prod-old", "parent: ~/work", "alias: q72 # line comment", "notes: keep me", "version: 7.10", "# head"} {
		if !strings.Contains(y, want) {
			t.Errorf("repo.yaml lacks %q:\n%s", want, y)
		}
	}
	if want := "moved q72: ~/work/prod-7.2 → ~/work/prod-old\n"; !strings.HasSuffix(errb.String(), want) {
		t.Errorf("stderr = %q, want suffix %q", errb.String(), want)
	}
	rec, err := LoadRecent(a.Ctx.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.LastUsed[filepath.Join(home, "work", "prod-old")]; !ok || len(rec.LastUsed) != 1 {
		t.Errorf("recent = %v, want only the new path", rec.LastUsed)
	}
}

func TestMvToAPath(t *testing.T) {
	a, _, errb, home, file := mvEnv(t, "archive/.keep")
	if err := os.Remove(filepath.Join(home, "archive", ".keep", ".git")); err != nil {
		t.Fatal(err)
	}
	if code := runMv(a, []string{"q72", "~/archive/prod-7.2"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if !exists(filepath.Join(home, "archive", "prod-7.2", "kept.txt")) {
		t.Error("the folder did not arrive")
	}
	if y := readFile(t, file); !strings.Contains(y, "parent: ~/archive") || !strings.Contains(y, "dir: prod-7.2") {
		t.Errorf("repo.yaml:\n%s", y)
	}
}

func TestMvRelativePathAgainstCwd(t *testing.T) {
	a, _, errb, home, file := mvEnv(t)
	t.Chdir(filepath.Join(home, "work"))
	if code := runMv(a, []string{"q72", "./moved"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if !exists(filepath.Join(home, "work", "moved", "kept.txt")) {
		t.Error("the folder did not arrive")
	}
	if y := readFile(t, file); !strings.Contains(y, "dir: moved") {
		t.Errorf("repo.yaml:\n%s", y)
	}
}

func TestMvNoAliasSaysNewName(t *testing.T) {
	a, _, errb, _ := manageApp(t, "", "work/plain")
	home := a.Home
	addProfiles(t, a, Profile{Parent: "~/work", Dir: "plain", Project: "plain", Remote: "git@h:t/p.git", Ref: "main"})
	a.Ctx.Core, _ = recordingCore(t, 0) // the move tells listeners, so the line below is all it prints
	if code := runMv(a, []string{"plain", "fancy"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if want := "moved plain: ~/work/plain → ~/work/fancy; it is now called fancy\n"; errb.String() != want {
		t.Errorf("stderr = %q, want %q", errb.String(), want)
	}
	if !exists(filepath.Join(home, "work", "fancy")) {
		t.Error("not moved")
	}
}

// TestMvRefusals: every refusal exits 1 (or 2), says why under `repo mv:`, and
// leaves the disk and repo.yaml as they were.
func TestMvRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, home string)
		args  []string
		want  string
		code  int
	}{
		{"destination exists", nil, []string{"q72", "other"}, "~/work/other already exists", 1},
		{"destination is a directory", nil, []string{"q72", "~/work/other"},
			"give the full new path, for example ~/work/other/prod-7.2", 1},
		{"destination parent missing", nil, []string{"q72", "~/nowhere/x"}, "~/nowhere does not exist", 1},
		{"source missing", func(t *testing.T, home string) {
			if err := os.RemoveAll(filepath.Join(home, "work", "prod-7.2")); err != nil {
				t.Fatal(err)
			}
		}, []string{"q72", "x"}, "does not exist; if you renamed or moved it by hand: repo edit q72 --path <new-folder>", 1},
		{"source is a symlink", func(t *testing.T, home string) {
			p := filepath.Join(home, "work", "prod-7.2")
			if err := os.Rename(p, filepath.Join(home, "real")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(home, "real"), p); err != nil {
				t.Fatal(err)
			}
		}, []string{"q72", "x"}, "is a symbolic link", 1},
		{"no .git", func(t *testing.T, home string) {
			if err := os.RemoveAll(filepath.Join(home, "work", "prod-7.2", ".git")); err != nil {
				t.Fatal(err)
			}
		}, []string{"q72", "x"}, "is not a git clone (no .git)", 1},
		{".git is a file", func(t *testing.T, home string) {
			g := filepath.Join(home, "work", "prod-7.2", ".git")
			if err := os.RemoveAll(g); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(g, []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, []string{"q72", "x"}, "use git worktree move", 1},
		{"has linked worktrees", func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, "work", "prod-7.2", ".git", "worktrees", "w1"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, []string{"q72", "x"}, "git worktree repair", 1},
		{"into itself", nil, []string{"q72", "~/work/prod-7.2/sub"}, "is inside ~/work/prod-7.2", 1},
		{"registered by another profile", func(t *testing.T, home string) {
			if err := os.RemoveAll(filepath.Join(home, "work", "other")); err != nil {
				t.Fatal(err)
			}
		}, []string{"q72", "other"}, "is the folder of profile other", 1},
		{"invalid bare name", nil, []string{"q72", ".."}, "invalid directory name", 2},
		{"empty name", nil, []string{"q72", ""}, "directory name is empty", 2},
		{"NUL in name", nil, []string{"q72", "a\x00b"}, "NUL", 2},
		{"unknown target", nil, []string{"nope", "x"}, `no profile matches "nope"`, protocol.PickExitNoTTY}, // D-05: offered, no terminal
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, _, errb, home, file := mvEnv(t)
			if c.setup != nil {
				c.setup(t, home)
			}
			pickNoTTY(t)
			before := readFile(t, file)
			if code := runMv(a, c.args); code != c.code {
				t.Fatalf("rc = %d, want %d (stderr %q)", code, c.code, errb.String())
			}
			if !strings.Contains(errb.String(), c.want) {
				t.Errorf("stderr %q lacks %q", errb.String(), c.want)
			}
			if got := readFile(t, file); got != before {
				t.Errorf("repo.yaml changed:\n%s", got)
			}
			if c.name == "destination parent missing" && exists(filepath.Join(home, "nowhere")) {
				t.Error("created the destination parent")
			}
			if c.setup == nil && !exists(filepath.Join(home, "work", "prod-7.2", "kept.txt")) {
				t.Error("the source was touched")
			}
		})
	}
}

func TestMvSameLocationIsNothingToDo(t *testing.T) {
	a, _, errb, _, file := mvEnv(t)
	before := readFile(t, file)
	for _, dst := range []string{"prod-7.2", "~/work/prod-7.2"} {
		errb.Reset()
		if code := runMv(a, []string{"q72", dst}); code != 0 {
			t.Fatalf("mv to %s rc = %d, stderr %q", dst, code, errb.String())
		}
		if want := "q72 is already at ~/work/prod-7.2; nothing to do\n"; !strings.HasSuffix(errb.String(), want) {
			t.Errorf("stderr = %q, want suffix %q", errb.String(), want)
		}
	}
	if readFile(t, file) != before {
		t.Error("repo.yaml changed")
	}
}

func TestMvCrossDevice(t *testing.T) {
	a, _, errb, home, file := mvEnv(t)
	t.Cleanup(func() { renameDir = os.Rename })
	renameDir = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EXDEV} }
	before := readFile(t, file)
	if code := runMv(a, []string{"q72", "x"}); code != 1 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{"different file systems", "copy it yourself", "repo edit q72 --path <new-folder>"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("stderr %q lacks %q", errb.String(), want)
		}
	}
	if readFile(t, file) != before || !exists(filepath.Join(home, "work", "prod-7.2")) {
		t.Error("something changed")
	}
}

func TestMvOtherRenameError(t *testing.T) {
	a, _, errb, _, _ := mvEnv(t)
	t.Cleanup(func() { renameDir = os.Rename })
	renameDir = func(string, string) error { return errors.New("permission denied") }
	if code := runMv(a, []string{"q72", "x"}); code != 1 || !strings.Contains(errb.String(), "permission denied; nothing was moved") {
		t.Errorf("rc = %d, stderr %q", code, errb.String())
	}
}

func TestMvRollsBackWhenTheSaveFails(t *testing.T) {
	a, _, errb, home, file := mvEnv(t)
	t.Cleanup(func() {
		storeUpdate = func(s *Store, m func(Profile) bool, f func(*Profile) error) (Profile, error) { return s.Update(m, f) }
	})
	storeUpdate = func(*Store, func(Profile) bool, func(*Profile) error) (Profile, error) {
		return Profile{}, errors.New("disk full")
	}
	before := readFile(t, file)
	if code := runMv(a, []string{"q72", "prod-old"}); code != 1 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if want := "repo mv: cannot update the profile (disk full); the folder was moved back to ~/work/prod-7.2\n"; !strings.HasSuffix(errb.String(), want) {
		t.Errorf("stderr = %q, want suffix %q", errb.String(), want)
	}
	if !exists(filepath.Join(home, "work", "prod-7.2", "kept.txt")) || exists(filepath.Join(home, "work", "prod-old")) {
		t.Error("the folder was not moved back")
	}
	if readFile(t, file) != before {
		t.Error("repo.yaml changed")
	}
}

func TestMvRollbackFails(t *testing.T) {
	a, _, errb, home, _ := mvEnv(t)
	calls := 0
	t.Cleanup(func() {
		renameDir = os.Rename
		storeUpdate = func(s *Store, m func(Profile) bool, f func(*Profile) error) (Profile, error) { return s.Update(m, f) }
	})
	renameDir = func(o, n string) error {
		calls++
		if calls > 1 {
			return errors.New("busy")
		}
		return os.Rename(o, n)
	}
	storeUpdate = func(*Store, func(Profile) bool, func(*Profile) error) (Profile, error) {
		return Profile{}, errors.New("disk full")
	}
	if code := runMv(a, []string{"q72", "prod-old"}); code != 1 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{"disk full", "busy", "it is now at ~/work/prod-old", "repo edit q72 --path ~/work/prod-old"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("stderr %q lacks %q", errb.String(), want)
		}
	}
	if !exists(filepath.Join(home, "work", "prod-old", "kept.txt")) {
		t.Error("the folder should stay where it was renamed to")
	}
}

func TestMvCdDirective(t *testing.T) {
	a, _, errb, home, _ := mvEnv(t)
	if err := os.MkdirAll(filepath.Join(home, "work", "prod-7.2", "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(t.TempDir(), "directives")
	a.Ctx.Directives = d

	t.Chdir(filepath.Join(home, "work", "other")) // outside the moved folder
	if code := runMv(a, []string{"q72", "prod-old"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if exists(d) {
		t.Errorf("a directive was written from outside the folder: %q", readFile(t, d))
	}

	t.Chdir(filepath.Join(home, "work", "prod-old", "sub", "deep"))
	if code := runMv(a, []string{"q72", "prod-new"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	got := readFile(t, d)
	want := filepath.Join(home, "work", "prod-new", "sub", "deep")
	if !strings.Contains(got, `"op":"cd"`) || !strings.Contains(got, want) {
		t.Errorf("directives = %q, want a cd to %s", got, want)
	}
}

func TestMvUsageErrors(t *testing.T) {
	a, _, errb, _, _ := mvEnv(t)
	if code := runMv(a, []string{"q72"}); code != 2 || !strings.Contains(errb.String(), "repo mv: missing <name-or-path>") {
		t.Errorf("one argument: rc = %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	if code := runMv(a, []string{"a", "b", "c"}); code != 2 || !strings.Contains(errb.String(), "takes at most 2 arguments") {
		t.Errorf("three arguments: rc = %d, stderr %q", code, errb.String())
	}
}

func TestMvHelp(t *testing.T) {
	for _, tc := range []struct{ name, cmd string }{{"default", "repo"}, {"renamed", "rp"}} {
		t.Run(tc.name, func(t *testing.T) {
			a, out, errb, _, _ := mvEnv(t)
			if tc.cmd == "rp" {
				renameCtx(t, a)
			}
			for _, arg := range []string{"-h", "--help", "help"} {
				out.Reset()
				if code := runMv(a, []string{arg}); code != 0 {
					t.Fatalf("mv %s rc = %d", arg, code)
				}
				for _, want := range []string{"usage: " + tc.cmd + " mv <target> <name-or-path>", "rename or move", tc.cmd + " mv p72 ~/archive/prod-7.2"} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("mv %s: stdout lacks %q:\n%s", arg, want, out.String())
					}
				}
			}
			if errb.String() != "" {
				t.Errorf("stderr = %q", errb.String())
			}
		})
	}
}

func TestMvRenamedNames(t *testing.T) {
	a, _, errb, _, _ := mvEnv(t)
	renameCtx(t, a)
	if code := runMv(a, []string{"q72", "other"}); code != 1 || !strings.Contains(errb.String(), "rp mv: ") {
		t.Errorf("rc = %d, stderr %q", code, errb.String())
	}
}

// TestMvNamesAreReserved: mv and move are subcommands, found by their words.
func TestMvNamesAreReserved(t *testing.T) {
	for _, w := range []string{"mv", "move"} {
		if _, ok := findSubcommand(w); !ok {
			t.Errorf("%q is not a registered subcommand", w)
		}
		if ValidateAlias(w) == nil {
			t.Errorf("alias %q is accepted", w)
		}
	}
}

// TestMvPreflightRefusesBeforeMoving (WR-02): a profile the store would refuse to
// save is known before the folder moves, so nothing is renamed and nothing has to
// be rolled back.
func TestMvPreflightRefusesBeforeMoving(t *testing.T) {
	yaml := strings.Replace(manageYAML, "    notes: keep me\n", "    notes: keep me\n    ref_type: bogus\n", 1)
	a, _, errb, file := manageApp(t, yaml, "work/prod-7.2", "work/other")
	before := readFile(t, file)
	moved := false
	t.Cleanup(func() { renameDir = os.Rename })
	renameDir = func(o, n string) error { moved = true; return os.Rename(o, n) }
	if code := runMv(a, []string{"q72", "prod-old"}); code != 1 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	if moved || exists(filepath.Join(a.Home, "work", "prod-old")) || !exists(filepath.Join(a.Home, "work", "prod-7.2")) {
		t.Error("the folder was renamed although the profile cannot be saved")
	}
	if want := "nothing was moved"; !strings.Contains(errb.String(), want) || !strings.Contains(errb.String(), "ref_type") {
		t.Errorf("stderr = %q, want a ref_type refusal that says %q", errb.String(), want)
	}
	if readFile(t, file) != before {
		t.Error("repo.yaml changed")
	}
}

// TestMvRollbackFailsKeepsTheShellWithTheFolder (WR-02): when the folder cannot be
// moved back, a shell that was inside it follows it to the new path instead of
// staying in a directory that no longer exists.
func TestMvRollbackFailsKeepsTheShellWithTheFolder(t *testing.T) {
	a, _, errb, home, _ := mvEnv(t)
	if err := os.MkdirAll(filepath.Join(home, "work", "prod-7.2", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(t.TempDir(), "directives")
	a.Ctx.Directives = d
	calls := 0
	t.Cleanup(func() {
		renameDir = os.Rename
		storeUpdate = func(s *Store, m func(Profile) bool, f func(*Profile) error) (Profile, error) { return s.Update(m, f) }
	})
	renameDir = func(o, n string) error {
		calls++
		if calls > 1 {
			return errors.New("busy")
		}
		return os.Rename(o, n)
	}
	storeUpdate = func(*Store, func(Profile) bool, func(*Profile) error) (Profile, error) {
		return Profile{}, errors.New("disk full")
	}
	t.Chdir(filepath.Join(home, "work", "prod-7.2", "sub"))
	if code := runMv(a, []string{"q72", "prod-old"}); code != 1 {
		t.Fatalf("rc = %d, stderr %q", code, errb.String())
	}
	got := readFile(t, d)
	want := filepath.Join(home, "work", "prod-old", "sub")
	if !strings.Contains(got, `"op":"cd"`) || !strings.Contains(got, want) {
		t.Errorf("directives = %q, want a cd to %s", got, want)
	}
}

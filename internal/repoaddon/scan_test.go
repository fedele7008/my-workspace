package repoaddon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// mkTree creates the given paths under root. A path ending in "/.git" gets a
// directory there, "/.gitfile" becomes a `.git` file (a worktree or submodule
// checkout), and anything else is a plain directory.
func mkTree(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		full := filepath.Join(root, p)
		switch {
		case strings.HasSuffix(p, "/.gitfile"):
			full = strings.TrimSuffix(full, ".gitfile") + ".git"
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		default:
			if err := os.MkdirAll(full, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func rel(t *testing.T, root string, paths []string) []string {
	t.Helper()
	out := make([]string, len(paths))
	for i, p := range paths {
		r, err := filepath.Rel(root, p)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = r
	}
	return out
}

func TestWalkClones(t *testing.T) {
	root := t.TempDir()
	mkTree(t, root,
		"a/x/.git",        // depth 2
		"b/c/y/.git",      // depth 3
		"d/e/f/z/.git",    // depth 4
		"w/file/.gitfile", // a .git file counts as a clone
		".hidden/h/.git",  // hidden directory: skipped
		"a/x/sub/n/.git",  // nested inside a clone: never reported
		"plain/empty",     // no clone
		"top/.git",        // depth 1
	)
	// A symlink to a clone elsewhere must not be followed.
	outside := t.TempDir()
	mkTree(t, outside, "real/.git")
	if err := os.Symlink(filepath.Join(outside, "real"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "a", "linkdir")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		depth int
		want  []string
	}{
		{1, []string{"top"}},
		{2, []string{"a/x", "top", "w/file"}},
		{3, []string{"a/x", "b/c/y", "top", "w/file"}},
		{4, []string{"a/x", "b/c/y", "d/e/f/z", "top", "w/file"}},
	} {
		got, warns := walkClones(root, tc.depth)
		if len(warns) != 0 {
			t.Errorf("depth %d: warnings %v", tc.depth, warns)
		}
		if g := rel(t, root, got); !slices.Equal(g, tc.want) {
			t.Errorf("depth %d: clones = %v, want %v", tc.depth, g, tc.want)
		}
	}
}

func TestWalkClonesRootIsClone(t *testing.T) {
	root := t.TempDir()
	mkTree(t, root, ".git", "sub/inner/.git")
	got, _ := walkClones(root, 2)
	if !slices.Equal(got, []string{root}) {
		t.Fatalf("clones = %v, want only the root %s", got, root)
	}
}

func TestWalkClonesUnreadableDirIsWarning(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	mkTree(t, root, "ok/.git", "locked/inner")
	if err := os.Chmod(filepath.Join(root, "locked"), 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(root, "locked"), 0o755)
	got, warns := walkClones(root, 3)
	if g := rel(t, root, got); !slices.Equal(g, []string{"ok"}) {
		t.Errorf("clones = %v, want [ok]", g)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "locked") {
		t.Errorf("warnings = %v, want one naming the locked directory", warns)
	}
}

func TestScanRowsStatus(t *testing.T) {
	old := inspectFn
	defer func() { inspectFn = old }()
	facts := map[string]Checkout{
		"/w/new-7.2":  {Remote: "git@h:team/prod.git", Ref: "release/7.2", RefType: "branch"},
		"/w/known":    {Remote: "git@h:team/known.git", Ref: "main", RefType: "branch"},
		"/w/noorigin": {Ref: "main", RefType: "branch"},
		"/w/tagged":   {Remote: "https://h/team/prod.git", Ref: "v7.2.1", RefType: "tag"},
	}
	inspectFn = func(dir string) (Checkout, error) {
		if dir == "/w/broken" {
			return Checkout{Path: dir}, errors.New("fatal: detected dubious ownership in repository")
		}
		c := facts[dir]
		c.Path = dir
		return c, nil
	}
	clones := []string{"/w/new-7.2", "/w/known", "/w/noorigin", "/w/broken", "/w/tagged"}
	registered := map[string]bool{realPath("/w/known"): true}

	rows := scanRows(clones, Settings{}, registered, "/home/u")
	want := []struct{ status, project, version string }{
		{"new", "prod", "7.2"},
		{"registered", "known", ""},
		{"new", "noorigin", ""}, // no remote: the directory name is the project
		{"skipped: fatal: detected dubious ownership in repository", "broken", ""},
		{"new", "prod", "7.2.1"},
	}
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for i, w := range want {
		r := rows[i]
		if r.Status != w.status || r.Project != w.project || r.Version != w.version {
			t.Errorf("row %d (%s) = {%q %q %q}, want %v", i, clones[i], r.Status, r.Project, r.Version, w)
		}
		if r.Path != clones[i] {
			t.Errorf("row %d path = %q, want %q", i, r.Path, clones[i])
		}
	}
}

// scanApp is an App over a temp home with clones at home/work/<name>, and every
// Inspect answered by fake.
func scanApp(t *testing.T, fake func(dir string) (Checkout, error), names ...string) (*App, func() string, func() string, string) {
	t.Helper()
	dirs := make([]string, len(names))
	for i, n := range names {
		dirs[i] = filepath.Join("work", n)
	}
	a, out, errb, file := manageApp(t, "", dirs...)
	old := inspectFn
	inspectFn = fake
	t.Cleanup(func() { inspectFn = old })
	return a, out.String, errb.String, file
}

func branchFacts(remote string) func(dir string) (Checkout, error) {
	return func(dir string) (Checkout, error) {
		return Checkout{Path: dir, Remote: remote, Ref: "release/" + filepath.Base(dir), RefType: "branch"}, nil
	}
}

func TestScanSkipRegisteredInLock(t *testing.T) {
	var a *App
	// Another terminal registers y after the walk and the store read but before
	// scan's own write: the fake runs in between.
	fake := func(dir string) (Checkout, error) {
		if filepath.Base(dir) == "y" {
			_, err := a.Store.Add([]Profile{{Parent: "~/work", Dir: "y", Project: "other", Ref: "main", RefType: "branch"}}, AddOptions{})
			if err != nil {
				t.Fatal(err)
			}
		}
		return Checkout{Path: dir, Remote: "git@h:t/p.git", Ref: "main", RefType: "branch"}, nil
	}
	var errs func() string
	var file string
	a, _, errs, file = scanApp(t, fake, "x", "y")

	if code := runScan(a, []string{filepath.Join(a.Home, "work"), "--yes"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if !strings.Contains(errs(), "registered 1 new clone(s)") {
		t.Errorf("the count must exclude the clone another terminal registered:\n%s", errs())
	}
	data, _ := os.ReadFile(file)
	if n := strings.Count(string(data), "dir: y"); n != 1 {
		t.Errorf("y registered %d times, want once:\n%s", n, data)
	}
	if n := strings.Count(string(data), "dir: x"); n != 1 {
		t.Errorf("x registered %d times, want once:\n%s", n, data)
	}
}

func TestScanWithoutYesRegistersNothing(t *testing.T) {
	a, _, errs, file := scanApp(t, branchFacts("git@h:t/p.git"), "p-1", "p-2")
	noTTY(t)
	if code := runScan(a, []string{filepath.Join(a.Home, "work")}); code != 0 {
		t.Fatalf("rc = %d", code)
	}
	if !strings.Contains(errs(), "2 new clone(s); run again with --yes to register them") {
		t.Errorf("stderr:\n%s", errs())
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("repo.yaml must not exist after a scan without --yes (stat err %v)", err)
	}
}

func TestScanIdempotent(t *testing.T) {
	a, _, errs, file := scanApp(t, branchFacts("git@h:t/p.git"), "p-1", "p-2")
	dir := filepath.Join(a.Home, "work")
	if code := runScan(a, []string{dir, "--yes"}); code != 0 {
		t.Fatalf("first rc = %d", code)
	}
	first, _ := os.ReadFile(file)
	if code := runScan(a, []string{dir, "--yes"}); code != 0 {
		t.Fatalf("second rc = %d", code)
	}
	second, _ := os.ReadFile(file)
	if string(first) != string(second) {
		t.Errorf("a second scan changed repo.yaml:\n%s\n---\n%s", first, second)
	}
	if !strings.Contains(errs(), "registered 0 new clone(s)") || !strings.Contains(errs(), "registered ") {
		t.Errorf("second scan must report 0 new:\n%s", errs())
	}
}

func TestScanPasswordRemote(t *testing.T) {
	a, _, errs, file := scanApp(t, branchFacts("https://u:hunter2@h/t/p.git"), "p-1")
	if code := runScan(a, []string{filepath.Join(a.Home, "work"), "--yes"}); code != 0 {
		t.Fatalf("rc = %d", code)
	}
	if !strings.Contains(errs(), "contains a password") || !strings.Contains(errs(), "u:***@h") {
		t.Errorf("want the password warning and a masked remote:\n%s", errs())
	}
	if strings.Contains(errs(), "hunter2") {
		t.Errorf("the password must never be printed:\n%s", errs())
	}
	if data, _ := os.ReadFile(file); !strings.Contains(string(data), "dir: p-1") {
		t.Errorf("the clone should still be registered:\n%s", data)
	}
}

func TestScanSkippedCloneDoesNotStopScan(t *testing.T) {
	fake := func(dir string) (Checkout, error) {
		if filepath.Base(dir) == "bad" {
			return Checkout{}, errors.New("fatal: detected dubious ownership\nhint: second line")
		}
		return Checkout{Path: dir, Remote: "git@h:t/p.git", Ref: "main", RefType: "branch"}, nil
	}
	a, _, errs, file := scanApp(t, fake, "bad", "good")
	if code := runScan(a, []string{filepath.Join(a.Home, "work"), "--yes"}); code != 0 {
		t.Fatalf("rc = %d", code)
	}
	if !strings.Contains(errs(), "skipped: fatal: detected dubious ownership") {
		t.Errorf("want the skipped row:\n%s", errs())
	}
	data, _ := os.ReadFile(file)
	if strings.Contains(string(data), "dir: bad") || !strings.Contains(string(data), "dir: good") {
		t.Errorf("only the readable clone is registered:\n%s", data)
	}
}

func TestScanArgumentErrors(t *testing.T) {
	a, _, errs, _ := scanApp(t, branchFacts(""), "p")
	for _, args := range [][]string{{"--depth", "0"}, {"--depth", "x"}, {"a", "b"}, {"--bogus"}} {
		if code := runScan(a, args); code != 2 {
			t.Errorf("scan %v rc = %d, want 2 (stderr %q)", args, code, errs())
		}
	}
	if code := runScan(a, []string{filepath.Join(a.Home, "nope")}); code != 1 {
		t.Errorf("a missing directory rc = %d, want 1", code)
	}
}

func TestScanDefaultsToWorkRoot(t *testing.T) {
	a, _, errs, file := scanApp(t, branchFacts("git@h:t/p.git"), "p-1")
	if code := runScan(a, []string{"--yes"}); code != 0 {
		t.Fatalf("rc = %d, stderr %q", code, errs())
	}
	if data, _ := os.ReadFile(file); !strings.Contains(string(data), "dir: p-1") {
		t.Errorf("scan without a directory should scan ~/work:\n%s", data)
	}
}

// TestScanHelpAndUsageErrors pins D-01 and D-02 for scan: help lists --depth and
// --yes with their descriptions, in the default names and the user's (D-04); a
// mistake prints three lines on stderr, exit 2, and registers nothing.
func TestScanHelpAndUsageErrors(t *testing.T) {
	for _, names := range []struct{ name, cmd string }{{"default", "repo"}, {"renamed", "rp"}} {
		t.Run(names.name, func(t *testing.T) {
			a, out, errb, file := manageApp(t, "", "work/p")
			if names.cmd == "rp" {
				renameCtx(t, a)
			}
			for _, arg := range []string{"-h", "--help", "help"} {
				out.Reset()
				errb.Reset()
				if code := runScan(a, []string{arg}); code != 0 {
					t.Fatalf("scan %s rc = %d, want 0", arg, code)
				}
				for _, want := range []string{
					"usage: " + names.cmd + " scan [DIR] [--depth N] [--yes]",
					"--depth int", "how many levels below DIR a clone may be",
					"--yes", "register every new clone without asking",
					"examples:", names.cmd + " scan ~/src --depth 3",
				} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("scan %s: stdout lacks %q:\n%s", arg, want, out.String())
					}
				}
				if errb.Len() != 0 {
					t.Errorf("scan %s wrote stderr: %q", arg, errb.String())
				}
			}
			for _, tc := range []struct {
				args []string
				want string
			}{
				{[]string{"--depth", "x"}, names.cmd + " scan: invalid argument"},
				{[]string{"--nope"}, names.cmd + " scan: unknown flag: --nope"},
				{[]string{"a", "b"}, names.cmd + " scan: takes at most 1 argument, received 2"},
			} {
				out.Reset()
				errb.Reset()
				if code := runScan(a, tc.args); code != 2 {
					t.Errorf("scan %v rc = %d, want 2", tc.args, code)
				}
				lines := strings.Split(strings.TrimRight(errb.String(), "\n"), "\n")
				if len(lines) != 3 || !strings.HasPrefix(lines[0], tc.want) || lines[2] != "run '"+names.cmd+" scan -h' for help" {
					t.Errorf("scan %v: not the three D-02 lines:\n%s", tc.args, errb.String())
				}
				if out.Len() != 0 {
					t.Errorf("a usage error wrote stdout: %q", out.String())
				}
			}
			if _, err := os.Stat(file); err == nil {
				t.Error("help or a usage error wrote repo.yaml")
			}
		})
	}
}

// TestScanMessagesUseNames pins D-04 for scan: every refusal and warning is said
// under the user's name for the repo command.
func TestScanMessagesUseNames(t *testing.T) {
	a, _, errs, _ := scanApp(t, branchFacts(""), "p")
	renameCtx(t, a)
	if code := runScan(a, []string{"--depth", "0"}); code != 2 || !strings.Contains(errs(), "rp scan: --depth must be at least 1, got 0") {
		t.Errorf("depth 0: rc %d, stderr %q", code, errs())
	}
	if code := runScan(a, []string{filepath.Join(a.Home, "nope")}); code != 1 || !strings.Contains(errs(), "rp scan: ~/nope is not a directory") {
		t.Errorf("missing directory: rc %d, stderr %q", code, errs())
	}
	if strings.Contains(errs(), "repo") {
		t.Errorf("a message names the default command: %q", errs())
	}
}

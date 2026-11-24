package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
)

func fullProfile() Profile {
	return Profile{
		Alias: "p72", Project: "prod", Version: "7.2",
		Remote: "git@example.com:team/prod.git", Ref: "release/7.2", RefType: "branch",
	}
}

func TestFormFields(t *testing.T) {
	p := fullProfile()
	specs := formSpecs(&p, allFields, false)
	want := []struct {
		name, title string
		ptr         *string
	}{
		{"alias", "Alias", &p.Alias},
		{"project", "Project", &p.Project},
		{"version", "Version", &p.Version},
		{"remote", "Remote URL", &p.Remote},
		{"ref", "Branch or tag", &p.Ref},
		{"ref_type", "Ref type (branch, tag or commit)", &p.RefType},
	}
	if len(specs) != len(want) {
		t.Fatalf("%d specs, want %d", len(specs), len(want))
	}
	for i, w := range want {
		s := specs[i]
		if s.Name != w.name || s.Title != w.title || s.Value != w.ptr {
			t.Errorf("spec %d = {%s %q}, want {%s %q} bound to the profile field", i, s.Name, s.Title, w.name, w.title)
		}
	}

	// The list limits the fields, keeping their order.
	sub := formSpecs(&p, []string{"version", "alias", "project"}, false)
	if len(sub) != 3 || sub[0].Name != "alias" || sub[1].Name != "project" || sub[2].Name != "version" {
		t.Errorf("subset = %+v", sub)
	}
}

func TestFormValidators(t *testing.T) {
	p := fullProfile()
	by := map[string]fieldSpec{}
	for _, s := range formSpecs(&p, allFields, false) {
		by[s.Name] = s
	}
	for _, c := range []struct {
		field, in string
		ok        bool
	}{
		{"alias", "", true},
		{"alias", "p72", true},
		{"alias", "ls", false},   // reserved
		{"alias", "a b", false},  // not one shell word
		{"project", "", false},   // required
		{"project", "  ", false}, // required
		{"project", "prod", true},
		{"version", "", true},
		{"version", "7\x1b[2J", false},
		{"remote", "", true}, // optional (D-02)
		{"remote", "a\x1bb", false},
		{"ref", "", false},
		{"ref", "release/7.2", true},
		{"ref_type", "branch", true},
		{"ref_type", "tag", true},
		{"ref_type", "svn", false},
		{"ref_type", "", false},
	} {
		err := by[c.field].Validate(c.in)
		if (err == nil) != c.ok {
			t.Errorf("%s %q: err = %v, want ok=%v", c.field, c.in, err, c.ok)
		}
	}
}

// In line mode huh validates the raw line before an empty one becomes the
// default, so there an empty answer is judged as the value it will become.
func TestFormValidatorsAccessible(t *testing.T) {
	p := Profile{Project: "prod"}
	by := map[string]fieldSpec{}
	for _, s := range formSpecs(&p, allFields, true) {
		by[s.Name] = s
	}
	if err := by["project"].Validate(""); err != nil {
		t.Errorf("empty line over a prefilled project: %v", err)
	}
	if err := by["remote"].Validate(""); err != nil {
		t.Errorf("empty line over an empty remote (optional, D-02): %v", err)
	}
	if err := by["remote"].Validate("a\x1bb"); err == nil {
		t.Error("a control character in the remote was accepted in line mode")
	}
	if err := by["alias"].Validate("ls"); err == nil {
		t.Error("reserved alias accepted in line mode")
	}
}

func TestInferInto(t *testing.T) {
	defer func(old func(string) (Checkout, error)) { inspectFn = old }(inspectFn)
	var st Settings
	co := Checkout{Remote: "git@example.com:team/prod.git", Ref: "release/7.2", RefType: "branch"}
	inspectFn = func(dir string) (Checkout, error) { return co, nil }

	var p Profile
	if err := inferInto(&p, "/w/prod-7.2", st); err != nil {
		t.Fatal(err)
	}
	want := Profile{Project: "prod", Version: "7.2", Remote: co.Remote, Ref: "release/7.2", RefType: "branch"}
	if p != want {
		t.Errorf("inferred %+v, want %+v", p, want)
	}

	// Given fields are never replaced.
	p = Profile{Project: "mine", Version: "9", Remote: "x", Ref: "release/7.2", RefType: "tag"}
	if err := inferInto(&p, "/w/prod-7.2", st); err != nil {
		t.Fatal(err)
	}
	if p.Project != "mine" || p.Version != "9" || p.Remote != "x" || p.RefType != "tag" {
		t.Errorf("a given field was replaced: %+v", p)
	}

	// A ref given by hand that is not the checkout's says nothing about its type.
	p = Profile{Ref: "v7.3"}
	if err := inferInto(&p, "/w/prod-7.2", st); err != nil {
		t.Fatal(err)
	}
	if p.RefType != "" || p.Version != "7.3" {
		t.Errorf("ref %q: ref_type %q version %q, want empty and 7.3", p.Ref, p.RefType, p.Version)
	}

	// No origin: the project is the directory name.
	co = Checkout{Ref: "main", RefType: "branch"}
	p = Profile{}
	if err := inferInto(&p, "/w/scratch", st); err != nil {
		t.Fatal(err)
	}
	if p.Project != "scratch" || p.Remote != "" || p.Version != "" {
		t.Errorf("no origin: %+v", p)
	}

	// An unreadable checkout leaves everything as it was.
	inspectFn = func(string) (Checkout, error) { return Checkout{}, errors.New("not a git repository") }
	p = Profile{Ref: "r"}
	if err := inferInto(&p, "/w/x", st); err == nil {
		t.Error("an Inspect error was swallowed")
	}
	if p != (Profile{Ref: "r"}) {
		t.Errorf("profile changed on error: %+v", p)
	}
}

// formEvents is the ordered log of what a line-mode runForm did to the terminal
// and its signal catch, written by the recorders formRecorders installs.
type formEvents struct {
	mu   sync.Mutex
	log  []string
	tty  *os.File
	held chan struct{}
	once sync.Once
}

func (e *formEvents) add(ev string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.log = append(e.log, ev)
}

func (e *formEvents) events() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.log)
}

func (e *formEvents) count(ev string) int {
	n := 0
	for _, x := range e.events() {
		if x == ev {
			n++
		}
	}
	return n
}

// formRecorders replaces formrun.NotifyForm, formrun.HoldSuspendKey and
// exitForSignal with recorders (no termios is touched, no signal is sent to the test process,
// nothing exits) and restores them at cleanup. The returned channel is the one
// the form catches signals on; hold fails with holdErr when it is not nil.
func formRecorders(t *testing.T, holdErr error) (*formEvents, chan os.Signal) {
	t.Helper()
	ev := &formEvents{held: make(chan struct{})}
	sigs := make(chan os.Signal, 4)
	oldNotify, oldHold, oldExit := formrun.NotifyForm, formrun.HoldSuspendKey, exitForSignal
	t.Cleanup(func() { formrun.NotifyForm, formrun.HoldSuspendKey, exitForSignal = oldNotify, oldHold, oldExit })
	formrun.NotifyForm = func() (<-chan os.Signal, func()) {
		return sigs, func() { ev.add("stop") }
	}
	formrun.HoldSuspendKey = func(tty *os.File) (func(), error) {
		ev.add("hold")
		ev.tty = tty
		ev.once.Do(func() { close(ev.held) })
		if holdErr != nil {
			return nil, holdErr
		}
		return func() { ev.add("restore") }, nil
	}
	exitForSignal = func(sig os.Signal) {
		ev.add(fmt.Sprintf("exit:%d", 128+int(sig.(syscall.Signal))))
	}
	return ev, sigs
}

func TestLineModeHoldsSuspend(t *testing.T) {
	setup := func(t *testing.T) (*App, *os.File, string) {
		a, _, _, file := manageApp(t, "", "work/prod-7.2")
		stubInspect(t, prodCheckout, nil)
		master := fakeTTY(t)
		t.Chdir(filepath.Join(a.Home, "work/prod-7.2"))
		return a, master, file
	}

	t.Run("submit", func(t *testing.T) {
		a, master, _ := setup(t)
		ev, _ := formRecorders(t, nil)
		if _, err := master.WriteString("p72\n\n\n\n\n\n"); err != nil {
			t.Fatal(err)
		}
		if code := a.add(nil); code != 0 {
			t.Fatalf("rc = %d", code)
		}
		if got := ev.events(); !slices.Equal(got, []string{"hold", "restore", "stop"}) {
			t.Errorf("events = %v, want [hold restore stop]", got)
		}
		if tty, _ := openTTY(); ev.tty != tty {
			t.Errorf("hold got tty %v, want the one openTTY returns (%v)", ev.tty, tty)
		}
	})

	t.Run("end of input", func(t *testing.T) {
		a, master, file := setup(t)
		ev, _ := formRecorders(t, nil)
		if _, err := master.WriteString("\x04"); err != nil {
			t.Fatal(err)
		}
		if code := a.add(nil); code != 130 {
			t.Fatalf("rc = %d, want 130", code)
		}
		if _, err := os.Stat(file); err == nil {
			t.Error("a cancelled form created repo.yaml")
		}
		if ev.count("hold") != 1 || ev.count("restore") != 1 {
			t.Errorf("events = %v, want one hold and one restore", ev.events())
		}
	})

	t.Run("failed hold", func(t *testing.T) {
		a, _, file := setup(t)
		ev, _ := formRecorders(t, errors.New("no termios"))
		if code := a.add(nil); code != 1 {
			t.Fatalf("rc = %d, want 1", code)
		}
		if _, err := os.Stat(file); err == nil {
			t.Error("a failed hold still wrote repo.yaml")
		}
		if got := ev.events(); !slices.Equal(got, []string{"hold", "stop"}) {
			t.Errorf("events = %v, want [hold stop]: no form runs and nothing is restored", got)
		}
	})
}

// TestLineModeSignalsExit: a signal that ends a line-mode form other than SIGINT
// reaches the add-on as the interrupted line and the exit (formrun returns it as
// an *InterruptedError once the terminal is restored); SIGINT is a cancellation.
func TestLineModeSignalsExit(t *testing.T) {
	for _, c := range []struct {
		sig  syscall.Signal
		want []string
	}{
		{syscall.SIGINT, []string{"hold", "restore", "stop"}},
		{syscall.SIGQUIT, []string{"hold", "restore", "stop", "exit:131"}},
		{syscall.SIGTERM, []string{"hold", "restore", "stop", "exit:143"}},
		{syscall.SIGHUP, []string{"hold", "restore", "stop", "exit:129"}},
	} {
		t.Run(c.sig.String(), func(t *testing.T) {
			fakeTTY(t)
			tty, _ := openTTY()
			ev, sigs := formRecorders(t, nil)
			sigs <- c.sig
			var v string
			in := huh.NewInput().Title("Alias").Value(&v)
			err := runForm(tty, huh.NewForm(huh.NewGroup(in)), nil)
			if !errors.Is(err, ErrFormCancelled) {
				t.Errorf("runForm = %v, want ErrFormCancelled", err)
			}
			if got := ev.events(); !slices.Equal(got, c.want) {
				t.Errorf("events = %v, want %v", got, c.want)
			}
		})
	}
}

// TestFormTypeAheadDiscard (user decision 2026-11-23, "Ignore typed-ahead Enter"):
// the profile-form runner fails closed when the discard fails, so no field is asked
// and the profile stays as it was. (The ordering and the multi-select rule are
// pinned in internal/formrun.) A pipe end stands in for the tty and TERM=dumb
// selects line mode.
func TestFormTypeAheadDiscard(t *testing.T) {
	t.Setenv("TERM", "dumb")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	boom := errors.New("boom")
	old := formrun.DiscardTypeAhead
	formrun.DiscardTypeAhead = func(*os.File) error { return boom }
	t.Cleanup(func() { formrun.DiscardTypeAhead = old })
	p := fullProfile()
	err = profileForm(r, "Register", &p, allFields)
	if !errors.Is(err, boom) || errors.Is(err, ErrFormCancelled) {
		t.Errorf("err = %v, want one wrapping the discard error", err)
	}
	if p != fullProfile() {
		t.Errorf("profile changed to %+v", p)
	}
}

// TestFolderRule: the Folder field of the edit form accepts its prefilled value as
// it is (even when that folder is gone) and any other value only when it is an
// existing git clone.
func TestFolderRule(t *testing.T) {
	home := t.TempDir()
	clone := filepath.Join(home, "work", "new")
	if err := os.MkdirAll(filepath.Join(clone, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(home, "work", "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	rule := folderRule("~/work/gone", home) // the original folder does not exist
	for _, c := range []struct {
		name, in, want string // want is a substring of the error; "" accepts
	}{
		{"unchanged but missing", "~/work/gone", ""},
		{"unchanged with spaces around", "  ~/work/gone  ", ""},
		{"empty", "", "folder is required"},
		{"blank", "   ", "folder is required"},
		{"control character", "~/work/a\x1bb", "control characters"},
		{"an existing clone", "~/work/new", ""},
		{"an existing clone by absolute path", clone, ""},
		{"a missing path", "~/work/nothere", filepath.Join(home, "work", "nothere") + " is not a directory"},
		{"a directory without .git", "~/work/plain", plain + " is not a git clone (no .git)"},
	} {
		err := rule(c.in)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want one containing %q", c.name, err, c.want)
		}
	}
}

func TestCloneLocation(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "work", "new", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "elsewhere", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A linked worktree's .git is a file: it still counts as a clone.
	if err := os.MkdirAll(filepath.Join(home, "work", "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "work", "wt", ".git"), []byte("gitdir: /x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ in, parent, dir string }{
		{"~/work/new", "~/work", "new"},
		{filepath.Join(home, "work", "new"), "~/work", "new"},
		{"~/work/wt", "~/work", "wt"},
		{filepath.Join(outside, "elsewhere"), outside, "elsewhere"},
	} {
		parent, dir, err := cloneLocation(c.in, home)
		if err != nil || parent != c.parent || dir != c.dir {
			t.Errorf("cloneLocation(%q) = %q, %q, %v; want %q, %q", c.in, parent, dir, err, c.parent, c.dir)
		}
	}

	// A relative input is resolved against the current directory.
	t.Chdir(filepath.Join(home, "work"))
	if parent, dir, err := cloneLocation("new", home); err != nil || parent != "~/work" || dir != "new" {
		t.Errorf("relative: %q, %q, %v", parent, dir, err)
	}
	if _, _, err := cloneLocation("missing", home); err == nil || !strings.HasSuffix(err.Error(), "is not a directory") {
		t.Errorf("missing relative: %v", err)
	}
}

// TestProfileFormExtraField: the edit form is the profile's six inputs plus the
// Folder field, last (line mode, so the prompts are plain text and the answers
// come from a pty). An empty answer keeps the prefilled folder; a typed one
// replaces it; allFields itself is still the six profile keys.
func TestProfileFormExtraField(t *testing.T) {
	if len(allFields) != 6 {
		t.Fatalf("allFields has %d keys, want the 6 profile keys: %v", len(allFields), allFields)
	}
	for _, c := range []struct {
		name, answers, want string
	}{
		{"keeps the prefilled folder", "\n\n\n\n\n\n\n", "~/work/old"},
		{"takes a typed folder", "\n\n\n\n\n\n~/work/new\n", "~/work/new"},
	} {
		t.Run(c.name, func(t *testing.T) {
			master := fakeTTY(t)
			if _, err := master.WriteString(c.answers); err != nil {
				t.Fatal(err)
			}
			tty, _ := openTTY()
			p := fullProfile()
			folder := "~/work/old"
			err := profileForm(tty, "Edit p72", &p, allFields,
				fieldSpec{fieldFolder, "Folder", &folder, func(string) error { return nil }})
			if err != nil {
				t.Fatal(err)
			}
			if folder != c.want {
				t.Errorf("folder = %q, want %q", folder, c.want)
			}
			if p != fullProfile() {
				t.Errorf("profile changed to %+v", p)
			}
		})
	}
}

package repoaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"charm.land/huh/v2"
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

// chunkReader returns its chunks one per Read call, then io.EOF.
type chunkReader struct{ chunks []string }

func (c *chunkReader) Read(b []byte) (int, error) {
	if len(c.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(b, c.chunks[0])
	c.chunks = c.chunks[1:]
	return n, nil
}

func TestDropSuspend(t *testing.T) {
	got, err := io.ReadAll(dropSuspend{strings.NewReader("p\x1a72\n")})
	if err != nil || string(got) != "p72\n" {
		t.Errorf("ReadAll = %q, %v, want \"p72\\n\"", got, err)
	}

	// A chunk that is only Ctrl-Z is never returned as 0 bytes with a nil error.
	buf := make([]byte, 16)
	n, err := dropSuspend{&chunkReader{[]string{"\x1a", "x\n"}}}.Read(buf)
	if err != nil || string(buf[:n]) != "x\n" {
		t.Errorf("first Read = %q, %v, want \"x\\n\", nil", buf[:n], err)
	}

	n, err = dropSuspend{&chunkReader{[]string{"\x1a"}}}.Read(buf)
	if n != 0 || err != io.EOF {
		t.Errorf("Ctrl-Z then end of input: Read = %d, %v, want 0, EOF", n, err)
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

// formRecorders replaces notifyForm, holdSuspendKey and exitForSignal with
// recorders (no termios is touched, no signal is sent to the test process,
// nothing exits) and restores them at cleanup. The returned channel is the one
// the form catches signals on; hold fails with holdErr when it is not nil.
func formRecorders(t *testing.T, holdErr error) (*formEvents, chan os.Signal) {
	t.Helper()
	ev := &formEvents{held: make(chan struct{})}
	sigs := make(chan os.Signal, 4)
	oldNotify, oldHold, oldExit := notifyForm, holdSuspendKey, exitForSignal
	t.Cleanup(func() { notifyForm, holdSuspendKey, exitForSignal = oldNotify, oldHold, oldExit })
	notifyForm = func() (<-chan os.Signal, func()) {
		return sigs, func() { ev.add("stop") }
	}
	holdSuspendKey = func(tty *os.File) (func(), error) {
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

// oneInputForm is a form of one Alias input bound to v.
func oneInputForm(v *string, validate func(string) error) *huh.Form {
	in := huh.NewInput().Title("Alias").Value(v)
	if validate != nil {
		in.Validate(validate)
	}
	return huh.NewForm(huh.NewGroup(in))
}

func TestLineModeRestoresOnSignal(t *testing.T) {
	for _, c := range []struct {
		sig  syscall.Signal
		name string
		want []string
	}{
		{syscall.SIGINT, "SIGINT", []string{"hold", "restore", "stop"}},
		{syscall.SIGQUIT, "SIGQUIT", []string{"hold", "restore", "exit:131", "stop"}},
		{syscall.SIGTERM, "SIGTERM", []string{"hold", "restore", "exit:143", "stop"}},
		{syscall.SIGHUP, "SIGHUP", []string{"hold", "restore", "exit:129", "stop"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, when := range []string{"queued", "after-hold"} {
				t.Run(when, func(t *testing.T) {
					fakeTTY(t)
					tty, _ := openTTY()
					ev, sigs := formRecorders(t, nil)
					if when == "queued" {
						sigs <- c.sig // arrived between the catch and the hold
					}
					var v string
					res := make(chan error, 1)
					go func() { res <- runForm(tty, oneInputForm(&v, nil), nil) }()
					if when == "after-hold" {
						select {
						case <-ev.held:
						case <-time.After(5 * time.Second):
							t.Fatal("the terminal was never held")
						}
						sigs <- c.sig
					}
					select {
					case err := <-res:
						if !errors.Is(err, ErrFormCancelled) {
							t.Errorf("runForm = %v, want ErrFormCancelled", err)
						}
					case <-time.After(5 * time.Second):
						t.Fatal("runForm did not return after the signal")
					}
					if got := ev.events(); !slices.Equal(got, c.want) {
						t.Errorf("events = %v, want %v", got, c.want)
					}
				})
			}
		})
	}
}

func TestLineModeRestoresOnPanic(t *testing.T) {
	master := fakeTTY(t)
	tty, _ := openTTY()
	ev, _ := formRecorders(t, nil)
	if _, err := master.WriteString("x\n"); err != nil {
		t.Fatal(err)
	}
	var v string
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = runForm(tty, oneInputForm(&v, func(string) error { panic("boom") }), nil)
	}()
	if s := fmt.Sprint(recovered); !strings.Contains(s, "boom") {
		t.Errorf("recovered %q, want a value naming the panic \"boom\"", s)
	}
	if got := ev.events(); !slices.Equal(got, []string{"hold", "restore", "stop"}) {
		t.Errorf("events = %v, want [hold restore stop]", got)
	}
}

// TestFormTypeAheadDiscard (user decision 2026-11-23, "Ignore typed-ahead Enter"):
// the profile-form runner throws the queued input away before the form reads
// anything, fails closed when it cannot, and the multi-selects never discard.
// No terminal is used: a pipe end stands in for the tty and TERM=dumb selects line
// mode; the form's first validation proves it has read, and the discard must come
// first.
func TestFormTypeAheadDiscard(t *testing.T) {
	t.Setenv("TERM", "dumb")
	// tty returns the read end of a pipe that holds content; the write end stays
	// open, so the form never sees end of input. Nothing but reads is done on it.
	tty := func(t *testing.T, content string) *os.File {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close(); w.Close() })
		if _, err := w.WriteString(content); err != nil {
			t.Fatal(err)
		}
		return r
	}
	stub := func(t *testing.T, fn func(*os.File) error) {
		t.Helper()
		old := discardTypeAhead
		discardTypeAhead = fn
		t.Cleanup(func() { discardTypeAhead = old })
	}
	oneInput := func(v *string) *huh.Form {
		return huh.NewForm(huh.NewGroup(huh.NewInput().Title("x").Value(v)))
	}

	t.Run("runFormWith discards once, before the form reads", func(t *testing.T) {
		f := tty(t, "x\n")
		var mu sync.Mutex
		var order []string
		note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
		var gotTTY *os.File
		stub(t, func(tt *os.File) error {
			note("discard")
			gotTTY = tt
			return nil
		})
		var v string
		in := huh.NewInput().Title("x").Value(&v).Validate(func(string) error { note("read"); return nil })
		if err := runFormWith(f, huh.NewForm(huh.NewGroup(in)), nil); err != nil {
			t.Fatal(err)
		}
		if gotTTY != f || !slices.Equal(order, []string{"discard", "read"}) {
			t.Errorf("order = %v, tty is the form's: %v; want [discard read] with the form's tty", order, gotTTY == f)
		}
	})
	t.Run("a failed discard stops profileForm", func(t *testing.T) {
		f := tty(t, "")
		boom := errors.New("boom")
		stub(t, func(*os.File) error { return boom })
		p := fullProfile()
		err := profileForm(f, "Register", &p, allFields)
		if !errors.Is(err, boom) || errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want one wrapping the discard error", err)
		}
		if p != fullProfile() {
			t.Errorf("profile changed to %+v", p)
		}
		if out, _ := os.ReadFile(f.Name()); strings.Contains(string(out), "Alias") {
			t.Errorf("a field was asked after the discard failed:\n%s", out)
		}
	})
	t.Run("runForm never discards", func(t *testing.T) {
		var calls int
		stub(t, func(*os.File) error { calls++; return nil })
		var v string
		if err := runForm(tty(t, "x\n"), oneInput(&v), nil); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Errorf("runForm called the discard %d times, want 0 (the multi-selects keep the input)", calls)
		}
	})
}

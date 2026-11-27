package formrun

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/creack/pty"
)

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

func TestRunFormDropSuspend(t *testing.T) {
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

// TestFormAborted (A-WR-05): ErrFormAborted is a kind of ErrFormCancelled, with
// the same text, so every caller that only knows cancellation keeps working, and
// the full-screen runner flags it only for a Ctrl-C the form actually received.
func TestFormAborted(t *testing.T) {
	if !errors.Is(ErrFormAborted, ErrFormCancelled) || errors.Is(ErrFormCancelled, ErrFormAborted) {
		t.Error("ErrFormAborted must be a kind of ErrFormCancelled, not the other way round")
	}
	if ErrFormAborted.Error() != ErrFormCancelled.Error() {
		t.Errorf("text = %q, want %q", ErrFormAborted.Error(), ErrFormCancelled.Error())
	}
	pass := func(_ tea.Model, msg tea.Msg) tea.Msg { return msg }
	swallow := func(_ tea.Model, msg tea.Msg) tea.Msg {
		if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "ctrl+c" {
			return nil
		}
		return msg
	}
	ctrlC := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	esc := tea.KeyPressMsg{Code: tea.KeyEscape}
	for _, tc := range []struct {
		name   string
		filter func(tea.Model, tea.Msg) tea.Msg
		keys   []tea.Msg
		want   bool
	}{
		{"ctrl+c", pass, []tea.Msg{ctrlC}, true},
		{"esc", pass, []tea.Msg{esc}, false},
		{"esc after a swallowed ctrl+c", swallow, []tea.Msg{ctrlC, esc}, false},
		{"nothing", pass, nil, false},
	} {
		f, aborted := trackAbort(tc.filter)
		for _, k := range tc.keys {
			f(nil, k)
		}
		if aborted() != tc.want {
			t.Errorf("%s: aborted = %v, want %v", tc.name, aborted(), tc.want)
		}
	}
}

// TestRunFormFilter: Ctrl-Z is dropped, a window size reaches onResize and is
// passed on, every other key is passed on unchanged.
func TestRunFormFilter(t *testing.T) {
	var widths []int
	f := FormFilter(func(w int) { widths = append(widths, w) })
	if got := f(nil, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}); got != nil {
		t.Errorf("Ctrl-Z passed on: %v", got)
	}
	k := tea.KeyPressMsg{Code: tea.KeyEnter}
	if got := f(nil, k); got != tea.Msg(k) {
		t.Errorf("Enter changed: %v", got)
	}
	ws := tea.WindowSizeMsg{Width: 77, Height: 10}
	if got := f(nil, ws); got != tea.Msg(ws) {
		t.Errorf("window size changed: %v", got)
	}
	if !slices.Equal(widths, []int{77}) {
		t.Errorf("onResize calls = %v, want [77]", widths)
	}
	if got := FormFilter(nil)(nil, ws); got != tea.Msg(ws) {
		t.Errorf("nil onResize changed the message: %v", got)
	}
}

// formEvents is the ordered log of what a line-mode form did to the terminal and
// its signal catch, written by the recorders formRecorders installs.
type formEvents struct {
	mu   sync.Mutex
	log  []string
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

// formRecorders replaces NotifyForm and HoldSuspendKey with recorders (no termios
// is touched, no signal is sent to the test process) and restores them at
// cleanup. The returned channel is the one the form catches signals on.
func formRecorders(t *testing.T) (*formEvents, chan os.Signal) {
	t.Helper()
	ev := &formEvents{held: make(chan struct{})}
	sigs := make(chan os.Signal, 4)
	oldNotify, oldHold := NotifyForm, HoldSuspendKey
	t.Cleanup(func() { NotifyForm, HoldSuspendKey = oldNotify, oldHold })
	NotifyForm = func() (<-chan os.Signal, func()) {
		return sigs, func() { ev.add("stop") }
	}
	HoldSuspendKey = func(tty *os.File) (func(), error) {
		ev.add("hold")
		ev.once.Do(func() { close(ev.held) })
		return func() { ev.add("restore") }, nil
	}
	return ev, sigs
}

// fakeTTY returns the slave of a fresh pty (TERM=dumb: line mode) and the master;
// the master is drained so echo never blocks the form.
func fakeTTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, s, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Setenv("TERM", "dumb")
	go func() { _, _ = io.Copy(io.Discard, m) }()
	t.Cleanup(func() { _ = m.Close(); _ = s.Close() })
	return m, s
}

func oneInputForm(v *string, validate func(string) error) *huh.Form {
	in := huh.NewInput().Title("Name").Value(v)
	if validate != nil {
		in.Validate(validate)
	}
	return huh.NewForm(huh.NewGroup(in))
}

// TestRunFormLineMode: the suspend key is held while the form is open and put
// back on every way out, end of input is a cancellation, and an answer is kept.
func TestRunFormLineMode(t *testing.T) {
	t.Run("submit", func(t *testing.T) {
		master, tty := fakeTTY(t)
		ev, _ := formRecorders(t)
		if _, err := master.WriteString("abc\n"); err != nil {
			t.Fatal(err)
		}
		var v string
		if err := RunForm(tty, oneInputForm(&v, nil), nil); err != nil {
			t.Fatal(err)
		}
		if v != "abc" {
			t.Errorf("answer = %q, want \"abc\"", v)
		}
		if got := ev.events(); !slices.Equal(got, []string{"hold", "restore", "stop"}) {
			t.Errorf("events = %v, want [hold restore stop]", got)
		}
	})
	t.Run("end of input cancels", func(t *testing.T) {
		master, tty := fakeTTY(t)
		ev, _ := formRecorders(t)
		if _, err := master.WriteString("\x04"); err != nil {
			t.Fatal(err)
		}
		var v string
		if err := RunForm(tty, oneInputForm(&v, nil), nil); !errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want ErrFormCancelled", err)
		}
		if got := ev.events(); !slices.Equal(got, []string{"hold", "restore", "stop"}) {
			t.Errorf("events = %v", got)
		}
	})
	t.Run("a failed hold opens no form", func(t *testing.T) {
		_, tty := fakeTTY(t)
		formRecorders(t)
		boom := errors.New("no termios")
		HoldSuspendKey = func(*os.File) (func(), error) { return nil, boom }
		var v string
		if err := RunForm(tty, oneInputForm(&v, nil), nil); !errors.Is(err, boom) {
			t.Errorf("err = %v, want the hold error", err)
		}
	})
}

// TestRunFormSignals: SIGINT is a cancellation; SIGQUIT, SIGTERM and SIGHUP come
// back as *InterruptedError after the terminal was restored. Nothing is printed.
func TestRunFormSignals(t *testing.T) {
	for _, c := range []struct {
		sig  syscall.Signal
		name string
	}{
		{syscall.SIGINT, "SIGINT"}, {syscall.SIGQUIT, "SIGQUIT"},
		{syscall.SIGTERM, "SIGTERM"}, {syscall.SIGHUP, "SIGHUP"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, when := range []string{"queued", "after-hold"} {
				t.Run(when, func(t *testing.T) {
					_, tty := fakeTTY(t)
					ev, sigs := formRecorders(t)
					if when == "queued" {
						sigs <- c.sig
					}
					var v string
					res := make(chan error, 1)
					go func() { res <- RunForm(tty, oneInputForm(&v, nil), nil) }()
					if when == "after-hold" {
						select {
						case <-ev.held:
						case <-time.After(5 * time.Second):
							t.Fatal("the terminal was never held")
						}
						sigs <- c.sig
					}
					var err error
					select {
					case err = <-res:
					case <-time.After(5 * time.Second):
						t.Fatal("RunForm did not return after the signal")
					}
					var ie *InterruptedError
					switch {
					case c.sig == syscall.SIGINT:
						// Ctrl-C is a cancellation that a caller can tell apart
						// from end of input (A-WR-05).
						if !errors.Is(err, ErrFormCancelled) || !errors.Is(err, ErrFormAborted) {
							t.Errorf("err = %v, want ErrFormAborted (a kind of ErrFormCancelled)", err)
						}
					case !errors.As(err, &ie) || ie.Signal != c.sig:
						t.Errorf("err = %v, want *InterruptedError for %s", err, c.name)
					}
					if got := ev.events(); !slices.Equal(got, []string{"hold", "restore", "stop"}) {
						t.Errorf("events = %v, want [hold restore stop]", got)
					}
				})
			}
		})
	}
}

func TestRunFormRestoresOnPanic(t *testing.T) {
	master, tty := fakeTTY(t)
	ev, _ := formRecorders(t)
	if _, err := master.WriteString("x\n"); err != nil {
		t.Fatal(err)
	}
	var v string
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = RunForm(tty, oneInputForm(&v, func(string) error { panic("boom") }), nil)
	}()
	if s := fmt.Sprint(recovered); !strings.Contains(s, "boom") {
		t.Errorf("recovered %q, want a value naming the panic \"boom\"", s)
	}
	if got := ev.events(); !slices.Equal(got, []string{"hold", "restore", "stop"}) {
		t.Errorf("events = %v, want [hold restore stop]", got)
	}
}

// TestDiscardTypeAhead (user decision 2026-11-23, "Ignore typed-ahead Enter"):
// RunFormWith throws the queued input away before the form reads anything, fails
// closed when it cannot, and RunForm never discards. A pipe end stands in for the
// tty and TERM=dumb selects line mode; the form's first validation proves it has
// read, and the discard must come first.
func TestDiscardTypeAhead(t *testing.T) {
	t.Setenv("TERM", "dumb")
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
		old := DiscardTypeAhead
		DiscardTypeAhead = fn
		t.Cleanup(func() { DiscardTypeAhead = old })
	}

	t.Run("RunFormWith discards once, before the form reads", func(t *testing.T) {
		f := tty(t, "x\n")
		var mu sync.Mutex
		var order []string
		note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
		var gotTTY *os.File
		stub(t, func(tt *os.File) error { note("discard"); gotTTY = tt; return nil })
		var v string
		in := huh.NewInput().Title("x").Value(&v).Validate(func(string) error { note("read"); return nil })
		if err := RunFormWith(f, huh.NewForm(huh.NewGroup(in)), nil); err != nil {
			t.Fatal(err)
		}
		if gotTTY != f || !slices.Equal(order, []string{"discard", "read"}) {
			t.Errorf("order = %v, tty is the form's: %v; want [discard read] with the form's tty", order, gotTTY == f)
		}
	})
	t.Run("a failed discard keeps the form closed", func(t *testing.T) {
		f := tty(t, "x\n")
		boom := errors.New("boom")
		stub(t, func(*os.File) error { return boom })
		var v string
		asked := false
		in := huh.NewInput().Title("x").Value(&v).Validate(func(string) error { asked = true; return nil })
		err := RunFormWith(f, huh.NewForm(huh.NewGroup(in)), nil)
		if !errors.Is(err, boom) || errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want one wrapping the discard error", err)
		}
		if asked || v != "" {
			t.Errorf("the form ran after the discard failed (asked=%v, v=%q)", asked, v)
		}
	})
	t.Run("RunForm never discards", func(t *testing.T) {
		var calls int
		stub(t, func(*os.File) error { calls++; return nil })
		var v string
		if err := RunForm(tty(t, "x\n"), oneInputForm(&v, nil), nil); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Errorf("RunForm called the discard %d times, want 0", calls)
		}
	})
}

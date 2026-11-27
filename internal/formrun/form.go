package formrun

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// ErrFormCancelled is returned when the user abandoned a form or a selection
// (Esc or Ctrl-C, or end of input). Callers map it to their own exit status and
// write nothing.
var ErrFormCancelled = errors.New("cancelled")

// ErrFormAborted is the cancellation by Ctrl-C (A-WR-05): Ctrl-C in the
// full-screen form, SIGINT in line mode. It is a kind of ErrFormCancelled, with
// the same text, so a caller that only knows cancellation treats it as before;
// a form whose Esc has a meaning of its own (the pre-post checklist's "post
// without") tests for it first, so Ctrl-C there still means "stop".
var ErrFormAborted error = abortedError{}

type abortedError struct{}

func (abortedError) Error() string        { return ErrFormCancelled.Error() }
func (abortedError) Is(target error) bool { return target == ErrFormCancelled }

// trackAbort wraps a full-screen form's filter: aborted reports whether the last
// key the form received after filter was Ctrl-C, which is huh's Quit key as well
// as Esc. A Ctrl-C the filter swallows does not count.
func trackAbort(filter func(tea.Model, tea.Msg) tea.Msg) (wrapped func(tea.Model, tea.Msg) tea.Msg, aborted func() bool) {
	var last atomic.Bool
	wrapped = func(m tea.Model, msg tea.Msg) tea.Msg {
		out := filter(m, msg)
		if k, ok := out.(tea.KeyPressMsg); ok {
			last.Store(k.String() == "ctrl+c")
		}
		return out
	}
	return wrapped, last.Load
}

// InterruptedError is returned by a line-mode form that was ended by SIGQUIT,
// SIGTERM or SIGHUP (SIGINT is a cancellation, ErrFormAborted). The terminal
// has been restored when it is returned. The runner prints nothing itself: the
// caller words the message with the name the user typed and ends the process
// with 128 plus the signal number, which is what core run reports for an add-on
// killed by that signal.
type InterruptedError struct{ Signal os.Signal }

func (e *InterruptedError) Error() string { return fmt.Sprintf("interrupted (%s)", e.Signal) }

// IsAccessible reports whether huh will use its line-based mode: it does so
// itself when TERM is dumb.
func IsAccessible() bool { return os.Getenv("TERM") == "dumb" }

// eofReader reports, on hit, that its source reached end of input. In accessible
// mode huh swallows end of input, keeps the default and asks the next field,
// which would register an answer the user never confirmed (and block again on
// the next read of a terminal).
type eofReader struct {
	r    io.Reader
	hit  chan struct{}
	once sync.Once
}

func (e *eofReader) Read(b []byte) (int, error) {
	n, err := e.r.Read(b)
	if err != nil && n == 0 {
		e.once.Do(func() { close(e.hit) })
	}
	return n, err
}

// HoldSuspendKey turns the terminal's suspend character off while a line-mode
// form is open and returns the func that puts it back. It is a variable so host
// tests can observe it; the default does nothing, and suspend_linux.go installs
// the real one on Linux, the only platform the tool supports (other builds exist
// only so host tests compile on the developer's macOS).
var HoldSuspendKey = func(tty *os.File) (restore func(), err error) {
	return func() {}, nil
}

// DiscardTypeAhead throws away the input already queued on tty, before a form
// draws (user decision 2026-11-23, "Ignore typed-ahead Enter"). It is a variable,
// like HoldSuspendKey; the default does nothing and flush_linux.go installs the
// real one on Linux.
var DiscardTypeAhead = func(tty *os.File) error { return nil }

// dropSuspend removes every 0x1a byte (Ctrl-Z) from what it reads. With the
// suspend character off, Ctrl-Z reaches the form as an ordinary byte in the line;
// it is dropped so it changes no answer (the terminal may still echo ^Z). It
// reads again when that left nothing and there was no error, so it never returns
// 0 bytes with a nil error.
type dropSuspend struct{ r io.Reader }

func (d dropSuspend) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return d.r.Read(b)
	}
	for {
		n, err := d.r.Read(b)
		k := 0
		for _, c := range b[:n] {
			if c != 0x1a {
				b[k] = c
				k++
			}
		}
		if k > 0 || err != nil {
			return k, err
		}
	}
}

// formSignals is what can end a line-mode form from outside: Ctrl-C and
// Ctrl-\, which the cooked terminal turns into SIGINT and SIGQUIT for the whole
// foreground job, SIGTERM, and SIGHUP when the terminal hangs up. They are caught,
// never ignored (an ignored disposition survives exec).
var formSignals = []os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}

// NotifyForm starts catching formSignals and returns the channel they arrive on
// and the func that stops the catch. It is a variable so host tests can deliver
// a signal to a form without signalling the test process.
var NotifyForm = func() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, len(formSignals))
	signal.Notify(ch, formSignals...)
	return ch, func() { signal.Stop(ch) }
}

// FormFilter is the Bubble Tea message filter of a full-screen form. Bubble Tea
// runs it on the program's event loop before the model's Update, so a field
// resized from here is never being rendered at the same moment. A window-size
// message calls onResize (when it is not nil) with the new width and is passed
// on unchanged; Ctrl-Z is dropped; every other message is passed on unchanged.
func FormFilter(onResize func(width int)) func(tea.Model, tea.Msg) tea.Msg {
	return func(_ tea.Model, msg tea.Msg) tea.Msg {
		switch m := msg.(type) {
		case tea.WindowSizeMsg:
			if onResize != nil {
				onResize(m.Width)
			}
		case tea.KeyPressMsg:
			// Ignored on purpose (user decision 2026-11-22, UAT G-02-1; D-14 as
			// amended): huh has no suspend handling of its own, and a suspend would
			// stop core run, the add-on and the form together, after which the shell
			// function cannot finish (docs/dev/architecture.md "The picker"). The
			// line-mode forms get the same rule in the line-mode branch of RunFormWith.
			if m.String() == "ctrl+z" {
				return nil
			}
		}
		return msg
	}
}

// RunForm runs f on tty with the multi-select keys of huh (scan, import, the
// trees checklist). Cancelling it (Esc or Ctrl-C in the full-screen form, Ctrl-C
// or Ctrl-D in line mode) returns ErrFormCancelled. onResize, when not nil, is
// called with the terminal width on every window-size message of the full-screen
// form; the line mode does not use it. The input already queued is kept.
func RunForm(tty *os.File, f *huh.Form, onResize func(width int)) error {
	return runBody(tty, f, FormFilter(onResize))
}

// RunFormWith is the runner of the forms that must not act on stale keys: it
// discards the input typed ahead on tty, so a quick Enter typed before the form
// appeared never submits or moves a form the user has not seen (user decision
// 2026-11-23), then runs f with filter in either mode. If the discard fails the
// form is not opened, so nothing is drawn or written (fail closed).
func RunFormWith(tty *os.File, f *huh.Form, filter func(tea.Model, tea.Msg) tea.Msg) error {
	if err := DiscardTypeAhead(tty); err != nil {
		return fmt.Errorf("discard typed-ahead input: %w", err)
	}
	return runBody(tty, f, filter)
}

// runBody runs f on tty: full-screen with filter in front of the form, or huh's
// line mode, which has no keys and does not use filter.
func runBody(tty *os.File, f *huh.Form, filter func(tea.Model, tea.Msg) tea.Msg) error {
	if !IsAccessible() {
		// huh quits on Ctrl-C only; Esc cancels too (D-03).
		km := huh.NewDefaultKeyMap()
		km.Quit = key.NewBinding(key.WithKeys("ctrl+c", "esc"), key.WithHelp("esc", "cancel"))
		filter, aborted := trackAbort(filter)
		// The order matters: huh v2.0.3 Form.WithProgramOptions replaces the whole
		// option list while WithInput and WithOutput append to it, so calling it
		// after them would drop the terminal and run the form on stdin and stdout.
		err := f.WithKeyMap(km).WithProgramOptions(tea.WithFilter(filter)).WithInput(tty).WithOutput(tty).Run()
		if errors.Is(err, huh.ErrUserAborted) {
			if aborted() {
				return ErrFormAborted
			}
			return ErrFormCancelled
		}
		return err
	}

	// Line mode leaves the terminal cooked with ISIG on, so Ctrl-C arrives as
	// SIGINT and Ctrl-Z as the kernel's suspend signal for the whole job (core run
	// and the add-on), after which the shell function cannot finish. Ctrl-Z is
	// ignored on purpose while a form is open (docs/dev/architecture.md "The
	// picker"): the suspend character is switched off and 0x1a is dropped from the
	// lines read. Whatever ends the process then has to put the character back
	// first, which Go's default action for a signal and a panic in another
	// goroutine would not do, hence the catch and the panic forwarding below.
	//
	// The order matters: the catch comes first, so a signal that arrives before it
	// finds the terminal untouched and every later one waits on sigs, and no signal
	// can find the character off with nothing to put it back. The restore is
	// deferred after the catch's stop, so on every return it runs first, while the
	// signals are still caught.
	sigs, stop := NotifyForm()
	defer stop()
	restore, err := HoldSuspendKey(tty)
	if err != nil {
		return err
	}
	restore = sync.OnceFunc(restore)
	defer restore()
	// ended is the way out when a signal arrives: Ctrl-C is a cancellation
	// (ErrFormAborted, a kind of ErrFormCancelled); the rest restore the terminal
	// and are reported to the caller, which ends the process.
	ended := func(sig os.Signal) error {
		if sig != syscall.SIGINT {
			restore()
			return &InterruptedError{Signal: sig}
		}
		return ErrFormAborted
	}
	select {
	case sig := <-sigs: // arrived between the catch and the hold
		return ended(sig)
	default:
	}

	in := &eofReader{r: dropSuspend{tty}, hit: make(chan struct{})}
	done := make(chan error, 1)
	crashed := make(chan string, 1)
	go func() {
		// huh runs every field, its validator and the reads on this goroutine and
		// recovers nothing; a panic here would end the process without running the
		// deferred restore, so it is forwarded to the caller's goroutine.
		defer func() {
			if r := recover(); r != nil {
				crashed <- fmt.Sprintf("%v\n\n%s", r, debug.Stack())
			}
		}()
		done <- f.WithAccessible(true).WithInput(in).WithOutput(tty).Run()
	}()
	select {
	case err := <-done:
		select {
		case <-in.hit: // end of input at the last prompt is a cancellation too
			return ErrFormCancelled
		default:
		}
		if errors.Is(err, huh.ErrUserAborted) {
			return ErrFormCancelled
		}
		return err
	case <-in.hit:
		// The form goroutine stays blocked in its next read; the process is about
		// to exit with the cancellation.
		return ErrFormCancelled
	case sig := <-sigs:
		return ended(sig)
	case p := <-crashed:
		panic(p)
	}
}

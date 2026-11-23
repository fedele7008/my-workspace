package ttyio

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// passwordLocked is a bytes.Buffer safe for the pty reader goroutine and the test.
type passwordLocked struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *passwordLocked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *passwordLocked) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// passwordPty is a pty whose slave end is what openTTY hands to ReadPassword.
type passwordPty struct {
	master, slave *os.File
	out           *passwordLocked
	exits         chan int
}

// passwordNewPty opens a pty, points the openTTY seam at its slave and the
// exitForSignal seam at a recorder, and copies everything the terminal shows
// into out. The test's own slave descriptor stays open for the whole test, so
// the line discipline keeps its settings between opens.
func passwordNewPty(t *testing.T) *passwordPty {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("pty.Open: %v", err)
	}
	p := &passwordPty{master: master, slave: slave, out: &passwordLocked{}, exits: make(chan int, 4)}
	oldOpen, oldExit := openTTY, exitForSignal
	openTTY = func() (*os.File, error) { return os.OpenFile(slave.Name(), os.O_RDWR, 0) }
	exitForSignal = func(code int) { p.exits <- code }
	t.Cleanup(func() {
		openTTY, exitForSignal = oldOpen, oldExit
		_ = master.Close()
		_ = slave.Close()
	})
	go func() { _, _ = io.Copy(p.out, master) }()
	return p
}

func (p *passwordPty) state(t *testing.T) *term.State {
	t.Helper()
	s, err := term.GetState(int(p.slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// waitFor waits until the terminal output contains text.
func (p *passwordPty) waitFor(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(p.out.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("never saw %q on the terminal; output %q", text, p.out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// passwordStart runs ReadPassword in a goroutine; the result arrives on done.
type passwordResult struct {
	line string
	err  error
}

func passwordStart(prompt string) chan passwordResult {
	done := make(chan passwordResult, 1)
	go func() {
		line, err := ReadPassword(prompt)
		done <- passwordResult{line, err}
	}()
	return done
}

func passwordWait(t *testing.T, done chan passwordResult) passwordResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("ReadPassword did not return")
	}
	return passwordResult{}
}

// TestPasswordReadNoEcho (D-10): the typed line comes back without its newline,
// the prompt is drawn on the terminal, and the typed text is never echoed.
func TestPasswordReadNoEcho(t *testing.T) {
	p := passwordNewPty(t)
	baseline := p.state(t)
	done := passwordStart("Bundle password: ")
	p.waitFor(t, "Bundle password: ")
	if _, err := p.master.Write([]byte("correct-horse-battery\r")); err != nil {
		t.Fatal(err)
	}
	r := passwordWait(t, done)
	if r.err != nil || r.line != "correct-horse-battery" {
		t.Fatalf("ReadPassword = %q, %v", r.line, r.err)
	}
	time.Sleep(100 * time.Millisecond)
	if out := p.out.String(); strings.Contains(out, "correct-horse-battery") {
		t.Errorf("the typed line was echoed: %q", out)
	}
	if *p.state(t) != *baseline {
		t.Errorf("terminal settings changed after a normal read")
	}
}

// TestPasswordSIGINTRestores (T-03-16): a SIGINT during the read puts the saved
// settings back at once and ends the process with 128+2; the prompt does not
// leave the terminal without echo.
func TestPasswordSIGINTRestores(t *testing.T) {
	p := passwordNewPty(t)
	baseline := p.state(t)
	done := passwordStart("Bundle password: ")
	p.waitFor(t, "Bundle password: ")
	// Echo is off while the prompt is open.
	deadline := time.Now().Add(5 * time.Second)
	for *p.state(t) == *baseline {
		if time.Now().After(deadline) {
			t.Fatal("the terminal settings never changed while the prompt was open")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	r := passwordWait(t, done)
	if !errors.Is(r.err, errInterrupted) || r.line != "" {
		t.Errorf("ReadPassword = %q, %v; want errInterrupted", r.line, r.err)
	}
	select {
	case code := <-p.exits:
		if code != 130 {
			t.Errorf("exit code = %d, want 130", code)
		}
	default:
		t.Errorf("exitForSignal was not called")
	}
	if *p.state(t) != *baseline {
		t.Errorf("terminal settings not restored after SIGINT")
	}
}

// TestPasswordSIGTSTPIgnored (D-10, Pitfall 10): Ctrl-Z while the prompt is open
// does nothing; the read goes on and still returns the line.
func TestPasswordSIGTSTPIgnored(t *testing.T) {
	p := passwordNewPty(t)
	done := passwordStart("Bundle password: ")
	p.waitFor(t, "Bundle password: ")
	if err := syscall.Kill(os.Getpid(), syscall.SIGTSTP); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("ReadPassword returned after SIGTSTP: %q, %v", r.line, r.err)
	default:
	}
	if _, err := p.master.Write([]byte("correct-horse-battery\r")); err != nil {
		t.Fatal(err)
	}
	if r := passwordWait(t, done); r.err != nil || r.line != "correct-horse-battery" {
		t.Fatalf("ReadPassword = %q, %v", r.line, r.err)
	}
	select {
	case code := <-p.exits:
		t.Errorf("exitForSignal(%d) was called for SIGTSTP", code)
	default:
	}
}

// TestPasswordNoTTY: where /dev/tty cannot be opened the error is ErrNoTTY and
// nothing is read.
func TestPasswordNoTTY(t *testing.T) {
	old := openTTY
	openTTY = func() (*os.File, error) { return nil, ErrNoTTY }
	t.Cleanup(func() { openTTY = old })
	if line, err := ReadPassword("p: "); line != "" || !errors.Is(err, ErrNoTTY) {
		t.Fatalf("ReadPassword = %q, %v; want ErrNoTTY", line, err)
	}
	// A file that is not a terminal is the same refusal.
	openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	if line, err := ReadPassword("p: "); line != "" || !errors.Is(err, ErrNoTTY) {
		t.Fatalf("ReadPassword on /dev/null = %q, %v; want ErrNoTTY", line, err)
	}
}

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
)

// failingTerm is a terminal whose reads fail.
type failingTerm struct{ confirmTerm }

func (f *failingTerm) Read([]byte) (int, error) { return 0, errors.New("read error") }

// TestTypedName (D-13, T-05-03): only the exact name, with nothing but its line
// ending, confirms; the banner goes to the terminal alone; no terminal is told
// apart from a cancel.
func TestTypedName(t *testing.T) {
	const banner = "\n  PRODUCTION  prod-eu\n  Type the cluster name to run it, or press Enter to cancel:\n  > "
	for _, c := range []struct {
		name, keys string
		ok         bool
	}{
		{"exact", "prod-eu\n", true},
		{"exact crlf", "prod-eu\r\n", true},
		{"trailing space", "prod-eu \n", false},
		{"leading space", " prod-eu\n", false},
		{"other case", "PROD-EU\n", false},
		{"prefix", "prod\n", false},
		{"longer", "prod-eu2\n", false},
		{"empty line", "\n", false},
		{"y", "y\n", false},
		{"end of input", "", false},
		{"no newline", "prod-eu", false},
		{"line longer than the cap", strings.Repeat("p", confirmMaxLine+10) + "\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			term := confirmWith(t, c.keys)
			ok, have := TypedName(banner, "prod-eu")
			if ok != c.ok || !have {
				t.Errorf("TypedName(%q) = %v, %v; want %v, true", c.keys, ok, have, c.ok)
			}
			if got := term.out.String(); got != banner {
				t.Errorf("terminal output = %q, want just the banner", got)
			}
			if !term.closed {
				t.Error("the terminal was not closed")
			}
		})
	}

	t.Run("empty want never confirms", func(t *testing.T) {
		confirmWith(t, "\n")
		if ok, have := TypedName(banner, ""); ok || !have {
			t.Errorf("TypedName with an empty want = %v, %v; want false, true", ok, have)
		}
	})

	t.Run("read error", func(t *testing.T) {
		term := &failingTerm{}
		old := confirmTTY
		confirmTTY = func() (io.ReadWriteCloser, error) { return term, nil }
		t.Cleanup(func() { confirmTTY = old })
		fgWith(t, true)
		if ok, have := TypedName(banner, "prod-eu"); ok || !have {
			t.Errorf("TypedName on a read error = %v, %v; want false, true", ok, have)
		}
	})

	t.Run("no terminal", func(t *testing.T) {
		old := confirmTTY
		confirmTTY = func() (io.ReadWriteCloser, error) { return nil, errors.New("no /dev/tty") }
		t.Cleanup(func() { confirmTTY = old })
		if ok, have := TypedName(banner, "prod-eu"); ok || have {
			t.Errorf("TypedName without a terminal = %v, %v; want false, false", ok, have)
		}
	})
}

// plainTerm is a terminal that is not an open file: no descriptor to ask the
// foreground question about.
type plainTerm struct{ confirmTerm }

func (p *plainTerm) SyscallConn() {} // shadows confirmTerm's: not a syscall.Conn

// TestTypedNameForeground (KUBE-07, T-05-52, T-05-54, Pitfall 6): a process
// that is not in the terminal's foreground process group (a background job)
// is told there is no terminal, before the banner is drawn and before a key is
// read, so it is blocked at once instead of being stopped by SIGTTIN; and a
// terminal whose descriptor cannot be asked fails closed the same way.
func TestTypedNameForeground(t *testing.T) {
	const banner = "\n  PRODUCTION  prod-eu\n  > "
	t.Run("background", func(t *testing.T) {
		term := confirmWith(t, "prod-eu\n")
		fgWith(t, false)
		if ok, have := TypedName(banner, "prod-eu"); ok || have {
			t.Errorf("TypedName in the background = %v, %v; want false, false", ok, have)
		}
		if got := term.out.String(); got != "" {
			t.Errorf("the banner was drawn for a background job: %q", got)
		}
		if !term.closed {
			t.Error("the terminal was not closed")
		}
	})
	t.Run("no descriptor", func(t *testing.T) {
		term := &plainTerm{confirmTerm{in: strings.NewReader("prod-eu\n")}}
		old := confirmTTY
		confirmTTY = func() (io.ReadWriteCloser, error) { return term, nil }
		t.Cleanup(func() { confirmTTY = old })
		fgWith(t, true)
		if ok, have := TypedName(banner, "prod-eu"); ok || have {
			t.Errorf("TypedName without a descriptor = %v, %v; want false, false", ok, have)
		}
		if got := term.out.String(); got != "" {
			t.Errorf("the banner was drawn: %q", got)
		}
	})
}

// blockingTerm is a terminal nobody types on: Read waits until Close, as a
// read of a real terminal in Go's poller does.
type blockingTerm struct {
	mu     sync.Mutex
	out    bytes.Buffer
	closed chan struct{}
	once   sync.Once
}

func (b *blockingTerm) Read([]byte) (int, error) { <-b.closed; return 0, os.ErrClosed }
func (b *blockingTerm) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.out.Write(p)
}
func (b *blockingTerm) Close() error                          { b.once.Do(func() { close(b.closed) }); return nil }
func (b *blockingTerm) SyscallConn() (syscall.RawConn, error) { return fakeRawConn{}, nil }
func (b *blockingTerm) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.out.String()
}

// TestTypedNameInterrupt (D-13): Ctrl-C at the question (SIGINT to this
// process) cancels: the blocked read ends, the answer is not ok, a terminal
// was there, and the process is not ended by the signal (so the guard exits 1,
// not 130). The cursor is moved past the echoed ^C.
func TestTypedNameInterrupt(t *testing.T) {
	const banner = "\n  PRODUCTION  prod-eu\n  > "
	term := &blockingTerm{closed: make(chan struct{})}
	old := confirmTTY
	confirmTTY = func() (io.ReadWriteCloser, error) { return term, nil }
	t.Cleanup(func() { confirmTTY = old })
	fgWith(t, true)

	type result struct{ ok, have bool }
	done := make(chan result, 1)
	go func() {
		ok, have := TypedName(banner, "prod-eu")
		done <- result{ok, have}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.HasPrefix(term.String(), banner) {
		if time.Now().After(deadline) {
			t.Fatalf("the banner never appeared; output %q", term.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.ok || !r.have {
			t.Errorf("TypedName after SIGINT = %v, %v; want false, true", r.ok, r.have)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TypedName did not return after SIGINT")
	}
	if got := term.String(); got != banner+"\n" {
		t.Errorf("terminal output = %q, want the banner and one newline", got)
	}
}

// TestTypedNameFlushesTypeAhead (A-WR-03, D-13, D-26): input queued on the
// terminal before the banner (a pasted block, keys typed while kubectl
// started) never answers the confirm: it is flushed once the process is known
// to be in the foreground and before the banner is drawn. A terminal whose
// queue cannot be flushed fails closed like a missing one, with no banner.
func TestTypedNameFlushesTypeAhead(t *testing.T) {
	const banner = "\n  PRODUCTION  prod-eu\n  > "
	t.Run("flushed before the banner", func(t *testing.T) {
		term := confirmWith(t, "prod-eu\n")
		flushes := 0
		flushWith(t, func(uintptr) error {
			flushes++
			if term.out.Len() != 0 {
				t.Errorf("flushed after the banner was drawn: %q", term.out.String())
			}
			return nil
		})
		if ok, have := TypedName(banner, "prod-eu"); !ok || !have {
			t.Errorf("TypedName = %v, %v; want true, true", ok, have)
		}
		if flushes != 1 {
			t.Errorf("flushed %d times, want 1", flushes)
		}
	})
	t.Run("not flushed in the background", func(t *testing.T) {
		confirmWith(t, "prod-eu\n")
		fgWith(t, false)
		flushWith(t, func(uintptr) error {
			t.Error("a background job flushed the terminal (TCFLSH would stop it with SIGTTOU)")
			return nil
		})
		if ok, have := TypedName(banner, "prod-eu"); ok || have {
			t.Errorf("TypedName = %v, %v; want false, false", ok, have)
		}
	})
	t.Run("flush fails", func(t *testing.T) {
		term := confirmWith(t, "prod-eu\n")
		flushWith(t, func(uintptr) error { return errors.New("not a terminal") })
		if ok, have := TypedName(banner, "prod-eu"); ok || have {
			t.Errorf("TypedName = %v, %v; want false, false", ok, have)
		}
		if got := term.out.String(); got != "" {
			t.Errorf("the banner was drawn: %q", got)
		}
		if !term.closed {
			t.Error("the terminal was not closed")
		}
	})
}

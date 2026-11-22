//go:build linux

package repoaddon

import (
	"io"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// ttyTermios reads the settings of the terminal behind f with a TCGETS on f.
func ttyTermios(t *testing.T, f *os.File) unix.Termios {
	t.Helper()
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var tio *unix.Termios
	var ioErr error
	if err := rc.Control(func(fd uintptr) { tio, ioErr = unix.IoctlGetTermios(int(fd), unix.TCGETS) }); err != nil {
		t.Fatal(err)
	}
	if ioErr != nil {
		t.Fatalf("TCGETS: %v", ioErr)
	}
	return *tio
}

// setTermios writes settings to the terminal behind f with TCSETS (no flush).
func setTermios(t *testing.T, f *os.File, tio unix.Termios) {
	t.Helper()
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var ioErr error
	if err := rc.Control(func(fd uintptr) { ioErr = unix.IoctlSetTermios(int(fd), unix.TCSETS, &tio) }); err != nil {
		t.Fatal(err)
	}
	if ioErr != nil {
		t.Fatalf("TCSETS: %v", ioErr)
	}
}

// openPty opens a pty pair, skipping the test when the host cannot provide one.
// Both ends are closed at cleanup.
func openPty(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, s, err := pty.Open()
	if err != nil {
		t.Skipf("pty.Open: %v", err)
	}
	t.Cleanup(func() { _ = m.Close(); _ = s.Close() })
	return m, s
}

// TestDisableSuspendKeyClearsAndRestoresVSUSP: the suspend character of a pty
// slave is switched off while the form holds it, and the returned func puts the
// original byte back.
func TestDisableSuspendKeyClearsAndRestoresVSUSP(t *testing.T) {
	_, slave := openPty(t)
	before := ttyTermios(t, slave)
	if before.Cc[unix.VSUSP] == 0 {
		t.Fatalf("precondition: pty VSUSP is already 0 (%#x); the test cannot show a change", before.Cc[unix.VSUSP])
	}

	restore, err := disableSuspendKey(slave)
	if err != nil {
		t.Fatalf("disableSuspendKey: %v", err)
	}
	if restore == nil {
		t.Fatal("disableSuspendKey returned a nil restore func")
	}
	held := ttyTermios(t, slave)
	if held.Cc[unix.VSUSP] != 0 {
		t.Fatalf("while held, VSUSP = %#x, want 0 (Ctrl-Z would still stop the job)", held.Cc[unix.VSUSP])
	}

	restore()
	after := ttyTermios(t, slave)
	if after.Cc[unix.VSUSP] != before.Cc[unix.VSUSP] {
		t.Fatalf("after restore VSUSP = %#x, want the original %#x", after.Cc[unix.VSUSP], before.Cc[unix.VSUSP])
	}
}

// TestDisableSuspendKeyRestoreTouchesOnlyVSUSP: a setting changed between hold
// and restore (here ECHO and VINTR, changed by someone else) survives the restore.
// The restore must re-read the current settings, not write back a snapshot.
func TestDisableSuspendKeyRestoreTouchesOnlyVSUSP(t *testing.T) {
	_, slave := openPty(t)
	restore, err := disableSuspendKey(slave)
	if err != nil {
		t.Fatalf("disableSuspendKey: %v", err)
	}

	changed := ttyTermios(t, slave)
	changed.Lflag &^= unix.ECHO
	changed.Cc[unix.VINTR] = 0x01 // ^A
	setTermios(t, slave, changed)

	restore()
	got := ttyTermios(t, slave)
	if got.Lflag&unix.ECHO != 0 {
		t.Errorf("restore re-enabled ECHO: it must leave other settings as the caller left them")
	}
	if got.Cc[unix.VINTR] != 0x01 {
		t.Errorf("restore reset VINTR to %#x, want the caller's 0x01", got.Cc[unix.VINTR])
	}
	if got.Cc[unix.VSUSP] == 0 {
		t.Errorf("VSUSP still 0 after restore")
	}
}

// TestDisableSuspendKeyAlreadyDisabled: a suspend character that is already 0
// is left alone: a non-nil no-op restore, nil error, settings unchanged.
func TestDisableSuspendKeyAlreadyDisabled(t *testing.T) {
	_, slave := openPty(t)
	tio := ttyTermios(t, slave)
	tio.Cc[unix.VSUSP] = 0
	setTermios(t, slave, tio)
	before := ttyTermios(t, slave)

	restore, err := disableSuspendKey(slave)
	if err != nil {
		t.Fatalf("disableSuspendKey: %v", err)
	}
	if restore == nil {
		t.Fatal("nil restore func")
	}
	restore()
	if after := ttyTermios(t, slave); after != before {
		t.Fatalf("settings changed although VSUSP was already 0:\n got  %+v\n want %+v", after, before)
	}
}

// TestDisableSuspendKeyNotATerminal: a regular file and a pipe are not
// terminals. The call must not panic, must return a usable func and nil error,
// and must not change the file.
func TestDisableSuspendKeyNotATerminal(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "notatty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("data"); err != nil {
		t.Fatal(err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	for name, file := range map[string]*os.File{"regular file": f, "pipe": pr} {
		restore, err := disableSuspendKey(file)
		if err != nil {
			t.Errorf("%s: err = %v, want nil", name, err)
		}
		if restore == nil {
			t.Fatalf("%s: nil restore func", name)
		}
		restore()
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	if err != nil || string(b) != "data" {
		t.Fatalf("regular file changed: %q, %v", b, err)
	}
}

// TestDisableSuspendKeyKeepsTypeAhead: input typed before the call is still
// readable afterwards (TCSETS applies at once and keeps pending input; TCSETSF
// would flush it, and a flushed Enter would be lost from a line-mode form).
func TestDisableSuspendKeyKeepsTypeAhead(t *testing.T) {
	master, slave := openPty(t)
	if _, err := master.WriteString("abc\n"); err != nil {
		t.Fatal(err)
	}
	// Wait until the line discipline has queued the bytes (FIONREAD on the slave),
	// so the call really runs with type-ahead pending: a call that ran first
	// would pass trivially.
	queued(t, slave, 4)

	restore, err := disableSuspendKey(slave)
	if err != nil {
		t.Fatalf("disableSuspendKey: %v", err)
	}
	defer restore()

	type result struct {
		b   []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		buf := make([]byte, 4)
		n, err := io.ReadFull(slave, buf)
		ch <- result{buf[:n], err}
	}()
	select {
	case r := <-ch:
		if r.err != nil || string(r.b) != "abc\n" {
			t.Fatalf("type-ahead after the call = %q (%v), want \"abc\\n\"", r.b, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("type-ahead was lost: nothing readable from the slave after the call")
	}
}

// queued waits until at least n bytes are readable from the terminal behind f
// (FIONREAD), failing the test after a deadline.
func queued(t *testing.T, f *os.File, n int) {
	t.Helper()
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var k int
		var ioErr error
		if err := rc.Control(func(fd uintptr) { k, ioErr = unix.IoctlGetInt(int(fd), unix.TIOCINQ) }); err != nil {
			t.Fatal(err)
		}
		if ioErr != nil {
			t.Fatalf("FIONREAD: %v", ioErr)
		}
		if k >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d bytes queued on the slave", k, n)
		}
		runtime.Gosched()
	}
}

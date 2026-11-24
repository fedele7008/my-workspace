//go:build linux

package picker

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"my-workspace/pkg/addonsdk"
)

// masterIsRaw reports whether the pty behind master is out of canonical mode (a
// TCGETS on the master end reports the slave's line discipline).
func masterIsRaw(t *testing.T, master *os.File) bool {
	t.Helper()
	rc, err := master.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var tio *unix.Termios
	var ioErr error
	if err := rc.Control(func(fd uintptr) { tio, ioErr = unix.IoctlGetTermios(int(fd), unix.TCGETS) }); err != nil {
		t.Fatal(err)
	}
	if ioErr != nil {
		t.Fatalf("TCGETS on the pty: %v", ioErr)
	}
	return tio.Lflag&unix.ICANON == 0
}

// TestRunWithEndsOnHangup: G-02-6 cause 3 on a real terminal. Closing the pty
// master hangs the slave up (tty_vhangup), and RunWith must end with an error,
// never with a choice or a cancel, instead of waiting for keys that cannot come.
// A woken read gets either zero bytes (mapped to errHungUp) or EIO
// (TTY_OTHER_CLOSED), and both are a correct end, so this test is not
// mutation-checked: TestRunWithEndsOnZeroByteRead is.
func TestRunWithEndsOnHangup(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("pty.Open: %v", err)
	}
	// pty.Open leaves master in blocking mode, where a Read blocked in the kernel
	// keeps the file open and Close would not hang the terminal up. Work on a
	// non-blocking duplicate, which Go's poller owns, so that Close wakes the
	// reader and really closes the descriptor.
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	_ = master.Close()
	master = os.NewFile(uintptr(fd), "ptmx")
	t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var drawn []byte
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			if n > 0 {
				mu.Lock()
				drawn = append(drawn, b[:n]...)
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	seen := func(text string) bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(string(drawn), text)
	}

	type result struct {
		id  string
		err error
	}
	res := make(chan result, 1)
	go func() {
		id, err := RunWith(hangupRequest(), slave, []string{"TERM=xterm-256color"}, DefaultOptions())
		res <- result{id, err}
	}()

	wait := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("the picker never %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	wait("switched the terminal to raw mode", func() bool { return masterIsRaw(t, master) })
	wait("drew the list", func() bool { return seen("beta") })

	_ = master.Close()

	select {
	case r := <-res:
		if r.err == nil {
			t.Fatalf("RunWith = %q, nil, want an error: the terminal hung up", r.id)
		}
		if errors.Is(r.err, addonsdk.ErrCancelled) {
			t.Errorf("RunWith error %v is a cancel: a hang-up is nobody's choice", r.err)
		}
		if r.id != "" {
			t.Errorf("RunWith id = %q, want empty: a hang-up never selects", r.id)
		}
		if errors.Is(r.err, errHungUp) {
			t.Logf("the hang-up was a zero-byte read: %v", r.err)
		} else {
			t.Logf("the hang-up raced into another read error (EIO): %v", r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunWith did not end after the terminal hung up")
	}
}

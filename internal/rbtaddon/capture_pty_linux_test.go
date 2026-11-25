//go:build linux

package rbtaddon

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// userTerm is a pty pair standing in for the user's terminal: the slave is what
// the add-on's stdout (and, unless a test says otherwise, stderr) is, and a
// goroutine collects everything written to it from the master.
type userTerm struct {
	t      *testing.T
	master *os.File
	slave  *os.File
	mu     sync.Mutex
	buf    bytes.Buffer
}

// newUserTerm opens the pair (a failure fails the test: the lane image build must
// exercise this path, so it is never skipped) and points childStdout and os.Stderr
// at the slave until the test ends.
func newUserTerm(t *testing.T) *userTerm {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	if master, err = nonBlockingDup(master); err != nil {
		slave.Close()
		t.Fatal(err)
	}
	u := &userTerm{t: t, master: master, slave: slave}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			if n > 0 {
				u.mu.Lock()
				u.buf.Write(b[:n])
				u.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	oldOut, oldErr := childStdout, os.Stderr
	childStdout, os.Stderr = slave, slave
	t.Cleanup(func() {
		childStdout, os.Stderr = oldOut, oldErr
		_ = master.Close()
		_ = slave.Close()
	})
	return u
}

// screen is what reached the terminal so far, with the CR bytes removed (a
// terminal shows CR LF and CR CR LF alike).
func (u *userTerm) screen() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return strings.ReplaceAll(u.buf.String(), "\r", "")
}

// waitScreen waits until the screen has want in it (or has had enough time) and
// returns the screen.
func (u *userTerm) waitScreen(want string) string {
	u.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(u.screen(), want) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	return u.screen()
}

// waitLen waits until the screen is n bytes long (or has had enough time).
func (u *userTerm) waitLen(n int) string {
	u.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for len(u.screen()) < n && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	return u.screen()
}

// termios reads the settings of the terminal (a TCGETS on the master end reports
// the slave's line discipline).
func (u *userTerm) termios() unix.Termios {
	u.t.Helper()
	rc, err := u.master.SyscallConn()
	if err != nil {
		u.t.Fatal(err)
	}
	var tio *unix.Termios
	var ioErr error
	if err := rc.Control(func(fd uintptr) { tio, ioErr = unix.IoctlGetTermios(int(fd), unix.TCGETS) }); err != nil {
		u.t.Fatal(err)
	}
	if ioErr != nil {
		u.t.Fatalf("TCGETS on the pty: %v", ioErr)
	}
	return *tio
}

// setSize sets the terminal's window size.
func (u *userTerm) setSize(rows, cols uint16) {
	u.t.Helper()
	rc, err := u.master.SyscallConn()
	if err != nil {
		u.t.Fatal(err)
	}
	var ioErr error
	if err := rc.Control(func(fd uintptr) {
		ioErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
	}); err != nil {
		u.t.Fatal(err)
	}
	if ioErr != nil {
		u.t.Fatalf("TIOCSWINSZ: %v", ioErr)
	}
}

// statFields are the fields of /proc/<pid>/stat after the command name: state,
// ppid, pgrp, session, tty_nr, ...
func statFields(t *testing.T, stat string) []string {
	t.Helper()
	i := strings.LastIndex(stat, ") ")
	if i < 0 {
		t.Fatalf("no command name in %q", stat)
	}
	return strings.Fields(stat[i+2:])
}

// TestRunChildPTY (D-29, F-01, SHELL-06): with the add-on's stdout a terminal, rbt
// writes to a pseudo-terminal the add-on reads and copies on, and everything the
// user relies on stays as it is without the add-on. Linux only; it runs in every
// lane image build.
func TestRunChildPTY(t *testing.T) {
	run := func(t *testing.T, body string) (code int, tail []byte) {
		t.Helper()
		code, tail, err := runChild(script(t, body), []string{"rbt", "post"}, os.Environ(), true)
		if err != nil {
			t.Fatal(err)
		}
		return code, tail
	}

	t.Run("stdout and stderr are terminals and the writes keep their order", func(t *testing.T) {
		u := newUserTerm(t)
		code, tail := run(t, `[ -t 1 ] && [ -t 2 ] && echo both-tty
printf '\n==> HTTP Authentication Required\n'
printf 'Username: dev\n' >&2
printf 'Review request #7 posted.\n\nhttps://rb.test/r/7/\n'`)
		if code != 0 {
			t.Fatalf("code = %d", code)
		}
		want := "both-tty\n\n==> HTTP Authentication Required\nUsername: dev\nReview request #7 posted.\n\nhttps://rb.test/r/7/\n"
		if got := u.waitScreen("r/7/\n"); got != want {
			t.Errorf("the terminal got %q, want %q", got, want)
		}
		id, url, _, ok := parsePosted(tail)
		if !ok || id != 7 || url != "https://rb.test/r/7/" {
			t.Errorf("parsePosted = (%d, %q, %v) on the tail %q, want (7, https://rb.test/r/7/, true)", id, url, ok, tail)
		}
		if !bytes.Contains(tail, []byte("posted.\r\n")) {
			t.Errorf("the tail %q has no CR LF line ends: rbt did not write to a terminal", tail)
		}
	})

	t.Run("a stderr that is a file stays rbt's own", func(t *testing.T) {
		u := newUserTerm(t)
		errPath := filepath.Join(t.TempDir(), "err.txt")
		errFile, err := os.Create(errPath)
		if err != nil {
			t.Fatal(err)
		}
		defer errFile.Close()
		os.Stderr = errFile // newUserTerm restores it
		code, tail := run(t, `[ -t 1 ] && echo out-tty
[ -t 2 ] && echo err-tty
echo to-stderr >&2
echo to-stdout`)
		if code != 0 {
			t.Fatalf("code = %d", code)
		}
		if got, want := u.waitScreen("to-stdout\n"), "out-tty\nto-stdout\n"; got != want {
			t.Errorf("the terminal got %q, want %q", got, want)
		}
		if b, _ := os.ReadFile(errPath); string(b) != "to-stderr\n" {
			t.Errorf("the stderr file holds %q, want exactly rbt's stderr", b)
		}
		if bytes.Contains(tail, []byte("to-stderr")) {
			t.Errorf("rbt's stderr reached the tail: %q", tail)
		}
	})

	t.Run("200 KiB arrive whole and the tail is the last 64 KiB", func(t *testing.T) {
		u := newUserTerm(t)
		code, tail := run(t, `awk 'BEGIN { for (i = 0; i < 25600; i++) printf "line%06d\n", i }'`)
		if code != 0 {
			t.Fatalf("code = %d", code)
		}
		if got := u.waitLen(25600 * 11); len(got) != 25600*11 {
			t.Errorf("the terminal got %d bytes (CR removed), want %d", len(got), 25600*11)
		}
		if len(tail) != tailKeep {
			t.Fatalf("tail is %d bytes, want %d", len(tail), tailKeep)
		}
		if !bytes.HasSuffix(tail, []byte("line025599\r\n")) {
			t.Errorf("the tail ends with %q, want the last line plus CR LF", tail[len(tail)-14:])
		}
	})

	t.Run("the status is rbt's", func(t *testing.T) {
		newUserTerm(t)
		if code, _ := run(t, `exit 3`); code != 3 {
			t.Errorf("exit 3 gave %d", code)
		}
		if code, _ := run(t, `kill -TERM $$`); code != 143 {
			t.Errorf("a SIGTERM death gave %d, want 143", code)
		}
	})

	t.Run("rbt stays in the add-on's session and controlling terminal", func(t *testing.T) {
		u := newUserTerm(t)
		mine, err := os.ReadFile("/proc/self/stat")
		if err != nil {
			t.Fatal(err)
		}
		f := statFields(t, string(mine))
		code, _ := run(t, `set -- $(sed 's/^.*) //' /proc/$$/stat)
echo "session $4 tty $5"`)
		if code != 0 {
			t.Fatalf("code = %d", code)
		}
		want := "session " + f[3] + " tty " + f[4] + "\n"
		if got := u.waitScreen("tty "); got != want {
			t.Errorf("rbt's session and tty_nr are %q, the add-on's are %q: rbt must not get a new session or controlling terminal", got, want)
		}
	})

	t.Run("the user's terminal settings are unchanged", func(t *testing.T) {
		u := newUserTerm(t)
		before := u.termios()
		if code, _ := run(t, `echo hello`); code != 0 {
			t.Fatalf("code = %d", code)
		}
		u.waitScreen("hello\n")
		if after := u.termios(); after != before {
			t.Errorf("termios changed:\n before %+v\n after  %+v", before, after)
		}
	})

	t.Run("rbt sees the window size and a resize reaches it", func(t *testing.T) {
		u := newUserTerm(t)
		u.setSize(30, 100)
		done := make(chan struct{})
		go func() {
			defer close(done)
			run(t, `exec 3>&1
echo "size $(stty size <&3)"
i=0
while [ $i -lt 50 ]; do
	s=$(stty size <&3)
	[ "$s" != "30 100" ] && break
	sleep 0.1
	i=$((i + 1))
done
echo "size $(stty size <&3)"`)
		}()
		if got := u.waitScreen("size 30 100\n"); !strings.Contains(got, "size 30 100\n") {
			t.Fatalf("rbt did not see 30 100: %q", got)
		}
		u.setSize(50, 120)
		_ = syscall.Kill(os.Getpid(), syscall.SIGWINCH)
		if got := u.waitScreen("size 50 120\n"); !strings.Contains(got, "size 50 120\n") {
			t.Errorf("after the resize rbt did not see 50 120: %q", got)
		}
		<-done
	})

	t.Run("a process rbt leaves behind cannot hold the call", func(t *testing.T) {
		u := newUserTerm(t)
		start := time.Now()
		code, tail := run(t, `sleep 5 &
echo done`)
		if d := time.Since(start); d > pipeGrace+3*time.Second {
			t.Errorf("the call took %v, want at most the grace period plus 3s", d)
		}
		if code != 0 {
			t.Errorf("code = %d", code)
		}
		if !bytes.Contains(tail, []byte("done")) {
			t.Errorf("the tail %q lacks what rbt wrote before exiting", tail)
		}
		u.waitScreen("done\n")
	})

	t.Run("no pty means the pipe", func(t *testing.T) {
		u := newUserTerm(t)
		old := openRbtPTY
		openRbtPTY = func(io.Writer, io.Writer) (*rbtPTY, error) { return nil, errors.New("no pty") }
		t.Cleanup(func() { openRbtPTY = old })
		code, tail := run(t, `if [ -t 1 ]; then echo tty; else echo not-tty; fi`)
		if code != 0 {
			t.Fatalf("code = %d", code)
		}
		if string(tail) != "not-tty\n" {
			t.Errorf("tail = %q, want %q", tail, "not-tty\n")
		}
		if got := u.waitScreen("not-tty\n"); got != "not-tty\n" {
			t.Errorf("the terminal got %q", got)
		}
	})
}

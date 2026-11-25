//go:build linux

package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

func init() { openRbtPTY = openLinuxRbtPTY }

// errNotTerminal says the add-on's stdout is not a terminal: rbt keeps a pipe.
var errNotTerminal = errors.New("stdout is not a terminal")

// openLinuxRbtPTY opens the pseudo-terminal for rbt's output when stdout is a
// terminal (see capture.go for why). The pseudo-terminal gets the size of the
// user's terminal; its line discipline stays the kernel default and the user's
// terminal is never touched. rbt itself is started by runChild as an ordinary
// child, never through pty.Start (which would make the pty its controlling
// terminal in a new session): rbt keeps the user's terminal for its stdin and
// /dev/tty, so Ctrl-C and getpass reach it directly (SHELL-06).
//
// Every ioctl on the user's terminal and on the master goes through
// RawConn.Control, never behind File.Fd(), which would switch the file to blocking
// mode (the same rule as formrun's suspend key).
func openLinuxRbtPTY(stdout, stderr io.Writer) (*rbtPTY, error) {
	out, ok := stdout.(*os.File)
	if !ok {
		return nil, errNotTerminal
	}
	if !isTerminal(out) {
		return nil, errNotTerminal
	}
	master, slave, err := pty.Open()
	if err != nil {
		return nil, err
	}
	// pty.Open's own ioctls leave master in blocking mode, where a Read blocked in
	// the kernel keeps the file open and Close cannot end it: a process rbt left
	// behind that holds the pty would hang the wait for the reader. Work on a
	// non-blocking duplicate, which Go's poller owns, so that Close wakes the reader.
	master, err = nonBlockingDup(master)
	if err != nil {
		slave.Close()
		return nil, err
	}
	copySize := func() { _ = copyWinsize(out, master) } // a sizing failure is not fatal
	copySize()

	withStderr := false
	if errf, ok := stderr.(*os.File); ok && isTerminal(errf) {
		same, serr := sameCharDevice(out, errf)
		withStderr = serr == nil && same
	}
	return &rbtPTY{master: master, slave: slave, withStderr: withStderr, resize: copySize}, nil
}

// nonBlockingDup returns a non-blocking duplicate of f owned by Go's poller and
// closes f. On an error f is closed too.
func nonBlockingDup(f *os.File) (*os.File, error) {
	rc, err := f.SyscallConn()
	if err != nil {
		f.Close()
		return nil, err
	}
	var fd int
	var dupErr error
	if err := rc.Control(func(n uintptr) { fd, dupErr = unix.FcntlInt(n, unix.F_DUPFD_CLOEXEC, 0) }); err != nil {
		f.Close()
		return nil, err
	}
	f.Close()
	if dupErr != nil {
		return nil, dupErr
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "ptmx"), nil
}

// isTerminal reports whether TCGETS succeeds on f.
func isTerminal(f *os.File) bool {
	rc, err := f.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	if err := rc.Control(func(fd uintptr) {
		_, ierr := unix.IoctlGetTermios(int(fd), unix.TCGETS)
		ok = ierr == nil
	}); err != nil {
		return false
	}
	return ok
}

// sameCharDevice reports whether a and b are the very same character device (a
// terminal that is stdout and stderr both has one device number), which is what
// lets rbt's stderr join the pty without any byte changing destination.
func sameCharDevice(a, b *os.File) (bool, error) {
	statOf := func(f *os.File) (unix.Stat_t, error) {
		var st unix.Stat_t
		rc, err := f.SyscallConn()
		if err != nil {
			return st, err
		}
		var ferr error
		if err := rc.Control(func(fd uintptr) { ferr = unix.Fstat(int(fd), &st) }); err != nil {
			return st, err
		}
		return st, ferr
	}
	sa, err := statOf(a)
	if err != nil {
		return false, err
	}
	sb, err := statOf(b)
	if err != nil {
		return false, err
	}
	if sa.Mode&unix.S_IFMT != unix.S_IFCHR || sb.Mode&unix.S_IFMT != unix.S_IFCHR {
		return false, nil
	}
	return sa.Rdev == sb.Rdev, nil
}

// copyWinsize sets the window size of the terminal behind dst to that of the
// terminal behind src.
func copyWinsize(src, dst *os.File) error {
	srcRC, err := src.SyscallConn()
	if err != nil {
		return err
	}
	var ws *unix.Winsize
	var getErr error
	if err := srcRC.Control(func(fd uintptr) { ws, getErr = unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ) }); err != nil {
		return err
	}
	if getErr != nil {
		return fmt.Errorf("read the window size: %w", getErr)
	}
	dstRC, err := dst.SyscallConn()
	if err != nil {
		return err
	}
	var setErr error
	if err := dstRC.Control(func(fd uintptr) { setErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, ws) }); err != nil {
		return err
	}
	return setErr
}

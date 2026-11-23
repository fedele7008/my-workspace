//go:build linux

package picker

import (
	"os"
	"sync"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func init() { rawPending = linuxRawPending }

// linuxRawPending switches tty to raw mode itself and then counts the bytes
// queued in the input buffer (TIOCINQ). It runs before Bubble Tea starts, so
// Bubble Tea saves our raw state and restores to it, and our restore puts the
// original mode back last. MakeRaw applies with TCSETS, which keeps queued
// input, and in non-canonical mode TIOCINQ counts every queued byte, including
// those received while the terminal was still canonical (RESEARCH A1).
//
// A TIOCINQ failure is not an error: pending is 0 and every LF is Ctrl-J.
// Every ioctl runs inside RawConn.Control, not behind tty.Fd(), which would
// switch the file to blocking mode.
func linuxRawPending(tty *os.File) (func(), int, error) {
	noop := func() {}
	rc, err := tty.SyscallConn()
	if err != nil {
		return noop, 0, err
	}
	var (
		state   *term.State
		pending int
		rawErr  error
	)
	if err := rc.Control(func(fd uintptr) {
		state, rawErr = term.MakeRaw(int(fd))
		if rawErr != nil {
			return
		}
		if n, err := unix.IoctlGetInt(int(fd), unix.TIOCINQ); err == nil && n > 0 {
			pending = n
		}
	}); err != nil {
		return noop, 0, err
	}
	if rawErr != nil {
		return noop, 0, rawErr
	}
	return sync.OnceFunc(func() {
		_ = rc.Control(func(fd uintptr) { _ = term.Restore(int(fd), state) })
	}), pending, nil
}

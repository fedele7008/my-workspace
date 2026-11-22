//go:build linux

package repoaddon

import (
	"os"

	"golang.org/x/sys/unix"
)

func init() { holdSuspendKey = disableSuspendKey }

// disableSuspendKey switches the suspend character (VSUSP) of the terminal tty
// off, so Ctrl-Z reaches a line-mode form as an ordinary byte instead of the
// kernel stopping the job, and returns the func that puts the saved character
// back. Setting it to 0 is _POSIX_VDISABLE on Linux, which the line discipline
// treats as "no suspend character", what `stty susp undef` sets. A file that is
// not a terminal has no key that can become a stop signal: nothing is changed.
//
// Every ioctl runs inside RawConn.Control, not behind tty.Fd(), which would switch
// the file to blocking mode.
func disableSuspendKey(tty *os.File) (func(), error) {
	noop := func() {}
	rc, err := tty.SyscallConn()
	if err != nil {
		return noop, err
	}
	var saved uint8
	var changed bool
	var setErr error
	if err := rc.Control(func(fd uintptr) {
		t, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
		if err != nil { // not a terminal
			return
		}
		saved = t.Cc[unix.VSUSP]
		if saved == 0 {
			return
		}
		t.Cc[unix.VSUSP] = 0
		// TCSETS applies at once and keeps pending input (TCSETSF would discard
		// type-ahead).
		if setErr = unix.IoctlSetTermios(int(fd), unix.TCSETS, t); setErr == nil {
			changed = true
		}
	}); err != nil {
		return noop, err
	}
	if setErr != nil {
		return noop, setErr
	}
	if !changed {
		return noop, nil
	}
	// Restore re-reads the current settings and puts back only the saved suspend
	// character, so nothing else is overwritten. It is best effort: after a hangup
	// the ioctl fails, and the terminal with its settings is gone.
	return func() {
		_ = rc.Control(func(fd uintptr) {
			t, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
			if err != nil {
				return
			}
			t.Cc[unix.VSUSP] = saved
			_ = unix.IoctlSetTermios(int(fd), unix.TCSETS, t)
		})
	}, nil
}

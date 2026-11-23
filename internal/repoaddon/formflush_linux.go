//go:build linux

package repoaddon

import (
	"os"

	"golang.org/x/sys/unix"
)

func init() { discardTypeAhead = flushTypeAhead }

// flushTypeAhead throws away the input already queued on the terminal tty, so a
// key typed before a profile form appeared (the Enter of a quick `repo add⏎⏎`)
// never reaches a form the user has not seen (user decision 2026-11-23, "Ignore
// typed-ahead Enter"). It is TCFLSH with TCIFLUSH: only input is discarded, never
// pending output, and no terminal setting changes.
//
// Only the foreground job reads the terminal. A file that is not a terminal has
// nothing queued (TCGETS fails), and a terminal whose foreground process group is
// not ours (TIOCGPGRP) is left alone: a TCFLSH from a background job would stop
// it with SIGTTOU, and a pty pair a host test opened with O_NOCTTY is never the
// controlling terminal of the test process. core run makes the add-on the
// foreground job of the user's terminal, so the real use is always flushed.
//
// Every ioctl runs inside RawConn.Control, not behind tty.Fd(), which would
// switch the file to blocking mode.
func flushTypeAhead(tty *os.File) error {
	rc, err := tty.SyscallConn()
	if err != nil {
		return err
	}
	var flushErr error
	if err := rc.Control(func(fd uintptr) {
		if _, err := unix.IoctlGetTermios(int(fd), unix.TCGETS); err != nil {
			return // not a terminal: nothing is queued
		}
		pgrp, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
		if err != nil || pgrp != unix.Getpgrp() {
			return // not the terminal of this job: not ours to flush
		}
		flushErr = unix.IoctlSetInt(int(fd), unix.TCFLSH, unix.TCIFLUSH)
	}); err != nil {
		return err
	}
	return flushErr
}

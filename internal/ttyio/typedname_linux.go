//go:build linux

package ttyio

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// foregroundGroup reports whether the terminal open on fd has this process's
// group as its foreground process group (tcgetpgrp equals getpgrp). An error,
// such as fd not being a terminal, is false.
func foregroundGroup(fd uintptr) bool {
	pgrp, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP)
	return err == nil && pgrp == syscall.Getpgrp()
}

// discardTypeAhead throws away the input already queued on the terminal open
// on fd: TCFLSH with TCIFLUSH, so pending output and the terminal settings are
// left alone (the same flush formrun uses before a form). The caller has
// checked that this process is the terminal's foreground job; an error (fd is
// not a terminal) fails the confirm closed.
func discardTypeAhead(fd uintptr) error {
	return unix.IoctlSetInt(int(fd), unix.TCFLSH, unix.TCIFLUSH)
}

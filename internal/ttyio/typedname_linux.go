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

//go:build linux

package cli

import (
	"os/exec"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// termState is a snapshot of the settings of the controlling terminal, taken
// before core run starts its add-on, so that core can put them back when the
// add-on ends without having cleaned up after itself (WR-02: SIGKILL, from core
// at the kill grace or from anywhere else, skips the add-on's own restore of the
// suspend key or of raw mode, and the shell, readline in particular, would take
// the modified state as its baseline). A nil *termState is valid and does
// nothing: there is no controlling terminal, or it is not ours to touch.
type termState struct {
	fd    int
	saved *unix.Termios
}

// snapshotTerminal opens /dev/tty and records its settings. It returns nil, and
// nothing stays open, when the process has no controlling terminal (tests, cron,
// a pipeline without a session), when the terminal cannot be read, or when this
// process is not in its foreground process group: changing the settings from a
// background group would stop the process with SIGTTOU. The descriptor is
// non-blocking (opening /dev/tty never waits for carrier) and close-on-exec, so
// the add-on never inherits it.
func snapshotTerminal() *termState {
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	if !inForeground(fd) {
		_ = unix.Close(fd)
		return nil
	}
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		_ = unix.Close(fd)
		return nil
	}
	return &termState{fd: fd, saved: t}
}

// inForeground reports whether this process's group is the foreground group of
// the terminal behind fd.
func inForeground(fd int) bool {
	pgrp, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return err == nil && pgrp == unix.Getpgrp()
}

// restore puts the snapshot back at once (TCSETS neither waits for output to
// drain nor discards type-ahead, so it cannot block). It is best effort: after a
// hangup the ioctl fails and the terminal with its settings is gone, and a core
// that has been moved out of the foreground group leaves the terminal alone.
func (s *termState) restore() {
	if s == nil || !inForeground(s.fd) {
		return
	}
	_ = unix.IoctlSetTermios(s.fd, unix.TCSETS, s.saved)
}

// close releases the descriptor.
func (s *termState) close() {
	if s != nil {
		_ = unix.Close(s.fd)
	}
}

// handOff prepares child, an `__import` add-on, to lead a process group of its
// own (D-02 as amended 2026-11-22). When core has a terminal (a non-nil
// snapshot, which means core is in its foreground group) the child's new group is
// also made the terminal's foreground group at exec, through Foreground and Ctty,
// so the add-on can read and write the terminal and the terminal's Ctrl-C reaches
// it and everything it started rather than core. The suspend character is cleared
// first (D-28): a Ctrl-Z would stop the add-on's group, which holds the terminal
// away from the shell, and a stopped group is never woken by anything core does.
// The saved snapshot keeps the original, so restore puts the character back.
// Without a terminal it is Setpgid only. A nil *termState is valid.
func (s *termState) handOff(child *exec.Cmd) {
	if s == nil {
		child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return
	}
	t := *s.saved
	t.Cc[unix.VSUSP] = 0
	_ = unix.IoctlSetTermios(s.fd, unix.TCSETS, &t)
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Foreground: true, Ctty: s.fd}
}

// reclaim makes core's own process group the terminal's foreground group again
// after an add-on that handOff gave it to has ended, and reports whether it is.
// Taking the terminal back from a background group raises SIGTTOU, so the signal
// is ignored for the length of the call only. With no terminal there is nothing
// to take back and it reports true.
func (s *termState) reclaim() bool {
	if s == nil {
		return true
	}
	signal.Ignore(syscall.SIGTTOU)
	_ = unix.IoctlSetPointerInt(s.fd, unix.TIOCSPGRP, unix.Getpgrp())
	signal.Reset(syscall.SIGTTOU)
	return inForeground(s.fd)
}

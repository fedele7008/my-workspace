package ttyio

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
)

// fgCheck reports whether this process is in the foreground process group of
// the terminal open on fd. It is foregroundGroup, which only Linux implements;
// on any other system it is false, so the confirm fails closed there. Tests
// replace it.
var fgCheck = foregroundGroup

// flushInput discards the input already queued on the terminal open on fd
// (discardTypeAhead: TCFLSH with TCIFLUSH, Linux only; elsewhere an error, so
// the confirm fails closed). Tests replace it.
var flushInput = discardTypeAhead

// TypedName writes banner on the controlling terminal and reads one line from
// it. ok is true only when the line, minus its trailing CR and LF, is exactly
// want: a different name, a trailing space, another case, an empty line (Enter),
// Ctrl-C, end of input and a read error are all not ok, and so is an empty want.
// haveTTY is false when there is no terminal to ask on, when this process is not
// in the terminal's foreground process group (a background job: reading would
// stop it with SIGTTIN, Pitfall 6) or when the banner cannot be written, so the
// caller can tell "the user cancelled" from "nobody was asked"; the kube guard
// blocks in both cases (D-13, KUBE-07). Nothing is drawn for a background job.
//
// Input already queued on the terminal (a pasted block, keys typed while the
// command started) is discarded before the banner is drawn (A-WR-03), so only
// a line typed after the user saw the banner can answer; a terminal whose
// queue cannot be flushed counts as no terminal.
//
// banner ends with the question. It goes to /dev/tty, not stderr, so a
// 2>/dev/null redirect cannot hide what the user is confirming (D-26), and the
// answer is read from /dev/tty alone: stdin may be kubectl's input (apply -f -)
// and a pipe there can never answer. The line is read in the terminal's normal
// line mode, never raw mode, as Confirm does.
//
// Ctrl-C is a cancel, not the end of the process: SIGINT is caught for the
// duration of the read, and on it the terminal gets a newline (after the echoed
// ^C) and is closed, which ends the blocked read (the file is in Go's poller,
// which is why its descriptor is only ever reached through SyscallConn: Fd would
// make it blocking). The caller then exits 1, not 130. The default handling of
// SIGINT is back once TypedName returns.
func TypedName(banner, want string) (ok, haveTTY bool) {
	tty, err := confirmTTY()
	if err != nil {
		return false, false
	}
	defer tty.Close()
	if !inForeground(tty) || !onDescriptor(tty, flushInput) {
		// A background job is never flushed (TCFLSH would stop it with
		// SIGTTOU): it is told there is no terminal before that.
		return false, false
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	defer signal.Stop(sigs)
	if _, err := io.WriteString(tty, banner); err != nil {
		return false, false
	}

	var interrupted atomic.Bool
	done := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-sigs:
			interrupted.Store(true)
			_, _ = io.WriteString(tty, "\n")
			_ = tty.Close()
		case <-done:
		}
	}()
	line, err := bufio.NewReaderSize(tty, confirmMaxLine).ReadSlice('\n')
	close(done)
	<-watched
	if err != nil || interrupted.Load() {
		return false, true
	}
	got := strings.TrimRight(string(line), "\r\n")
	return want != "" && got == want, true
}

// inForeground asks fgCheck about the terminal's descriptor. A terminal that
// is not an open file has no descriptor to ask about and is not foreground.
func inForeground(tty io.ReadWriteCloser) bool {
	return onDescriptor(tty, func(fd uintptr) error {
		if !fgCheck(fd) {
			return errNotForeground
		}
		return nil
	})
}

// errNotForeground is inForeground's answer for a background job.
var errNotForeground = errors.New("not the terminal's foreground process group")

// onDescriptor runs f on the terminal's descriptor through RawConn.Control
// (never Fd, which would make the file blocking) and reports whether it
// succeeded. A terminal that is not an open file has no descriptor: false.
func onDescriptor(tty io.ReadWriteCloser, f func(fd uintptr) error) bool {
	sc, ok := tty.(syscall.Conn)
	if !ok {
		return false
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return false
	}
	var ferr error
	if err := rc.Control(func(fd uintptr) { ferr = f(fd) }); err != nil {
		return false
	}
	return ferr == nil
}

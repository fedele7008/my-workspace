// Package ttyio is terminal input and output that must never touch stdin or
// stdout. A shell function captures the core's stdout with $(...) and a pipeline
// may feed its stdin, so a secret typed by the user is read from, and prompted
// on, the controlling terminal (/dev/tty) alone.
package ttyio

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

// ErrNoTTY says there is no controlling terminal to ask on (cron, a container
// without a tty, a pipeline started without a session). The caller decides what
// that means: the bundle commands end with exit 75.
var ErrNoTTY = errors.New("no terminal to ask on")

// errInterrupted is what ReadPassword returns when a signal ended the prompt and
// the exit hook returned (it never does in production: it ends the process).
var errInterrupted = errors.New("password prompt interrupted")

// openTTY opens the controlling terminal for reading and writing. The file is
// close-on-exec (os.OpenFile sets it), so no child inherits it. A failure of any
// kind is ErrNoTTY.
var openTTY = func() (*os.File, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, ErrNoTTY
	}
	return f, nil
}

// exitForSignal ends the process with the conventional status of a signal death
// (128 plus the signal number). Tests replace it.
var exitForSignal = func(code int) { os.Exit(code) }

// ReadPassword writes prompt on the controlling terminal and reads one line from
// it with echo off. The line is returned without its newline. The value is never
// logged and never part of an error.
//
// The terminal is put back exactly as it was on every way out. SIGINT, SIGTERM
// and SIGHUP restore the saved settings, end the line and exit with 128 plus the
// signal number (Ctrl-C gives 130): without that the user's shell would be left
// with echo off. SIGTSTP (Ctrl-Z) is caught and does nothing, so the process is
// never stopped with echo off (signal.Ignore is not used: an ignored disposition
// would survive exec into a child).
func ReadPassword(prompt string) (string, error) {
	tty, err := openTTY()
	if err != nil {
		return "", err
	}
	fd := int(tty.Fd())
	saved, err := term.GetState(fd)
	if err != nil {
		_ = tty.Close()
		return "", ErrNoTTY
	}

	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGTSTP)
	defer signal.Stop(sigs)

	if _, err := fmt.Fprint(tty, prompt); err != nil {
		_ = tty.Close()
		return "", ErrNoTTY
	}

	type result struct {
		line []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		b, err := term.ReadPassword(fd)
		done <- result{b, err}
	}()

	for {
		select {
		case r := <-done:
			_, _ = fmt.Fprint(tty, "\n")
			_ = tty.Close()
			if r.err != nil {
				return "", fmt.Errorf("could not read the password: %w", readFailure(r.err))
			}
			return string(r.line), nil
		case sig := <-sigs:
			if sig == syscall.SIGTSTP {
				continue // Ctrl-Z is ignored while the prompt is open
			}
			_ = term.Restore(fd, saved)
			_, _ = fmt.Fprint(tty, "\n")
			code := 128
			if s, ok := sig.(syscall.Signal); ok {
				code += int(s)
			}
			// The tty is left open on purpose: the reading goroutine still holds its
			// descriptor, and the process is about to exit (a closed number could be
			// reused by the time that read returns).
			exitForSignal(code)
			return "", errInterrupted
		}
	}
}

// readFailure turns the reader's error into one that cannot carry the typed
// bytes (it never does, but the rule is kept explicit): end of input is named,
// anything else keeps only its text.
func readFailure(err error) error {
	if err.Error() == "EOF" {
		return errors.New("end of input")
	}
	return err
}

package ttyio

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"syscall"
	"testing"
)

// confirmTerm is a fake terminal: the user's keystrokes in, what the program
// drew out.
type confirmTerm struct {
	in     io.Reader
	out    bytes.Buffer
	closed bool
}

func (c *confirmTerm) Read(p []byte) (int, error)  { return c.in.Read(p) }
func (c *confirmTerm) Write(p []byte) (int, error) { return c.out.Write(p) }
func (c *confirmTerm) Close() error                { c.closed = true; return nil }

// SyscallConn makes the fake look like an open file, so TypedName gets as far
// as its foreground check (which the tests replace with fgWith).
func (c *confirmTerm) SyscallConn() (syscall.RawConn, error) { return fakeRawConn{}, nil }

// fakeRawConn hands descriptor 0 to Control; the fgCheck stub ignores it.
type fakeRawConn struct{}

func (fakeRawConn) Control(f func(fd uintptr)) error { f(0); return nil }
func (fakeRawConn) Read(func(fd uintptr) bool) error { return errors.New("not supported") }
func (fakeRawConn) Write(func(fd uintptr) bool) error {
	return errors.New("not supported")
}

// fgWith replaces the foreground check with a fixed answer, and the type-ahead
// flush with one that succeeds (the fake has nothing queued).
func fgWith(t *testing.T, fg bool) {
	t.Helper()
	old := fgCheck
	fgCheck = func(uintptr) bool { return fg }
	t.Cleanup(func() { fgCheck = old })
	flushWith(t, func(uintptr) error { return nil })
}

// flushWith replaces the type-ahead flush.
func flushWith(t *testing.T, f func(uintptr) error) {
	t.Helper()
	old := flushInput
	flushInput = f
	t.Cleanup(func() { flushInput = old })
}

// confirmWith replaces the terminal seam with a fake that holds keys.
func confirmWith(t *testing.T, keys string) *confirmTerm {
	t.Helper()
	term := &confirmTerm{in: strings.NewReader(keys)}
	old := confirmTTY
	confirmTTY = func() (io.ReadWriteCloser, error) { return term, nil }
	t.Cleanup(func() { confirmTTY = old })
	fgWith(t, true)
	return term
}

// TestConfirm (D-14.1): only y or yes, in any case, is yes; everything else, end
// of input included, is no; the question is drawn on the terminal side only.
func TestConfirm(t *testing.T) {
	cases := []struct {
		name, keys string
		yes        bool
	}{
		{"y", "y\n", true},
		{"Y", "Y\n", true},
		{"yes", "yes\n", true},
		{"YES", "YES\n", true},
		{"spaces-around", "  y \n", true},
		{"crlf", "y\r\n", true},
		{"n", "n\n", false},
		{"empty-line-is-the-default-no", "\n", false},
		{"maybe", "maybe\n", false},
		{"yep", "yep\n", false},
		{"end-of-input", "", false},
		{"answer-without-newline", "y", false},
		{"line-longer-than-the-cap", strings.Repeat("y", confirmMaxLine+10) + "\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			term := confirmWith(t, c.keys)
			yes, have := Confirm("Apply these changes? [y/N] ")
			if yes != c.yes || !have {
				t.Errorf("Confirm = %v, %v; want %v, true", yes, have, c.yes)
			}
			if got := term.out.String(); got != "Apply these changes? [y/N] " {
				t.Errorf("terminal output = %q, want just the prompt", got)
			}
			if !term.closed {
				t.Error("the terminal was not closed")
			}
		})
	}
}

func TestConfirmNoTerminal(t *testing.T) {
	old := confirmTTY
	confirmTTY = func() (io.ReadWriteCloser, error) { return nil, errors.New("no /dev/tty") }
	t.Cleanup(func() { confirmTTY = old })
	if yes, have := Confirm("go? "); yes || have {
		t.Errorf("Confirm = %v, %v; want false, false", yes, have)
	}
}

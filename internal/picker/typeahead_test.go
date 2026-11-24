package picker

import (
	"errors"
	"io"
	"os"
	"runtime"
	"testing"
)

// readAll reads from r until the terminal hangs up (pendingReader reports the
// zero-byte read of a closed writer as errHungUp, the same read a hung-up
// terminal returns), in chunks of at most chunk bytes.
func readAll(t *testing.T, r io.Reader, chunk int) string {
	t.Helper()
	var out []byte
	buf := make([]byte, chunk)
	for {
		n, err := r.Read(buf)
		out = append(out, buf[:n]...)
		if errors.Is(err, errHungUp) {
			return string(out)
		}
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
	}
}

// pipeWith returns the read end of a pipe holding input (writer closed).
func pipeWith(t *testing.T, input string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	if _, err := w.WriteString(input); err != nil {
		t.Fatal(err)
	}
	w.Close()
	return r
}

func TestPendingReader(t *testing.T) {
	t.Run("only the counted bytes are rewritten", func(t *testing.T) {
		pr := &pendingReader{f: pipeWith(t, "a\nb\nc"), left: 3}
		if got := readAll(t, pr, 64); got != "a\rb\nc" {
			t.Errorf("Read = %q, want %q", got, "a\rb\nc")
		}
	})
	t.Run("nothing is rewritten when nothing was queued", func(t *testing.T) {
		pr := &pendingReader{f: pipeWith(t, "a\nb\n"), left: 0}
		if got := readAll(t, pr, 64); got != "a\nb\n" {
			t.Errorf("Read = %q, want it untouched", got)
		}
	})
	t.Run("split reads rewrite the same bytes as one big read", func(t *testing.T) {
		pr := &pendingReader{f: pipeWith(t, "a\nb\nc"), left: 3}
		if got := readAll(t, pr, 1); got != "a\rb\nc" {
			t.Errorf("one byte at a time: Read = %q, want %q", got, "a\rb\nc")
		}
	})
	t.Run("a zero-byte read is a hang-up, not the end of input", func(t *testing.T) {
		pr := &pendingReader{f: pipeWith(t, "")}
		n, err := pr.Read(make([]byte, 8))
		if n != 0 || err == nil {
			t.Fatalf("Read = %d, %v, want 0 and an error", n, err)
		}
		if !errors.Is(err, errHungUp) {
			t.Errorf("Read error = %v, want errHungUp", err)
		}
		if errors.Is(err, io.EOF) {
			t.Errorf("Read error = %v wraps io.EOF: Bubble Tea would take it as the normal end of input and keep running", err)
		}
	})
	t.Run("bytes before the hang-up still arrive", func(t *testing.T) {
		pr := &pendingReader{f: pipeWith(t, "ab")}
		if got := readAll(t, pr, 64); got != "ab" {
			t.Errorf("Read = %q, want %q", got, "ab")
		}
	})
	t.Run("Close leaves the wrapped file open", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		pr := &pendingReader{f: r}
		if err := pr.Close(); err != nil {
			t.Fatalf("Close = %v, want nil", err)
		}
		if _, err := w.WriteString("x"); err != nil {
			t.Fatalf("write after Close: %v", err)
		}
		buf := make([]byte, 1)
		if n, err := r.Read(buf); err != nil || n != 1 || buf[0] != 'x' {
			t.Errorf("read after Close = %d, %v, %q, want the pipe still open", n, err, buf)
		}
	})
	t.Run("Fd and Name are the wrapped file's", func(t *testing.T) {
		f := pipeWith(t, "")
		pr := &pendingReader{f: f}
		if pr.Fd() != f.Fd() || pr.Name() != f.Name() {
			t.Errorf("Fd/Name = %d/%q, want %d/%q", pr.Fd(), pr.Name(), f.Fd(), f.Name())
		}
	})
}

func TestRawPendingDefault(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("typeahead_linux.go replaced the default; the PTY tests cover the Linux path")
	}
	restore, pending, err := rawPending(nil)
	if err != nil || pending != 0 {
		t.Fatalf("rawPending = (_, %d, %v), want (_, 0, nil)", pending, err)
	}
	restore()
	restore()
}

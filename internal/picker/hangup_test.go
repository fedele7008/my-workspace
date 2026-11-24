//go:build unix

package picker

import (
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// hangupRequest is the two-item request the hang-up tests draw.
func hangupRequest() protocol.PickRequest {
	return protocol.PickRequest{
		Header: []string{"name"},
		Items: []protocol.PickItem{
			{ID: "a", Cells: []string{"alpha"}},
			{ID: "b", Cells: []string{"beta"}},
		},
	}
}

// TestRunWithEndsOnZeroByteRead: G-02-6 cause 3, the deterministic proof of the
// mapping at RunWith level (the TestPendingReader subtests prove pendingReader
// alone). A terminal that has hung up reads as zero bytes, and Bubble Tea's input
// loop would take that as the end of input and keep the program running with no
// input for ever; RunWith must end with errHungUp instead, never with a choice or
// a cancel. The terminal here is one end of a Unix socket pair whose peer shut
// down its write side, so every read of the picker's end returns zero bytes and
// io.EOF exactly like a hung-up terminal, and, unlike a pty, it never fails with
// EIO instead: this test fails on every run when the mapping is missing.
func TestRunWithEndsOnZeroByteRead(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	if err := syscall.Shutdown(fds[1], syscall.SHUT_WR); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	end := os.NewFile(uintptr(fds[0]), "picker-end")
	peer := os.NewFile(uintptr(fds[1]), "peer-end")
	t.Cleanup(func() { _ = end.Close(); _ = peer.Close() })
	// Drain what the picker draws so its writes never block; the copy ends when
	// the picker's end is closed.
	go func() { _, _ = io.Copy(io.Discard, peer) }()

	// A socket cannot be switched to raw mode, and the mapping does not depend on it.
	saved := rawPending
	rawPending = func(*os.File) (func(), int, error) { return func() {}, 0, nil }
	t.Cleanup(func() { rawPending = saved })

	type result struct {
		id  string
		err error
	}
	res := make(chan result, 1)
	go func() {
		id, err := RunWith(hangupRequest(), end, []string{"TERM=xterm-256color"}, DefaultOptions())
		res <- result{id, err}
	}()
	select {
	case r := <-res:
		err := r.err
		if !errors.Is(err, errHungUp) {
			t.Fatalf("RunWith = %q, %v, want an error for which errors.Is(err, errHungUp)", r.id, err)
		}
		if errors.Is(err, addonsdk.ErrCancelled) {
			t.Errorf("RunWith error %v is a cancel: a hang-up is nobody's choice", err)
		}
		if err.Error() != "picker: terminal hung up" {
			t.Errorf("RunWith error = %q, want %q", err.Error(), "picker: terminal hung up")
		}
		if r.id != "" {
			t.Errorf("RunWith id = %q, want empty: a hang-up never selects", r.id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunWith did not end on a zero-byte read: the hang-up was taken as the end of input")
	}
}

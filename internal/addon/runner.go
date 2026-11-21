//go:build unix

package addon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

// waitDelay bounds how long Wait lingers for output pipes that a surviving
// grandchild still holds open after the add-on itself is gone. The whole group
// is killed on cancel, so this is only the backstop.
const waitDelay = 200 * time.Millisecond

// overflowError is the failure of a protocol call whose stdout exceeded its cap.
// It is deterministic: the same executable floods the same way every time.
type overflowError struct{ max int }

func (e *overflowError) Error() string { return fmt.Sprintf("output exceeds %d bytes", e.max) }

// timeoutError is the failure of a protocol call that outlived its deadline. It
// is transient by nature and never cached.
type timeoutError struct{ d time.Duration }

func (e *timeoutError) Error() string { return fmt.Sprintf("timed out after %s", e.d) }

// capWriter keeps at most max bytes. The first write that would exceed max
// records the overflow, stores only what still fits, cancels the call and fails,
// so a flooding add-on is stopped instead of drained (T-01-26).
type capWriter struct {
	max    int
	buf    bytes.Buffer
	over   bool
	cancel context.CancelFunc
}

func (w *capWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); len(p) > room {
		if room > 0 {
			w.buf.Write(p[:room])
		}
		w.over = true
		w.cancel()
		return 0, io.ErrShortWrite
	}
	return w.buf.Write(p)
}

// runHardened runs the add-on protocol call `path args...` and returns its
// stdout. path must be absolute: nothing here searches PATH and no shell is
// involved. The call is bounded three ways (ADDON-04, D-12):
//
//   - time: after timeout the add-on's whole process group is killed with
//     SIGKILL, so a background grandchild that inherited stdout cannot outlive
//     the call or keep it waiting (T-01-25);
//   - size: more than max bytes on stdout cancels the call and returns an
//     *overflowError (T-01-26);
//   - input: stdin is /dev/null and stderr is discarded, so an add-on can neither
//     block on the user's terminal nor write noise into the shell start.
//
// The output returned with an overflow error is the first max bytes only. A
// non-zero exit status is returned as the exec error, with the output so far.
func runHardened(path string, args, env []string, timeout time.Duration, max int) ([]byte, error) {
	return runHardenedIn(path, args, env, nil, timeout, max)
}

// runHardenedIn is runHardened with a request on the add-on's stdin: a non-nil
// stdin is fed to it, nil leaves stdin as /dev/null. The kill, size and timeout
// bounds are the same single implementation.
func runHardenedIn(path string, args, env []string, stdin []byte, timeout time.Duration, max int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The child is its own group leader (Setpgid), so -pid names the group.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = waitDelay
	w := &capWriter{max: max, cancel: cancel}
	cmd.Stdout, cmd.Stderr = w, io.Discard
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}

	err := cmd.Run()
	if cmd.Process != nil && errors.Is(err, exec.ErrWaitDelay) {
		// The add-on exited but something it started still holds our pipe. Do not
		// leave it running behind the shell.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		err = nil
	}
	switch {
	case w.over:
		return w.buf.Bytes(), &overflowError{max: max}
	case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, &timeoutError{d: timeout}
	case err != nil:
		return w.buf.Bytes(), err
	}
	return w.buf.Bytes(), nil
}

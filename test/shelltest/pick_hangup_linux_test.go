//go:build linux

package shelltest

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// hangupMaster returns master as a file whose Close really closes the pty. A
// master from pty.Open is in blocking mode (pty calls Fd on it), and then a
// Read that is blocked in the kernel, like the recorder's, holds the file open:
// Close returns at once but the descriptor stays open, so the terminal never
// hangs up. The returned file shares master's open file description with the
// non-blocking flag set, so Go's poller owns it and Close wakes the blocked
// reader and closes the descriptor. The duplicate is close-on-exec: a plain dup
// would be inherited by core and the add-on, which would then keep the master
// open and the terminal would never hang up. master itself is closed here: the
// returned file is the only holder left, and its Close is the hang-up.
func hangupMaster(t *testing.T, master *os.File) *os.File {
	t.Helper()
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	_ = master.Close()
	return os.NewFile(uintptr(fd), "ptmx")
}

// pickWaitBody is the add-on of TestRunPickEndsOnHangup: it starts the core
// picker in the background, records its pid and waits for it, ending with the
// picker's status, so a picker that never ends keeps the add-on, and core run
// behind it, waiting.
const pickWaitBody = wpFunc +
	"\"$MW_CORE\" pick < '%REQ%' > '%DIR%/answer.json' &\n" +
	"wp '%DIR%/pick.pid' $!\n" +
	"wait $!\n"

// TestRunPickEndsOnHangup: G-02-6 cause 3. A hung-up terminal reads as zero
// bytes, Bubble Tea's input loop takes that as the end of input, and a picker
// that no SIGHUP reaches would wait for ever; with the add-on alive the whole
// chain (core run, add-on, picker) would then hang on a closed terminal. Core is
// started with SIGHUP ignored, as under nohup or a shell that does not forward
// the hang-up, so only the hang-up itself reaches the chain: closing the pty
// master must end the picker (status 1), the add-on and core run, with nothing
// left running. A real hang-up reaches the picker's read by one of two racing
// kernel paths (zero bytes, or EIO), so this test proves the whole chain ends,
// not the mapping of the zero-byte read (internal/picker's tests prove that).
func TestRunPickEndsOnHangup(t *testing.T) {
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  waiter:\n    enabled: true\n")
	dir := h.Path("pids")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	req := h.Path("request.json")
	h.WriteFile("request.json", pickRequestJSON)
	body := strings.NewReplacer("%DIR%", dir, "%REQ%", req).Replace(pickWaitBody)
	h.WriteFile("addons/my-workspace-waiter", "#!/bin/sh\n"+manifestPrelude("waiter")+body)
	if err := os.Chmod(h.Path("addons/my-workspace-waiter"), 0o755); err != nil {
		t.Fatal(err)
	}
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	master = hangupMaster(t, master)
	defer master.Close()
	defer slave.Close()

	// sh ignores SIGHUP and execs core, so core is the session leader with the
	// pty as its controlling terminal and SIGHUP ignored (inherited by the
	// add-on and the picker).
	cmd := exec.Command("/bin/sh", "-c", `trap '' HUP; exec "$0" "$@"`, coreBin, "run", "waiter", "main", "--")
	cmd.Dir = h.Dir
	cmd.Env = append(h.Env(), "MW_ADDON_DIR="+h.Path("addons"), "MW_SHELL=bash", "TERM=xterm-256color")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pickPID int
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if pickPID > 0 {
			_ = syscall.Kill(pickPID, syscall.SIGKILL)
		}
	})
	rec := &ptyRecorder{}
	rec.start(master)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	pickPID = readPIDFile(t, dir+"/pick.pid")
	waitRawMode(t, master)
	rec.waitFor(t, "beta")

	// The only hang-up the chain gets.
	_ = master.Close()

	var werr error
	select {
	case werr = <-done:
	case <-time.After(stepTimeout):
		t.Fatal("core run did not end after the terminal hung up: the picker is still waiting on a terminal that is gone")
	}
	var ee *exec.ExitError
	if !errors.As(werr, &ee) || ee.ExitCode() != 1 {
		t.Fatalf("core: %v, want exit status 1 (the picker's failure, passed through the add-on)", werr)
	}
	if !processGone(pickPID) {
		t.Errorf("the picker (pid %d) is still running after core run returned", pickPID)
	}
}

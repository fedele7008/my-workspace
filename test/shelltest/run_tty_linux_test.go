//go:build linux

package shelltest

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// ptyTermios reads the settings of the pty behind master (a TCGETS on the
// master end reports the slave's line discipline).
func ptyTermios(t *testing.T, master *os.File) unix.Termios {
	t.Helper()
	rc, err := master.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var tio *unix.Termios
	var ioErr error
	if err := rc.Control(func(fd uintptr) { tio, ioErr = unix.IoctlGetTermios(int(fd), unix.TCGETS) }); err != nil {
		t.Fatal(err)
	}
	if ioErr != nil {
		t.Fatalf("TCGETS on the pty: %v", ioErr)
	}
	return *tio
}

// TestRunRestoresTerminalAfterKilledAddon: an add-on that cannot clean up after
// itself (SIGKILL, from core at the kill grace or from anywhere else) must not
// leave the user's terminal modified (WR-02: the suspend key off or raw mode,
// which readline would then adopt as its baseline). Core snapshots the settings
// of its controlling terminal before it starts the add-on and puts them back
// when the add-on ended by a signal. A normal exit is the add-on's own business
// and its terminal settings stay as it left them.
func TestRunRestoresTerminalAfterKilledAddon(t *testing.T) {
	const modify = "stty -echo -icanon susp undef\n"
	const loop = "while :; do sleep 0.1; done\n"
	for _, tc := range []struct {
		name     string
		body     string         // after the add-on changed the terminal and signalled readiness
		send     syscall.Signal // sent to core alone once the add-on is ready; 0 for none
		want     int            // core's exit status
		restored bool
	}{
		// SIGKILL from anywhere but core: the add-on died by a signal.
		{name: "add-on-killed", body: "kill -KILL $$\n", want: 137, restored: true},
		// Core's own SIGKILL at the grace (an add-on that ignores SIGTERM).
		{name: "kill-grace", body: "trap '' TERM\n" + loop, send: syscall.SIGTERM, want: 143, restored: true},
		// Normal exits are left alone, whatever the add-on did to the terminal.
		{name: "normal-exit", body: "exit 0\n", want: 0, restored: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHome(t)
			h.WriteConfig("schema: 1\naddons:\n  waiter:\n    enabled: true\n")
			ready := h.Path("waiter.ready")
			h.WriteFile("addons/my-workspace-waiter", "#!/bin/sh\n"+modify+": > '"+ready+"'\n"+tc.body)
			if err := os.Chmod(h.Path("addons/my-workspace-waiter"), 0o755); err != nil {
				t.Fatal(err)
			}
			master, slave, err := pty.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer master.Close()
			// The test keeps the slave open until it has read the settings back, so
			// the line discipline cannot be reset by a last close.
			defer slave.Close()
			baseline := ptyTermios(t, master)

			cmd := exec.Command(coreBin, "run", "waiter", "main", "--")
			cmd.Dir = h.Dir
			cmd.Env = append(h.Env(), "MW_ADDON_DIR="+h.Path("addons"), "MW_SHELL=bash")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
			// Core leads a session whose controlling terminal is the pty and is the
			// foreground process group: what a shell function's job looks like.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
			go func() { _, _ = io.Copy(io.Discard, master) }()
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()

			waitForFile(t, ready, "add-on never signalled readiness")
			if tc.send != 0 {
				if err := syscall.Kill(cmd.Process.Pid, tc.send); err != nil {
					t.Fatal(err)
				}
			}
			var werr error
			select {
			case werr = <-done:
			case <-time.After(coreKillGrace + stepTimeout):
				t.Fatalf("core did not exit")
			}
			var ee *exec.ExitError
			code := 0
			if werr != nil {
				if !errors.As(werr, &ee) {
					t.Fatalf("core: %v", werr)
				}
				code = ee.ExitCode()
			}
			if code != tc.want {
				t.Fatalf("core exit = %d, want %d", code, tc.want)
			}
			got := ptyTermios(t, master)
			if tc.restored {
				if got != baseline {
					t.Fatalf("terminal not restored after the add-on was killed:\n got  %+v\n want %+v", got, baseline)
				}
				return
			}
			if got.Lflag&unix.ECHO != 0 || got.Cc[unix.VSUSP] != 0 {
				t.Fatalf("a normal exit changed the terminal settings back: %+v (the add-on left echo and the suspend key off)", got)
			}
		})
	}
}

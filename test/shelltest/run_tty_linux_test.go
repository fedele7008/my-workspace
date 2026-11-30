//go:build linux

package shelltest

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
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
			h.WriteFile("addons/my-workspace-waiter", "#!/bin/sh\n"+manifestPrelude("waiter")+modify+": > '"+ready+"'\n"+tc.body)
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

// bgGroupScript is the session leader of TestRunLeavesTerminalAloneInBackground.
// Under job control (set -m) the background job gets its own process group, while
// the leader's group stays the terminal's foreground group. $1 is core, $2 the
// file that receives core's exit status. The status is written to $2.tmp and
// renamed, because the test polls for $2 and reads it at once: a plain
// `echo > $2` creates the file before it writes, and under the slow amd64
// emulator the test once read it empty. The sleep 0.5 before the rename keeps
// that window open on every run.
const bgGroupScript = "set -m\n\"$1\" run waiter main -- &\njob=$!\nwait \"$job\"\necho $? > \"$2.tmp\"\nsleep 0.5\nmv \"$2.tmp\" \"$2\"\n"

// procStat returns the state letter and process group of pid, from /proc.
func procStat(t *testing.T, pid int) (state byte, pgrp int) {
	t.Helper()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatalf("read /proc/%d/stat: %v", pid, err)
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	pgrp, err = strconv.Atoi(f[2])
	if err != nil {
		t.Fatalf("parse /proc/%d/stat %q: %v", pid, s, err)
	}
	return f[0][0], pgrp
}

// TestRunLeavesTerminalAloneInBackground: when core run is not in the foreground
// process group of its terminal, it must not touch the terminal's settings, even
// when the add-on ends by a signal (WR-02). Otherwise the TCSETS from a background
// group stops core with SIGTTOU and the shell waits for ever.
func TestRunLeavesTerminalAloneInBackground(t *testing.T) {
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  waiter:\n    enabled: true\n")
	ready := h.Path("waiter.ready")
	release := h.Path("waiter.release")
	status := h.Path("core.status")
	// The add-on does not touch the terminal. It reports its parent (core) pid
	// through an atomic rename, waits until the test has inspected core (core must
	// still be alive for that), then ends itself with SIGKILL.
	h.WriteFile("addons/my-workspace-waiter", "#!/bin/sh\n"+manifestPrelude("waiter")+"echo $PPID > '"+ready+".tmp'\nmv '"+ready+".tmp' '"+ready+"'\nwhile [ ! -e '"+release+"' ]; do sleep 0.02; done\nkill -KILL $$\n")
	if err := os.Chmod(h.Path("addons/my-workspace-waiter"), 0o755); err != nil {
		t.Fatal(err)
	}
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("pty.Open: %v", err)
	}
	defer master.Close()
	defer slave.Close()
	baseline := ptyTermios(t, master)

	leader := exec.Command("/bin/bash", "-c", bgGroupScript, "bash", coreBin, status)
	leader.Dir = h.Dir
	leader.Env = append(h.Env(), "MW_ADDON_DIR="+h.Path("addons"), "MW_SHELL=bash")
	leader.Stdin, leader.Stdout, leader.Stderr = slave, slave, slave
	leader.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := leader.Start(); err != nil {
		t.Fatal(err)
	}
	leaderPid := leader.Process.Pid
	corePid := 0
	t.Cleanup(func() {
		_ = syscall.Kill(-leaderPid, syscall.SIGKILL)
		if corePid > 0 {
			_ = syscall.Kill(-corePid, syscall.SIGKILL)
			_ = syscall.Kill(corePid, syscall.SIGKILL)
		}
	})
	go func() { _, _ = io.Copy(io.Discard, master) }()
	go func() { _ = leader.Wait() }()

	waitForFile(t, ready, "add-on never signalled readiness")
	b, err := os.ReadFile(ready)
	if err != nil {
		t.Fatal(err)
	}
	if corePid, err = strconv.Atoi(strings.TrimSpace(string(b))); err != nil {
		t.Fatalf("add-on reported pid %q: %v", b, err)
	}
	// Precondition: core is in a background group of this terminal, so the test
	// really exercises the WR-02 guard and not the foreground path.
	// The session leader keeps the terminal's foreground group (its own), so core
	// is in the background exactly when its group is not the leader's.
	if _, pgrp := procStat(t, corePid); pgrp == leaderPid {
		t.Fatalf("precondition: core (pgrp %d) is in the terminal's foreground group; the test needs a background group", pgrp)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// Core must finish on its own. A core stopped by SIGTTOU never writes the
	// status file, and the test then reports the stopped state.
	deadline := time.Now().Add(stepTimeout)
	for {
		if _, err := os.Stat(status); err == nil {
			break
		}
		if time.Now().After(deadline) {
			state, _ := procStat(t, corePid)
			t.Fatalf("core did not exit after the add-on was killed (state %c; T = stopped, e.g. SIGTTOU from the terminal restore)", state)
		}
		time.Sleep(20 * time.Millisecond)
	}
	sb, err := os.ReadFile(status)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(sb)); got != "137" {
		t.Fatalf("core exit = %s, want 137 (the add-on was SIGKILLed)", got)
	}
	if got := ptyTermios(t, master); got != baseline {
		t.Fatalf("background core changed the terminal settings:\n got  %+v\n want %+v", got, baseline)
	}
}

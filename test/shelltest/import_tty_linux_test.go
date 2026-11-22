//go:build linux

package shelltest

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// slowManifest is what the fixture add-on answers to __manifest: an add-on named
// slow that takes part in export and import.
const slowManifest = `{"protocol":1,"name":"slow","version":"0.0.1","commands":[{"id":"x","default_name":"slowx"}],"lifecycle":["export","import"]}`

// slowAddon is a POSIX sh add-on. Its __import (body) is the part the subtests
// vary; __export hands over one file.
func slowAddon(importBody string) string {
	return `#!/bin/sh
case "$1" in
  __manifest)
    printf '%s\n' '` + slowManifest + `'
    ;;
  __export)
    printf '%s\n' '{"schema":1,"payload_schema":1,"summary":"1 file","files":[{"path":"s.txt","data":"aGk="}]}'
    ;;
  __import)
` + importBody + `
    ;;
esac
`
}

// slowHold is the __import of the long-running fixture: it reads its request
// (descriptor 3), records its own process group and the terminal's foreground
// group (fields 3 and 6 after the closing parenthesis of /proc/$$/stat), starts a
// sleep that outlives it unless the core kills the group, says it is ready and
// waits. Ctrl-C ends it with status 130; SIGTERM is left at its default.
const slowHold = `    cat <&3 >/dev/null
    trap 'exit 130' INT
    dir="$MW_STATE_DIR"
    mkdir -p "$dir"
    stat=$(cat /proc/$$/stat)
    set -- ${stat##*)}
    echo "$3 $6 $$" > "$dir/slow-ids"
    sleep 300 &
    echo $! > "$dir/slow-child.pid"
    echo "slow: ready" >&2
    wait`

// slowDone is the __import of the well-behaved variant: a result on descriptor 4,
// exit 0, and a sleep left running behind it.
const slowDone = `    cat <&3 >/dev/null
    mkdir -p "$MW_STATE_DIR"
    sleep 300 &
    echo $! > "$MW_STATE_DIR/slow-child.pid"
    printf '%s\n' '{"schema":1,"changes":[{"action":"add","kind":"file","subject":"s.txt"}]}' >&4`

// lockedBuffer is a bytes.Buffer safe for the pty reader goroutine and the test.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// importRun is one `my-workspace import` started with a pty as its terminal.
type importRun struct {
	h        *Home
	cmd      *exec.Cmd
	master   *os.File
	out      *lockedBuffer
	done     chan struct{}
	waitErr  error
	baseline unix.Termios
}

// ids reads the fixture's slow-ids and slow-child.pid: the add-on's process
// group, the terminal's foreground group at that moment, the add-on's pid and the
// pid of the sleep it started.
func (r *importRun) ids(t *testing.T) (pgrp, tpgid, addonPid, sleepPid int) {
	t.Helper()
	state := r.h.Path(".local/state/my-workspace") + "/"
	f := strings.Fields(readFile(t, state+"slow-ids"))
	if len(f) != 3 {
		t.Fatalf("slow-ids = %v, want pgrp, tpgid and pid", f)
	}
	var err error
	nums := make([]int, 3)
	for i := range nums {
		if nums[i], err = strconv.Atoi(f[i]); err != nil {
			t.Fatalf("slow-ids %v: %v", f, err)
		}
	}
	sp, err := strconv.Atoi(strings.TrimSpace(readFile(t, state+"slow-child.pid")))
	if err != nil {
		t.Fatal(err)
	}
	return nums[0], nums[1], nums[2], sp
}

// exitCode waits for the core to end and returns its exit status.
func (r *importRun) exitCode(t *testing.T, within time.Duration) int {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(within):
		t.Fatalf("core did not exit within %v\noutput:\n%s", within, r.out.String())
	}
	var ee *exec.ExitError
	switch {
	case r.waitErr == nil:
		return 0
	case errors.As(r.waitErr, &ee):
		return ee.ExitCode()
	}
	t.Fatalf("core: %v", r.waitErr)
	return -1
}

// gone fails the test unless pid no longer runs (a zombie nobody reaped counts as
// gone: it holds no process group member's resources and runs no code).
func gone(t *testing.T, pid int, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return
		}
		s := string(b)
		if f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:]); len(f) > 0 && f[0] == "Z" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s (pid %d) is still running after the import ended", what, pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// startImport exports a one-add-on workspace from a first home, then starts
// `my-workspace import` in a fresh second home with the pty as the core's
// controlling terminal, the way a shell's foreground job has it: the core leads a
// session whose terminal is the pty and is its foreground process group.
func startImport(t *testing.T, importBody string) *importRun {
	t.Helper()
	const password = "correct horse battery"
	hA := NewHome(t)
	hA.WriteConfig("schema: 1\naddons:\n  slow:\n    enabled: true\n")
	hA.WriteFile("addons/my-workspace-slow", slowAddon(slowHold))
	if err := os.Chmod(hA.Path("addons/my-workspace-slow"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := runCore(t, hA, []string{"MW_ADDON_DIR=" + hA.Path("addons"), "MW_BUNDLE_PASSWORD=" + password}, "export", hA.Path("out/ws.mwbundle")); r.RC != 0 {
		t.Fatalf("export rc = %d\n%s", r.RC, r.Stderr)
	}
	raw, err := os.ReadFile(hA.Path("out/ws.mwbundle"))
	if err != nil {
		t.Fatal(err)
	}

	hB := NewHome(t)
	hB.WriteFile("in/ws.mwbundle", string(raw))
	hB.WriteFile("addons/my-workspace-slow", slowAddon(importBody))
	if err := os.Chmod(hB.Path("addons/my-workspace-slow"), 0o755); err != nil {
		t.Fatal(err)
	}

	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close() })
	// The test keeps the slave open until it has read the settings back, so the
	// line discipline cannot be reset by a last close.
	t.Cleanup(func() { _ = slave.Close() })

	r := &importRun{h: hB, master: master, out: &lockedBuffer{}, done: make(chan struct{})}
	r.baseline = ptyTermios(t, master)
	r.cmd = exec.Command(coreBin, "import", hB.Path("in/ws.mwbundle"))
	r.cmd.Dir = hB.Dir
	r.cmd.Env = append(hB.Env(), "MW_ADDON_DIR="+hB.Path("addons"), "MW_BUNDLE_PASSWORD="+password, "USER=bob", "TERM=dumb")
	r.cmd.Stdin, r.cmd.Stdout, r.cmd.Stderr = slave, slave, slave
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := r.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := r.cmd.Process.Pid
	// Whatever the test leaves behind (the core, the add-on's group, the sleep) is
	// killed with the core's session.
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	go func() { _, _ = io.Copy(r.out, master) }()
	go func() {
		r.waitErr = r.cmd.Wait()
		close(r.done)
	}()
	return r
}

// waitReady waits for the add-on's `slow: ready` on the terminal.
func (r *importRun) waitReady(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(stepTimeout)
	for !strings.Contains(r.out.String(), "slow: ready") {
		if time.Now().After(deadline) {
			t.Fatalf("the add-on never said ready\noutput:\n%s", r.out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestImportPassthrough (D-02 as amended 2026-11-22, D-28): `__import` runs as an
// interactive pass-through with the terminal attached. On a terminal the add-on
// leads a process group that is the terminal's foreground group; Ctrl-Z is
// ignored for the call; Ctrl-C and SIGTERM end the call and everything the
// add-on started (T-03-08); and the core takes the terminal back with its
// settings as the shell left them (T-03-09).
func TestImportPassthrough(t *testing.T) {
	RequireContainer(t)

	t.Run("foreground", func(t *testing.T) {
		r := startImport(t, slowHold)
		r.waitReady(t)
		pgrp, tpgid, _, _ := r.ids(t)
		if pgrp != tpgid {
			t.Errorf("add-on group %d is not the terminal's foreground group %d", pgrp, tpgid)
		}
		if core := r.cmd.Process.Pid; pgrp == core {
			t.Errorf("add-on shares the core's process group %d, want one of its own", core)
		}
	})

	t.Run("ctrl-z-ignored", func(t *testing.T) {
		r := startImport(t, slowHold)
		r.waitReady(t)
		_, _, addonPid, _ := r.ids(t)
		if got := ptyTermios(t, r.master); got.Cc[unix.VSUSP] != 0 {
			t.Errorf("suspend character during the call = %#x, want it disabled", got.Cc[unix.VSUSP])
		}
		if _, err := r.master.Write([]byte{0x1a}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		for what, pid := range map[string]int{"core": r.cmd.Process.Pid, "add-on": addonPid} {
			if state, _ := procStat(t, pid); state == 'T' {
				t.Errorf("%s (pid %d) was stopped by Ctrl-Z", what, pid)
			}
		}
	})

	t.Run("ctrl-c", func(t *testing.T) {
		r := startImport(t, slowHold)
		r.waitReady(t)
		_, _, _, sleepPid := r.ids(t)
		if _, err := r.master.Write([]byte{0x03}); err != nil {
			t.Fatal(err)
		}
		if code := r.exitCode(t, 5*time.Second); code != 130 {
			t.Errorf("core exit = %d, want 130\noutput:\n%s", code, r.out.String())
		}
		gone(t, sleepPid, "the add-on's sleep")
		if got := ptyTermios(t, r.master); got != r.baseline {
			t.Errorf("terminal not restored after Ctrl-C:\n got  %+v\n want %+v", got, r.baseline)
		}
	})

	t.Run("sigterm", func(t *testing.T) {
		r := startImport(t, slowHold)
		r.waitReady(t)
		_, _, _, sleepPid := r.ids(t)
		if err := syscall.Kill(r.cmd.Process.Pid, syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		// The kill grace (10 s) is the upper bound; the forwarded signal ends the sh
		// add-on at once.
		code := r.exitCode(t, coreKillGrace+2*time.Second)
		if code != 143 {
			t.Errorf("core exit = %d, want 143 (the add-on died of SIGTERM)\noutput:\n%s", code, r.out.String())
		}
		gone(t, sleepPid, "the add-on's sleep")
		if got := ptyTermios(t, r.master); got != r.baseline {
			t.Errorf("terminal not restored after SIGTERM:\n got  %+v\n want %+v", got, r.baseline)
		}
	})

	t.Run("normal-exit", func(t *testing.T) {
		r := startImport(t, slowDone)
		if code := r.exitCode(t, stepTimeout); code != 0 {
			t.Fatalf("core exit = %d, want 0\noutput:\n%s", code, r.out.String())
		}
		out := r.out.String()
		if strings.Contains(out, "could not take the terminal back") {
			t.Errorf("the core reported it could not take the terminal back:\n%s", out)
		}
		if !strings.Contains(out, "slow: 1 added, 0 unchanged") {
			t.Errorf("output lacks the add-on's summary line:\n%s", out)
		}
		// The sleep the add-on left behind does not outlive the call.
		sp, err := strconv.Atoi(strings.TrimSpace(readFile(t, r.h.Path(".local/state/my-workspace/slow-child.pid"))))
		if err != nil {
			t.Fatal(err)
		}
		gone(t, sp, "the add-on's sleep")
		if got := ptyTermios(t, r.master); got != r.baseline {
			t.Errorf("terminal not restored after a normal exit:\n got  %+v\n want %+v", got, r.baseline)
		}
	})
}

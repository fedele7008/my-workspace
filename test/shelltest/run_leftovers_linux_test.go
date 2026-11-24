//go:build linux

package shelltest

import (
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

// ptyRecorder collects everything the terminal's master end delivers, so a test
// can wait for text the picker drew and inspect what was written after a point.
type ptyRecorder struct {
	mu  sync.Mutex
	buf []byte
}

// start copies master into the buffer in a goroutine until a read fails.
func (r *ptyRecorder) start(master io.Reader) {
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			if n > 0 {
				r.mu.Lock()
				r.buf = append(r.buf, b[:n]...)
				r.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
}

// len is the number of bytes recorded so far.
func (r *ptyRecorder) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.buf)
}

// since returns what was recorded from offset off on.
func (r *ptyRecorder) since(off int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if off > len(r.buf) {
		off = len(r.buf)
	}
	return string(r.buf[off:])
}

// waitFor polls every 20 ms until the recording contains text and fails after
// stepTimeout, naming the text.
func (r *ptyRecorder) waitFor(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(stepTimeout)
	for {
		if strings.Contains(r.since(0), text) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the terminal never showed %q", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitRawMode polls the pty's settings every 20 ms until canonical mode is off.
func waitRawMode(t *testing.T, master *os.File) {
	t.Helper()
	deadline := time.Now().Add(stepTimeout)
	for {
		if ptyTermios(t, master).Lflag&unix.ICANON == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the picker never switched the terminal to raw mode")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// processGone is an IMMEDIATE check, unlike gone in import_tty_linux_test.go
// (which polls): it reports true when /proc/<pid>/stat cannot be read or the
// process is a zombie or dead. The claim under test is that nothing the add-on
// started is running when core returns, so the check runs right after core's
// Wait, never after a grace.
func processGone(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if len(f) == 0 {
		return true
	}
	return f[0] == "Z" || f[0] == "X"
}

// readPIDFile waits for the file and parses its trimmed content as a pid.
func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	waitForFile(t, path, "the add-on never wrote "+path)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("%s holds %q: %v", path, b, err)
	}
	return pid
}

// pickRequestJSON is a two-item pick request.
const pickRequestJSON = `{"header":["name"],"items":[{"id":"a","cells":["alpha"]},{"id":"b","cells":["beta"]}]}`

// TestRunKillsLeftoversOfKilledAddon: G-02-6. Core run must stop and reap what a
// signal-killed add-on left behind before it returns, because once it returns the
// shell takes the terminal back and drops the job, and no terminal signal reaches
// the leftovers any more.
func TestRunKillsLeftoversOfKilledAddon(t *testing.T) {
	for _, tc := range []struct {
		name string
		// body is the add-on after the prelude; %DIR% is the directory of the pid
		// files and %REQ% the pick request file.
		body        string
		closeTerm   bool          // close the terminal's master right after the kill
		normalExit  bool          // no kill: the add-on ends by itself with status 0
		minElapsed  time.Duration // core must take at least this long after the kill
		wantCode    int
		pidFiles    []string // read before the kill, in this order
		waitForPick bool     // wait until the picker has drawn its list
		checkTerm   bool     // compare the termios and look for the picker's own exit
	}{
		{
			name:        "terminal-open",
			body:        pickAddonBody,
			wantCode:    137,
			pidFiles:    []string{"addon.pid", "pick.pid", "chain.pid", "grand.pid"},
			waitForPick: true,
			checkTerm:   true,
		},
		// The UAT's "terminal closed right after the kill": nothing may be left
		// running, with the terminal gone.
		{
			name:        "terminal-closed",
			body:        pickAddonBody,
			closeTerm:   true,
			wantCode:    137,
			pidFiles:    []string{"addon.pid", "pick.pid", "chain.pid", "grand.pid"},
			waitForPick: true,
		},
		// A leftover that ignores SIGTERM (the ignore is inherited by its sleep)
		// is SIGKILLed after leftoverGrace (1 s, minus slack here).
		{
			name:       "term-ignored",
			body:       termIgnoredBody,
			wantCode:   137,
			minElapsed: 900 * time.Millisecond,
			pidFiles:   []string{"addon.pid", "chain.pid", "grand.pid"},
		},
		// A normal exit is the add-on's own business: what it left running stays.
		// Its body ignores SIGHUP because core is the session leader here and the
		// kernel's SIGHUP to the foreground group on its exit would kill the sleeper
		// whatever core did; core never sends SIGHUP to leftovers, and this trap
		// would hide a change that made it do so, so that rule must stay.
		{
			name:       "normal-exit",
			body:       normalExitBody,
			normalExit: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHome(t)
			h.WriteConfig("schema: 1\naddons:\n  waiter:\n    enabled: true\n")
			dir := h.Path("pids")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			req := h.Path("request.json")
			h.WriteFile("request.json", pickRequestJSON)
			body := strings.NewReplacer("%DIR%", dir, "%REQ%", req).Replace(tc.body)
			h.WriteFile("addons/my-workspace-waiter", "#!/bin/sh\n"+manifestPrelude("waiter")+body)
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
			cmd.Env = append(h.Env(), "MW_ADDON_DIR="+h.Path("addons"), "MW_SHELL=bash", "TERM=xterm-256color")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
			// Core leads a session whose controlling terminal is the pty and is the
			// foreground process group: what a shell function's job looks like.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var pids []int
			t.Cleanup(func() {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				for _, p := range pids {
					_ = syscall.Kill(p, syscall.SIGKILL)
				}
			})
			rec := &ptyRecorder{}
			rec.start(master)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()

			if tc.normalExit {
				select {
				case werr := <-done:
					if werr != nil {
						t.Fatalf("core: %v, want exit status 0", werr)
					}
				case <-time.After(stepTimeout):
					t.Fatalf("core did not exit within %v", stepTimeout)
				}
				// Right after core's Wait: no polling, no grace.
				sleeper := readPIDFile(t, dir+"/sleeper.pid")
				pids = append(pids, sleeper)
				if processGone(sleeper) {
					t.Fatalf("the add-on's background process (pid %d) was stopped although the add-on exited normally", sleeper)
				}
				return
			}

			pidOf := map[string]int{}
			for _, name := range tc.pidFiles {
				p := readPIDFile(t, dir+"/"+name)
				pidOf[name] = p
				pids = append(pids, p)
			}
			if tc.waitForPick {
				// Raw mode alone is switched on before Bubble Tea starts, and Bubble
				// Tea installs its SIGTERM handler in Run before the first frame, so
				// killing earlier would test a picker that cannot clean up yet.
				waitRawMode(t, master)
				rec.waitFor(t, "beta")
			}
			off := rec.len()
			addonPID := pidOf["addon.pid"]
			killedAt := time.Now()
			if err := syscall.Kill(addonPID, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			if tc.closeTerm {
				_ = master.Close()
			}

			var werr error
			select {
			case werr = <-done:
			case <-time.After(stepTimeout):
				t.Fatalf("core did not exit within %v after the add-on was killed", stepTimeout)
			}
			elapsed := time.Since(killedAt)
			var ee *exec.ExitError
			if !errors.As(werr, &ee) || ee.ExitCode() != tc.wantCode {
				t.Fatalf("core: %v, want exit status %d", werr, tc.wantCode)
			}
			if elapsed < tc.minElapsed {
				t.Errorf("core returned %v after the kill, want at least %v: the SIGTERM-proof leftover cannot have been gone yet", elapsed, tc.minElapsed)
			}
			for _, what := range []string{"pick.pid", "chain.pid", "grand.pid"} {
				if p, ok := pidOf[what]; ok && !processGone(p) {
					t.Errorf("%s (pid %d) is still running after core run returned", what, p)
				}
			}
			if t.Failed() || !tc.checkTerm {
				return
			}
			if got := ptyTermios(t, master); got != baseline {
				t.Fatalf("terminal not restored:\n got  %+v\n want %+v", got, baseline)
			}
			if !strings.Contains(rec.since(off), "\x1b[?25h") {
				t.Fatalf("the picker never showed the cursor again before core returned: it was killed outright instead of asked to end, and a picker killed outright leaves a kitty, iTerm2 or xterm terminal sending keys as escape sequences (keyboard enhancements still pushed)")
			}
		})
	}
}

// wpFunc defines wp in an add-on script: wp NAME VALUE writes VALUE atomically
// (NAME.tmp, then mv) so the test never reads a half-written pid.
const wpFunc = "wp() { echo \"$2\" > \"$1.tmp\"; mv \"$1.tmp\" \"$1\"; }\n"

// pickAddonBody is the add-on of the terminal cases: it starts the core picker
// and a grandchild chain in the background, records their pids, and waits. It
// ignores SIGHUP first (inherited by everything it starts): in this harness core
// is the session leader, so the kernel sends SIGHUP to core's group when core
// exits and would kill the leftovers whatever core did. In a real shell the
// shell is the session leader and survives, so nothing delivers that SIGHUP; the
// ignore keeps the test from passing for the wrong reason.
const pickAddonBody = wpFunc +
	"trap '' HUP\n" +
	"wp '%DIR%/addon.pid' $$\n" +
	"\"$MW_CORE\" pick < '%REQ%' > '%DIR%/answer.json' &\n" +
	"wp '%DIR%/pick.pid' $!\n" +
	"/bin/sh -c 'sleep 300 & echo $! > \"$1/grand.pid.tmp\"; mv \"$1/grand.pid.tmp\" \"$1/grand.pid\"; wait' sh '%DIR%' &\n" +
	"wp '%DIR%/chain.pid' $!\n" +
	"wait\n"

// termIgnoredBody starts, instead of a picker, a chain whose shell ignores SIGTERM
// (the ignore is inherited by the sleep it starts), so only the SIGKILL after
// leftoverGrace can end it. It ignores SIGHUP as pickAddonBody does: otherwise
// the kernel's SIGHUP to core's group when core, the session leader here, exits
// would end the chain and the case could not tell a core that skipped the SIGKILL.
const termIgnoredBody = wpFunc +
	"trap '' HUP\n" +
	"wp '%DIR%/addon.pid' $$\n" +
	"/bin/sh -c 'trap \"\" TERM; sleep 300 & echo $! > \"$1/grand.pid.tmp\"; mv \"$1/grand.pid.tmp\" \"$1/grand.pid\"; wait' sh '%DIR%' &\n" +
	"wp '%DIR%/chain.pid' $!\n" +
	"wait\n"

// normalExitBody leaves a background sleep running and exits 0. The trap is there
// because the harness makes core the session leader with its own group in the
// foreground, and the kernel sends SIGHUP to that group when a session leader
// exits, which would kill the sleeper right after core returns whatever core did.
// Core itself never sends SIGHUP to leftovers (only SIGTERM and SIGKILL), so a core
// that wrongly stopped them on a normal exit would still kill and reap the sleeper
// before its Wait returns, and the immediate check would fail. The trap would
// hide a future change that made core send SIGHUP to leftovers on a normal exit,
// so that rule must stay.
const normalExitBody = wpFunc +
	"trap '' HUP\n" +
	"sleep 300 &\n" +
	"wp '%DIR%/sleeper.pid' $!\n" +
	"exit 0\n"

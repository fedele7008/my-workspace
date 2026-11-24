//go:build linux

package cli

import (
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// adoptOrphans makes core a child subreaper until the returned func is called.
// While the add-on runs, core is the nearest subreaper ancestor, so when the
// add-on dies its children (the picker it started, git during a clone, an editor)
// are re-parented to core instead of init, where core can still find and stop
// them (G-02-6). The attribute is cleared again at the end of the call so a
// long-lived caller (the package tests) is not left a subreaper. On a kernel
// without PR_SET_CHILD_SUBREAPER nothing is adopted, so nothing is found later and
// the behaviour is what it was before: the returned func does nothing.
func adoptOrphans() (stop func()) {
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return func() {}
	}
	return func() { _ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0) }
}

// statPPID returns the parent pid from the content of /proc/<pid>/stat. The
// command name (field 2) may contain spaces and ')', so the fields are read after
// the LAST ')': the first is the state, the second the ppid. It reports false when
// there is no ')', fewer than two fields follow, or the ppid is not a number.
func statPPID(stat []byte) (int, bool) {
	s := string(stat)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(f[1])
	if err != nil {
		return 0, false
	}
	return ppid, true
}

// childPIDs lists the processes whose parent is this process: a scan of /proc for
// every all-digit name whose stat reports ppid == our pid. A stat that cannot be
// read means the process has already gone away and is skipped.
func childPIDs() []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		if ppid, ok := statPPID(stat); ok && ppid == self {
			out = append(out, pid)
		}
	}
	return out
}

// reapChild collects pid without blocking, and reports whether it is gone
// (reaped now, or not our child any more).
func reapChild(pid int) bool {
	for {
		wpid, err := unix.Wait4(pid, nil, unix.WNOHANG, nil)
		switch {
		case err == unix.EINTR:
			continue
		case err == unix.ECHILD:
			return true
		case err != nil:
			return false
		}
		return wpid == pid
	}
}

// stopLeftovers stops and reaps every child core still has. Precondition: it is
// called only after the add-on itself has been reaped, when every child core has
// is something the add-on left behind (core starts nothing else during run), and
// core is a child subreaper (adoptOrphans), so the add-on's orphans are among
// them. Only core's own children are signalled, never a process group, and a
// child's pid cannot be reused before core reaps it, so no unrelated process can
// be hit.
//
// SIGTERM comes first because core still holds the terminal for the job: a picker
// can undo the terminal modes it switched on (keyboard enhancements, hidden
// cursor, bracketed paste) and an editor or git can clean up, and nothing they
// write can land on the shell's prompt, which is drawn only after core returns.
// Whatever is still running after grace gets SIGKILL, and after limit more core
// returns regardless (a process in uninterruptible sleep dies when it leaves it;
// it is re-parented upward when core exits).
func stopLeftovers(grace, limit time.Duration) {
	if len(childPIDs()) == 0 {
		return
	}
	const round = 10 * time.Millisecond
	termed := map[int]bool{}
	polite := time.Now().Add(grace)
	for {
		pids := childPIDs()
		for _, pid := range pids {
			if !termed[pid] {
				termed[pid] = true
				_ = unix.Kill(pid, unix.SIGTERM)
			}
		}
		left := 0
		for _, pid := range pids {
			if !reapChild(pid) {
				left++
			}
		}
		if left == 0 && len(childPIDs()) == 0 {
			return
		}
		if !time.Now().Before(polite) {
			break
		}
		time.Sleep(round)
	}
	forced := time.Now().Add(limit)
	for {
		pids := childPIDs()
		left := 0
		for _, pid := range pids {
			_ = unix.Kill(pid, unix.SIGKILL)
			if !reapChild(pid) {
				left++
			}
		}
		if left == 0 && len(childPIDs()) == 0 {
			return
		}
		if !time.Now().Before(forced) {
			return
		}
		time.Sleep(round)
	}
}

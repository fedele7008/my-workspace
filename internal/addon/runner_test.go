//go:build unix

package addon

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// groupAlive reports whether any live process still belongs to process group
// pgid. A killed process the container's init has not reaped yet is a zombie
// and does not count: on Linux the state is read from /proc.
func groupAlive(pgid int) bool {
	if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return true // no /proc to tell a zombie from a live process
	}
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		// pid (comm) state ppid pgrp ...; comm may contain spaces and parens.
		s := string(b)
		rest := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
		if len(rest) < 3 {
			continue
		}
		if g, _ := strconv.Atoi(rest[2]); g == pgid && rest[0] != "Z" {
			return true
		}
	}
	return false
}

func TestRunHardened(t *testing.T) {
	const timeout = 300 * time.Millisecond

	t.Run("grandchild", func(t *testing.T) {
		// The add-on starts a background process that inherits stdout and then hangs.
		// A naive CommandContext returns only when that grandchild exits (30 s); the
		// hardened runner kills the whole group at the deadline.
		pidFile := filepath.Join(t.TempDir(), "pid")
		exe := script(t, "echo $$ > '"+pidFile+"'\nsleep 30 &\nsleep 30")
		start := time.Now()
		_, err := runHardened(exe, nil, baseEnv, timeout, ManifestLimit)
		d := time.Since(start)
		var te *timeoutError
		if !errors.As(err, &te) || !strings.Contains(err.Error(), "timed out after 300ms") {
			t.Fatalf("err = %v, want a timeout error naming 300ms", err)
		}
		if d > timeout+400*time.Millisecond {
			t.Fatalf("took %s, want at most timeout+400ms", d)
		}
		b, rerr := os.ReadFile(pidFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		pgid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pgid <= 1 {
			t.Fatalf("bad pid %q", b)
		}
		deadline := time.Now().Add(time.Second)
		for groupAlive(pgid) {
			if time.Now().After(deadline) {
				t.Fatalf("process group %d still has live members after the call returned", pgid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	t.Run("flood", func(t *testing.T) {
		const limit = 64 << 10
		exe := script(t, "exec yes aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		start := time.Now()
		out, err := runHardened(exe, nil, baseEnv, 5*time.Second, limit)
		var oe *overflowError
		if !errors.As(err, &oe) || !strings.Contains(err.Error(), "output exceeds 65536 bytes") {
			t.Fatalf("err = %v, want an overflow error", err)
		}
		if len(out) > limit+4096 {
			t.Fatalf("kept %d bytes, want at most the cap plus one write chunk", len(out))
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("flood took %s: the cap did not stop it", d)
		}
	})

	t.Run("normal", func(t *testing.T) {
		exe := script(t, `printf 'hello %s\n' "$1"`)
		out, err := runHardened(exe, []string{"world"}, baseEnv, 2*time.Second, ManifestLimit)
		if err != nil || string(out) != "hello world\n" {
			t.Fatalf("out = %q, err = %v", out, err)
		}
	})

	t.Run("exit status", func(t *testing.T) {
		exe := script(t, "echo partial\nexit 3")
		out, err := runHardened(exe, nil, baseEnv, 2*time.Second, ManifestLimit)
		if err == nil || !strings.Contains(err.Error(), "exit status 3") {
			t.Fatalf("err = %v, want exit status 3", err)
		}
		if string(out) != "partial\n" {
			t.Fatalf("out = %q", out)
		}
	})

	t.Run("stdin is /dev/null", func(t *testing.T) {
		exe := script(t, "cat\necho done")
		out, err := runHardened(exe, nil, baseEnv, 2*time.Second, ManifestLimit)
		if err != nil || string(out) != "done\n" {
			t.Fatalf("out = %q, err = %v", out, err)
		}
	})

	t.Run("lingering background child is not left running", func(t *testing.T) {
		// The add-on exits at once but leaves a child holding stdout. The call must
		// return promptly and must not leave that child behind.
		pidFile := filepath.Join(t.TempDir(), "pid")
		exe := script(t, "echo $$ > '"+pidFile+"'\nsleep 30 &\necho ok")
		start := time.Now()
		out, err := runHardened(exe, nil, baseEnv, 2*time.Second, ManifestLimit)
		if err != nil || string(out) != "ok\n" {
			t.Fatalf("out = %q, err = %v", out, err)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("took %s, want the 200 ms wait delay, not the timeout", d)
		}
		b, rerr := os.ReadFile(pidFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		pgid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		deadline := time.Now().Add(time.Second)
		for groupAlive(pgid) {
			if time.Now().After(deadline) {
				t.Fatalf("a background child of group %d survived the call", pgid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

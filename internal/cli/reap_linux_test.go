//go:build linux

package cli

import (
	"os/exec"
	"testing"
)

func TestStatPPID(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want int
		ok   bool
	}{
		{"plain", "1 (sh) S 7 1 1 0", 7, true},
		{"comm with a space and a parenthesis", "42 (a b) c) R 99 42 42", 99, true},
		{"trailing newline", "1 (sh) S 7 1 1 0\n", 7, true},
		{"no parenthesis", "garbage", 0, false},
		{"empty", "", 0, false},
		{"only the state follows", "5 (x)", 0, false},
		{"state but no ppid", "5 (x) S", 0, false},
		{"ppid not a number", "5 (x) S abc 1", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := statPPID([]byte(tc.in))
			if got != tc.want || ok != tc.ok {
				t.Fatalf("statPPID(%q) = %d, %v; want %d, %v", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestChildPIDs: a child of the test process is listed. The test never calls
// stopLeftovers: that would signal every child of the test binary.
func TestChildPIDs(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skipf("no sleep: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	for _, pid := range childPIDs() {
		if pid == cmd.Process.Pid {
			return
		}
	}
	t.Fatalf("childPIDs() = %v, want it to contain the started child %d", childPIDs(), cmd.Process.Pid)
}

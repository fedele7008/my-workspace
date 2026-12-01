//go:build unix

package kubeaddon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// processAlive reports whether pid names a process that has not exited.
func processAlive(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func killPid(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }

// TestRelayKillsGroup (B-IN-04): when the Tab relay or doctor's version probe
// runs out of time, everything kubectl started goes too (a credential plugin
// such as aws eks get-token), not only kubectl: repeated Tab presses must not
// pile up orphans. The fake kubectl starts a child, records its pid and waits.
func TestRelayKillsGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := "#!/bin/sh\nsleep 30 &\necho $! > " + pidFile + "\nwait\n"
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	old := lookKubectl
	lookKubectl = func() (string, error) { return filepath.Join(dir, "kubectl"), nil }
	t.Cleanup(func() { lookKubectl = old })

	for name, run := range map[string]func(context.Context) error{
		"relay": func(ctx context.Context) error { _, err := kubectlRelay(ctx, []string{"get", "pods", ""}); return err },
		"probe": func(ctx context.Context) error { _, err := kubectlVersion(ctx); return err },
	} {
		t.Run(name, func(t *testing.T) {
			_ = os.Remove(pidFile)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if err := run(ctx); err == nil {
				t.Fatal("a kubectl that hangs gave no error")
			}
			data, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatalf("the fake kubectl did not start its child: %v", err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = killPid(pid) })
			deadline := time.Now().Add(3 * time.Second)
			for processAlive(pid) {
				if time.Now().After(deadline) {
					t.Fatalf("kubectl's child %d outlived the timeout", pid)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

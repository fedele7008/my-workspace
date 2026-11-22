//go:build !linux

package cli

import (
	"os/exec"
	"syscall"
)

// termState is the terminal snapshot of tty_linux.go. Core targets Linux only;
// elsewhere (the macOS development host) nothing is snapshotted or restored.
type termState struct{}

func snapshotTerminal() *termState { return nil }

func (s *termState) restore() {}

func (s *termState) close() {}

// handOff gives child a process group of its own; there is no terminal to hand
// over off Linux.
func (s *termState) handOff(child *exec.Cmd) {
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// reclaim has nothing to take back off Linux.
func (s *termState) reclaim() bool { return true }

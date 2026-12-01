//go:build unix

package kubeaddon

import (
	"errors"
	"os/exec"
	"syscall"
)

// ownGroup makes cmd lead its own process group and, when its context ends,
// kills the whole group: kubectl and anything it started, such as an exec
// credential plugin (aws eks get-token, kubelogin), which a kill of kubectl
// alone would leave running (B-IN-04). Call it before cmd starts.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// cmd leads its group (Setpgid), so -pid names the group.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
}

// killGroup kills what is left of cmd's group after it ran: kubectl exited,
// but a child it started may still hold the output pipe (exec.ErrWaitDelay).
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

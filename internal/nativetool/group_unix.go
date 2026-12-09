//go:build !windows

package nativetool

import (
	"os/exec"
	"syscall"
	"time"
)

// group runs cmd in a process group of its own, which its context's end stops whole: a terminate, then a kill
// after grace while cmd has not exited. A tool's own children, a shim's or a wrapper's, go with it.
func group(cmd *exec.Cmd, exited <-chan struct{}) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		pid := cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		go func() {
			select {
			case <-exited:
			case <-time.After(grace):
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		}()
		return nil
	}
}

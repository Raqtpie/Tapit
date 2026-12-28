//go:build unix

package cc

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

// A shell launched by an owned CLI may still hold the pipe open. Limit both
// cancellation and final cleanup to this new process group, never Desktop's.
func startCLIProcess(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stop := sync.OnceValue(func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	})
	cmd.Cancel = stop
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() { _ = stop() }, nil
}

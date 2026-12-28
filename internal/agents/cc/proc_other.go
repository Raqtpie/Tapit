//go:build !unix && !windows

package cc

import "os/exec"

func startCLIProcess(cmd *exec.Cmd) (func(), error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {}, nil
}

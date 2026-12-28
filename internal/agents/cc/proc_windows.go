//go:build windows

package cc

import (
	"os/exec"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Keep the job handle in the parent. Killing only the CLI would leave tools
// holding its pipes. A job assignment failure is a failed launch.
func startCLIProcess(cmd *exec.Cmd) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	closeJob := func() { _ = windows.CloseHandle(job) }
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		closeJob()
		return nil, err
	}
	var assigned atomic.Bool
	cmd.Cancel = func() error {
		if !assigned.Load() {
			return cmd.Process.Kill()
		}
		return windows.TerminateJobObject(job, 1)
	}
	if err := cmd.Start(); err != nil {
		closeJob()
		return nil, err
	}
	var attach error
	err = cmd.Process.WithHandle(func(h uintptr) {
		attach = windows.AssignProcessToJobObject(job, windows.Handle(h))
	})
	if err == nil {
		err = attach
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		closeJob()
		return nil, err
	}
	assigned.Store(true)
	return closeJob, nil
}

//go:build windows

package services

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func configureSkillExecCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = 2 * time.Second
}

func runSkillExecCmd(_ context.Context, cmd *exec.Cmd) error {
	job, jobErr := windows.CreateJobObject(nil, nil)
	if jobErr == nil {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(
			job,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err != nil {
			_ = windows.CloseHandle(job)
			job = 0
		}
	}
	if job != 0 {
		defer windows.CloseHandle(job)
		cmd.Cancel = func() error {
			_ = windows.TerminateJobObject(job, 1)
			if cmd.Process != nil {
				return cmd.Process.Kill()
			}
			return nil
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if job != 0 && cmd.Process != nil {
		if proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
			_ = windows.AssignProcessToJobObject(job, proc)
			_ = windows.CloseHandle(proc)
		}
	}
	return cmd.Wait()
}

func isSkillExecutable(_ os.FileInfo) bool {
	return true
}

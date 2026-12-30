package main

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/tonyflux/pkp/internal/i18n"
)

const restartHandleEnv = "PKP_INTERNAL_RESTART_PARENT"

// Wails beta.28 destroys its message window but leaves the single-instance
// mutex open until process exit. Pass the child a waitable handle, not a PID
// that could be reused. Only the child waits, before claiming any locks.
func launchRestart(exe string) error {
	parent, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, true, uint32(os.Getpid()))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(parent)}}
	cmd.Env = append(os.Environ(), restartHandleEnv+"="+strconv.FormatUint(uint64(parent), 10))
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func waitForRestartParent() {
	value, ok := os.LookupEnv(restartHandleEnv)
	if !ok {
		return
	}
	os.Unsetenv(restartHandleEnv)
	n, err := strconv.ParseUint(value, 10, strconv.IntSize)
	if err != nil || n == 0 || len(os.Args) != 1 {
		return
	}
	parent := windows.Handle(n)
	if pid, err := windows.GetProcessId(parent); err != nil || int(pid) != os.Getppid() {
		return
	}
	result, err := windows.WaitForSingleObject(parent, 15000)
	windows.CloseHandle(parent)
	if err != nil || result != windows.WAIT_OBJECT_0 {
		if err == nil {
			err = windows.ERROR_TIMEOUT
		}
		i18n.Set(i18n.System())
		restartFailed(err)
		os.Exit(1)
	}
}

func showRestartFailure(message string) {
	body, _ := windows.UTF16PtrFromString(message)
	title, _ := windows.UTF16PtrFromString("PKP")
	_, _ = windows.MessageBox(0, body, title, windows.MB_OK|windows.MB_ICONERROR)
}

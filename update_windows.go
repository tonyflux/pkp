package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/tonyflux/pkp/internal/crashlog"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/update"
)

const installBusyArg = "--pkp-install-busy"

func installerRunning() (bool, error) {
	installerName, _ := windows.UTF16PtrFromString(`Global\PKP.InstallerRunning`)
	installer, err := windows.OpenMutex(windows.SYNCHRONIZE, false, installerName)
	if err == nil {
		windows.CloseHandle(installer)
		return true, nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	return false, err
}

func appRunningSecurityAttributes() *windows.SecurityAttributes {
	// Grant SYNCHRONIZE and MUTEX_MODIFY_STATE/STANDARD_RIGHTS (0x001F0001) to
	// LocalSystem, Administrators, and Authenticated Users so standard and
	// elevated instances can share Global\PKP.ApplicationRunning cleanly.
	sd, err := windows.SecurityDescriptorFromString("D:(A;;0x001F0001;;;SY)(A;;0x001F0001;;;BA)(A;;0x001F0001;;;AU)")
	if err != nil {
		return nil
	}
	var sa windows.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	sa.SecurityDescriptor = sd
	return &sa
}

// NSIS waits for every profile's process, not just the one requesting update.
func holdUpdateInstallLock() (func(), error) {
	if busy, err := installerRunning(); err != nil {
		return nil, err
	} else if busy {
		return nil, update.ErrInstallInProgress
	}

	name, _ := windows.UTF16PtrFromString(`Global\PKP.ApplicationRunning`)
	handle, err := windows.CreateMutex(appRunningSecurityAttributes(), false, name)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// Another user session or an elevated instance owns the mutex; re-check the
		// installer mutex rather than misreporting an unexpected startup crash.
		if busy, checkErr := installerRunning(); checkErr != nil {
			return nil, checkErr
		} else if busy {
			return nil, update.ErrInstallInProgress
		}
		return func() {}, nil
	}
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, err
	}

	if busy, err := installerRunning(); err != nil {
		windows.CloseHandle(handle)
		return nil, err
	} else if busy {
		windows.CloseHandle(handle)
		return nil, update.ErrInstallInProgress
	}
	return func() { windows.CloseHandle(handle) }, nil
}

func runInstallBusyNotice() bool {
	if len(os.Args) != 2 || os.Args[1] != installBusyArg {
		return false
	}
	i18n.Set(i18n.System())
	message, _ := windows.UTF16PtrFromString(i18n.T("PKP 正在安装或更新中，请等待完成并关闭安装程序后再打开。"))
	title, _ := windows.UTF16PtrFromString("PKP")
	_, _ = windows.MessageBox(0, message, title, windows.MB_OK|windows.MB_ICONINFORMATION|windows.MB_SETFOREGROUND)
	return true
}

// Launch the cached helper asynchronously so pkp.exe exits immediately and
// never keeps the install folder locked or blocks NSIS process detection.
func notifyUpdateInstallInProgress() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	helper, err := crashlog.UpdateWatcherExecutable(exe)
	if err != nil {
		return
	}
	cmd := exec.Command(helper, installBusyArg)
	cmd.Dir = filepath.Dir(helper)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

package services

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func shortcutOrigin(dir string, f *os.File) string {
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) != nil || info.FileIndexHigh|info.FileIndexLow == 0 {
		return ""
	}
	return shortcutLocation(fmt.Sprintf("%s\x00%x:%x:%x:%d", dir, info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds()))
}

// Don't show a temporary folder on the desktop during a slow batch.
func makeStageDir(dir *os.File, name string) error {
	h, err := openPublishChild(dir, name, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return err
	}
	return windows.CloseHandle(h)
}

func removeStageDir(dir *os.File, name string) {
	if h, err := openPublishChild(dir, name, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|windows.FILE_DELETE_ON_CLOSE); err == nil {
		windows.CloseHandle(h)
	}
}

func shortcutSingleLink(f *os.File, _ os.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil &&
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 && info.NumberOfLinks == 1
}

package services

import (
	"golang.org/x/sys/windows"
	"os"
	"unsafe"
)

func catalogOpenSkillFile(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}

func catalogOpenDirectory(path string) (*os.File, error) {
	return os.Open(path)
}

func catalogOpenRoot(path string) (*os.Root, error) {
	return os.OpenRoot(path)
}

type catalogRenameInfo struct {
	ReplaceIfExists uint32
	RootDirectory   windows.Handle
	FileNameLength  uint32
	FileName        [1]uint16
}

func catalogPublish(root *os.File, from, to string) error {
	name, err := windows.NewNTUnicodeString(from)
	if err != nil {
		return err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(root.Fd()), ObjectName: name}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, windows.DELETE|windows.SYNCHRONIZE, &oa, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	target, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	n := (len(target) - 1) * 2
	var layout catalogRenameInfo
	buffer := make([]byte, max(int(unsafe.Sizeof(layout)), int(unsafe.Offsetof(layout.FileName))+n))
	info := (*catalogRenameInfo)(unsafe.Pointer(&buffer[0]))
	info.RootDirectory = windows.Handle(root.Fd())
	info.FileNameLength = uint32(n)
	copy(unsafe.Slice(&info.FileName[0], len(target)-1), target[:len(target)-1])
	return windows.NtSetInformationFile(handle, &status, &buffer[0], uint32(len(buffer)), windows.FileRenameInformation)
}

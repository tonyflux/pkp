package services

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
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
	return renameExclusive(root, from, root, to, windows.FILE_DIRECTORY_FILE)
}

func publishNoReplace(src *os.File, from string, dst *os.File, to string) error {
	return renameExclusive(src, from, dst, to, windows.FILE_NON_DIRECTORY_FILE)
}

func openPublishChild(root *os.File, child string, mode, flags uint32) (windows.Handle, error) {
	return openPublishHandle(root, child, mode, flags, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
}

func openPublishHandle(root *os.File, child string, mode, flags, access, share uint32) (windows.Handle, error) {
	name, err := windows.NewNTUnicodeString(child)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(root.Fd()), ObjectName: name}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	var attrs uint32
	if mode == windows.FILE_CREATE && flags&windows.FILE_DIRECTORY_FILE != 0 {
		attrs = windows.FILE_ATTRIBUTE_HIDDEN
	}
	err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE, &oa, &status, nil, attrs,
		share, mode, flags|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	return handle, err
}

func renameExclusive(root *os.File, from string, dst *os.File, to string, kind uint32) error {
	handle, err := openPublishChild(root, from, windows.FILE_OPEN, kind)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return renameHandleExclusive(handle, dst, to)
}

func renameHandleExclusive(handle windows.Handle, dst *os.File, to string) error {
	target, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	n := (len(target) - 1) * 2
	var layout catalogRenameInfo
	buffer := make([]byte, max(int(unsafe.Sizeof(layout)), int(unsafe.Offsetof(layout.FileName))+n))
	info := (*catalogRenameInfo)(unsafe.Pointer(&buffer[0]))
	info.RootDirectory = windows.Handle(dst.Fd())
	info.FileNameLength = uint32(n)
	copy(unsafe.Slice(&info.FileName[0], len(target)-1), target[:len(target)-1])
	var status windows.IO_STATUS_BLOCK
	err = windows.NtSetInformationFile(handle, &status, &buffer[0], uint32(len(buffer)), windows.FileRenameInformation)
	if err == windows.STATUS_OBJECT_NAME_COLLISION {
		return os.ErrExist
	}
	return err
}

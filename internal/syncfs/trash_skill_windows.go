//go:build windows

package syncfs

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/tonyflux/pkp/internal/i18n"
	"golang.org/x/sys/windows"
)

func trashSkill(root, name string, expectedRoot, expectedItem os.FileInfo) error {
	return trashSkillWindows(root, name, expectedRoot, expectedItem, Trash)
}

// Open a child relative to the held root, without following its final reparse point.
func openSkillChild(parent windows.Handle, name string, access, share uint32) (windows.Handle, error) {
	u, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return windows.InvalidHandle, ErrUnsafePath
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: u}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE, &attrs, &status, nil, 0,
		share, windows.FILE_OPEN,
		windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return handle, nil
}

func renameSkillHandle(source, parent windows.Handle, name string) error {
	filename, err := windows.UTF16FromString(name)
	if err != nil {
		return ErrUnsafePath
	}
	filename = filename[:len(filename)-1]
	var header struct {
		Replace uint32
		Root    windows.Handle
		Length  uint32
		Name    [1]uint16
	}
	offset := unsafe.Offsetof(header.Name)
	data := make([]byte, max(int(unsafe.Sizeof(header)), int(offset)+2*len(filename)))
	payload := (*struct {
		Replace uint32
		Root    windows.Handle
		Length  uint32
	})(unsafe.Pointer(&data[0]))
	payload.Root = parent
	payload.Length = uint32(2 * len(filename))
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&data[offset])), len(filename)), filename)
	var status windows.IO_STATUS_BLOCK
	return windows.NtSetInformationFile(source, &status, &data[0], uint32(len(data)), windows.FileRenameInformation)
}

func trashSkillWindows(root, name string, expectedRoot, expectedItem os.FileInfo, recycle func(string) error) error {
	if !expectedItem.IsDir() && expectedItem.Mode()&os.ModeSymlink == 0 {
		return ErrUnsafePath
	}
	if err := checkComponents(root); err != nil {
		return err
	}
	rootPath, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return ErrUnsafePath
	}
	rootHandle, err := windows.CreateFile(rootPath, windows.FILE_READ_ATTRIBUTES|windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return pathError(root, err)
	}
	defer windows.CloseHandle(rootHandle)
	info, err := os.Stat(root)
	if err != nil || !os.SameFile(info, expectedRoot) {
		return ErrRootChanged
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	stageName := fmt.Sprintf("pkp-trash-%x", nonce)
	stagePath := filepath.Join(root, stageName)
	if err := os.Mkdir(stagePath, 0700); err != nil {
		return pathError(stagePath, err)
	}
	stageHandle, err := openSkillChild(rootHandle, stageName, windows.FILE_READ_ATTRIBUTES|windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return fmt.Errorf("%w: empty staging directory at %s", pathError(stagePath, err), stagePath)
	}
	stageFile := os.NewFile(uintptr(stageHandle), stagePath)
	if stageFile == nil {
		windows.CloseHandle(stageHandle)
		return fmt.Errorf("%w: empty staging directory at %s", ErrUnavailable, stagePath)
	}
	defer stageFile.Close()
	stageInfo, err := os.Lstat(stagePath)
	if err != nil || !stageInfo.IsDir() || isReparse(stageInfo) || !os.SameFile(stageInfo, stageInfo) {
		return fmt.Errorf("%w: empty staging directory at %s", ErrUnstable, stagePath)
	}
	stageOpenInfo, err := stageFile.Stat()
	if err != nil || !os.SameFile(stageOpenInfo, stageInfo) {
		return fmt.Errorf("%w: staging directory at %s", ErrUnstable, stagePath)
	}
	removeStage := func() {
		current, err := os.Lstat(stagePath)
		if err == nil && os.SameFile(current, stageInfo) {
			_ = stageFile.Close()
			_ = os.Remove(stagePath)
		}
	}
	item, err := openSkillChild(rootHandle, name, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		removeStage()
		return pathError(filepath.Join(root, name), err)
	}
	// os.File.Stat on the no-follow handle records file ID immediately, including
	// when the item itself is a symbolic link.
	itemFile := os.NewFile(uintptr(item), filepath.Join(root, name))
	if itemFile == nil {
		windows.CloseHandle(item)
		removeStage()
		return ErrUnavailable
	}
	itemInfo, err := itemFile.Stat()
	defer itemFile.Close()
	if err != nil || !os.SameFile(itemInfo, expectedItem) || itemInfo.Mode().Type() != expectedItem.Mode().Type() {
		removeStage()
		return ErrUnstable
	}
	if err := renameSkillHandle(item, stageHandle, name); err != nil {
		removeStage()
		return pathError(filepath.Join(root, name), err)
	}
	recoveryPath := filepath.Join(stagePath, name)
	rollback := func(cause error) error {
		if err := renameSkillHandle(item, rootHandle, name); err != nil {
			return i18n.Errorf("移回失败，项目可能位于 %s（根目录也可能已移动）：%w", recoveryPath, cause)
		}
		_ = itemFile.Close()
		removeStage()
		return cause
	}
	actualStage, err := os.Lstat(stagePath)
	if err != nil || !os.SameFile(actualStage, stageInfo) {
		return rollback(ErrUnstable)
	}
	if err := itemFile.Close(); err != nil {
		return i18n.Errorf("移回失败，项目可能位于 %s（根目录也可能已移动）：%w", recoveryPath, err)
	}
	if err := stageFile.Close(); err != nil {
		return i18n.Errorf("移回失败，项目可能位于 %s（根目录也可能已移动）：%w", recoveryPath, err)
	}
	if err := recycle(stagePath); err != nil {
		current, statErr := os.Lstat(stagePath)
		if statErr == nil && os.SameFile(current, stageInfo) {
			moved, statErr := os.Lstat(recoveryPath)
			if statErr == nil && os.SameFile(moved, expectedItem) {
				stage, openErr := openSkillChild(rootHandle, stageName, windows.FILE_READ_ATTRIBUTES|windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
				if openErr == nil {
					stageFile := os.NewFile(uintptr(stage), stagePath)
					opened, statErr := stageFile.Stat()
					if statErr == nil && os.SameFile(opened, stageInfo) {
						itemHandle, itemErr := openSkillChild(stage, name, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
						if itemErr == nil {
							itemFile := os.NewFile(uintptr(itemHandle), recoveryPath)
							itemInfo, itemErr := itemFile.Stat()
							if itemErr == nil && os.SameFile(itemInfo, expectedItem) && renameSkillHandle(itemHandle, rootHandle, name) == nil {
								itemFile.Close()
								stageFile.Close()
								_ = os.Remove(stagePath)
								return i18n.Errorf("系统回收站操作失败，项目可能已经移入回收站：%w", err)
							}
							itemFile.Close()
						}
					}
					stageFile.Close()
				}
			}
		}
		return i18n.Errorf("操作未完成，项目可能位于 %s 或系统回收站：%w", recoveryPath, err)
	}
	return nil
}

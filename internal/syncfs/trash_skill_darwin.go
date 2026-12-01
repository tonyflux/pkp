//go:build darwin && cgo

package syncfs

/*
#include <stdlib.h>
#include "platform_darwin.h"
*/
import "C"

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/tonyflux/pkp/internal/i18n"
	"golang.org/x/sys/unix"
)

func trashSkill(root, name string, expectedRoot, expectedItem os.FileInfo) error {
	return trashSkillDarwin(root, name, expectedRoot, expectedItem, func(path string) error {
		p := C.CString(path)
		defer C.free(unsafe.Pointer(p))
		if code := C.pkp_sync_trash(p); code != 0 {
			return pathError(path, syscall.Errno(code))
		}
		return nil
	})
}

func trashSkillDarwin(root, name string, expectedRoot, expectedItem os.FileInfo, recycle func(string) error) error {
	from, err := openNoFollow(root)
	if err != nil {
		return pathError(root, err)
	}
	defer from.Close()
	rootInfo, err := from.Stat()
	if err != nil {
		return pathError(root, err)
	}
	if !rootInfo.IsDir() || !os.SameFile(rootInfo, expectedRoot) {
		return ErrRootChanged
	}
	if !expectedItem.IsDir() && expectedItem.Mode()&os.ModeSymlink == 0 {
		return ErrUnsafePath
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return pathError(root, err)
	}
	stageName := fmt.Sprintf("pkp-trash-%x", nonce)
	stagePath := filepath.Join(root, stageName)
	if err = unix.Mkdirat(int(from.Fd()), stageName, 0700); err != nil {
		return pathError(stagePath, err)
	}
	fd, err := unix.Openat(int(from.Fd()), stageName, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("%w: empty staging directory at %s", pathError(stagePath, err), stagePath)
	}
	stage := os.NewFile(uintptr(fd), stagePath)
	defer stage.Close()
	stageInfo, err := stage.Stat()
	if err != nil {
		return fmt.Errorf("%w: empty staging directory at %s", pathError(stagePath, err), stagePath)
	}
	var stageEntry unix.Stat_t
	stageStat, ok := stageInfo.Sys().(*syscall.Stat_t)
	if !ok || unix.Fstatat(int(from.Fd()), stageName, &stageEntry, unix.AT_SYMLINK_NOFOLLOW) != nil || stageEntry.Dev != stageStat.Dev || stageEntry.Ino != stageStat.Ino || stageInfo.Mode().Perm() != 0700 {
		return fmt.Errorf("%w: staging directory at %s", ErrUnstable, stagePath)
	}
	removeStage := func() {
		var current unix.Stat_t
		original, ok := stageInfo.Sys().(*syscall.Stat_t)
		if ok && unix.Fstatat(int(from.Fd()), stageName, &current, unix.AT_SYMLINK_NOFOLLOW) == nil && current.Dev == original.Dev && current.Ino == original.Ino {
			_ = unix.Unlinkat(int(from.Fd()), stageName, unix.AT_REMOVEDIR)
		}
	}
	rename := func(a *os.File, an string, b *os.File, bn string) error {
		ca, cb := C.CString(an), C.CString(bn)
		defer C.free(unsafe.Pointer(ca))
		defer C.free(unsafe.Pointer(cb))
		if code := C.pkp_sync_rename(C.int(a.Fd()), ca, C.int(b.Fd()), cb); code != 0 {
			return syscall.Errno(code)
		}
		return nil
	}
	itemPath := filepath.Join(root, name)
	info, err := os.Lstat(itemPath)
	if err != nil || !os.SameFile(info, expectedItem) || info.Mode().Type() != expectedItem.Mode().Type() {
		removeStage()
		return ErrUnstable
	}
	currentRoot, err := openNoFollow(root)
	if err != nil {
		removeStage()
		return pathError(root, err)
	}
	currentInfo, err := currentRoot.Stat()
	currentRoot.Close()
	if err != nil || !os.SameFile(currentInfo, expectedRoot) {
		removeStage()
		return ErrRootChanged
	}
	if err = rename(from, name, stage, name); err != nil {
		removeStage()
		return pathError(itemPath, err)
	}
	recoveryPath := filepath.Join(stagePath, name)
	rollback := func(cause error) error {
		if e := rename(stage, name, from, name); e != nil {
			return i18n.Errorf("移回失败，项目可能位于 %s（根目录也可能已移动）：%w", recoveryPath, cause)
		}
		removeStage()
		return cause
	}
	var moved unix.Stat_t
	if err = unix.Fstatat(int(stage.Fd()), name, &moved, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return rollback(pathError(recoveryPath, err))
	}
	expected, ok := expectedItem.Sys().(*syscall.Stat_t)
	if !ok || moved.Dev != expected.Dev || moved.Ino != expected.Ino {
		return rollback(ErrUnstable)
	}
	// Foundation receives the container, never a potentially followed symlink.
	// Its Put Back restores the container; the child must then be moved out.
	currentStage, err := openNoFollow(stagePath)
	if err != nil {
		return rollback(pathError(stagePath, err))
	}
	currentInfo, err = currentStage.Stat()
	currentStage.Close()
	if err != nil || !os.SameFile(currentInfo, stageInfo) {
		return rollback(ErrUnstable)
	}
	if err = recycle(stagePath); err != nil {
		return rollback(i18n.Errorf("系统回收站操作失败，项目可能已经移入回收站：%w", err))
	}
	return nil
}

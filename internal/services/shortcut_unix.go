//go:build unix

package services

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

type shortcutPlatform struct{}

func (b *shortcutBatch) shortcutData(category, key string) ([]byte, error) {
	return []byte(shortcutMagic + key), nil
}

// Only Windows needs an explicit desktop refresh after a batch.
func shortcutsCreated(string) {}

func makeStageDir(dir *os.File, name string) error {
	return unix.Mkdirat(int(dir.Fd()), name, 0o700)
}

// Do not unlink a file substituted for the staging directory.
func removeStageDir(dir *os.File, name string) {
	_ = unix.Unlinkat(int(dir.Fd()), name, unix.AT_REMOVEDIR)
}

func shortcutSingleLink(_ *os.File, info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Nlink == 1
}

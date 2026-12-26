package services

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func shortcutOrigin(dir string, f *os.File) string {
	var st unix.Statx_t
	const mask = unix.STATX_INO | unix.STATX_BTIME
	if unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, mask, &st) != nil || st.Mask&mask != mask || st.Ino == 0 {
		return ""
	}
	return shortcutLocation(fmt.Sprintf("%s\x00%x:%x:%x:%d:%d", dir, st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec))
}

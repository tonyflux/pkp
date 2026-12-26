package services

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
	"golang.org/x/text/unicode/norm"
)

func shortcutOrigin(dir string, f *os.File) string {
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Ino == 0 {
		return ""
	}
	// Finder may decompose accented characters in the folder name too.
	return shortcutLocation(fmt.Sprintf("%s\x00%x:%x:%d:%d", norm.NFC.String(dir), st.Dev, st.Ino, st.Btim.Sec, st.Btim.Nsec))
}

package services

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/text/unicode/norm"

	"github.com/tonyflux/pkp/internal/syncfs"
)

type shortcutIdentity struct {
	origin   string
	dir      string
	dev      int32
	inode    uint64
	birth    unix.Timespec
	rootData bool
}

// Only a batch's pinned staging directory can share a lookup. Opens use a fresh
// value, so a later mount cannot inherit another disk's UUID.
type shortcutVolume struct {
	dev             int32
	uuid            string
	known, rootData bool
}

func (v *shortcutVolume) load(f *os.File, dev int32, lookup func(*os.File) (string, bool, error)) error {
	if v.known {
		if v.dev != dev {
			return errShortcutMoved
		}
		return nil
	}
	uuid, rootData, err := lookup(f)
	if err != nil && err != syncfs.ErrUnsupported {
		return errShortcutVolume
	}
	*v = shortcutVolume{dev: dev, uuid: uuid, rootData: rootData, known: true}
	return nil
}

func identifyShortcut(dir string, f *os.File, volume *shortcutVolume) (shortcutIdentity, error) {
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Ino == 0 {
		return shortcutIdentity{}, errShortcutVolume
	}
	if err := volume.load(f, st.Dev, syncfs.FileVolumeUUID); err != nil {
		return shortcutIdentity{}, err
	}
	return darwinShortcutIdentity(dir, &st, volume.uuid, volume.rootData), nil
}

const volumeOriginPrefix = "uuid:"

func darwinShortcutIdentity(dir string, st *unix.Stat_t, volume string, rootData bool) shortcutIdentity {
	id := shortcutIdentity{dir: norm.NFC.String(dir), dev: st.Dev, inode: st.Ino, birth: st.Btim, rootData: rootData}
	if volume == "" {
		// Keep the old file-level binding on filesystems without a UUID.
		id.origin = id.deviceOrigin(st.Dev)
	} else {
		id.origin = volumeOriginPrefix + shortcutLocation(fmt.Sprintf("%s\x00%s:%x:%d:%d", id.dir, volume, id.inode, id.birth.Sec, id.birth.Nsec))
	}
	return id
}

func (id shortcutIdentity) deviceOrigin(dev int32) string {
	return shortcutLocation(fmt.Sprintf("%s\x00%x:%x:%d:%d", id.dir, dev, id.inode, id.birth.Sec, id.birth.Nsec))
}

// Only an unversioned device digest may be upgraded to a stable UUID.
func (id shortcutIdentity) legacyDevice(saved string) bool {
	return len(saved) == 64 && strings.HasPrefix(id.origin, volumeOriginPrefix) && lowerHex(saved)
}

func (id shortcutIdentity) matches(saved string) bool {
	return saved == id.origin || id.legacyDevice(saved) && id.matchesDevice(saved, shortcutMounts)
}

func shortcutMounts() []unix.Statfs_t {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || n == 0 {
		return nil
	}
	mounts := make([]unix.Statfs_t, n)
	n, err = unix.Getfsstat(mounts, unix.MNT_NOWAIT)
	if err != nil {
		return nil
	}
	return mounts[:min(n, len(mounts))]
}

func (id shortcutIdentity) matchesDevice(saved string, list func() []unix.Statfs_t) bool {
	if saved == id.deviceOrigin(id.dev) {
		return true
	}
	// A system APFS mount (e.g. Preboot) can inherit Data's old number at boot.
	// Check the entire fingerprint, never just the path or device number.
	if !id.rootData || id.birth.Sec <= 0 {
		return false
	}
	mounts := list()
	for i := range mounts {
		m := &mounts[i]
		if m.Flags&unix.MNT_LOCAL == 0 || m.Fsid.Val[0] == id.dev || unix.ByteSliceToString(m.Fstypename[:]) != "apfs" {
			continue
		}
		if m.Flags&unix.MNT_ROOTFS == 0 && !strings.HasPrefix(unix.ByteSliceToString(m.Mntonname[:]), "/System/Volumes/") {
			continue
		}
		if saved == id.deviceOrigin(m.Fsid.Val[0]) {
			return true
		}
	}
	return false
}

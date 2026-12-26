package services

import (
	_ "embed"

	"golang.org/x/sys/unix"

	"github.com/tonyflux/pkp/internal/lanshare"
)

// Rez -useDF with one 'icns' resource (kCustomIconResource, -16455) per file.
// Use the prebuilt forks directly: no AppKit, image decoding or thumbnail URLs.
var (
	//go:embed shortcuticons/folder.rsrc
	folderIcon []byte
	//go:embed shortcuticons/image.rsrc
	imageIcon []byte
	//go:embed shortcuticons/video.rsrc
	videoIcon []byte
	//go:embed shortcuticons/audio.rsrc
	audioIcon []byte
	//go:embed shortcuticons/document.rsrc
	documentIcon []byte
	//go:embed shortcuticons/archive.rsrc
	archiveIcon []byte
	//go:embed shortcuticons/other.rsrc
	otherIcon []byte
)

func shortcutIcon(e *Entry) []byte {
	switch shortcutCategory(e) {
	case "folder":
		return folderIcon
	case "video":
		return videoIcon
	case "audio":
		return audioIcon
	case "archive":
		return archiveIcon
	case "image":
		return imageIcon
	case "document":
		return documentIcon
	}
	return otherIcon
}

// The shortcut is usable without an icon. Only decorate an original local
// reference; never follow a replacement path or overwrite a user's icon.
func ensureShortcutIcon(path, key string, entry *Entry) {
	f, err := lanshare.OpenNoFollow(path, false)
	if err != nil {
		return
	}
	defer f.Close()
	fd := int(f.Fd())
	const finder, fork = "com.apple.FinderInfo", "com.apple.ResourceFork"
	var info [32]byte
	_, err = unix.Fgetxattr(fd, finder, info[:])
	if err != nil && err != unix.ENOATTR || info[8]&0x04 != 0 {
		return
	}
	data, err := readShortcutFile(f, int64(len(shortcutMagic)+len(key)))
	if err != nil || string(data) != shortcutMagic+key {
		return
	}
	// NODEFAULT avoids creating ._ sidecars on non-native volumes.
	if unix.Fsetxattr(fd, fork, shortcutIcon(entry), unix.XATTR_CREATE|unix.XATTR_NODEFAULT) != nil {
		return
	}
	info[8] |= 0x04 // kHasCustomIcon (0x0400, big endian)
	if unix.Fsetxattr(fd, finder, info[:], unix.XATTR_NODEFAULT) != nil {
		_ = unix.Fremovexattr(fd, fork)
	}
}

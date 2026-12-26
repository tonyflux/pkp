package services

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/tonyflux/pkp/internal/drive"
)

func TestShortcutFinderIcons(t *testing.T) {
	cases := map[string]struct {
		name string
		icon []byte
	}{
		"folder": {"folder.mp4", folderIcon}, "image": {"photo", imageIcon}, "video": {"film.MKV", videoIcon},
		"audio": {"song.flac", audioIcon}, "document": {"book.pdf", documentIcon},
		"archive": {"data.zip", archiveIcon}, "other": {"data.bin", otherIcon},
	}
	d, s := shortcutFixture(t, func(id string) drive.File {
		f := shortcutVideo(id)
		f.Name = cases[id].name
		if id == "folder" {
			f.Kind = drive.KindFolder
		}
		if id == "image" {
			f.MimeType = "image/jpeg"
		}
		return f
	})
	dir := t.TempDir()
	seen := make(map[string]bool)
	for id, tc := range cases {
		name, err := exportOne(t.Context(), d, s.key, id, dir)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		var info [32]byte
		if _, err := unix.Getxattr(path, "com.apple.FinderInfo", info[:]); err != nil || info[8]&4 == 0 {
			t.Fatalf("%s missing custom icon flag: %v", name, err)
		}
		fork := make([]byte, len(tc.icon))
		if n, err := unix.Getxattr(path, "com.apple.ResourceFork", fork); err != nil || n != len(fork) || !bytes.Equal(fork, tc.icon) || seen[string(fork)] {
			t.Fatalf("%s missing or indistinguishable type icon: %v", name, err)
		}
		seen[string(fork)] = true
	}
}

func TestShortcutIconOnlyBackfillsOriginal(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	dir := t.TempDir()
	name, err := exportOne(t.Context(), d, s.key, "video", dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	body, err := os.ReadFile(path)
	if err != nil || len(body) != 37 {
		t.Fatalf("shortcut contents: %d bytes, %v", len(body), err)
	}
	for _, attr := range []string{"com.apple.ResourceFork", "com.apple.FinderInfo"} {
		if err := unix.Removexattr(path, attr); err != nil {
			t.Fatal(err)
		}
	}
	copyPath := filepath.Join(dir, "copy.pkp")
	if err := os.WriteFile(copyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ResolveShortcut(t.Context(), copyPath); err != nil || !got.Confirm {
		t.Fatalf("copied shortcut: %+v, %v", got, err)
	}
	if _, err := unix.Getxattr(copyPath, "com.apple.ResourceFork", nil); err != unix.ENOATTR {
		t.Fatalf("modified unconfirmed copy: %v", err)
	}
	if got, err := d.ResolveShortcut(t.Context(), path); err != nil || got.Confirm {
		t.Fatalf("old shortcut: %+v, %v", got, err)
	}
	ensureShortcutIcon(path, string(body[len(shortcutMagic):]), &Entry{Category: "image"})
	fork := make([]byte, len(videoIcon))
	if _, err := unix.Getxattr(path, "com.apple.ResourceFork", fork); err != nil || !bytes.Equal(fork, videoIcon) {
		t.Fatalf("old icon not filled or existing icon overwritten: %v", err)
	}
}

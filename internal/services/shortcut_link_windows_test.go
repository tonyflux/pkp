package services

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsShortcutShell(t *testing.T) {
	config := filepath.Join(t.TempDir(), "示例 · Café")
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := shortcutRoot(config)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	b := shortcutBatch{config: config, private: root}
	const key = "0123456789abcdef0123456789abcdef"
	for _, category := range []string{"folder", "image", "video", "audio", "document", "archive", "other"} {
		data, err := b.shortcutData(category, key)
		if err != nil || shellLinkKey(data) != key {
			t.Fatalf("%s: shell link did not round-trip: %v", category, err)
		}
		icon := filepath.Join(config, "shortcut-v1-"+category+".ico")
		u, err := windows.UTF16FromString(icon)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := binary.Append(nil, binary.LittleEndian, u[:len(u)-1])
		if err != nil || !bytes.Contains(data, encoded) {
			t.Fatalf("%s: missing Unicode icon path", category)
		}
		if raw, err := os.ReadFile(icon); err != nil || !bytes.HasPrefix(raw, []byte{0, 0, 1, 0}) {
			t.Fatalf("%s: missing icon: %v", category, err)
		}
	}
}

func TestWindowsShortcutIconConcurrentPublishAndRepair(t *testing.T) {
	const name = "shortcut-v1-video.ico"
	want, err := shortcutIcons.ReadFile("shortcuticons/video.ico")
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(want)
	corrupt[len(corrupt)-1] ^= 1
	for _, initial := range [][]byte{nil, {}, want[:12], corrupt} {
		dir := t.TempDir()
		root, err := shortcutRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		if initial != nil {
			if err := root.WriteFile(name, initial, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		start := make(chan struct{})
		results := make(chan error, 8)
		for range cap(results) {
			go func() {
				<-start
				results <- installShortcutIcon(root, name, want)
			}()
		}
		close(start)
		for range cap(results) {
			if err := <-results; err != nil {
				t.Errorf("initial size %d: %v", len(initial), err)
			}
		}
		if got, err := root.ReadFile(name); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("initial size %d: incorrect icon: %v", len(initial), err)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
			t.Fatalf("leaked staging file: %v, %v", files, err)
		}
	}
}

func TestWindowsShortcutIconRejectsLinksAndReplacements(t *testing.T) {
	const name = "shortcut-v1-video.ico"
	dir := t.TempDir()
	root, err := shortcutRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	want := []byte("icon")
	if err := root.WriteFile(name, []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale, err := checkShortcutIcon(root, name, want)
	if err != nil || stale == nil {
		t.Fatalf("corruption not detected: %v", err)
	}
	if err := root.Rename(name, "original"); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(name, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, previous := range []os.FileInfo{nil, stale} {
		if err := publishShortcutIcon(root, name, want, previous); err == nil {
			t.Fatal("accepted a replacement with incorrect content")
		}
		if got, err := root.ReadFile(name); err != nil || string(got) != "keep" {
			t.Fatalf("modified a replacement: %q, %v", got, err)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatalf("leaked staging file after collision: %v, %v", files, err)
	}
	if err := publishShortcutIcon(root, name, []byte("keep"), nil); err != nil {
		t.Fatalf("rejected a concurrent winner with correct content: %v", err)
	}
	if err := root.Link(name, "copy"); err != nil {
		t.Fatal(err)
	}
	if err := installShortcutIcon(root, name, []byte("keep")); err == nil {
		t.Fatal("accepted a hard link")
	}
	t.Run("symlink", func(t *testing.T) {
		if err := root.Symlink("original", "alias.ico"); err != nil {
			t.Skipf("cannot create Windows symlink: %v", err)
		}
		if err := installShortcutIcon(root, "alias.ico", []byte("bad")); err == nil {
			t.Fatal("accepted a symlink")
		}
	})
}

func TestWindowsShortcutLaunch(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	dir := t.TempDir()
	name, err := exportOne(t.Context(), d, s.key, "movie", dir)
	if err != nil || name != "film.mkv.lnk" {
		t.Fatalf("native shortcut: %q, %v", name, err)
	}
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	arg := shortcutArg + shellLinkKey(data)
	q := NewExternalOpenService()
	for _, invalid := range []string{shortcutArg, arg + " --other", shortcutArg + "../file", `\\host\share\test.lnk`} {
		q.OpenArgs([]string{"pkp.exe", invalid}, dir)
	}
	if q.OpenURL(arg) || len(q.Pending(t.Context(), 0)) != 0 {
		t.Fatal("accepted unsafe launch")
	}
	for _, value := range []string{path, arg} {
		q.OpenArgs([]string{"pkp.exe", value}, dir)
		pending := q.Pending(t.Context(), 0)
		if len(pending) != 1 || pending[0].Kind != "shortcut" {
			t.Fatalf("lost launch: %+v", pending)
		}
		target, err := d.ResolveShortcut(t.Context(), pending[0].Value)
		if err != nil || target.Entry.ID != "movie" || target.Confirm != (value == arg) {
			t.Fatalf("wrong target or missing confirmation: %+v %v", target, err)
		}
		q.Ack(t.Context(), 0, pending[0].ID, true)
	}
}

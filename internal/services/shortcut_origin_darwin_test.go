//go:build darwin && cgo

package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/unix"
	"golang.org/x/text/unicode/norm"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/syncfs"
)

func TestShortcutVolumeSurvivesDeviceRenumbering(t *testing.T) {
	const dir = "/Users/example/Café"
	st := unix.Stat_t{Dev: 17, Ino: 42, Btim: unix.Timespec{Sec: 123, Nsec: 456}}
	saved := darwinShortcutIdentity(dir, &st, "volume-a", true).origin
	st.Dev = 13
	if !darwinShortcutIdentity(norm.NFD.String(dir), &st, "volume-a", true).matches(saved) {
		t.Fatal("same file after restart and Finder normalization requested confirmation")
	}
	if darwinShortcutIdentity(dir, &st, "volume-b", true).matches(saved) ||
		darwinShortcutIdentity(dir, &st, "", false).matches(saved) {
		t.Fatal("accepted the same file number on another or unidentified volume")
	}
	st.Btim.Nsec++
	if darwinShortcutIdentity(dir, &st, "volume-a", true).matches(saved) {
		t.Fatal("a reused inode bypassed confirmation")
	}
}

func TestShortcutLegacyMounts(t *testing.T) {
	const dir = "/Users/example/Desktop"
	st := unix.Stat_t{Dev: 13, Ino: 42, Btim: unix.Timespec{Sec: 123, Nsec: 456}}
	old := shortcutLocation(dir + "\x0011:2a:123:456") // Previous device 17 in hex.
	id := darwinShortcutIdentity(dir, &st, "data", true)
	mount := unix.Statfs_t{Flags: unix.MNT_LOCAL}
	mount.Fsid.Val[0] = 17
	copy(mount.Fstypename[:], "apfs")
	copy(mount.Mntonname[:], "/System/Volumes/Preboot")
	list := func() []unix.Statfs_t { return []unix.Statfs_t{mount} }
	if !id.matchesDevice(old, list) || id.matchesDevice(old, func() []unix.Statfs_t { return nil }) {
		t.Fatal("expected automatic migration only with a matching system mount")
	}
	external := darwinShortcutIdentity(dir, &st, "external", false)
	if external.matchesDevice(old, list) || !external.legacyDevice(old) {
		t.Fatal("an external disk must require explicit approval after renumbering")
	}
	st.Dev = 17
	if !darwinShortcutIdentity(dir, &st, "external", false).matches(external.origin) {
		t.Fatal("remounting a UUID-bound external drive lost the original")
	}
	clear(mount.Mntonname[:])
	copy(mount.Mntonname[:], "/Volumes/Other")
	if id.matchesDevice(old, list) || id.legacyDevice(strings.Repeat("z", 64)) || id.legacyDevice(external.origin) {
		t.Fatal("offered migration for the wrong volume or record format")
	}
}

func TestShortcutVolumeLookup(t *testing.T) {
	f, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, _, err := syncfs.FileVolumeUUID(f); !errors.Is(err, unix.EBADF) {
		t.Fatalf("volume I/O failure confused with missing UUID: %v", err)
	}
	var v shortcutVolume
	for _, cause := range []error{unix.EIO, unix.ESTALE, unix.EACCES, unix.EINVAL} {
		err := v.load(nil, 17, func(*os.File) (string, bool, error) { return "", false, cause })
		if err != errShortcutVolume || v.known {
			t.Fatalf("cached unstable identity on %v: %+v, %v", cause, v, err)
		}
	}
	calls := 0
	lookup := func(*os.File) (string, bool, error) {
		calls++
		return "volume", false, nil
	}
	for range 100 {
		if err := v.load(nil, 17, lookup); err != nil || v.uuid != "volume" {
			t.Fatalf("failed to recover after disk became available: %+v %v", v, err)
		}
	}
	if calls != 1 || v.load(nil, 18, lookup) != errShortcutMoved {
		t.Fatalf("batch failed to pin one volume: %+v (%d lookups)", v, calls)
	}
	var other shortcutVolume
	err = other.load(nil, 17, func(*os.File) (string, bool, error) { return "", false, syncfs.ErrUnsupported })
	if err != nil || !other.known || other.uuid != "" {
		t.Fatalf("genuinely unsupported volume did not permit device binding: %+v %v", other, err)
	}
}

func TestShortcutVolumeWithoutUUID(t *testing.T) {
	// macOS devfs supports volume attributes but does not supply a volume UUID.
	dev, err := os.Open("/dev")
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if _, _, err := syncfs.FileVolumeUUID(dev); err != syncfs.ErrUnsupported {
		t.Fatalf("volume without UUID: %v", err)
	}
	var volume shortcutVolume
	st := unix.Stat_t{Dev: 17, Ino: 42, Btim: unix.Timespec{Sec: 123}}
	if err := volume.load(dev, st.Dev, syncfs.FileVolumeUUID); err != nil {
		t.Fatal(err)
	}
	const dir = "/Volumes/Shared"
	file := darwinShortcutIdentity(dir, &st, volume.uuid, volume.rootData)
	if !file.matches(file.deviceOrigin(st.Dev)) {
		t.Fatal("original did not open on the current mount")
	}
	st.Dev++
	remounted := darwinShortcutIdentity(dir, &st, "", false)
	if remounted.matches(file.origin) || remounted.legacyDevice(file.origin) {
		t.Fatal("renumbered mount without UUID bypassed confirmation or offered a stable binding")
	}
}

func TestShortcutMigratesOriginalFolderAfterRestart(t *testing.T) {
	d, s := shortcutFixture(t, func(id string) drive.File {
		return drive.File{ID: id, Kind: drive.KindFolder, Name: "ビデオ", UserID: "u"}
	})
	dir := shortcutPath(t.TempDir())
	name, err := exportOne(t.Context(), d, s.key, "folder", dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	_, record, id, err := d.localShortcut(path)
	if err != nil || record.Origin == "" || record.Origin != id.origin || id.origin == id.deviceOrigin(id.dev) {
		t.Fatalf("expected export to bind the volume UUID: %v", err)
	}
	// Reconstruct the previous format independently of the current mount layout.
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	record.Origin = shortcutLocation(fmt.Sprintf("%s\x00%x:%x:%d:%d", norm.NFC.String(dir), st.Dev, st.Ino, st.Btim.Sec, st.Btim.Nsec))
	writeLegacyRecord(t, filepath.Join(d.configDir, "shortcuts-"+s.key, record.Key), record)
	check := func(file string, confirm, canBind bool) {
		t.Helper()
		got, err := d.ResolveShortcut(t.Context(), file)
		if err != nil || got.Confirm != confirm || (got.Remember != "") != canBind || !got.Entry.Folder || got.Entry.ID != "folder" {
			t.Fatalf("%s: %+v %v", file, got, err)
		}
	}
	moved := filepath.Join(t.TempDir(), name)
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	check(moved, true, true)
	// A copy at the exact saved path must not claim the original's record.
	if err := os.WriteFile(path, []byte(shortcutMagic+record.Key), 0o600); err != nil {
		t.Fatal(err)
	}
	check(path, true, true)
	renamed := filepath.Join(dir, "自定义.pkp")
	if err := os.Rename(moved, renamed); err != nil {
		t.Fatal(err)
	}
	check(renamed, false, false)
	_, updated, _, err := d.localShortcut(renamed)
	if err != nil || updated.Origin != id.origin {
		t.Fatalf("opening the verified original did not persist the stable binding: %v", err)
	}
	check(renamed, false, false)
	check(path, true, false)
}

// Seed a device digest that cannot match any currently assigned device.
func legacyDeviceShortcut(t *testing.T, d *DriveService, s *accountSession) (path, registry string, record shortcutRecord) {
	t.Helper()
	dir := shortcutPath(t.TempDir())
	name, err := exportOne(t.Context(), d, s.key, "item", dir)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, name)
	_, record, id, err := d.localShortcut(path)
	if err != nil {
		t.Fatal(err)
	}
	record.Origin = id.deviceOrigin(-1)
	registry = filepath.Join(d.configDir, "shortcuts-"+s.key, record.Key)
	writeLegacyRecord(t, registry, record)
	return path, registry, record
}

func writeLegacyRecord(t *testing.T, registry string, record shortcutRecord) {
	t.Helper()
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestShortcutRebindSurvivesRestart(t *testing.T) {
	d, s := shortcutFixture(t, func(id string) drive.File {
		return drive.File{ID: id, Name: "Films", Kind: drive.KindFolder, UserID: "u"}
	})
	path, _, old := legacyDeviceShortcut(t, d, s)
	got, err := d.ResolveShortcut(t.Context(), path)
	if err != nil || !got.Confirm || got.Remember == "" || got.Account != s.key || !got.Entry.Folder {
		t.Fatalf("missing device silently trusted or not repairable: %+v %v", got, err)
	}
	_, current, _, err := d.localShortcut(path)
	if err != nil || current != old {
		t.Fatalf("review alone modified the record: %+v %v", current, err)
	}
	bound, err := d.RememberShortcut(t.Context(), path, got.Remember)
	if err != nil || bound.Confirm || bound.Remember != "" || bound.Entry.ID != old.ID {
		t.Fatalf("did not bind selected original: %+v %v", bound, err)
	}
	if _, err := d.RememberShortcut(t.Context(), path, got.Remember); err != errShortcutInvalid {
		t.Fatalf("approval could be reused: %v", err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	opts := d.opts
	opts.Passwords = &memoryVault{}
	reopened := NewDriveService(opts, nil)
	if err := reopened.ServiceStartup(t.Context(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.ServiceShutdown() })
	renamed := filepath.Join(filepath.Dir(path), "重启后 · Films.pkp")
	if err := os.Rename(path, renamed); err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.ResolveShortcut(t.Context(), renamed); err != nil || got.Confirm || !got.Entry.Folder || got.Entry.ID != old.ID || got.Account != s.key {
		t.Fatalf("lost binding after restart and rename: %+v %v", got, err)
	}
	if err := os.WriteFile(path, []byte(shortcutMagic+old.Key), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.ResolveShortcut(t.Context(), path); err != nil || !got.Confirm || got.Remember != "" {
		t.Fatalf("replacement could claim a UUID binding: %+v %v", got, err)
	}
}

func replaceShortcutFile(t *testing.T, path string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err == nil {
		err = os.Rename(path, path+".kept")
	}
	if err == nil {
		err = os.WriteFile(path, body, 0o600)
	}
	if err != nil {
		t.Error(err)
	}
}

func TestShortcutRebindRejectsChanges(t *testing.T) {
	var swap, renamed atomic.Bool
	var path string
	d, s := shortcutFixture(t, func(id string) drive.File {
		if swap.Swap(false) {
			replaceShortcutFile(t, path)
		}
		f := shortcutVideo(id)
		if renamed.Load() {
			f.Name = "changed.mp4"
		}
		return f
	})
	path, registry, record := legacyDeviceShortcut(t, d, s)
	got, err := d.ResolveShortcut(t.Context(), path)
	if err != nil || !got.Confirm || got.Remember == "" {
		t.Fatalf("review: %+v %v", got, err)
	}
	reject := func(why string) {
		t.Helper()
		if _, err := d.RememberShortcut(t.Context(), path, got.Remember); err != errShortcutInvalid {
			t.Fatalf("accepted %s: %v", why, err)
		}
	}
	renamed.Store(true)
	reject("changed cloud name")
	renamed.Store(false)
	changed := record
	changed.Origin = shortcutLocation("different registration")
	writeLegacyRecord(t, registry, changed)
	reject("different legacy registration")
	writeLegacyRecord(t, registry, record)
	swap.Store(true)
	reject("same-key file swapped during cloud verification")
	reject("same-key file swapped before approval")
	if _, actual, _, err := d.localShortcut(path); err != nil || actual != record {
		t.Fatalf("rejected approval changed the binding: %+v %v", actual, err)
	}
}

func TestShortcutReadOnlyMigrationRechecksOriginal(t *testing.T) {
	var swap atomic.Bool
	var path string
	d, s := shortcutFixture(t, func(id string) drive.File {
		if swap.Swap(false) {
			replaceShortcutFile(t, path)
		}
		return shortcutVideo(id)
	})
	path, registry, old := legacyDeviceShortcut(t, d, s)
	_, _, file, err := d.localShortcut(path)
	if err != nil {
		t.Fatal(err)
	}
	old.Origin = file.deviceOrigin(file.dev)
	writeLegacyRecord(t, registry, old)
	// Block creation of the temporary record, not just the final rename.
	dir := filepath.Dir(registry)
	if err := unix.Chflags(dir, unix.UF_IMMUTABLE); err != nil {
		t.Fatal(err)
	}
	defer unix.Chflags(dir, 0)
	if got, err := d.ResolveShortcut(t.Context(), path); err != nil || got.Confirm || got.Entry.ID != old.ID {
		t.Fatalf("verified original blocked: %+v %v", got, err)
	}
	swap.Store(true)
	if got, err := d.ResolveShortcut(t.Context(), path); err != errShortcutInvalid || got.Entry.ID != "" {
		t.Fatalf("opened a replacement after failed staging: %+v %v", got, err)
	}
	if _, actual, _, err := d.localShortcut(path); err != nil || actual != old {
		t.Fatalf("read-only registration changed: %+v %v", actual, err)
	}
}

func TestShortcutRebindFailedCommit(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	path, registry, old := legacyDeviceShortcut(t, d, s)
	got, err := d.ResolveShortcut(t.Context(), path)
	if err != nil || got.Remember == "" {
		t.Fatalf("review: %+v %v", got, err)
	}
	// Allow writing the temporary record but forbid replacing the original.
	if err := unix.Chflags(registry, unix.UF_IMMUTABLE); err != nil {
		t.Fatal(err)
	}
	defer unix.Chflags(registry, 0)
	if _, err := d.RememberShortcut(t.Context(), path, got.Remember); err != errShortcutBind {
		t.Fatalf("ignored failed rebind: %v", err)
	}
	if _, actual, _, err := d.localShortcut(path); err != nil || actual != old {
		t.Fatalf("lost old record: %+v %v", actual, err)
	}
	if entries, err := os.ReadDir(filepath.Dir(registry)); err != nil || len(entries) != 1 || entries[0].Name() != old.Key {
		t.Fatalf("failed transaction left files: %v %v", entries, err)
	}
	if err := unix.Chflags(registry, 0); err != nil {
		t.Fatal(err)
	}
	_, _, file, err := d.localShortcut(path)
	if err != nil {
		t.Fatal(err)
	}
	old.Origin = file.deviceOrigin(file.dev)
	writeLegacyRecord(t, registry, old)
	if err := unix.Chflags(registry, unix.UF_IMMUTABLE); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ResolveShortcut(t.Context(), path); err != nil || got.Confirm || got.Entry.ID != old.ID {
		t.Fatalf("read-only profile blocked a verified original: %+v %v", got, err)
	}
}

func TestShortcutBatchPinsOnlyTheVolume(t *testing.T) {
	dir := shortcutPath(t.TempDir())
	root, err := shortcutRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	batch := shortcutBatch{directory: dir}
	data := []byte(shortcutMagic + randomLocalID())
	first, err := writeShortcut(root, "first.pkp", data, &batch)
	if err != nil {
		t.Fatal(err)
	}
	second, err := writeShortcut(root, "second.pkp", data, &batch)
	if err != nil || first == second {
		t.Fatalf("batch reused a file's identity: %q %q %v", first, second, err)
	}
	batch.volume.dev++ // A cached volume must never apply to another device.
	if _, err := writeShortcut(root, "third.pkp", data, &batch); err != errShortcutMoved {
		t.Fatalf("accepted a changed destination: %v", err)
	}
	if _, err := root.Stat("third.pkp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed identity lookup left a partial shortcut: %v", err)
	}
}

package services

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/syncfs"
)

func TestShortcutBatchStopDuringLookup(t *testing.T) {
	for _, reason := range []string{"cancel", "switch", "lock-unlock", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			var calls atomic.Int32
			started, release := make(chan struct{}), make(chan struct{})
			d, s := shortcutFixture(t, func(id string) drive.File {
				if calls.Add(1) == 2 {
					close(started)
					<-release
				}
				return shortcutVideo(id)
			})
			other := seedSession(t, d, "b@example.com")
			lock := NewAppLockService(d, nil, nil)
			dir := t.TempDir()
			done := make(chan ShortcutReport, 1)
			go func() {
				r, err := d.ExportShortcuts(t.Context(), 1, []ShortcutItem{{other.key, "first"}, {other.key, "waiting"}, {other.key, "last"}}, dir)
				if err != nil {
					t.Error(err)
				}
				done <- r
			}()
			defer close(release)
			select {
			case <-started:
			case r := <-done:
				t.Fatalf("premature completion: %+v", r)
			}
			switch reason {
			case "cancel":
				d.CancelShortcutExport(1)
			case "switch":
				if _, err := d.SwitchAccount(s.key); err != nil {
					t.Fatal(err)
				}
			case "lock-unlock":
				lock.lock()
				lock.releaseLock()
			case "shutdown":
				if err := d.ServiceShutdown(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case r := <-done:
				if r.Created != 1 || r.Processed != 1 || r.FailedIndex != -1 || r.Stopped == "" || calls.Load() != 2 {
					t.Fatalf("wrong receipt: %+v, requests %d", r, calls.Load())
				}
				if reason == "lock-unlock" && r.Stopped != errAppLocked.Error() {
					t.Fatal(r.Stopped)
				}
				if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != r.Filename {
					t.Fatalf("cancellation lost a file or left staging behind: %v %v", files, err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("did not cancel in-flight lookup")
			}
		})
	}
}

func TestShortcutBatchPublicationIndependentOfLogin(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	dir := t.TempDir()
	// A concurrent sign-in for another account does not own this publication.
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := exportOne(t.Context(), d, s.key, "one", dir); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unrelated login blocked export")
	}
}

func TestShortcutBatchSyncAndAlternatingNames(t *testing.T) {
	dir := t.TempDir()
	root, err := syncfs.Identify(dir)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	d, s := shortcutFixture(t, func(id string) drive.File {
		switch calls.Add(1) {
		case 1:
			if list, err := os.ReadDir(dir); err != nil || len(list) != 0 {
				t.Errorf("staging before validation: %v %v", list, err)
			}
		case 2:
			list, skipped, err := syncfs.Scan(t.Context(), root, nil, false, nil)
			if err != nil || len(list) != 1 || list[0].Directory || len(skipped) != 1 || !strings.HasSuffix(skipped[0].Path, ".partial") {
				t.Errorf("staging entered snapshot: %v %v %v", list, skipped, err)
			}
		}
		f := shortcutVideo(id)
		f.Name = id + ".bin"
		return f
	})
	items := []ShortcutItem{{s.key, "a"}, {s.key, "b"}, {s.key, "a"}, {s.key, "b"}, {s.key, "a"}, {s.key, "b"}}
	r, err := d.ExportShortcuts(t.Context(), 1, items, dir)
	if err != nil || r.Created != 6 || r.Processed != 6 || r.Stopped != "" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, id := range []string{"a", "b"} {
		for _, suffix := range []string{"", " (1)", " (2)"} {
			got, err := d.ResolveShortcut(t.Context(), filepath.Join(dir, id+suffix+".bin"+shortcutExtension("other")))
			if err != nil || got.Entry.ID != id || got.Confirm {
				t.Fatalf("wrong collision target: %+v %v", got, err)
			}
		}
	}
}

func TestShortcutBatchRejectsMovedDirectory(t *testing.T) {
	dir := t.TempDir()
	moved := filepath.Join(t.TempDir(), "old")
	var pinned atomic.Bool
	d, s := shortcutFixture(t, func(id string) drive.File {
		if err := os.Rename(dir, moved); err != nil {
			if runtime.GOOS != "windows" {
				t.Error(err)
			}
			pinned.Store(true) // Windows may prevent renaming an open directory.
		} else if err := os.Mkdir(dir, 0700); err != nil {
			t.Error(err)
		}
		return shortcutVideo(id)
	})
	r, err := d.ExportShortcuts(t.Context(), 1, []ShortcutItem{{s.key, "a"}}, dir)
	if pinned.Load() {
		if err != nil || r.Created != 1 {
			t.Fatalf("pinned directory: %+v %v", r, err)
		}
		return
	}
	if err != nil || r.Stopped != errShortcutMoved.Error() || r.Processed != 0 || r.Created != 0 {
		t.Fatalf("reported stale destination: %+v %v", r, err)
	}
	for _, p := range []string{dir, moved} {
		if files, err := os.ReadDir(p); err != nil || len(files) != 0 {
			t.Fatalf("published after move: %v %v", files, err)
		}
	}
}

func TestShortcutBatchNetworkStop(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusRequestTimeout} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			d := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
				if authAndTokenRoutes(w, r) {
					return
				}
				calls.Add(1)
				if shortcutLookupID(r) == "gone" {
					_ = json.NewEncoder(w).Encode(drive.FileList{})
					return
				}
				http.Error(w, `{"error":"busy"}`, status)
			})
			t.Cleanup(func() { _ = d.ServiceShutdown() })
			s, _ := d.active()
			items := []ShortcutItem{{s.key, "a"}, {s.key, "gone"}, {s.key, "b"}, {s.key, "c"}, {s.key, "d"}, {s.key, "e"}}
			r, err := d.ExportShortcuts(t.Context(), 1, items, t.TempDir())
			want := 5 // A missing file resets the consecutive transport failure count.
			if status == http.StatusTooManyRequests {
				want = 1
			}
			if err != nil || r.Processed != want || r.Created != 0 || r.FailedIndex != 0 || r.Stopped == "" || int(calls.Load()) != want {
				t.Fatalf("%+v %v calls=%d", r, err, calls.Load())
			}
		})
	}
}

func TestShortcutBatchCacheExpires(t *testing.T) {
	var deleted atomic.Bool
	d, s := shortcutFixture(t, func(id string) drive.File {
		if id == "folder" {
			return drive.File{ID: id, Kind: drive.KindFolder, Name: id, Trashed: deleted.Load()}
		}
		f := shortcutVideo(id)
		f.ParentID = "folder"
		return f
	})
	a, cache := shortcutAccount(s), make(shortcutParents)
	if _, err := d.liveShortcut(t.Context(), a, "first", "", cache); err != nil {
		t.Fatal(err)
	}
	deleted.Store(true)
	for key, proof := range cache {
		proof.until = time.Now().Add(-time.Second)
		cache[key] = proof
	}
	if _, err := d.liveShortcut(t.Context(), a, "second", "", cache); !errors.Is(err, errShortcutCloud) {
		t.Fatalf("reused stale folder: %v", err)
	}
}

func TestShortcutBatchUnwritableConfigAndDeadline(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	dir := t.TempDir()
	items := []ShortcutItem{{s.key, "one"}}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if r, err := d.ExportShortcuts(ctx, 1, items, dir); err != nil || r.Processed != 0 || r.Stopped != errShortcutTimeout.Error() {
		t.Fatalf("expired batch: %+v %v", r, err)
	}
	bad := &DriveService{configDir: filepath.Join(t.TempDir(), "missing")}
	if _, err := bad.ExportShortcuts(t.Context(), 1, items, dir); !errors.Is(err, errShortcutSave) {
		t.Fatalf("missing config: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("unexpected output: %v %v", files, err)
	}
}

func TestShortcutBatchEarlyCancelAndProgress(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	dir := t.TempDir()
	d.CancelShortcutExport(2)
	d.CancelShortcutExport(1) // a late cancellation from an abandoned picker
	r, err := d.ExportShortcuts(t.Context(), 2, []ShortcutItem{{s.key, "one"}}, dir)
	if err != nil || r.Processed != 0 || !r.Cancelled {
		t.Fatalf("early cancel lost: %+v %v", r, err)
	}
	r, err = d.ExportShortcuts(t.Context(), 1, []ShortcutItem{{s.key, "late"}}, dir)
	if err != nil || !r.Cancelled || r.Created != 0 {
		t.Fatalf("stale export accepted: %+v %v", r, err)
	}
	synctest.Test(t, func(t *testing.T) {
		w := &shortcutEvents{}
		bad := make([]ShortcutItem, 1000)
		r, err := d.ExportShortcuts(previewTestContext(w), 3, bad, dir)
		if err != nil || r.Processed != len(bad) || r.Created != 0 || len(w.steps) != 1 || w.steps[0].Done != 1 {
			t.Fatalf("unbounded events: %+v %v, events=%d", r, err, len(w.steps))
		}
	})
}

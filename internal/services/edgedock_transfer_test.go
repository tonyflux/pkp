package services

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/upload"
)

type dockBackend struct{ parkedBackend }

func (dockBackend) GetFile(ctx context.Context, _ string, _ drive.GetFileParams) (*drive.File, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (dockBackend) CreateUpload(ctx context.Context, _ drive.UploadParams) (*drive.UploadSlot, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func dockAccount(t testing.TB, key string, history int) *accountSession {
	t.Helper()
	dir := t.TempDir()
	journal := func(name string, tasks any) string {
		path := filepath.Join(dir, name+".json")
		data, err := json.Marshal(map[string]any{"version": 1, "tasks": tasks})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	up := []upload.Task{{ID: "u1", Name: "private", State: upload.StateUploading}}
	down := []download.Task{
		{ID: "d1", State: download.StatePaused, Path: filepath.Join(dir, "paused")},
		{ID: "d2", State: download.StateFailed, Path: filepath.Join(dir, "failed")},
	}
	for i := range history {
		id := strconv.Itoa(i + 3)
		up = append(up, upload.Task{ID: "u" + id, Name: "photo.jpg", State: upload.StateDone})
		down = append(down, download.Task{ID: "d" + id, Name: "film.mkv", State: download.StateDone})
	}
	s := &accountSession{key: key, uploads: upload.New(dockBackend{}, 1, nil), downloads: download.New(dockBackend{}, download.Options{})}
	s.uploads.Open(journal("uploads", up), quiet())
	s.downloads.Open(journal("downloads", down), quiet())
	t.Cleanup(s.uploads.Close)
	t.Cleanup(s.downloads.Close)
	return s
}

func TestEdgeDockTransfers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := dockAccount(t, "a", 2), dockAccount(t, "b", 0)
		b.needsPassword = true
		d := &DriveService{configErr: errConfigDir, current: a, accounts: []*accountSession{b, a}}
		menu := NewMenuBarService(d, nil, nil)
		e := NewEdgeDockService(d, nil, menu, nil, "")
		d.menu, menu.edge = menu, e
		a.uploads.OnRemove, a.downloads.OnRemove = d.transferRemoved, d.transferRemoved
		e.shown.Store(true)
		check := func(want EdgeTransfers, running, attention int, kind, account, id string, blocked bool) {
			t.Helper()
			if got := e.State(); got.Transfers != want || got.Account != d.current.key {
				t.Fatalf("edge %s: %+v, want %+v", got.Account, got.Transfers, want)
			}
			got := menu.State()
			item := got.Item
			if got.Running != running || got.Attention != attention || item.Kind != kind || itemID(item) != id || item.Blocked != blocked ||
				item.Download != nil && item.Download.Account != account || item.Upload != nil && item.Upload.Account != account {
				t.Fatalf("menu %+v, download %+v, upload %+v", got, item.Download, item.Upload)
			}
		}
		// Restored moving uploads become interrupted. Equal dates prefer the
		// current account and downloads, even if it is not the first session.
		check(EdgeTransfers{FailedCount: 2}, 2, 4, "download", "a", "d2", false)
		if err := a.downloads.Remove("d2"); err != nil {
			t.Fatal(err)
		}
		if len(e.dirty) != 1 || len(menu.dirty) != 1 {
			t.Fatal("removal left a stale status")
		}
		<-e.dirty
		<-menu.dirty
		check(EdgeTransfers{FailedCount: 1}, 2, 3, "upload", "a", "u1", false)
		if err := a.uploads.Remove("u1"); err != nil {
			t.Fatal(err)
		}
		if len(e.dirty) != 1 || len(menu.dirty) != 1 {
			t.Fatal("upload removal left a stale status")
		}
		check(EdgeTransfers{}, 2, 2, "download", "b", "d2", true)
		if err := a.downloads.Resume("d1"); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "upload")
		if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
			t.Fatal(err)
		}
		u, err := a.uploads.Add(path, upload.Target{})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		e.telemetryOwner = a.key
		e.cloud = edgeCloudProgress([]TaskSummary{{Phase: drive.PhasePending, Progress: 60}, {Phase: drive.PhaseError}, {Phase: drive.PhaseComplete}})
		check(EdgeTransfers{ActiveCount: 3, FailedCount: 1, Percent: 20}, 3, 2, "download", "a", "d1", false)
		if err := a.downloads.Remove("d1"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		check(EdgeTransfers{ActiveCount: 2, FailedCount: 1, Percent: 30}, 2, 2, "upload", "a", u.ID, false)
		d.current = b
		check(EdgeTransfers{FailedCount: 2}, 2, 2, "upload", "a", u.ID, false)
		if err := a.uploads.Remove(u.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		check(EdgeTransfers{FailedCount: 2}, 1, 2, "download", "b", "d2", true)
		e.win = &dockWindowRecorder{}
		e.ready.Store(true)
		e.SetEnabled(false)
		<-e.dirty
		e.SetAIUsage(3, 10)
		if len(e.dirty) != 0 || e.SetSide("left").Side != "left" {
			t.Fatal("disabled dock should skip telemetry but still apply preferences")
		}
		if err := b.downloads.Remove("d2"); err != nil {
			t.Fatal(err)
		}
		if got := e.SetEnabled(true); got.AIUsed != 3 || got.Transfers.FailedCount != 1 || got.Side != "left" {
			t.Fatalf("reopening lost updates: %+v", got)
		}
	})
}

// Compare the previous all-account read/filter/encode with actual dock
// publication on the same two accounts and 10,000 completed records.
func BenchmarkEdgeDockTransfers(b *testing.B) {
	a, other := dockAccount(b, "a", 2500), dockAccount(b, "b", 2500)
	d := &DriveService{configErr: errConfigDir, accounts: []*accountSession{a, other}, current: a}
	e := NewEdgeDockService(d, nil, nil, nil, "")
	e.shown.Store(true)
	b.Run("FullHistory", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var old struct {
				Uploads   []UploadTask
				Downloads []DownloadTask
			}
			for _, u := range d.Uploads() {
				if u.Account == a.key {
					old.Uploads = append(old.Uploads, u)
				}
			}
			for _, t := range d.Downloads() {
				if t.Account == a.key {
					old.Downloads = append(old.Downloads, t)
				}
			}
			if _, err := json.Marshal(old); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Aggregate", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			e.publish(false)
		}
	})
}

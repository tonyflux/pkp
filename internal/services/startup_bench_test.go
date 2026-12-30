package services

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/index"
	"github.com/tonyflux/pkp/internal/upload"
)

// A returning user with a local index. No keychain, real accounts or network.
func restoreFixture(t testing.TB, count, history int) DriveOptions {
	t.Helper()
	opts := DriveOptions{ConfigDir: t.TempDir(), Passwords: &memoryVault{}, Logger: quiet(), NoIndexSync: true}
	d := NewDriveService(opts, nil)
	file := accountsFile{Version: accountsVersion}
	write := func(path string, data any) {
		t.Helper()
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	up := make([]upload.Task, history)
	down := make([]download.Task, history)
	for i := range history {
		up[i] = upload.Task{ID: fmt.Sprintf("u%d", i+1), Name: "picture.jpg", State: upload.StateDone}
		down[i] = download.Task{ID: fmt.Sprintf("d%d", i+1), Name: "film.mkv", State: download.StateDone}
	}
	for n := range count {
		login := fmt.Sprintf("user%d@example.invalid", n)
		key := drive.DeviceIDFor(login)
		file.Current = key
		file.Accounts = append(file.Accounts, accountRecord{Key: key, DeviceID: key, Login: login, UserID: key})
		if err := d.credentialsStore(key).Save(drive.Token{Username: login, DeviceID: key, UserID: key, RefreshToken: "fixture"}); err != nil {
			t.Fatal(err)
		}
		store, err := index.Open(d.accountFile(key, "index-", ".sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		if err = store.SetMeta(index.MetaAccount, key); err != nil {
			t.Fatal(err)
		}
		if err = store.SetMeta(index.MetaFullAt, "2026-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
		if err = store.Upsert([]index.Row{{ID: key, Name: login, Kind: drive.KindFile}}); err != nil {
			t.Fatal(err)
		}
		if err = store.Close(); err != nil {
			t.Fatal(err)
		}
		plays := playsFile{Version: playsVersion}
		for i := range maxPlays {
			plays.Plays = append(plays.Plays, playRecord{FileID: fmt.Sprint(i), Name: login, Position: 10, Duration: 3600, Thumbnail: strings.Repeat("p", 150)})
		}
		write(d.playsPath(key), plays)
		if history > 0 {
			write(d.accountFile(key, "uploads-", ".json"), map[string]any{"version": 1, "tasks": up})
			write(d.accountFile(key, "downloads-", ".json"), map[string]any{"version": 1, "tasks": down})
		}
	}
	write(d.accountsPath(), file)
	write(d.settingsPath(), d.LocalSettings())
	return opts
}

func BenchmarkRestorePlayHistory(b *testing.B) {
	d := NewDriveService(restoreFixture(b, 1, 0), nil)
	if err := d.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		b.Fatal(err)
	}
	defer d.ServiceShutdown()
	s, err := d.active()
	if err != nil {
		b.Fatal(err)
	}
	rows := make([]index.Row, maxPlays)
	for i := range rows {
		rows[i] = index.Row{ID: fmt.Sprint(i), Kind: drive.KindFile, Name: "Clip.mkv", ThumbnailLink: "https://example.invalid/cover"}
	}
	if err := s.index().store.Upsert(rows); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		plays, err := d.LocalPlayHistory(s.key)
		if err != nil || len(plays) != maxPlays || !plays[0].Available || plays[0].Name != rows[0].Name {
			b.Fatalf("history: %+v, %v", plays, err)
		}
	}
}

// Measure the service startup boundary plus the first offline page. The
// background queues and indexes are joined before reusing the same files.
func BenchmarkRestoreFirstPage(b *testing.B) {
	for _, c := range []struct{ accounts, history int }{{1, 0}, {5, 0}, {20, 0}, {5, 200}} {
		b.Run(fmt.Sprintf("%d-accounts/%d-done", c.accounts, 2*c.accounts*c.history), func(b *testing.B) {
			opts := restoreFixture(b, c.accounts, c.history)
			b.ReportAllocs()
			for b.Loop() {
				d := NewDriveService(opts, nil)
				if err := d.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
					b.Fatal(err)
				}
				page, err := d.List(ListRequest{View: "all"})
				if err != nil || page.Live || page.Total != 1 || page.Entries[0].ID != d.Status().AccountID {
					b.Fatalf("offline list: %+v, %v", page, err)
				}
				b.StopTimer()
				if err := d.ServiceShutdown(); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
		})
	}
}

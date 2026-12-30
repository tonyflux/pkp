package services

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/drive"
)

func TestRestoreRejectsIncompleteAccountLists(t *testing.T) {
	for _, key := range []string{"", "first"} {
		d := NewDriveService(DriveOptions{ConfigDir: t.TempDir(), Passwords: &memoryVault{}, Logger: quiet(), NoIndexSync: true}, nil)
		file := accountsFile{Version: accountsVersion, Accounts: []accountRecord{{Key: "first"}, {Key: key}}}
		if err := d.writeAccounts(file); err != nil {
			t.Fatal(err)
		}
		if err := d.restore(); !errors.Is(err, errAccountsUnreadable) || len(d.Accounts()) != 0 {
			t.Fatalf("restored a partial list with second key %q: %v", key, err)
		}
		if err := d.saveAccounts(); !errors.Is(err, errAccountsUnreadable) {
			t.Fatalf("allowed replacing an incomplete account list: %v", err)
		}
	}
}

func TestRestoreImmediateAccessAndRemoval(t *testing.T) {
	opts := restoreFixture(t, 6, 10)
	d := NewDriveService(opts, nil)
	file, found, err := readAccounts(d.accountsPath())
	if err != nil || !found {
		t.Fatalf("read account fixture: found=%t, err=%v", found, err)
	}
	stale := file.Accounts[3].Key
	if err := os.Remove(d.credentialsPath(stale)); err != nil {
		t.Fatal(err)
	}
	// With the selected account missing, choose the newest usable one, not a parked one.
	file.Accounts[3].UsedAt = "2026-07-03T01:00:00Z"
	file.Accounts[1].UsedAt = "2026-07-01T01:00:00Z"
	file.Current = "missing"
	if err := d.writeAccounts(file); err != nil {
		t.Fatal(err)
	}
	if err := d.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	accounts := d.Accounts()
	if len(accounts) != 6 || !accounts[1].Current || !accounts[3].NeedsPassword || !d.Status().Configured {
		t.Fatalf("restored: %+v", accounts)
	}
	if _, err := d.byKey(stale).liveQueue(); !errors.Is(err, drive.ErrPasswordRequired) {
		t.Fatalf("parked upload: %v", err)
	}
	if _, err := d.byKey(stale).liveDownloads(); !errors.Is(err, drive.ErrPasswordRequired) {
		t.Fatalf("parked download: %v", err)
	}
	owner := accounts[5]
	if _, err := d.SwitchAccount(owner.ID); err != nil {
		t.Fatal(err)
	}
	var readers sync.WaitGroup
	for range 3 {
		readers.Go(func() {
			p, err := d.List(ListRequest{View: "all"})
			if err != nil || p.Live || len(p.Entries) != 1 || p.Entries[0].ID != owner.ID {
				t.Errorf("offline switch: %+v, %v", p, err)
			}
			s := d.byKey(owner.ID)
			if rows := s.playLog().list(); len(rows) != maxPlays || rows[0].Name != owner.Login {
				t.Error("wrong play record")
			}
			if len(s.queue().List()) != 10 || len(s.downloadQueue().List()) != 10 {
				t.Error("incomplete journal after switch")
			}
		})
	}
	removed := accounts[4].ID
	if _, err := d.RemoveAccount(removed); err != nil {
		t.Fatal(err)
	}
	readers.Wait()
	d.restoring.Wait()
	if len(d.Uploads()) != 50 || len(d.Downloads()) != 50 || d.Status().AccountID != owner.ID {
		t.Fatal("removal lost parked records or changed selection")
	}
	for _, path := range []string{d.credentialsPath(removed), d.accountFile(removed, "index-", ".sqlite"), d.accountFile(removed, "uploads-", ".json"), d.accountFile(removed, "downloads-", ".json")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("late restore recreated %s: %v", path, err)
		}
	}
}

func TestRestoreImmediateShutdownPreservesQueues(t *testing.T) {
	opts := restoreFixture(t, 5, 8)
	first := NewDriveService(opts, nil)
	if err := first.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := first.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	for _, s := range first.sessions() {
		if s.index() != nil {
			t.Errorf("index outlived shutdown for %s", s.key)
		}
	}
	next := NewDriveService(opts, nil)
	if err := next.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	defer next.ServiceShutdown()
	if len(next.Uploads()) != 40 || len(next.Downloads()) != 40 {
		t.Error("shutdown lost journal records")
	}
	if page, err := next.ListAllAccounts(ListRequest{}, "", nil); err != nil || page.Total != 5 {
		t.Fatalf("lost indexed files: %+v, %v", page, err)
	}
}

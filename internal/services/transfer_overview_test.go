package services

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/upload"
)

func TestTransferOverviewKeepsUnfinishedAcrossAccounts(t *testing.T) {
	a, b := dockAccount(t, "a", 3), dockAccount(t, "b", 2)
	b.needsPassword = true
	d := &DriveService{current: a, accounts: []*accountSession{a, b}}
	up, down := d.IncompleteUploads(), d.IncompleteDownloads().Tasks
	if len(up.Tasks) != 2 || up.Tasks[0].Account != "a" || up.Tasks[1].Account != "b" || up.Tasks[1].State != upload.StateInterrupted || up.Revision < up.Tasks[1].Revision {
		t.Fatalf("overview lost interrupted uploads or their revision: %+v", up)
	}
	if len(down) != 4 || down[0].State != download.StatePaused || down[1].State != download.StateFailed || down[2].Account != "b" {
		t.Fatalf("paused and failed downloads: %+v", down)
	}
	allUp, allDown := d.UploadSnapshot().Tasks, d.DownloadSnapshot().Tasks
	if len(allUp) != 7 || len(allDown) != 9 || !slices.Equal(up.Tasks, slices.DeleteFunc(allUp, func(row UploadTask) bool { return row.State == upload.StateDone })) || !slices.Equal(down, slices.DeleteFunc(allDown, func(row DownloadTask) bool { return row.State == download.StateDone })) {
		t.Fatal("opening the full history lost records or changed queue order")
	}
}

// Includes both RPC payloads, not WebView decoding or bridge overhead.
func BenchmarkLocalTransferPayload(b *testing.B) {
	a, other := dockAccount(b, "a", 2500), dockAccount(b, "b", 2500)
	d := &DriveService{current: a, accounts: []*accountSession{a, other}}
	measure := func(b *testing.B, uploads func() UploadSnapshot, downloads func() DownloadSnapshot) {
		b.ReportAllocs()
		var size int
		for b.Loop() {
			up, err := json.Marshal(uploads())
			if err != nil {
				b.Fatal(err)
			}
			down, err := json.Marshal(downloads())
			if err != nil {
				b.Fatal(err)
			}
			size = len(up) + len(down)
		}
		b.ReportMetric(float64(size), "wire-B/op")
	}
	b.Run("Full", func(b *testing.B) { measure(b, d.UploadSnapshot, d.DownloadSnapshot) })
	b.Run("Overview", func(b *testing.B) { measure(b, d.IncompleteUploads, d.IncompleteDownloads) })
}

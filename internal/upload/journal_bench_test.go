package upload

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Include the actual atomic save and sync, with active slots amid a large
// batch. Parallel uploads finish slightly out of order, often in one second.
func BenchmarkJournalSave(b *testing.B) {
	q := New(restartBackend{}, 4, nil)
	q.Open(filepath.Join(b.TempDir(), "uploads.json"), quietLog)
	for i := range 10004 {
		id := strconv.Itoa(i + 1)
		name := "photo-" + id + ".jpg"
		at := time.Unix(1700000000+int64((i+i%5)/3), 0).UTC().Format(time.RFC3339)
		j := &job{Task: Task{ID: "u" + id, FileID: "file-" + id, Name: name, Path: "/photos/" + name, State: StateDone, Size: 8 << 20, Done: 8 << 20, UpdatedAt: at}}
		if i%2501 == 2500 {
			j.ctx, j.keepSlot = context.Background(), true
			j.resume = &resumeState{FileID: j.FileID, Size: j.Size}
			j.FileID, j.State, j.Done = "", StateUploading, 1<<20
		}
		q.addJob(j)
	}
	q.seq = len(q.jobs)
	active := q.order[len(q.order)-1]
	q.jmu.Lock()
	defer q.jmu.Unlock()
	b.Run("snapshot", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			active.Done++
			q.snapshot(keepDone)
		}
	})
	b.Run("save", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			active.Done++
			if err := q.writeJournalLocked(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

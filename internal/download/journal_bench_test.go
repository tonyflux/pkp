package download

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Include the atomic save. Keep four transfers with live part offsets amid
// a batch completing slightly out of order, often within one second.
func BenchmarkJournalSave(b *testing.B) {
	q := New(noBackend{}, Options{})
	path := filepath.Join(b.TempDir(), "downloads.json")
	q.Open(path, quietLog)
	for i := range 10004 {
		id := strconv.Itoa(i + 1)
		name := "clip-" + id + ".mkv"
		at := time.Unix(1700000000+int64((i+i%5)/3), 0).UTC().Format(time.RFC3339)
		j := &job{Task: Task{ID: "d" + id, FileID: "file-" + id, Name: name, Path: "/movies/" + name, State: StateDone, Size: 64 << 20, Done: 64 << 20, UpdatedAt: at}}
		if i%2501 == 2500 {
			j.State, j.Done, j.Threads = StateDownloading, 1<<20, 4
			j.parts = plan(j.Size, j.Threads)
			j.parts[0].Pos = j.Done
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
			active.parts[0].Pos++
			q.snapshot(keepDone)
		}
	})
	b.Run("save", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			active.parts[0].Pos++
			q.writeJournalLocked()
		}
		rs, _, err := readJournal(path)
		if err != nil || len(rs) != keepDone+4 || rs[len(rs)-1].Parts[0].Pos != active.parts[0].Pos {
			b.Fatalf("missing journal progress: %d records, %v", len(rs), err)
		}
	})
}

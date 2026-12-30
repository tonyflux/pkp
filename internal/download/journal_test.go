package download

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tonyflux/pkp/internal/drive"
)

// noBackend is a queue that is never asked for a link.
type noBackend struct{}

func (noBackend) GetFile(context.Context, string, drive.GetFileParams) (*drive.File, error) {
	return nil, errors.New("unexpected link request")
}

func TestJournalRestoreRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "downloads.json")
	half := []part{{Start: 0, End: 10, Pos: 5}}
	if err := writeJournal(path, 0, []record{
		{Task: Task{ID: "d1", FileID: "a", State: StateDone, Size: 10, Done: 10}},
		{Task: Task{ID: "d2", FileID: "b", State: StateDownloading, Size: 10, Done: 5, Speed: 9, Threads: 4}, Parts: half},
		{Task: Task{ID: "d3", FileID: "c", State: StatePaused, Size: 10, Done: 5}, Parts: half},
		{Task: Task{ID: "d4", FileID: "d", State: StateQueued, Size: 10}},
		{Task: Task{ID: "d7", FileID: "e", State: StateFailed, Size: 10, Error: "磁盘空间不足"}, Parts: []part{{End: 10}}},
		{Task: Task{ID: "x9", FileID: "f", State: StateDone}},
	}); err != nil {
		t.Fatal(err)
	}
	q := New(noBackend{}, Options{})
	q.Open(path, quietLog)
	defer q.Close()

	type want struct {
		state     string
		resumable bool
	}
	wants := map[string]want{
		"d1": {StateDone, false},
		"d2": {StateInterrupted, true}, // downloading when the app quit
		"d3": {StatePaused, true},
		"d4": {StateInterrupted, false}, // queued, nothing on disk
		"d7": {StateFailed, false},      // failed before a byte landed
	}
	got := q.List()
	if len(got) != len(wants) {
		t.Fatalf("restored %d records: %+v", len(got), got)
	}
	for _, tk := range got {
		w := wants[tk.ID]
		if tk.State != w.state || tk.Resumable != w.resumable || tk.Speed != 0 || tk.Threads != 0 {
			t.Errorf("%s came back %+v, want %+v", tk.ID, tk, w)
		}
	}
	if got[4].Error != "磁盘空间不足" || got[1].Done != 5 {
		t.Errorf("records lost their details: %+v", got)
	}
	if q.seq != 7 {
		t.Errorf("next id after d%d, want after d7", q.seq)
	}

	// Only the newest finished downloads are kept; the rest stay however old.
	history := New(nil, Options{})
	history.addJob(&job{Task: Task{ID: "d1", State: StateDone, UpdatedAt: "2026-10-12T01:00:00Z"}})
	history.addJob(&job{Task: Task{ID: "d2", State: StatePaused, UpdatedAt: "2026-09-01T00:00:00Z", Done: 7, Threads: 4, Speed: 3}, parts: partsOf(half)})
	history.addJob(&job{Task: Task{ID: "d3", State: StateDone, UpdatedAt: "2026-10-12T03:00:00Z"}})
	history.addJob(&job{Task: Task{ID: "d4", State: StateDone, UpdatedAt: "2026-10-12T02:00:00Z"}})
	history.addJob(&job{Task: Task{ID: "d5", State: StateDone, UpdatedAt: "2026-10-12T02:00:00Z"}})
	rs, _ := history.snapshot(2)
	if len(rs) != 3 || rs[0].ID != "d2" || rs[1].ID != "d3" || rs[2].ID != "d4" {
		t.Fatalf("kept %+v", rs)
	}
	if rs[0].Done != 7 || len(rs[0].Parts) != 1 || rs[0].Threads != 0 || rs[0].Speed != 0 {
		t.Fatalf("a paused download lost what it had: %+v", rs[0])
	}
	history.jobs["d2"].parts[0].Pos++
	next, _ := history.snapshot(2)
	if rs[0].Parts[0].Pos != 5 || next[0].Parts[0].Pos != 6 {
		t.Fatalf("stale or shared part offsets: %v -> %v", rs[0].Parts, next[0].Parts)
	}

	// An unreadable journal is moved aside, not overwritten.
	bad := filepath.Join(t.TempDir(), "downloads.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	q2 := New(noBackend{}, Options{})
	q2.Open(bad, quietLog)
	if n := len(q2.List()); n != 0 {
		t.Fatalf("restored %d records from garbage", n)
	}
	if _, err := os.Stat(bad + ".bad"); err != nil {
		t.Fatalf("the unreadable journal was not kept aside: %v", err)
	}
	q2.Close()
	if rs, _, err := readJournal(bad); err != nil || len(rs) != 0 {
		t.Fatalf("after close the journal is %d records, %v", len(rs), err)
	}
}

func TestDownloadRevisionAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "downloads.json")
	if err := writeJournal(path, 10, []record{
		{Task: Task{ID: "d10", State: StateDone}},
		{Task: Task{ID: "d2", State: StatePaused, Path: filepath.Join(dir, "partial")}},
	}); err != nil {
		t.Fatal(err)
	}
	published := make(chan Task, 1)
	q := New(noBackend{}, Options{OnChange: func(task Task) { published <- task }})
	q.Open(path, quietLog)
	before := q.ListTasks(false)
	if len(before) != 1 || before[0].Revision == 0 || before[0].Revision > CurrentRevision() {
		t.Fatalf("unversioned paused download: %+v", before)
	}
	watermark := CurrentRevision()
	if err := q.Cancel("d2"); err != nil {
		t.Fatal(err)
	}
	q.Close()
	close(published)
	event := <-published
	if event.State != StateCancelled || event.Revision <= watermark || event != q.List()[0] || before[0].State != StatePaused {
		t.Fatalf("cancel event %+v, pre-cancel snapshot %+v", event, before)
	}
	rs, seq, err := readJournal(path)
	if err != nil || seq != 10 || len(rs) != 2 || rs[0].ID != "d2" || rs[0].Revision != 0 || rs[1].Revision != 0 {
		t.Fatalf("journal: %+v seq=%d err=%v", rs, seq, err)
	}
	next := New(noBackend{}, Options{})
	next.Open(path, quietLog)
	defer next.Close()
	if now := next.List()[0]; now.Revision <= event.Revision || now.Revision > CurrentRevision() || now.State != StateCancelled {
		t.Fatalf("stale event %+v could replace restored task %+v", event, now)
	}
}

// A saved assistant card names a transfer by its ID, and conversations
// outlive the queue. An ID handed out twice would aim a confirmed action at
// a task the user never chose, so the number survives removal and restart.
func TestQueueDoesNotReuseIDsAfterRestart(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "downloads.json")
	src := func(fileID, name string) Source { return Source{FileID: fileID, Name: name, Dir: dir} }

	q := New(noBackend{}, Options{})
	q.Open(journal, quietLog)
	first, err := q.Add(src("f1", "first.bin"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := q.Add(src("f2", "second.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != "d1" || second.ID != "d2" {
		t.Fatalf("ids %q, %q", first.ID, second.ID)
	}
	if err := q.Remove(second.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	q.Close()

	restored := New(noBackend{}, Options{})
	restored.Open(journal, quietLog)
	defer restored.Close()
	next, err := restored.Add(src("f3", "second.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if next.ID != "d3" {
		t.Fatalf("restart gave %q: the removed d2 must not come back", next.ID)
	}
}

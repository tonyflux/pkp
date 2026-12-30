package upload

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/tonyflux/pkp/internal/drive"
)

func TestUploadCommitSurvivesStaleJournal(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(*Queue, string) error
		want string
	}{
		{"ordinary", nil, StateDone},
		{"cancel", (*Queue).Cancel, StateDone},
		{"remove", (*Queue).Remove, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old, b, d, journal, task := pendingUpload(t, false)
				if tc.stop != nil {
					if err := tc.stop(old, task.ID); err != nil {
						t.Fatal(err)
					}
				}
				// Success wins even when the *last* journal write never lands.
				if err := os.Mkdir(journal+".tmp", 0o700); err != nil {
					t.Fatal(err)
				}
				close(d.reply)
				old.running.Wait()
				old.Close()
				if err := os.Remove(journal + ".tmp"); err != nil {
					t.Fatal(err)
				}
				q := New(b, 1, nil)
				q.oss.Transport = d
				q.Open(journal, quietLog)
				q.RecoverCleanup()
				if tc.stop == nil {
					if err := q.Retry(task.ID); err != nil {
						t.Fatal(err)
					}
				}
				q.running.Wait()
				q.Close()
				if got := listed(q, task.ID); got.State != tc.want || tc.want == StateDone && got.FileID != "p-1" {
					t.Fatalf("lost acknowledged upload: %+v", got)
				}
				if created, trash := b.state(); created != 1 || len(trash) != 0 || d.puts != 1 {
					t.Fatalf("stale pending replayed: create=%d put=%d trash=%v", created, d.puts, trash)
				}
				if files, err := os.ReadDir(q.checkpoints); err != nil || len(files) != 0 {
					t.Fatalf("terminal snapshot did not supersede receipts: %v %v", files, err)
				}
			})
		})
	}
}

func TestUploadReservationFailureDoesNotSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		path, journal := filepath.Join(dir, "source"), filepath.Join(dir, "uploads.json")
		if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		b := &slotBackend{endpoint: "http://127.0.0.1"}
		d := &delayedUpload{reply: make(pendingSuccess)}
		close(d.reply)
		q := New(b, 1, nil)
		q.Open(journal, quietLog)
		q.oss.Transport = d
		if err := os.WriteFile(q.checkpoints, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		task, err := q.Add(path, Target{})
		if err != nil {
			t.Fatal(err)
		}
		q.running.Wait()
		q.Close()
		if created, trash := b.state(); created != 1 || len(trash) != 0 || d.puts != 0 || listed(q, task.ID).State != StateFailed {
			t.Fatalf("unprotected request: create=%d put=%d trash=%v task=%+v", created, d.puts, trash, listed(q, task.ID))
		}
	})
}

func TestUploadStaleReceiptCannotReplaceNewerSlot(t *testing.T) {
	for _, suffix := range []string{storedSuffix, deniedSuffix} {
		synctest.Test(t, func(t *testing.T) {
			old, b, d, journal, task := pendingUpload(t, true)
			old.Close()
			close(d.reply)
			old.running.Wait()
			stale := record{Task: task, Resume: &resumeState{FileID: "previous"}, Generation: 1}
			if err := saveRecord(filepath.Join(old.checkpoints, "commit-u1-99999999999"+suffix), stale); err != nil {
				t.Fatal(err)
			}
			q := New(b, 1, nil)
			q.Open(journal, quietLog)
			q.oss.Transport = d
			q.SetResumable(true)
			if err := q.Retry(task.ID); err != nil {
				t.Fatal(err)
			}
			q.running.Wait()
			q.Close()
			if created, trash := b.state(); created != 1 || len(trash) != 0 || d.puts != 1 || listed(q, task.ID).FileID != "p-1" {
				t.Fatalf("newer grant replaced: create=%d put=%d trash=%v task=%+v", created, d.puts, trash, listed(q, task.ID))
			}
		})
	}
}

func TestUploadUnknownCommitBlocksReplayAcrossHandoff(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			old, b, d, journal, task := pendingUpload(t, true)
			if cancel {
				if err := old.Cancel(task.ID); err != nil {
					t.Fatal(err)
				}
			}
			old.Close()
			next := New(b, 1, nil)
			next.oss.Transport = d
			next.Open(journal, quietLog)
			next.SetResumable(true)
			next.RecoverCleanup()
			// Make publication fail after the new queue has read the reservation.
			marker := old.jobs[task.ID].receipt
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			close(d.reply)
			old.running.Wait()
			if !cancel {
				if err := next.Retry(task.ID); err != nil {
					t.Fatal(err)
				}
			}
			next.running.Wait()
			if got := listed(next, task.ID); got.State != StateFailed || got.Resumable || got.CleanupPending != cancel {
				t.Fatalf("unknown outcome lost or reoffered: %+v", got)
			}
			if err := next.Remove(task.ID); !errors.Is(err, errCleanupPending) {
				t.Fatalf("unproven cleanup: %v", err)
			}
			next.Close()
			final := New(b, 1, nil)
			final.Open(journal, quietLog)
			final.RecoverCleanup()
			final.running.Wait()
			if !listed(final, task.ID).CleanupPending {
				t.Fatal("restart lost the unresolved marker")
			}
			b.complete()
			if err := final.Remove(task.ID); err != nil {
				t.Fatal(err)
			}
			final.Close()
			if created, trash := b.state(); created != 1 || len(trash) != 0 || d.puts != 1 {
				t.Fatalf("replayed unknown upload: create=%d put=%d trash=%v", created, d.puts, trash)
			}
		})
	}
}

func TestUploadLiveLateGrantHandoff(t *testing.T) {
	for _, mode := range []string{"pending", "reservation failed", "publish failed", "forgotten", "parked"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				path, journal := filepath.Join(dir, "source"), filepath.Join(dir, "uploads.json")
				if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
					t.Fatal(err)
				}
				b := &delayedGrant{release: make(chan struct{})}
				old := New(b, 1, nil)
				old.Open(journal, quietLog)
				task, err := old.Add(path, Target{})
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if err := old.Remove(task.ID); err != nil {
					t.Fatal(err)
				}
				if mode == "reservation failed" {
					if err := os.WriteFile(old.checkpoints, nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				old.Close()
				var events []Task
				next := New(b, 1, func(t Task) { events = append(events, t) })
				next.Open(journal, quietLog)
				if mode == "parked" {
					next.Close()
				} else {
					next.RecoverCleanup()
				}
				switch mode {
				case "pending":
					b.trashErr = errors.New("offline")
				case "publish failed":
					reserved := old.jobs[task.ID].latePath
					if err := os.Mkdir(filepath.Join(old.checkpoints, filepath.Base(reserved)[1:]), 0o700); err != nil {
						t.Fatal(err)
					}
				case "forgotten", "parked":
					next.Forget()
					// Revocation must work even before removing the old files.
					next = New(b, 1, func(t Task) { events = append(events, t) })
					next.Open(journal, quietLog)
					next.RecoverCleanup()
				}
				close(b.release)
				old.running.Wait()
				next.running.Wait()
				if mode == "pending" {
					if len(events) != 1 || !events[0].CleanupPending || events[0].State != StateFailed || events[0].ID == task.ID || events[0].Revision <= task.Revision || events[0] != listed(next, events[0].ID) {
						t.Fatalf("live owner did not publish late cleanup failure: %+v / %+v", next.List(), events)
					}
					b.trashErr = nil
					if err := next.Remove(events[0].ID); err != nil {
						t.Fatal(err)
					}
				} else if mode == "reservation failed" || mode == "publish failed" {
					if len(events) != 1 || !events[0].CleanupPending || events[0].State != StateFailed || events[0] != listed(next, events[0].ID) {
						t.Fatalf("lost cleanup evidence: %+v / %+v", next.List(), events)
					}
					next.Close()
					if created, trash := b.state(); created != 1 || len(trash) != 0 {
						t.Fatalf("unrecorded grant touched the drive: create=%d trash=%v", created, trash)
					}
					rows, _, err := readJournal(journal)
					if err != nil || len(rows) != 1 || rows[0].Resume == nil || rows[0].Resume.FileID != "p-1" {
						t.Fatalf("successor failed to save identity: %v %v", rows, err)
					}
					return
				} else if len(events) != 0 {
					t.Fatalf("stale account event: %v", events)
				}
				next.Close()
				var want []string
				if mode == "pending" {
					want = []string{"p-1"}
				}
				if created, trash := b.state(); created != 1 || !slices.Equal(trash, want) || len(next.List()) != 0 {
					t.Fatalf("unexpected cleanup: create=%d trash=%v rows=%v", created, trash, next.List())
				}
			})
		})
	}
}

type batchBackend struct {
	slotBackend
	active atomic.Int32
	peak   atomic.Int32
	gate   chan struct{}
}

func (b *batchBackend) Trash(ctx context.Context, ids []string) error {
	active := b.active.Add(1)
	defer b.active.Add(-1)
	for peak := b.peak.Load(); active > peak && !b.peak.CompareAndSwap(peak, active); peak = b.peak.Load() {
	}
	<-b.gate
	if ids[0] == "p-2" {
		return errors.New("offline")
	}
	return b.slotBackend.Trash(ctx, ids)
}

func TestUploadBatchOrderedCleanup(t *testing.T) {
	for _, mode := range []string{"remove", "cancel", "disk error"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				journal := filepath.Join(dir, "uploads.json")
				b := &batchBackend{gate: make(chan struct{})}
				var rs []record
				ids := []string{"missing", "u20"}
				for i := 1; i <= 10; i++ {
					n := strconv.Itoa(i)
					made, err := b.CreateUpload(t.Context(), drive.UploadParams{Name: n})
					if err != nil {
						t.Fatal(err)
					}
					rs = append(rs, record{Task: Task{ID: "u" + n, Name: n, State: StateInterrupted}, Resume: &resumeState{FileID: made.File.ID}})
					ids = append(ids, "u"+n)
				}
				rs = append(rs, record{Task: Task{ID: "u20", State: StateDone}})
				if err := writeJournal(journal, 20, rs); err != nil {
					t.Fatal(err)
				}
				q := New(b, 1, nil)
				q.Open(journal, quietLog)
				q.SetResumable(true)
				action := q.RemoveBatch
				if mode == "cancel" {
					// Queued retries have kept slots, but no upload worker can enter OSS.
					q.active = 1
					for _, id := range ids[2:] {
						if err := q.Retry(id); err != nil {
							t.Fatal(err)
						}
					}
					action = q.CancelBatch
				} else if mode == "disk error" {
					if err := os.Mkdir(journal+".tmp", 0o700); err != nil {
						t.Fatal(err)
					}
				}
				done := make(chan []error, 1)
				go func() { done <- action(ids) }()
				synctest.Wait()
				if mode == "remove" {
					if rows := q.ListTasks(false); len(rows) != 0 {
						t.Fatalf("pending removals visible during cleanup: %+v", rows)
					}
				}
				if mode != "disk error" {
					if peak := b.peak.Load(); peak < 1 || peak > cleanupLimit {
						t.Fatalf("peak cleanup concurrency %d", peak)
					}
					rows, _, err := readJournal(journal)
					if err != nil || len(rows) < 10 {
						t.Fatalf("missing batch intent: %v %v", rows, err)
					}
					for _, r := range rows[:10] {
						if !r.Cleanup.stopped() || r.Resume == nil {
							t.Fatalf("incomplete batch boundary: %+v", r)
						}
					}
					// Remaining workers may rely on this snapshot, not new per-item writes.
					if err := os.Mkdir(journal+".tmp", 0o700); err != nil {
						t.Fatal(err)
					}
				}
				close(b.gate)
				results := <-done
				q.running.Wait()
				if len(results) != len(ids) || results[0] == nil || results[1] != nil {
					t.Fatalf("bad results: %v", results)
				}
				for i, id := range ids[2:] {
					failure := mode == "disk error" || id == "u2"
					if (results[i+2] != nil) != (failure && mode != "cancel") {
						t.Fatalf("%s: result %v", id, results[i+2])
					}
					row := listed(q, id)
					if row.CleanupPending != failure || !failure && (mode == "cancel" && row.State != StateCancelled || mode == "remove" && row.ID != "") {
						t.Fatalf("%s: %+v", id, row)
					}
				}
				if mode == "remove" {
					if rows := q.ListTasks(false); len(rows) != 1 || rows[0].ID != "u2" || !rows[0].CleanupPending {
						t.Fatalf("failed cleanup not restored in overview: %+v", rows)
					}
				}
				if _, trash := b.state(); mode == "disk error" && len(trash) != 0 || mode != "disk error" && len(trash) != 9 {
					t.Fatalf("batch trash: %v", trash)
				}
				if err := os.Remove(journal + ".tmp"); err != nil {
					t.Fatal(err)
				}
				q.Close()
			})
		})
	}
}

func TestUploadRevisionAcrossSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old, b, d, journal, task := pendingUpload(t, true)
		active := listed(old, task.ID)
		if task.Revision == 0 || active.Revision <= task.Revision || CurrentRevision() < active.Revision {
			t.Fatalf("invalid queue revisions: queued=%d active=%d current=%d", task.Revision, active.Revision, CurrentRevision())
		}
		d.fail = true
		close(d.reply)
		old.running.Wait()
		old.Close()
		stale := listed(old, task.ID)
		next := New(b, 1, nil)
		next.Open(journal, quietLog)
		defer next.Close()
		if current := listed(next, task.ID); current.Revision <= stale.Revision || current.Revision > CurrentRevision() {
			t.Fatalf("old and restored revisions: %v %v", stale.Revision, current.Revision)
		}
	})
}

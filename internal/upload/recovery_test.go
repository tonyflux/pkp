package upload

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

type recoveryBackend struct {
	slotBackend
	lookupErr, trashErr error
	trashStarted        chan struct{}
	trashRelease        chan struct{}
	unconfirmed         bool
}

func (b *recoveryBackend) GetFile(ctx context.Context, id string, params drive.GetFileParams) (*drive.File, error) {
	if b.lookupErr != nil {
		return nil, b.lookupErr
	}
	if b.unconfirmed {
		f := b.files[id]
		return &f, nil
	}
	return b.slotBackend.GetFile(ctx, id, params)
}

func (b *recoveryBackend) Trash(ctx context.Context, ids []string) error {
	if b.trashStarted != nil {
		close(b.trashStarted)
		<-b.trashRelease
	}
	if b.trashErr != nil {
		return b.trashErr
	}
	return b.slotBackend.Trash(ctx, ids)
}

// Consume the body and leave the result in flight until the test releases it.
type delayedUpload struct {
	reply pendingSuccess
	fail  bool
	puts  int
}

func (d *delayedUpload) RoundTrip(r *http.Request) (*http.Response, error) {
	d.puts++
	res, err := d.reply.RoundTrip(r)
	if err == nil && d.fail {
		res.StatusCode = http.StatusForbidden
	}
	return res, err
}

func pendingUpload(t *testing.T, resumable bool) (*Queue, *recoveryBackend, *delayedUpload, string, Task) {
	t.Helper()
	dir := t.TempDir()
	path, journal := filepath.Join(dir, "source"), filepath.Join(dir, "uploads.json")
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &recoveryBackend{slotBackend: slotBackend{endpoint: "http://127.0.0.1", lifetime: time.Hour}}
	d := &delayedUpload{reply: make(pendingSuccess)}
	q := New(b, 1, nil)
	q.Open(journal, quietLog)
	q.SetResumable(resumable)
	q.oss.Transport = d
	task, err := q.Add(path, Target{ParentID: "folder"})
	if err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	if d.puts != 1 {
		t.Fatal("OSS has not received the upload")
	}
	return q, b, d, journal, task
}

func (b *recoveryBackend) complete() {
	f := b.files["p-1"]
	f.Phase = drive.PhaseComplete
	b.files[f.ID] = f
}

func TestRecoveredUploadProtectsLateSuccess(t *testing.T) {
	for _, tc := range []struct {
		name             string
		stop             func(*Queue, string) error
		remove, noResume bool
	}{
		{name: "remove", remove: true},
		{name: "retry"},
		{name: "resume disabled", noResume: true},
		{name: "cancel", stop: (*Queue).Cancel},
		{name: "removed in flight", stop: (*Queue).Remove, remove: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old, b, d, journal, task := pendingUpload(t, !tc.noResume)
				if tc.stop != nil {
					if err := tc.stop(old, task.ID); err != nil {
						t.Fatal(err)
					}
				}
				old.Close() // synctest advances through the entire grace period
				b.complete()
				close(d.reply)
				old.running.Wait()
				if err := os.Remove(task.Path); err != nil {
					t.Fatal(err)
				}
				q := New(b, 1, nil)
				q.Open(journal, quietLog)
				q.SetResumable(true)
				q.oss.Transport = d
				q.RecoverCleanup()
				if tc.stop == nil {
					action := q.Retry
					if tc.remove {
						action = q.Remove
					}
					if err := action(task.ID); err != nil {
						t.Fatal(err)
					}
				}
				q.running.Wait()
				q.Close()
				if got := listed(q, task.ID); tc.remove && got.ID != "" || !tc.remove && (got.State != StateDone || got.FileID != "p-1" || got.Resumable) {
					t.Fatalf("recovered record: %+v", got)
				}
				if created, trash := b.state(); created != 1 || d.puts != 1 || len(trash) != 0 {
					t.Fatalf("replayed successful upload: create=%d, puts=%d, trash=%v", created, d.puts, trash)
				}
			})
		})
	}
}

func TestUploadCleanupRequiresDurableIntent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, b, d, path, task := pendingUpload(t, true)
		if err := os.Mkdir(path+".tmp", 0o700); err != nil {
			t.Fatal(err)
		}
		if err := q.Cancel(task.ID); err == nil {
			t.Fatal("cancellation claimed persistence despite a blocked journal")
		}
		d.fail = true
		close(d.reply)
		q.running.Wait()
		if _, trash := b.state(); len(trash) != 0 || !listed(q, task.ID).CleanupPending {
			t.Fatalf("undurable intent deleted the slot or lost the record: trash=%v task=%+v", trash, listed(q, task.ID))
		}
		if err := os.Remove(path + ".tmp"); err != nil {
			t.Fatal(err)
		}
		if err := q.Remove(task.ID); err != nil {
			t.Fatal(err)
		}
		q.Close()
		if _, trash := b.state(); !slices.Equal(trash, []string{"p-1"}) || len(q.List()) != 0 {
			t.Fatalf("cleanup retry did not settle exactly once: %v", trash)
		}
	})
}

func TestUploadTimedSnapshotRetainsCleanupUntilConfirmed(t *testing.T) {
	for _, stop := range []struct {
		name   string
		action func(*Queue, string) error
		intent cleanupIntent
		want   string
	}{
		{"cancel", (*Queue).Cancel, cleanupCancel, StateCancelled},
		{"remove", (*Queue).Remove, cleanupRemove, ""},
	} {
		t.Run(stop.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q, b, d, journal, task := pendingUpload(t, true)
				b.trashStarted, b.trashRelease = make(chan struct{}), make(chan struct{})
				b.trashErr = errors.New("network down")
				d.fail = true
				if err := stop.action(q, task.ID); err != nil {
					t.Fatal(err)
				}
				checkEvidence := func() {
					t.Helper()
					time.Sleep(journalDelay + time.Millisecond)
					synctest.Wait()
					rs, _, err := readJournal(journal)
					if err != nil || len(rs) != 1 || rs[0].Cleanup != stop.intent || rs[0].Resume == nil || rs[0].Resume.FileID != "p-1" || rs[0].Resumable {
						t.Fatalf("unresolved cleanup evidence: %+v, %v", rs, err)
					}
				}
				checkEvidence() // timer fires before the delayed transfer result
				close(d.reply)
				<-b.trashStarted
				q.touchJournal() // another job scheduled the normal timer
				checkEvidence()
				crashJournal := filepath.Join(t.TempDir(), "uploads.json")
				data, err := os.ReadFile(journal)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(crashJournal, data, 0o600); err != nil {
					t.Fatal(err)
				}
				close(b.trashRelease)
				q.running.Wait()
				if got := listed(q, task.ID); got.State != StateFailed || got.Error == "" || !got.CleanupPending || got.Resumable || q.Retry(task.ID) == nil {
					t.Fatalf("unconfirmed cleanup offered a restart: %+v", got)
				}
				if n, failed, item := q.Summary(); n != 0 || failed != 1 || item.ID != task.ID || !item.CleanupPending {
					t.Fatalf("unconfirmed cleanup missing from menu: %d/%d %+v", n, failed, item)
				}
				q.Close()
				checkEvidence()
				b.trashStarted, b.trashErr = nil, nil
				next := New(b, 1, nil)
				next.Open(crashJournal, quietLog)
				next.SetResumable(true)
				next.oss.Transport = d
				if err := next.Retry(task.ID); !errors.Is(err, errCleanupPending) {
					t.Fatalf("restarted a cancelled upload: %v", err)
				}
				next.RecoverCleanup()
				next.running.Wait()
				next.Close()
				if got := listed(next, task.ID); got.State != stop.want || got.Resumable || got.CleanupPending || got.Error != "" {
					t.Fatalf("recovered intent: %+v", got)
				}
				if n, failed, item := next.Summary(); n != 0 || failed != 0 || item.ID != "" {
					t.Fatalf("recovered cleanup stayed in menu: %d/%d %+v", n, failed, item)
				}
				if created, trash := b.state(); created != 1 || d.puts != 1 || !slices.Equal(trash, []string{"p-1"}) {
					t.Fatalf("cancelled upload replayed: create=%d puts=%d trash=%v", created, d.puts, trash)
				}
			})
		})
	}
}

func TestUploadLateSuccessWinsOverStalePending(t *testing.T) {
	for _, remove := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			old, b, d, journal, task := pendingUpload(t, true)
			old.Close()
			next := New(b, 1, nil)
			next.Open(journal, quietLog)
			next.SetResumable(true)
			next.oss.Transport = d
			// The drive still reports PENDING when OSS acknowledges the PUT.
			close(d.reply)
			old.running.Wait()
			action := next.Retry
			if remove {
				action = next.Remove
			}
			if err := action(task.ID); err != nil {
				t.Fatal(err)
			}
			next.running.Wait()
			next.Close()
			if got := listed(next, task.ID); remove && got.ID != "" || !remove && (got.State != StateDone || got.FileID != "p-1") {
				t.Fatalf("late OSS acknowledgment lost: %+v", got)
			}
			if created, trash := b.state(); created != 1 || len(trash) != 0 || d.puts != 1 {
				t.Fatalf("stale PENDING caused replay: creates=%d trash=%v puts=%d", created, trash, d.puts)
			}
			if _, err := os.Stat(next.checkpointDir(task.ID)); !os.IsNotExist(err) {
				t.Fatalf("completed slot retained recovery data: %v", err)
			}
		})
	}
}

func TestUploadHandoffBlocksReplayWhileOSSStillOwnsCheckpoint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old, b, d, journal, task := pendingUpload(t, true)
		old.Close()
		q := New(b, 1, nil)
		q.Open(journal, quietLog)
		q.SetResumable(true)
		q.oss.Transport = d
		if err := q.Retry(task.ID); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := listed(q, task.ID); got.State != StateFailed || got.Error == "" || d.puts != 1 {
			t.Fatalf("reused an in-flight OSS grant: %+v puts=%d", got, d.puts)
		}
		if err := q.Remove(task.ID); err == nil {
			t.Fatal("submitted cleanup against an in-flight upload")
		}
		b.complete()
		close(d.reply)
		old.running.Wait()
		if err := q.Remove(task.ID); err != nil {
			t.Fatal(err)
		}
		q.Close()
		if created, trash := b.state(); created != 1 || len(trash) != 0 || d.puts != 1 || len(q.List()) != 0 {
			t.Fatalf("handoff altered successful file: creates=%d trash=%v puts=%d", created, trash, d.puts)
		}
	})
}

func TestUploadLateGrantSurvivesFailedCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		path, journal := filepath.Join(dir, "source"), filepath.Join(dir, "uploads.json")
		if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		b := &delayedGrant{recoveryBackend: recoveryBackend{trashErr: errors.New("offline")}, release: make(chan struct{})}
		q := New(b, 1, nil)
		q.Open(journal, quietLog)
		job, err := q.Add(path, Target{})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if err := q.Remove(job.ID); err != nil {
			t.Fatal(err)
		}
		q.Close()
		next := New(b, 1, nil)
		next.Open(journal, quietLog)
		next.Close()
		close(b.release)
		q.running.Wait()
		b.trashErr = nil
		recovered := New(b, 1, nil)
		recovered.Open(journal, quietLog)
		recovered.RecoverCleanup()
		recovered.running.Wait()
		recovered.Close()
		if created, trash := b.state(); created != 1 || !slices.Equal(trash, []string{"p-1"}) || len(recovered.List()) != 0 {
			t.Fatalf("late orphan: created=%d trash=%v jobs=%v", created, trash, recovered.List())
		}
	})
}

type delayedGrant struct {
	recoveryBackend
	release chan struct{}
}

func (b *delayedGrant) CreateUpload(ctx context.Context, p drive.UploadParams) (*drive.UploadSlot, error) {
	<-b.release
	return b.slotBackend.CreateUpload(ctx, p)
}

func TestUploadLateGrantCannotRecreateRemovedAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		path, journal := filepath.Join(dir, "source"), filepath.Join(dir, "uploads.json")
		if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		b := &delayedGrant{release: make(chan struct{})}
		q := New(b, 1, nil)
		q.Open(journal, quietLog)
		if _, err := q.Add(path, Target{}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		q.Close()
		if err := os.RemoveAll(q.checkpoints); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(journal); err != nil {
			t.Fatal(err)
		}
		close(b.release)
		q.running.Wait()
		if _, err := os.Stat(q.checkpoints); !os.IsNotExist(err) {
			t.Fatalf("removed account recreated by late worker: %v", err)
		}
		if created, trash := b.state(); created != 1 || len(trash) != 0 {
			t.Fatalf("late worker acted after account removal: created=%d trash=%v", created, trash)
		}
	})
}

func TestUploadTrashSubmissionIsNotConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old, b, d, journal, task := pendingUpload(t, true)
		old.Close()
		d.fail = true
		close(d.reply)
		old.running.Wait()
		q := New(b, 1, nil)
		q.Open(journal, quietLog)
		b.unconfirmed = true
		if err := q.Remove(task.ID); !errors.Is(err, errCleanupPending) {
			t.Fatalf("unconfirmed trash: %v", err)
		}
		q.Close()
		if got := listed(q, task.ID); !got.CleanupPending || got.Error == "" {
			t.Fatalf("lost cleanup: %+v", got)
		}
		b.unconfirmed = false
		next := New(b, 1, nil)
		next.Open(journal, quietLog)
		next.RecoverCleanup()
		next.running.Wait()
		next.Close()
		if _, trash := b.state(); !slices.Equal(trash, []string{"p-1"}) || len(next.List()) != 0 {
			t.Fatalf("repeated an already completed trash: %v", trash)
		}
	})
}

func TestUploadUnconfirmedSlotCannotBeReusedOrTrashed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*drive.File)
	}{
		{"drive unavailable", nil},
		{"wrong id", func(f *drive.File) { f.ID = "someone-else" }},
		{"wrong parent", func(f *drive.File) { f.ParentID = "other" }},
		{"folder", func(f *drive.File) { f.Kind = drive.KindFolder }},
		{"changed size", func(f *drive.File) { f.Size++ }},
		{"unknown phase", func(f *drive.File) { f.Phase = "" }},
		{"processing", func(f *drive.File) { f.Phase = drive.PhaseRunning }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old, b, d, journal, task := pendingUpload(t, true)
				old.Close()
				d.fail = true
				close(d.reply)
				old.running.Wait()
				original := b.files["p-1"]
				if tc.mutate == nil {
					b.lookupErr = drive.ErrPasswordRequired
				} else {
					f := original
					tc.mutate(&f)
					b.files["p-1"] = f
				}
				q := New(b, 1, nil)
				q.oss.Transport = d
				q.Open(journal, quietLog)
				q.SetResumable(true)
				if err := q.Retry(task.ID); err != nil {
					t.Fatal(err)
				}
				q.running.Wait()
				if got := listed(q, task.ID); got.State != StateFailed || got.Error == "" {
					t.Fatalf("unknown state was not reported: %+v", got)
				}
				if err := q.Remove(task.ID); err == nil {
					t.Fatal("unconfirmed removal reported success")
				}
				q.Close()
				if created, trash := b.state(); created != 1 || len(trash) != 0 || d.puts != 1 {
					t.Fatalf("unknown file changed: create=%d puts=%d trash=%v", created, d.puts, trash)
				}
				if rs, _, err := readJournal(journal); err != nil || len(rs) != 1 || rs[0].Resume == nil || rs[0].Resume.FileID != "p-1" {
					t.Fatalf("lost evidence: %+v, %v", rs, err)
				}
				b.lookupErr = nil
				b.files["p-1"] = original
				b.complete()
				next := New(b, 1, nil)
				next.Open(journal, quietLog)
				next.RecoverCleanup()
				next.running.Wait()
				next.Close()
				if _, trash := b.state(); len(trash) != 0 || len(next.List()) != 0 {
					t.Fatalf("completed file not protected: trash=%v jobs=%+v", trash, next.List())
				}
			})
		})
	}
}

package upload

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

// fakeBackend never hands out a grant, so a job that reaches CreateUpload
// fails with "no grant"; folders record which parent each was made under.
type fakeBackend struct {
	created chan drive.UploadParams
	mu      sync.Mutex
	folders []string // "parent/name" in creation order
}

func (f *fakeBackend) CreateUpload(ctx context.Context, p drive.UploadParams) (*drive.UploadSlot, error) {
	select {
	case f.created <- p:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &drive.UploadSlot{File: drive.File{ID: "file-" + p.Name}}, nil
}

func (f *fakeBackend) EnsureFolder(_ context.Context, parentID, name string) (*drive.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.folders = append(f.folders, parentID+"/"+name)
	return &drive.File{ID: "dir-" + name}, nil
}

func (f *fakeBackend) Trash(context.Context, []string) error { return nil }

func (*fakeBackend) GetFile(context.Context, string, drive.GetFileParams) (*drive.File, error) {
	return nil, errors.New("unexpected file lookup")
}

// Two files in the same subtree must share one server folder chain, created
// once per level and passed down as the parent of the next.
func TestQueueCreatesFolderTreeOnce(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a", "b"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	backend := &fakeBackend{created: make(chan drive.UploadParams, 2)}
	events := make(chan Task, 64)
	q := New(backend, 2, func(task Task) { events <- task })
	for _, p := range paths {
		if _, err := q.Add(p, Target{ParentID: "root", Dir: "photos/2024"}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if got := (<-backend.created).ParentID; got != "dir-2024" {
			t.Fatalf("file created under %q, want dir-2024", got)
		}
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if strings.Join(backend.folders, ",") != "root/photos,dir-photos/2024" {
		t.Fatalf("folders created = %v", backend.folders)
	}
}

func TestQueueRejectsWorkDuringAndAfterClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "source")
		if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		journal := filepath.Join(dir, "uploads.json")
		kept := Task{ID: "u1", Path: path, Name: "source", Size: 4, Done: 2, State: StateInterrupted, Resumable: true}
		if err := writeJournal(journal, 1, []record{{Task: kept, Resume: &resumeState{FileID: "placeholder", Size: kept.Size}}}); err != nil {
			t.Fatal(err)
		}

		// Hold the last job's final event so Close is waiting on running.
		release := make(chan struct{})
		q := New(restartBackend{}, 1, func(task Task) {
			if task.State == StateInterrupted && task.ParentID == "busy" {
				<-release
			}
		})
		q.Open(journal, quietLog)
		q.SetResumable(true)
		restored := kept
		restored.Revision = listed(q, kept.ID).Revision
		checkpoint := filepath.Join(q.checkpoints, kept.ID)
		if err := os.MkdirAll(checkpoint, 0o700); err != nil {
			t.Fatal(err)
		}
		active, err := q.Add(path, Target{ParentID: "busy"})
		if err != nil {
			t.Fatal(err)
		}
		closed := make(chan struct{})
		go func() {
			q.Close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
			t.Error("Close returned before the interrupted upload settled")
		default:
		}

		req := DirectRequest{
			ID: "sync", Path: path, Name: "fail.bin", Checkpoint: filepath.Join(dir, "sync"),
			SaveSlot: func(*drive.UploadSlot) error { return nil },
		}
		checkRejected := func() {
			t.Helper()
			if _, err := q.Add(path, Target{}); !errors.Is(err, context.Canceled) {
				t.Errorf("add = %v", err)
			}
			if err := q.Retry(kept.ID); !errors.Is(err, context.Canceled) {
				t.Errorf("retry = %v", err)
			}
			if err := q.Remove(kept.ID); !errors.Is(err, context.Canceled) {
				t.Errorf("remove = %v", err)
			}
			if _, err := q.Send(t.Context(), req, nil); !errors.Is(err, context.Canceled) {
				t.Errorf("direct send = %v", err)
			}
			if got := q.List(); len(got) != 2 || got[0] != restored || got[1].ID != active.ID || got[1].State != StateInterrupted {
				t.Errorf("interrupted uploads changed: %+v", got)
			}
		}
		checkRejected()
		close(release)
		<-closed
		checkRejected()

		rs, _, err := readJournal(journal)
		if err != nil || len(rs) != 2 || rs[0].Task != kept || rs[0].Resume == nil || rs[0].Resume.FileID != "placeholder" {
			t.Errorf("lost resumable upload in journal: %v", err)
		}
		if _, err := os.Stat(checkpoint); err != nil {
			t.Errorf("lost checkpoint: %v", err)
		}
	})
}

// Hold the retry's first cloud read until the queue stops. Cleanup uses its
// own context so a cancelled read doesn't preclude a fresh verification.
type lateReadBackend struct {
	slotBackend
	release chan struct{}
	trash   chan struct{}
}

func (b *lateReadBackend) GetFile(ctx context.Context, id string, params drive.GetFileParams) (*drive.File, error) {
	if _, cleanup := ctx.Deadline(); !cleanup {
		<-b.release
		return nil, errors.New("file service unavailable")
	}
	return b.slotBackend.GetFile(ctx, id, params)
}

func (b *lateReadBackend) Trash(ctx context.Context, ids []string) error {
	if b.trash != nil {
		<-b.trash
	}
	return b.slotBackend.Trash(ctx, ids)
}

func TestQueueStopCauseOnClose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stop   func(*Queue, string) error
		queued bool
		late   bool
		want   string // empty for a removed job
	}{
		{"cancel", (*Queue).Cancel, false, false, StateCancelled},
		{"remove", (*Queue).Remove, false, false, ""},
		{"remove during cancel cleanup", (*Queue).Cancel, false, false, ""},
		{"close", nil, false, false, StateInterrupted},
		{"queued cancel", (*Queue).Cancel, true, false, StateCancelled},
		{"queued remove", (*Queue).Remove, true, false, ""},
		{"queued close", nil, true, false, StateInterrupted},
		{"cancel past close grace", (*Queue).Cancel, false, true, StateCancelled},
		{"remove past close grace", (*Queue).Remove, false, true, ""},
		{"close past grace", nil, false, true, StateInterrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				journal := filepath.Join(dir, "uploads.json")
				path := filepath.Join(dir, "source")
				if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
					t.Fatal(err)
				}
				kept := Task{ID: "u1", Path: path, Name: "source", Dir: "folder", Size: 4, State: StateInterrupted}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := writeJournal(journal, 1, []record{{Task: kept, Resume: &resumeState{FileID: "placeholder", ParentID: "folder-id", Size: 4, ModTime: info.ModTime()}}}); err != nil {
					t.Fatal(err)
				}
				backend := &lateReadBackend{release: make(chan struct{})}
				backend.files = map[string]drive.File{"placeholder": {ID: "placeholder", Kind: drive.KindFile, Name: "source", Size: 4, ParentID: "folder-id", Phase: drive.PhasePending}}
				if tc.name == "remove during cancel cleanup" {
					backend.trash = make(chan struct{})
				}
				var events []string
				q := New(backend, 1, func(task Task) {
					events = append(events, task.State)
					if tc.queued && task.State == StateQueued {
						<-backend.release // before the worker can acquire a slot
					}
				})
				q.Open(journal, quietLog)
				q.SetResumable(true)
				checkpoint := filepath.Join(q.checkpoints, kept.ID)
				if err := os.MkdirAll(checkpoint, 0o700); err != nil {
					t.Fatal(err)
				}
				retried := make(chan error, 1)
				go func() { retried <- q.Retry(kept.ID) }()
				synctest.Wait()
				if tc.stop != nil {
					if err := tc.stop(q, kept.ID); err != nil {
						t.Fatal(err)
					}
				}
				release := backend.release
				if backend.trash != nil {
					close(release)
					synctest.Wait()
					if err := q.Retry(kept.ID); err == nil {
						t.Fatal("retried while the prior attempt was still cleaning up")
					}
					if err := q.Remove(kept.ID); err != nil {
						t.Fatal(err)
					}
					release = backend.trash
				}
				closed := make(chan struct{})
				go func() { q.Close(); close(closed) }()
				synctest.Wait()
				if tc.stop == nil {
					// A late Cancel cannot reclassify an earlier shutdown.
					if err := q.Cancel(kept.ID); err != nil {
						t.Fatal(err)
					}
				}
				if tc.late {
					<-closed // the final journal write precedes the backend's reply
					if err := os.WriteFile(filepath.Join(checkpoint, "successor"), []byte("new"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				close(release)
				<-closed
				if err := <-retried; err != nil {
					t.Fatal(err)
				}
				q.running.Wait()

				wantEvents := []string{StateQueued}
				if !tc.queued {
					wantEvents = append(wantEvents, StateUploading)
				}
				if tc.want != "" && !tc.late {
					wantEvents = append(wantEvents, tc.want)
				}
				if !slices.Equal(events, wantEvents) {
					t.Errorf("events = %v, want %v", events, wantEvents)
				}
				created, trashed := backend.state()
				_, statErr := os.Stat(checkpoint)
				keep := tc.want == StateInterrupted
				wantTrash := []string{"placeholder"}
				if keep || tc.late {
					wantTrash = nil // only the successor can clean a handed-off slot
				}
				if created != 0 || !slices.Equal(trashed, wantTrash) {
					t.Errorf("created=%d trash=%v, want no new slots and trash=%v", created, trashed, wantTrash)
				}
				if keep || tc.late {
					if statErr != nil {
						t.Errorf("lost checkpoint: %v", statErr)
					}
				} else if !os.IsNotExist(statErr) {
					t.Errorf("checkpoint not removed: %v", statErr)
				}
				rs, seq, err := readJournal(journal)
				if err != nil || seq != 1 {
					t.Fatalf("journal: seq=%d err=%v", seq, err)
				}
				jobs := q.List()
				if tc.late {
					if _, err := os.Stat(filepath.Join(checkpoint, "successor")); err != nil {
						t.Fatalf("late worker touched successor checkpoint: %v", err)
					}
					if len(rs) != 1 || rs[0].Resume == nil || rs[0].Resume.FileID != "placeholder" || rs[0].Resumable != keep {
						t.Fatalf("handoff lost upload slot: %+v", rs)
					}
					if !keep {
						if rs[0].State != StateCancelled || !rs[0].Cleanup.stopped() {
							t.Fatalf("handoff lost cleanup intent: %+v", rs)
						}
						next := New(backend, 1, nil)
						next.Open(journal, quietLog)
						next.RecoverCleanup()
						next.running.Wait()
						next.Close()
						if _, trash := backend.state(); !slices.Equal(trash, []string{"placeholder"}) || listed(next, kept.ID).State != tc.want {
							t.Fatalf("recovered cleanup: trash=%v jobs=%v", trash, next.List())
						}
						return
					}
				}
				if tc.want == "" {
					if len(rs) != 0 || len(jobs) != 0 {
						t.Errorf("removed upload reappeared: records=%d jobs=%v", len(rs), jobs)
					}
					return
				}
				if len(jobs) != 1 || jobs[0].State != tc.want || jobs[0].Resumable != keep || jobs[0].Error != "" {
					t.Errorf("stopped jobs: %+v", jobs)
				}
				if len(rs) != 1 || rs[0].State != tc.want || rs[0].Resumable != keep || (rs[0].Resume != nil) != keep || (keep && rs[0].Resume.FileID != "placeholder") {
					t.Errorf("journal did not preserve %s with slot kept=%v", tc.want, keep)
				}
			})
		})
	}
}

type lateSlotBackend struct {
	*slotBackend
	release chan struct{}
}

func (b *lateSlotBackend) CreateUpload(ctx context.Context, p drive.UploadParams) (*drive.UploadSlot, error) {
	<-b.release
	return b.slotBackend.CreateUpload(ctx, p)
}

func TestQueueLateSlotAndCompletionOnClose(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stop     func(*Queue, string) error
		complete bool
		late     bool
		want     string
	}{
		{"grant after cancel", (*Queue).Cancel, false, false, StateCancelled},
		{"grant after remove", (*Queue).Remove, false, false, ""},
		{"grant during close", nil, false, false, StateInterrupted},
		{"grant past close grace", nil, false, true, StateInterrupted},
		{"success after cancel", (*Queue).Cancel, true, false, StateDone},
		{"success after remove", (*Queue).Remove, true, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, "source")
				if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
					t.Fatal(err)
				}
				release := make(chan struct{})
				slots := &slotBackend{endpoint: "http://127.0.0.1", lifetime: time.Hour}
				var backend Backend = slots
				if !tc.complete {
					backend = &lateSlotBackend{slotBackend: slots, release: release}
				}
				journal := filepath.Join(dir, "uploads.json")
				q := New(backend, 1, nil)
				q.oss.Transport = pendingSuccess(release)
				q.Open(journal, quietLog)
				q.SetResumable(true)
				task, err := q.Add(path, Target{})
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if tc.stop != nil {
					if err := tc.stop(q, task.ID); err != nil {
						t.Fatal(err)
					}
				}
				closed := make(chan struct{})
				go func() { q.Close(); close(closed) }()
				synctest.Wait()
				if tc.late {
					<-closed
				}
				close(release)
				<-closed
				q.running.Wait()
				created, trash := slots.state()
				keep := tc.stop == nil && !tc.late
				var wantTrash []string
				if !keep && !tc.complete {
					wantTrash = []string{"p-1"}
				}
				if created != 1 || !slices.Equal(trash, wantTrash) {
					t.Errorf("created=%d trash=%v, want one slot and trash=%v", created, trash, wantTrash)
				}
				if _, err := os.Stat(filepath.Join(q.checkpoints, task.ID)); !os.IsNotExist(err) {
					t.Errorf("unexpected checkpoint: %v", err)
				}
				rs, seq, err := readJournal(journal)
				if err != nil || seq != 1 {
					t.Fatalf("journal: seq=%d err=%v", seq, err)
				}
				if tc.want == "" {
					if len(rs) != 0 || len(q.List()) != 0 {
						t.Error("late response restored a removed upload")
					}
					return
				}
				got := listed(q, task.ID)
				if len(rs) != 1 || rs[0].State != tc.want || got.State != tc.want || (rs[0].Resume != nil) != keep || got.Resumable != keep {
					t.Fatalf("expected %s with slot kept=%v, got %+v", tc.want, keep, got)
				}
				if tc.complete && rs[0].FileID != "p-1" {
					t.Error("completed upload lost its cloud ID")
				}
			})
		})
	}
}

// OSS accepted all the bytes but hasn't reported success to the queue yet.
type pendingSuccess chan struct{}

func (release pendingSuccess) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return nil, err
	}
	<-release
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": {`"stored"`}}, Body: http.NoBody, Request: r}, nil
}

func TestQueueCloseLeavesDirectSlotWithCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "source")
		if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		backend := &slotBackend{lifetime: time.Hour}
		journal := filepath.Join(dir, "uploads.json")
		q := New(backend, 1, func(task Task) { t.Errorf("direct job escaped: %+v", task) })
		q.Open(journal, quietLog)
		release := make(chan struct{})
		saveErr := errors.New("owner journal failed")
		req := DirectRequest{
			ID: "sync", Path: path, Name: "direct", Checkpoint: filepath.Join(dir, "sync"),
			SaveSlot: func(*drive.UploadSlot) error { <-release; return saveErr },
		}
		var states []string
		done := make(chan struct{})
		go func() {
			defer close(done)
			id, err := q.Send(t.Context(), req, func(task Task) { states = append(states, task.State) })
			if id != "p-1" || !errors.Is(err, saveErr) {
				t.Errorf("direct result = %q, %v", id, err)
			}
		}()
		synctest.Wait()
		closed := make(chan struct{})
		go func() { q.Close(); close(closed) }()
		synctest.Wait()
		close(release)
		<-closed
		<-done
		if !slices.Equal(states, []string{StateQueued, StateUploading, StateInterrupted}) {
			t.Errorf("direct events = %v", states)
		}
		if _, trash := backend.state(); len(trash) != 0 {
			t.Errorf("trashed caller's slot: %v", trash)
		}
		if _, err := os.Stat(filepath.Join(req.Checkpoint, "direct.json")); err != nil {
			t.Errorf("lost caller's checkpoint: %v", err)
		}
		if rs, _, err := readJournal(journal); err != nil || len(rs) != 0 || len(q.List()) != 0 {
			t.Errorf("direct transfer leaked into manual queue: %v", err)
		}
	})
}

func TestQueueRejectsMissingGrant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.bin")
	if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend := &fakeBackend{created: make(chan drive.UploadParams, 1)}
	events := make(chan Task, 64)
	q := New(backend, 1, func(task Task) { events <- task })
	task, err := q.Add(path, Target{ParentID: "folder"})
	if err != nil {
		t.Fatal(err)
	}
	final := waitFor(t, events, task.ID, func(tk Task) bool { return !tk.Active() })
	if final.State != StateFailed || final.Done != 0 || final.FileID != "" || !strings.Contains(final.Error, "no resumable upload grant") {
		t.Fatalf("missing grant incorrectly accepted: %+v", final)
	}
	if err := q.Remove(task.ID); err != nil {
		t.Fatal(err)
	}
	if len(q.List()) != 0 || q.Remove(task.ID) == nil {
		t.Fatal("removed task still listed")
	}
}

func TestQueueCancelWhileQueued(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a", "b"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	// The first create holds the only slot until the test releases it.
	backend := &fakeBackend{created: make(chan drive.UploadParams)}
	events := make(chan Task, 64)
	q := New(backend, 1, func(task Task) { events <- task })
	first, err := q.Add(paths[0], Target{})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, first.ID, func(tk Task) bool { return tk.State == StateUploading })
	second, err := q.Add(paths[1], Target{})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Cancel(second.ID); err != nil {
		t.Fatal(err)
	}
	cancelled := waitFor(t, events, second.ID, func(tk Task) bool { return !tk.Active() })
	if cancelled.State != StateCancelled {
		t.Fatalf("queued job ended as %s", cancelled.State)
	}
	<-backend.created
	waitFor(t, events, first.ID, func(tk Task) bool { return !tk.Active() })
	if err := q.Retry(second.ID); err != nil {
		t.Fatal(err)
	}
	<-backend.created
	retried := waitFor(t, events, second.ID, func(tk Task) bool { return !tk.Active() })
	if retried.State != StateFailed || !strings.Contains(retried.Error, "no resumable upload grant") {
		t.Fatalf("retried job incorrectly completed without a grant: %+v", retried)
	}
}

// gateBackend holds every create until the test lets one through (it then
// fails, freeing the slot), so the test sees how many files are moving at
// once and in which order they started.
type gateBackend struct {
	started chan string
	release chan struct{}
}

func (b *gateBackend) CreateUpload(ctx context.Context, p drive.UploadParams) (*drive.UploadSlot, error) {
	b.started <- p.Name
	select {
	case <-b.release:
		return nil, errors.New("held")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (*gateBackend) EnsureFolder(context.Context, string, string) (*drive.File, error) {
	return nil, errors.New("unexpected folder create")
}

func (*gateBackend) Trash(context.Context, []string) error { return nil }

func (*gateBackend) GetFile(context.Context, string, drive.GetFileParams) (*drive.File, error) {
	return nil, errors.New("unexpected file lookup")
}

// The concurrent uploads setting: raising it starts waiting files at once, lowering it
// lets moving files finish and holds the rest, and files start in the order
// they were queued whatever the limit.
func TestQueueLimitFollowsSetting(t *testing.T) {
	dir := t.TempDir()
	backend := &gateBackend{started: make(chan string, 8), release: make(chan struct{})}
	q := New(backend, 1, nil)
	defer q.Close()
	for _, name := range []string{"a", "b", "c", "d"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Add(p, Target{}); err != nil {
			t.Fatal(err)
		}
	}
	// expect checks which files start next: exactly these, in whatever order
	// their goroutines reach the server, and nothing beyond them.
	expect := func(names ...string) {
		t.Helper()
		var got []string
		for range names {
			select {
			case name := <-backend.started:
				got = append(got, name)
			case <-time.After(5 * time.Second):
				t.Fatalf("started %v, want %v", got, names)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, names) {
			t.Fatalf("started %v, want %v next in line", got, names)
		}
		select {
		case name := <-backend.started:
			t.Fatalf("%s started over the limit", name)
		case <-time.After(100 * time.Millisecond):
		}
	}

	expect("a")
	q.SetParallel(3)
	expect("b", "c")
	q.SetParallel(1)
	backend.release <- struct{}{}
	backend.release <- struct{}{}
	expect() // two still moving would be over a limit of one
	backend.release <- struct{}{}
	expect("d")
	backend.release <- struct{}{}
}

type ossBackend struct{ endpoint string }

func (b ossBackend) CreateUpload(context.Context, drive.UploadParams) (*drive.UploadSlot, error) {
	return &drive.UploadSlot{File: drive.File{ID: "uploaded"}, OSS: &drive.OSSCredentials{
		Endpoint: b.endpoint, Bucket: "bucket", Key: "object", AccessKeyID: "test", AccessKeySecret: "test",
	}}, nil
}
func (ossBackend) Trash(context.Context, []string) error { return nil }
func (ossBackend) GetFile(context.Context, string, drive.GetFileParams) (*drive.File, error) {
	return nil, errors.New("unexpected file lookup")
}
func (ossBackend) EnsureFolder(context.Context, string, string) (*drive.File, error) {
	return nil, errors.New("unexpected folder create")
}

func TestQueueProgressBetweenEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var events []Task
		q := New(nil, 1, func(task Task) { events = append(events, task) })
		j := &job{Task: Task{ID: "u1", Size: 1200}, ctx: t.Context()}
		q.addJob(j)
		q.setState(j, StateUploading)
		time.Sleep(200 * time.Millisecond)
		q.progress(j, 200)
		time.Sleep(650 * time.Millisecond)
		q.progress(j, 850)
		time.Sleep(150 * time.Millisecond)
		q.progress(j, 1000) // Speed sample due, but too early for another event.
		if got := q.List()[0]; got.Done != 1000 || got.Speed != 1000 || len(events) != 3 || got.Revision != events[2].Revision {
			t.Fatalf("between events: %+v, events: %+v", got, events)
		}
		time.Sleep(50 * time.Millisecond)
		q.progress(j, 1050)
		q.finish(j, "uploaded", nil)
		if len(events) != 5 || events[1].Done != 200 || events[2].Done != 850 || events[3].Done != 1050 || events[3].Speed != 1000 || events[4].State != StateDone {
			t.Fatalf("unexpected progress or completion: %+v", events)
		}
	})
}

func TestQueueUploadsBytesThroughOSS(t *testing.T) {
	content := "local file bytes, without a hash pass"
	stored := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/bucket/object" {
			http.Error(w, "unexpected request", 400)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		stored <- string(body)
		w.Header().Set("ETag", `"uploaded"`)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	events := make(chan Task, 64)
	q := New(ossBackend{endpoint: server.URL}, 1, func(task Task) { events <- task })
	task, err := q.Add(path, Target{})
	if err != nil {
		t.Fatal(err)
	}
	final := waitFor(t, events, task.ID, func(tk Task) bool { return !tk.Active() })
	if final.State != StateDone || final.FileID != "uploaded" || final.Done != int64(len(content)) {
		t.Fatalf("upload ended as %+v", final)
	}
	select {
	case got := <-stored:
		if got != content {
			t.Fatalf("uploaded bytes = %q, want %q", got, content)
		}
	default:
		t.Fatal("completed without storing the file")
	}
}

func waitFor(t *testing.T, events <-chan Task, id string, ok func(Task) bool) Task {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case tk := <-events:
			if tk.ID == id && ok(tk) {
				return tk
			}
		case <-deadline:
			t.Fatalf("no matching event for %s", id)
		}
	}
}

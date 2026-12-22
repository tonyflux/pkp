package upload

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

func TestDirectUploadPersistsSlotBeforeSendingAndResumesWithoutRecreate(t *testing.T) {
	oss, endpoint := newFakeOSS(t)
	backend := &slotBackend{endpoint: endpoint, lifetime: time.Hour}
	path, want := threeParts(t)
	var manual atomic.Int32
	q := New(backend, 1, func(Task) { manual.Add(1) })
	t.Cleanup(q.Close)
	journal := filepath.Join(t.TempDir(), "uploads.json")
	q.Open(journal, quietLog)
	checkpoint := filepath.Join(t.TempDir(), "operation")
	persistErr := errors.New("journal unavailable")
	req := DirectRequest{ID: "sync-op", Path: path, Name: "safe.tmp", ParentID: "folder", Checkpoint: checkpoint,
		SaveSlot: func(slot *drive.UploadSlot) error {
			if slot.File.ID == "" || slot.OSS == nil {
				t.Fatal("slot callback has no usable recovery identity")
			}
			return persistErr
		}}
	id, err := q.Send(context.Background(), req, nil)
	if id != "p-1" || !errors.Is(err, persistErr) {
		t.Fatalf("save failure = %q, %v", id, err)
	}
	oss.mu.Lock()
	started := oss.nextID
	oss.mu.Unlock()
	if started != 0 {
		t.Fatal("OSS transfer started before owner persisted the slot")
	}
	if slot, err := RecoverDirect(req); err != nil || slot == nil || slot.File.ID != id || slot.OSS.Key != "obj-1" {
		t.Fatalf("owner lost the durable slot: %+v, %v", slot, err)
	}
	oss.set(func(_ string, part int) bool { return part > 1 }, nil)
	req.SaveSlot = func(*drive.UploadSlot) error { return nil }
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() { _, err := q.Send(ctx, req, nil); finished <- err }()
	oss.waitStored(t, "obj-1#1")
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("direct upload did not stop")
	}
	q.Close()
	oss.set(nil, nil)
	q2 := New(backend, 1, nil)
	t.Cleanup(q2.Close)
	if id, err = q2.Send(context.Background(), req, nil); err != nil || id != "p-1" {
		t.Fatalf("resume = %q, %v", id, err)
	}
	created, trashed := backend.state()
	if created != 1 || len(trashed) != 0 {
		t.Fatalf("created=%d trashed=%v", created, trashed)
	}
	oss.mu.Lock()
	got, firstPart := oss.objects["obj-1"], oss.received["obj-1#1"]
	oss.mu.Unlock()
	if !bytes.Equal(got, want) || firstPart != 1 {
		t.Fatalf("wrong resumed content or retransferred completed part (%d)", firstPart)
	}
	if len(q.List()) != 0 || len(q2.List()) != 0 || manual.Load() != 0 {
		t.Fatal("direct upload leaked into manual transfer center")
	}
	if rs, _, err := readJournal(journal); err != nil || len(rs) != 0 {
		t.Fatalf("manual journal contains direct job: %v %v", rs, err)
	}
}

type ambiguousBackend struct {
	*slotBackend
	calls atomic.Int32
}

func (b *ambiguousBackend) CreateUpload(context.Context, drive.UploadParams) (*drive.UploadSlot, error) {
	b.calls.Add(1)
	return nil, errors.New("response lost after server accepted creation")
}

func TestDirectUploadLostCreateResponseCannotBlindlyRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(path, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &ambiguousBackend{slotBackend: &slotBackend{}}
	req := DirectRequest{ID: "unknown", Path: path, Name: "new", Checkpoint: filepath.Join(t.TempDir(), "op"), SaveSlot: func(*drive.UploadSlot) error { return nil }}
	for range 2 {
		q := New(b, 1, nil)
		_, err := q.Send(context.Background(), req, nil)
		q.Close()
		if !errors.Is(err, ErrUnknown) {
			t.Fatalf("lost create response = %v", err)
		}
	}
	if b.calls.Load() != 1 {
		t.Fatalf("ambiguous operation created %d times", b.calls.Load())
	}
}

func TestDirectUploadAdmissionAfterQueueWait(t *testing.T) {
	for _, stop := range []string{"cancel", "close"} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				backend := &slotBackend{}
				q := New(backend, 1, nil)
				busy := &job{ctx: t.Context()}
				q.enqueue(busy)
				if err := q.acquire(busy.ctx, busy); err != nil {
					t.Fatal(err)
				}
				dir := t.TempDir()
				path := filepath.Join(dir, "data")
				if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
					t.Fatal(err)
				}
				admitted := 0
				refused := errors.New("intent not durable")
				req := DirectRequest{ID: "waiting", Path: path, Name: "temp", Checkpoint: filepath.Join(dir, "checkpoint"),
					BeforeCreate: func(context.Context) error { admitted++; return refused },
					SaveSlot:     func(*drive.UploadSlot) error { return errors.New("unexpected slot") }}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() { _, err := q.Send(ctx, req, nil); done <- err }()
				synctest.Wait()
				if stop == "close" {
					q.Close()
				} else {
					cancel()
				}
				if err := <-done; !errors.Is(err, context.Canceled) || admitted != 0 {
					t.Fatalf("waiting job entered create: %v admissions=%d", err, admitted)
				}
				q.release()
				q.Close()
				if _, err := RecoverDirect(req); !errors.Is(err, ErrUnknown) {
					t.Fatalf("missing historical checkpoint proved rejection: %v", err)
				}
				next := New(backend, 1, nil)
				defer next.Close()
				if _, err := next.Send(t.Context(), req, nil); !errors.Is(err, refused) || admitted != 1 {
					t.Fatalf("unexpected retry: %v admissions=%d", err, admitted)
				}
				if slot, err := RecoverDirect(req); err != nil || slot != nil || backend.created != 0 {
					t.Fatalf("failed intent reached the server: %v %v creates=%d", slot, err, backend.created)
				}
			})
		})
	}
}

type rejectingDirect struct {
	*slotBackend
	status int
	calls  int
}

func (b *rejectingDirect) CreateUpload(context.Context, drive.UploadParams) (*drive.UploadSlot, error) {
	b.calls++
	return nil, &drive.APIError{Status: b.status}
}

func TestDirectUploadOnlyRetriesConfirmedRejection(t *testing.T) {
	for _, status := range []int{403, 408, 503} {
		backend := &rejectingDirect{slotBackend: &slotBackend{}, status: status}
		dir := t.TempDir()
		req := DirectRequest{ID: "same-op", Name: "temp", Path: filepath.Join(dir, "data"), Checkpoint: filepath.Join(dir, "op"), SaveSlot: func(*drive.UploadSlot) error { return nil }}
		if err := os.WriteFile(req.Path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			q := New(backend, 1, nil)
			_, err := q.Send(t.Context(), req, nil)
			q.Close()
			if err == nil || errors.Is(err, ErrUnknown) != (status != 403) {
				t.Fatalf("status %d: %v", status, err)
			}
		}
		slot, err := RecoverDirect(req)
		if slot != nil || status == 403 && (err != nil || backend.calls != 2) || status != 403 && (!errors.Is(err, ErrUnknown) || backend.calls != 1) {
			t.Fatalf("status %d: %v %v creates=%d", status, slot, err, backend.calls)
		}
		req.ID = "foreign-op"
		if _, err := RecoverDirect(req); !errors.Is(err, ErrUnknown) {
			t.Fatal("accepted evidence from another operation")
		}
	}
}

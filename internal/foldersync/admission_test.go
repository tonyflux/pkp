package foldersync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tonyflux/pkp/internal/syncfs"
)

type waitingUpload struct {
	*memoryCloud
	queued chan struct{}
}

func (b waitingUpload) Upload(ctx context.Context, _ UploadRequest, _ func(int64, int64)) (Node, error) {
	close(b.queued)
	<-ctx.Done()
	return Node{}, ctx.Err()
}

func TestSyncQueuedUploadCanResumeOrDetach(t *testing.T) {
	for _, action := range []string{"resume", "remove", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			m, b, root := newTestManager(t)
			writeSyncFile(t, root, "file", "original")
			pair := pairFromPreview(t, m, previewConfig(root))
			waiting := waitingUpload{b, make(chan struct{})}
			m.opts.Backend = func(string) (Backend, error) { return waiting, nil }
			r := m.pairs[pair.ID]
			exit := make(chan struct{})
			go func() { defer close(exit); m.reconcile(r) }()
			select {
			case <-waiting.queued:
			case <-exit:
				t.Fatal("upload failed before joining queue")
			}
			var err error
			if action == "shutdown" {
				err = m.Close()
			} else {
				err = m.Pause(t.Context(), pair.ID, true)
			}
			<-exit
			if err != nil || b.writes != 0 {
				t.Fatalf("queue cancellation: %v, writes=%d", err, b.writes)
			}
			m.opts.Backend = func(string) (Backend, error) { return b, nil }
			loaded, err := New(m.opts)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(root, ".pkp-sync")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cancelled staging still claims the root: %v", err)
			}
			if action == "remove" {
				if err = loaded.RemoveAccount(t.Context(), pair.Account); err != nil || b.writes != 0 || len(loaded.List()) != 0 {
					t.Fatalf("removal started a queued upload: %v writes=%d", err, b.writes)
				}
				return
			}
			loaded.ctx = t.Context()
			if err = loaded.Pause(t.Context(), pair.ID, false); err != nil {
				t.Fatal(err)
			}
			loaded.reconcile(loaded.pairs[pair.ID])
			if b.writes != 2 || len(b.nodes) != 1 || loaded.List()[0].State != "idle" {
				t.Fatalf("queue did not recover: %+v, writes=%d", loaded.List(), b.writes)
			}
		})
	}
}

func TestSyncCrashedWaiterAbandonedOnEdit(t *testing.T) {
	m, b, root := newTestManager(t)
	writeSyncFile(t, root, "x", "source")
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	op := r.record.Operations[0]
	op.Stage, op.Temp = uploadQueued, ".pkp-sync-"+op.ID
	stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, stage, op.ID+".upload", "sou")
	if err = m.saveLocked(); err != nil {
		t.Fatal(err)
	}
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if err = loaded.BeginEdit(t.Context(), pair.ID); err != nil || b.writes != 0 {
		t.Fatalf("started a crashed waiter: %v, writes=%d", err, b.writes)
	}
	if _, err = os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan staging after edit: %v", err)
	}
}

type uploadReceipt struct {
	*memoryCloud
	slot string
}

func (b uploadReceipt) RecoverUpload(req UploadRequest) error {
	if b.slot != "" {
		return req.SaveSlot(b.slot, []byte(`{"slot":true}`))
	}
	return nil
}

func (b uploadReceipt) Upload(ctx context.Context, req UploadRequest, progress func(int64, int64)) (Node, error) {
	if b.slot == "" {
		return b.memoryCloud.Upload(ctx, req, progress)
	}
	return (&slotCloud{b.memoryCloud, b.slot}).Upload(ctx, req, progress)
}

func TestSyncUploadReceiptReconcilesOwnerJournalGap(t *testing.T) {
	for _, mode := range []string{"partial", "rejected", "pending", "completed"} {
		t.Run(mode, func(t *testing.T) {
			m, b, root := newTestManager(t)
			writeSyncFile(t, root, "file", "original")
			pair := pairFromPreview(t, m, previewConfig(root))
			r := m.pairs[pair.ID]
			op := r.record.Operations[0]
			op.Stage, op.Temp = uploadIntent, ".pkp-sync-"+op.ID
			stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
			if err != nil {
				t.Fatal(err)
			}
			backend := uploadReceipt{memoryCloud: b}
			data, wantID, writes := "original", op.ID, 2
			switch mode {
			case "partial":
				op.Stage, data = uploadQueued, "ori"
			case "pending", "completed":
				backend.slot, wantID = "stored", "stored"
				n := Node{ID: wantID, Name: op.Temp, ParentID: pair.CloudID, Size: 8, Phase: "PENDING"}
				if mode == "completed" {
					n.Phase, writes = "COMPLETE", 1
					b.bytes[wantID] = []byte(data)
				}
				b.nodes[wantID] = n
			}
			writeSyncFile(t, stage, op.ID+".upload", data)
			m.opts.Backend = func(string) (Backend, error) { return backend, nil }
			m.reconcile(r)
			if r.record.Pair.State != "idle" || b.writes != writes || len(b.nodes) != 1 || b.nodes[wantID].Name != "file" || string(b.bytes[wantID]) != "original" {
				t.Fatalf("created another slot or published partial bytes: %+v, writes=%d", b.nodes, b.writes)
			}
		})
	}
}

func TestSyncRejectedCreateIsNotRetriedByRemoval(t *testing.T) {
	m, b, root := newTestManager(t)
	writeSyncFile(t, root, "file", "original")
	pair := pairFromPreview(t, m, previewConfig(root))
	op := m.pairs[pair.ID].record.Operations[0]
	op.Stage, op.Temp = uploadIntent, ".pkp-sync-"+op.ID
	m.opts.Backend = func(string) (Backend, error) { return uploadReceipt{memoryCloud: b}, nil }
	if err := m.RemoveAccount(t.Context(), pair.Account); err != nil || len(m.List()) != 0 || b.writes != 0 {
		t.Fatalf("removal repeated a rejected upload: %v, writes=%d", err, b.writes)
	}
}

type refusedFolder struct{ *memoryCloud }

func (b refusedFolder) Mkdir(context.Context, string, string, string) (Node, error) {
	return Node{}, ErrPermission
}

func TestSyncMkdirRejectionDoesNotBecomeUnknown(t *testing.T) {
	m, b, root := newTestManager(t)
	if err := os.Mkdir(filepath.Join(root, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	m.opts.Backend = func(string) (Backend, error) { return refusedFolder{b}, nil }
	m.reconcile(m.pairs[pair.ID])
	if m.List()[0].State != "permission" {
		t.Fatalf("rejection hidden: %+v", m.List())
	}
	m.opts.Backend = func(string) (Backend, error) { return b, nil }
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	loaded.ctx = t.Context()
	loaded.reconcile(loaded.pairs[pair.ID])
	if b.writes != 2 || len(b.nodes) != 1 || loaded.List()[0].State != "idle" {
		t.Fatalf("failed to retry rejected folder: %+v", loaded.List())
	}
}

func TestSyncRepairRetainsPreservedDeletionThroughPreview(t *testing.T) {
	m, b, root := newTestManager(t)
	b.nodes["keep"] = Node{ID: "keep", Name: "keep", ParentID: "root", Size: 4}
	b.bytes["keep"] = []byte("keep")
	b.nodes["new"] = Node{ID: "new", Name: "new", ParentID: "root", Size: 3}
	b.bytes["new"] = []byte("new")
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	r.record.Baseline["keep"] = baseline{Cloud: nodeAt(r.record.Snapshot.Cloud, "keep"), Preserved: "local"}
	r.record.Operations = []*operation{{ID: uid(), Action: "download", Direction: "download", Path: "new", Cloud: nodeAt(r.record.Snapshot.Cloud, "new"), ConfigVersion: configProof(pair.Config), Stage: "download-intent"}}
	r.record.Repair = true
	if err := m.saveBaselineLocked(r); err != nil {
		t.Fatal(err)
	}
	if err := m.BeginEdit(t.Context(), pair.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := loaded.Preview(t.Context(), pair.Config)
	if err != nil || preview.Downloads != 0 || preview.Deletes != 0 || preview.Conflicts != 0 {
		t.Fatalf("repair resurrected a preserved deletion: %+v %v", preview, err)
	}
	if _, changed, err := loaded.Start(t.Context(), preview.ID); err != nil || changed != nil {
		t.Fatalf("preview and start used different baselines: %v %+v", err, changed)
	}
	if loaded.pairs[pair.ID].record.Baseline["keep"].Preserved != "local" || b.writes != 1 {
		t.Fatal("repair reset a previously verified deletion")
	}
}

func TestSyncRepairRechecksOriginalEvidence(t *testing.T) {
	for _, action := range []string{"edit", "remove", "account", "damaged"} {
		t.Run(action, func(t *testing.T) {
			m, b, root := newTestManager(t)
			b.nodes["file"] = Node{ID: "file", Name: "file", Size: 4, ParentID: "root"}
			b.bytes["file"] = []byte("data")
			pair := pairFromPreview(t, m, previewConfig(root))
			r := m.pairs[pair.ID]
			r.record.Operations[0].Stage = "download-intent"
			old := filepath.Join(t.TempDir(), "old")
			if err := os.Rename(root, old); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			m.reconcile(r)
			if !r.record.Repair {
				t.Fatal("replacement was not detected")
			}
			loaded, err := New(m.opts)
			if err != nil {
				t.Fatal(err)
			}
			settle := func() error {
				switch action {
				case "remove":
					return loaded.Remove(t.Context(), pair.ID)
				case "account":
					return loaded.RemoveAccount(t.Context(), pair.Account)
				default:
					return loaded.BeginEdit(t.Context(), pair.ID)
				}
			}
			if err = settle(); !errors.Is(err, syncfs.ErrRootChanged) || b.writes != 0 {
				t.Fatalf("accepted the wrong root: %v", err)
			}
			if err = os.Remove(root); err != nil {
				t.Fatal(err)
			}
			if err = os.Rename(old, root); err != nil {
				t.Fatal(err)
			}
			if action == "edit" {
				if err = loaded.Pause(t.Context(), pair.ID, true); err != nil {
					t.Fatal(err)
				}
				if err = settle(); !errors.Is(err, context.Canceled) || b.writes != 0 {
					t.Fatalf("repair ignored explicit pause: %v", err)
				}
				if err = loaded.Pause(t.Context(), pair.ID, false); err != nil {
					t.Fatal(err)
				}
			}
			if action == "damaged" {
				writeSyncFile(t, filepath.Join(m.opts.Dir, pair.ID), "baseline-"+r.record.Version+".json", "{}")
				if err = settle(); !errors.Is(err, ErrRepair) || b.writes != 0 {
					t.Fatalf("damaged baseline accepted: %v", err)
				}
				return
			}
			if err = settle(); err != nil || b.writes != 1 {
				t.Fatalf("original evidence refused: %v writes=%d", err, b.writes)
			}
			if data, err := os.ReadFile(filepath.Join(root, "file")); err != nil || string(data) != "data" {
				t.Fatalf("missing settled file: %q %v", data, err)
			}
		})
	}
}

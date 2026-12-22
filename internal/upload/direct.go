package upload

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
)

// ErrUnknown means slot creation may have succeeded without a usable response.
// Reconcile the cloud operation before supplying a recovered Slot; never retry
// the operation under a new ID merely because Send returned this error.
var ErrUnknown = i18n.New("暂无法确认云端是否已创建，请先核对云端状态")

var (
	errDirectCheckpoint = i18n.New("断点续传记录与当前操作不匹配")
	errDirectActive     = i18n.New("传输操作正在进行")
	errDirectExpired    = i18n.New("上传授权已过期，请先核对云端状态")
)

// DirectRequest sends an immutable caller-owned regular file. ID and Checkpoint
// belong to exactly one operation and must survive interruption; Checkpoint is
// a private directory, not a manual-upload checkpoint. SaveSlot must durably
// save the grant and its file ID before returning nil. An expired recovered
// grant is not replaced or trashed: the caller must first reconcile its file.
type DirectRequest struct {
	ID, Path, ParentID, Name, Checkpoint string
	Slot                                 *drive.UploadSlot
	// BeforeCreate runs after admission and before submitting a new slot.
	BeforeCreate func(context.Context) error
	SaveSlot     func(*drive.UploadSlot) error
}

type directJob struct {
	checkpoint string
	progress   func(Task)
}

type directRecord struct {
	ID, Path, ParentID, Name string
	Size                     int64
	ModTime                  time.Time
	Creating                 bool
	Slot                     *drive.UploadSlot
	Complete                 bool
}

// Send shares this account queue's FIFO file slots and OSS executor, but never
// enters List, the manual journal, or OnChange. Cancelling retains all recovery
// evidence and never trashes a cloud version. The caller owns final cleanup.
func (q *Queue) Send(ctx context.Context, req DirectRequest, onProgress func(Task)) (string, error) {
	if req.ID == "" || req.Name == "" || req.SaveSlot == nil || !filepath.IsAbs(req.Path) || !filepath.IsAbs(req.Checkpoint) {
		return "", errDirectCheckpoint
	}
	info, err := os.Lstat(req.Path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errDirectCheckpoint
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	j := &job{Task: Task{ID: req.ID, Path: req.Path, ParentID: req.ParentID, Name: req.Name, Size: info.Size(), State: StateQueued, UpdatedAt: stamp()}, ctx: ctx, cancel: cancel,
		direct: &directJob{checkpoint: filepath.Clean(req.Checkpoint), progress: onProgress}}
	if err := q.lockForWork(); err != nil {
		return "", err
	}
	for other := range q.direct {
		if other.ID == req.ID || other.direct.checkpoint == j.direct.checkpoint {
			q.mu.Unlock()
			return "", errors.Join(ErrUnknown, errDirectActive)
		}
	}
	q.direct[j] = struct{}{}
	q.enqueue(j)
	q.running.Add(1)
	q.directRunning.Add(1)
	defer func() {
		q.mu.Lock()
		delete(q.direct, j)
		q.mu.Unlock()
		q.running.Done()
		q.directRunning.Done()
	}()
	q.emitAndUnlock(j, true)
	if err := q.acquire(ctx, j); err != nil {
		q.finish(j, "", err)
		return "", err
	}
	defer q.release()
	q.setState(j, StateUploading)
	id, err := q.send(ctx, j, req, info)
	q.finish(j, id, err)
	return id, err
}

// RecoverDirect reads evidence only. A nil slot without error proves that
// creation was rejected or not attempted. Absence alone proves neither.
func RecoverDirect(req DirectRequest) (*drive.UploadSlot, error) {
	info, err := os.Lstat(req.Path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.Join(ErrUnknown, err)
	}
	r, err := readDirect(req, info)
	if err != nil || r.Slot == nil && r.Creating {
		return nil, errors.Join(ErrUnknown, err)
	}
	return r.Slot, nil
}

func readDirect(req DirectRequest, info os.FileInfo) (directRecord, error) {
	data, err := os.ReadFile(filepath.Join(req.Checkpoint, "direct.json"))
	if err != nil {
		return directRecord{}, err
	}
	// Missing Creating must not decode as an explicit rejection.
	r := directRecord{Creating: true}
	if json.Unmarshal(data, &r) != nil || r.ID != req.ID || r.Path != req.Path || r.ParentID != req.ParentID || r.Name != req.Name || r.Size != info.Size() || !r.ModTime.Equal(info.ModTime()) ||
		r.Complete && r.Slot == nil || r.Slot != nil && (r.Slot.File.ID == "" || r.Slot.OSS == nil) {
		return directRecord{}, errDirectCheckpoint
	}
	return r, nil
}

func checkDirectFile(path string, before os.FileInfo) error {
	after, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return errDirectCheckpoint
	}
	return nil
}

func (q *Queue) send(ctx context.Context, j *job, req DirectRequest, info os.FileInfo) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := checkDirectFile(req.Path, info); err != nil {
		return "", err
	}
	if err := os.MkdirAll(req.Checkpoint, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(req.Checkpoint, "direct.json")
	r, err := readDirect(req, info)
	if errors.Is(err, os.ErrNotExist) {
		r = directRecord{ID: req.ID, Path: req.Path, ParentID: req.ParentID, Name: req.Name, Size: info.Size(), ModTime: info.ModTime()}
		if req.BeforeCreate != nil && req.Slot == nil {
			// Bridge the two journals: interruption during the owner's intent
			// write still leaves positive evidence of non-submission.
			if err = saveRecord(path, r); err != nil {
				return "", err
			}
		}
	} else if err != nil {
		return "", errors.Join(ErrUnknown, err)
	}
	if req.Slot != nil {
		if r.Slot != nil && (r.Slot.File.ID != req.Slot.File.ID || !sameGrant(r.Slot.OSS, req.Slot.OSS)) {
			return "", errDirectCheckpoint
		}
		r.Slot = req.Slot
	}
	if r.Complete && r.Slot != nil && r.Slot.File.ID != "" && r.Slot.OSS != nil {
		if err := req.SaveSlot(r.Slot); err != nil {
			return r.Slot.File.ID, err
		}
		q.progress(j, info.Size())
		return r.Slot.File.ID, nil
	}
	if r.Slot == nil {
		if r.Creating {
			return "", ErrUnknown
		}
		if req.BeforeCreate != nil {
			if err := req.BeforeCreate(ctx); err != nil {
				return "", err
			}
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		r.Creating = true
		if err := saveRecord(path, r); err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			r.Creating = false
			return "", errors.Join(err, saveRecord(path, r))
		}
		r.Slot, err = q.backend.CreateUpload(ctx, drive.UploadParams{ParentID: req.ParentID, Name: req.Name, Size: info.Size()})
		if err != nil {
			var api *drive.APIError
			if errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != 408 || errors.Is(err, drive.ErrPasswordRequired) || errors.Is(err, drive.ErrNoCredentials) {
				r.Slot, r.Creating = nil, false
				return "", errors.Join(err, saveRecord(path, r))
			}
			return "", errors.Join(ErrUnknown, err)
		}
	}
	if r.Slot == nil || r.Slot.File.ID == "" || r.Slot.OSS == nil {
		return "", ErrUnknown
	}
	// Keep the response even if the owner's journal fails. No bytes may be
	// sent until both our recovery record and the owner's callback succeed.
	if err := saveRecord(path, r); err != nil {
		return r.Slot.File.ID, errors.Join(ErrUnknown, err)
	}
	if err := req.SaveSlot(r.Slot); err != nil {
		return r.Slot.File.ID, err
	}
	slot := &resumeState{FileID: r.Slot.File.ID, Grant: *r.Slot.OSS, Size: info.Size(), ModTime: info.ModTime()}
	if !slot.fresh(time.Now()) {
		return slot.FileID, errDirectExpired
	}
	q.mu.Lock()
	j.resume, j.FileID = slot, slot.FileID
	q.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return slot.FileID, err
	}
	if err := checkDirectFile(req.Path, info); err != nil {
		return slot.FileID, err
	}
	if err := q.transfer(ctx, j, slot, true); err != nil {
		return slot.FileID, err
	}
	if err := checkDirectFile(req.Path, info); err != nil {
		return slot.FileID, err
	}
	r.Complete = true
	if err := saveRecord(path, r); err != nil {
		return slot.FileID, err
	}
	q.progress(j, info.Size())
	return slot.FileID, nil
}

func sameGrant(a, b *drive.OSSCredentials) bool {
	return a != nil && b != nil && *a == *b
}

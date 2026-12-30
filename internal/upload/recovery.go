package upload

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
)

var (
	errSlotUnknown    = i18n.New("暂无法确认云端文件状态，已保留上传记录，请稍后重试")
	errCleanupPending = i18n.New("云端上传未清理完毕，已保留记录，请稍后点“移除”重试")
)

type cleanupIntent string

const (
	cleanupCancel  cleanupIntent = "cancel"
	cleanupRemove  cleanupIntent = "remove"
	cleanupReplace cleanupIntent = "replace" // no resume: retire the old object before starting over
)

func (c cleanupIntent) stopped() bool { return c == cleanupCancel || c == cleanupRemove }

func (j *job) removing() bool {
	return j.cleanup == cleanupRemove && (j.State != StateFailed || j.cleaning)
}

// Only timed-out workers participate in the handoff. A new Open attaches
// before scanning the receipt directory; the retiring worker unlinks itself
// before notifying the current owner. Either side therefore sees a late file.
var retiring sync.Map // checkpoint directory -> *retirement

type retirement struct {
	mu     sync.Mutex
	next   *Queue
	ctx    context.Context
	revoke context.CancelFunc
	late   string
	failed *record
}

func (q *Queue) attachRetirements() {
	retiring.Range(func(key, value any) bool {
		if filepath.Dir(key.(string)) == q.checkpoints {
			r := value.(*retirement)
			r.mu.Lock()
			if r.ctx.Err() == nil {
				r.next = q
			}
			r.mu.Unlock()
		}
		return true
	})
}

func (q *Queue) detachRetirements(forget bool) {
	retiring.Range(func(key, value any) bool {
		if filepath.Dir(key.(string)) == q.checkpoints {
			r := value.(*retirement)
			r.mu.Lock()
			if forget || r.next == q {
				r.next = nil
			}
			if forget {
				r.revoke()
				retiring.CompareAndDelete(key, r)
			}
			r.mu.Unlock()
		}
		return true
	})
}

func (q *Queue) retire(j *job) {
	if dir := q.checkpointDir(j.ID); dir != "" && !q.forgotten {
		ctx, revoke := context.WithCancel(context.Background())
		r := &retirement{ctx: ctx, revoke: revoke}
		if _, busy := retiring.LoadOrStore(dir, r); busy {
			revoke()
		} else {
			j.retirement = r
			if j.creating {
				// A later account removal revokes this exact path even if the
				// same account has signed back in before the response arrives.
				path, err := reserveLate(q.checkpoints)
				if err != nil {
					q.journal.log.Warn("upload: could not reserve cleanup receipt", "error", err)
				} else {
					j.latePath = path
				}
			}
		}
	}
	if j.Active() {
		j.State, j.Speed = StateInterrupted, 0
		j.Revision = revision.Add(1)
		if j.cleanup.stopped() {
			j.State = StateCancelled
		} else if !j.keepSlot && j.resume != nil {
			j.cleanup = cleanupReplace
		}
		q.indexJob(j)
	}
}

const storedReceipt = ".oss-stored"

func (q *Queue) retired(j *job) {
	r := j.retirement
	if r == nil {
		return
	}
	if j.latePath != "" {
		_ = os.Remove(j.latePath)
	}
	r.mu.Lock()
	retiring.CompareAndDelete(q.checkpointDir(j.ID), r)
	next := r.next
	r.next = nil
	r.revoke()
	r.mu.Unlock()
	if next != nil {
		next.takeOwnership(j.ID, r.late, r.failed)
	}
}

type slotStatus int

const (
	slotPending slotStatus = iota
	slotComplete
	slotGone
)

// Only a live pending file with the original identity may be reused or
// trashed. A running/unknown phase may be the server processing a successful
// upload. The hash sent to CreateUpload is not a content checksum.
func (q *Queue) slotState(ctx context.Context, j *job, slot *resumeState) (slotStatus, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if slot.FileID == "" {
		return 0, errSlotUnknown
	}
	q.mu.Lock()
	owner, busy := retiring.Load(q.checkpointDir(j.ID))
	busy = busy && owner != j.retirement
	q.mu.Unlock()
	if busy {
		return 0, errSlotUnknown
	}
	f, err := q.backend.GetFile(ctx, slot.FileID, drive.GetFileParams{})
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err != nil {
		var api *drive.APIError
		if drive.IsInRecycleBin(err) || drive.IsNotFound(err) && errors.As(err, &api) && api.Name == "file_not_found" {
			return q.goneState(j, slot)
		}
		return 0, errSlotUnknown
	}
	if f == nil || f.ID != slot.FileID || f.Kind != drive.KindFile || int64(f.Size) != slot.Size ||
		f.Name != cmp.Or(slot.Name, j.Name) || (slot.UserID != "" && f.UserID != slot.UserID) ||
		(slot.Created != "" && f.CreatedTime != slot.Created) ||
		(slot.ParentID != "" && f.ParentID != slot.ParentID) || (slot.ParentID == "" && j.Dir == "" && f.ParentID != j.ParentID) {
		return 0, errSlotUnknown
	}
	if !f.Trashed && f.Phase == drive.PhaseComplete {
		return slotComplete, nil
	}
	if f.Trashed {
		return q.goneState(j, slot)
	}
	if f.Phase != drive.PhasePending {
		return 0, errSlotUnknown
	}
	return q.commitState(j, slot)
}

func (q *Queue) goneState(j *job, slot *resumeState) (slotStatus, error) {
	if state, err := q.commitState(j, slot); err != nil || state == slotComplete {
		return state, err
	}
	return slotGone, nil
}

// Trash submits an asynchronous drive task. Keep the ID until a read-back
// actually sees the recycle bin, an absent file, or a completed upload.
func (q *Queue) cleanSlot(ctx context.Context, j *job, slot *resumeState) (string, error) {
	select {
	case <-ctx.Done():
		return "", errCleanupPending
	case q.cleaners <- struct{}{}:
		defer func() { <-q.cleaners }()
	}
	ctx, cancel := context.WithTimeout(ctx, trashTimeout)
	defer cancel()
	for submitted := false; ; submitted = true {
		state, err := q.slotState(ctx, j, slot)
		if err != nil {
			return "", errCleanupPending
		}
		switch state {
		case slotComplete:
			return slot.FileID, nil
		case slotGone:
			return "", nil
		}
		if !submitted {
			if ctx.Err() != nil {
				return "", errCleanupPending
			}
			if err := q.backend.Trash(ctx, []string{slot.FileID}); err != nil {
				return "", errCleanupPending
			}
			continue
		}
		select {
		case <-ctx.Done():
			return "", errCleanupPending
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// One worker owns the slot through verification, cleanup and local release.
func (q *Queue) discard(j *job) (string, error) {
	q.mu.Lock()
	if q.handedOff {
		q.mu.Unlock()
		return "", context.Canceled
	}
	if j.cleanup == "" {
		j.cleanup = cleanupReplace
	}
	slot, boundary := j.resume, j.stop
	q.mu.Unlock()
	if boundary != nil {
		<-boundary.done
		if boundary.err != nil {
			return "", errCleanupPending
		}
	} else if err := q.recordStop(true); err != nil {
		return "", errCleanupPending
	}
	return q.discardRecorded(j, slot)
}

func (q *Queue) discardRecorded(j *job, slot *resumeState) (string, error) {
	id, err := q.cleanSlot(q.ownership, j, slot)
	if err == nil && id == "" {
		q.deleteCheckpoint(j)
		q.clearSlot(j)
	}
	return id, err
}

func (q *Queue) clearSlot(j *job) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.handedOff {
		q.releaseReceipt(j)
		j.generation++
		j.resume = nil
		if j.cleanup == cleanupReplace {
			j.cleanup = ""
		}
	}
}

// Legacy receipts share the SDK directory: only Open may prune one after
// seeing a durable terminal state. New receipts outlive the SDK directory.
func (q *Queue) completeCheckpoint(j *job) {
	if dir := q.checkpointDir(j.ID); dir != "" && j.receipt == "" {
		if _, err := os.Stat(filepath.Join(dir, storedReceipt)); !os.IsNotExist(err) {
			return
		}
	}
	q.deleteCheckpoint(j)
}

// Serialize with the final snapshot, never hold up List or Cancel on disk I/O.
func (q *Queue) deleteCheckpoint(j *job) {
	q.jmu.Lock()
	defer q.jmu.Unlock()
	if q.ownership.Err() != nil {
		return
	}
	if dir := q.checkpointDir(j.ID); dir != "" {
		if _, busy := retiring.Load(dir); !busy {
			_ = os.RemoveAll(dir)
		}
	}
}

// RecoverCleanup runs only on a live session, never when parked for sign-in.
// It settles one interrupted cleanup at a time and never queues an upload.
func (q *Queue) RecoverCleanup() {
	if q.lockForWork() != nil {
		return
	}
	q.recovering = true
	var pending []*job
	for _, j := range q.jobs {
		if q.claimCleanup(j) {
			pending = append(pending, j)
		}
	}
	q.recoverAndUnlock(pending)
}

func (q *Queue) claimCleanup(j *job) bool {
	if j == nil || !j.recoverable || !j.cleanup.stopped() || j.resume == nil || j.Active() || j.cleaning {
		return false
	}
	if _, busy := retiring.Load(q.checkpointDir(j.ID)); busy {
		return false
	}
	j.cleaning, j.recoverable = true, false
	if j.removing() {
		q.stats.Remove(j.ID)
	}
	return true
}

func (q *Queue) recoverAndUnlock(pending []*job) {
	if len(pending) == 0 {
		q.mu.Unlock()
		return
	}
	q.running.Add(1)
	q.mu.Unlock()
	go func() {
		defer q.running.Done()
		if q.OnRemove != nil {
			q.OnRemove()
		}
		for _, j := range pending {
			// Open already read this intent from disk. Do not rewrite the
			// whole journal once per recovered record before checking it.
			id, err := q.discardRecorded(j, j.resume)
			q.finishCleanup(j, id, err)
		}
	}()
}

func (q *Queue) finishCleanup(j *job, id string, err error) error {
	if id != "" {
		q.completeCheckpoint(j)
	}
	q.mu.Lock()
	j.cleaning = false
	if q.handedOff {
		q.indexJob(j)
		q.mu.Unlock()
		q.retired(j)
		return context.Canceled
	}
	if id != "" {
		q.releaseReceipt(j)
	}
	if err != nil {
		j.State, j.Error = StateFailed, errCleanupPending.Error()
	} else if j.cleanup == cleanupRemove {
		q.deleteJob(j)
		q.mu.Unlock()
		q.touchJournal()
		return nil
	} else {
		if id != "" {
			j.State, j.FileID, j.Done = StateDone, id, j.Size
		} else if j.cleanup == cleanupCancel {
			j.State, j.Done = StateCancelled, 0
		}
		j.Error, j.resume, j.cleanup = "", nil, ""
	}
	j.UpdatedAt = stamp()
	q.emitAndUnlock(j, true)
	return err
}

// A create response that misses even the final snapshot cannot update the
// next session's journal. Save its identity separately until cleanup succeeds.
const latePrefix = "late-"

func (q *Queue) lateGrant(j *job, slot *resumeState) {
	slot.Grant = drive.OSSCredentials{} // cleanup needs only the file identity
	r := record{Task: j.Task, Resume: slot, Cleanup: cleanupRemove}
	r.State = StateCancelled
	owner := j.retirement
	if owner == nil || owner.ctx.Err() != nil {
		return
	}
	if j.latePath == "" {
		owner.failed = &r
		return
	}
	receipt := filepath.Join(q.checkpoints, filepath.Base(j.latePath)[1:])
	if err := saveLate(j.latePath, receipt, r); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			q.journal.log.Warn("upload: could not save late cleanup receipt", "error", err)
			owner.failed = &r
		}
		return
	}
	owner.mu.Lock()
	hasSuccessor := owner.next != nil
	owner.mu.Unlock()
	if !hasSuccessor {
		if _, err := q.cleanSlot(owner.ctx, j, slot); err == nil {
			_ = os.Remove(receipt)
			return
		}
	}
	owner.late = receipt
}

func reserveLate(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".late-")
	if err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func saveLate(reserved, path string, value any) error {
	f, err := os.OpenFile(reserved, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return commitJSON(f, path, value)
}

func (q *Queue) restoreLate(path string) *job {
	data, err := os.ReadFile(path)
	var r record
	if err != nil || json.Unmarshal(data, &r) != nil || r.Resume == nil || r.Resume.FileID == "" {
		if !errors.Is(err, os.ErrNotExist) {
			q.journal.log.Warn("upload: unreadable late grant", "path", path)
		}
		return nil
	}
	if _, busy := retiring.Load(q.checkpointDir(r.ID)); busy {
		return nil // the writer is still handling this exact grant
	}
	q.prune = append(q.prune, path)
	return q.addLate(r, true)
}

func (q *Queue) addLate(r record, durable bool) *job {
	for _, j := range q.jobs {
		if j.resume != nil && j.resume.FileID == r.Resume.FileID {
			return nil
		}
	}
	q.seq++
	r.ID = "u" + strconv.Itoa(q.seq)
	r.Revision = revision.Add(1)
	j := &job{Task: r.Task, resume: r.Resume, cleanup: cleanupRemove, recoverable: durable}
	q.addJob(j)
	return j
}

// The old worker never calls the new backend or writes the new journal. A
// live successor owns the cleanup and publishes any failure on its own row.
func (q *Queue) takeOwnership(id, late string, failed *record) {
	if q.lockForWork() != nil {
		return
	}
	if failed != nil {
		// No durable receipt: expose the identity to the live owner, but
		// require a new, persisted Remove before attempting any cleanup.
		j := q.addLate(*failed, false)
		if j == nil {
			q.mu.Unlock()
			return
		}
		j.State, j.Error, j.UpdatedAt = StateFailed, errCleanupPending.Error(), stamp()
		q.running.Add(1)
		defer q.running.Done()
		q.emitAndUnlock(j, true)
		return
	}
	j := q.jobs[id]
	if late != "" {
		j = q.restoreLate(late)
	}
	if !q.recovering || !q.claimCleanup(j) {
		q.mu.Unlock()
		return
	}
	q.recoverAndUnlock([]*job{j})
}

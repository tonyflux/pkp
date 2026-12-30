package upload

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tonyflux/pkp/internal/drive"
)

// Only PUT Object and CompleteMultipartUpload can commit an object. A crash
// during part uploads must still allow ordinary multipart resume. Reserve a
// durable, unique file before the committing request, then rename it in place
// on a definitive reply. An unresolved reservation is *not* a failed PUT.
const (
	commitPrefix = "commit-"
	storedSuffix = ".stored"
	deniedSuffix = ".rejected"
)

type ossCommit struct {
	queue     *Queue
	job       *job
	slot      *resumeState
	path      string
	uncertain bool
}

func (c *ossCommit) Do(r *http.Request) (*http.Response, error) {
	multipart := strings.Contains(r.URL.RawQuery, "uploadId=")
	if !(r.Method == http.MethodPut && !multipart || r.Method == http.MethodPost && multipart) {
		return c.queue.oss.Do(r)
	}
	// SDK retries after a lost response must not overwrite a possible success.
	var err error
	switch {
	case c.uncertain:
		err = errSlotUnknown
	case c.path == "":
		err = c.reserve()
		if err != nil && !errors.Is(err, context.Canceled) {
			c.queue.journal.log.Warn("upload: could not reserve OSS receipt", "error", err)
			err = errSlotUnknown
		}
	}
	if err == nil {
		err = r.Context().Err()
	}
	if err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, err
	}
	resp, err := c.queue.oss.Do(r)
	if err != nil || resp.StatusCode < 400 || resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout {
		c.uncertain = true
	}
	return resp, err
}

func (c *ossCommit) reserve() error {
	q, j := c.queue, c.job
	q.jmu.Lock()
	defer q.jmu.Unlock()
	q.mu.Lock()
	if err := j.ctx.Err(); err != nil {
		q.mu.Unlock()
		return err
	}
	identity := *c.slot
	identity.Grant = drive.OSSCredentials{}
	r := record{Task: j.Task, Resume: &identity, Generation: j.generation + 1}
	r.Revision = 0
	if !j.keepSlot {
		r.Cleanup = cleanupReplace
	}
	q.mu.Unlock()
	reserved, err := reserveLate(q.checkpoints)
	if err != nil {
		return err
	}
	path := filepath.Join(q.checkpoints, commitPrefix+j.ID+"-"+filepath.Base(reserved)[len(".late-"):])
	if err := saveLate(reserved, path, r); err != nil {
		return err
	}
	q.mu.Lock()
	j.receipt, j.generation = path, r.Generation
	q.mu.Unlock()
	c.path = path
	return nil
}

func (c *ossCommit) settle(uploadErr error) {
	if c.path == "" || uploadErr != nil && c.uncertain {
		return
	}
	suffix := storedSuffix
	if uploadErr != nil {
		suffix = deniedSuffix
	}
	// No create or mkdir here: account removal revokes this exact path.
	if err := commitDirectRecord(c.path, c.path+suffix); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			c.queue.journal.log.Warn("upload: could not settle OSS receipt", "error", err)
		}
		return
	}
	if uploadErr != nil {
		q := c.queue
		q.mu.Lock()
		if !q.handedOff {
			q.prune = append(q.prune, c.path+suffix)
			c.job.receipt = ""
		}
		q.mu.Unlock()
	}
}

// Called with mu held, in the same transition that removes the slot from
// the journal. A pending marker can also be superseded by cloud COMPLETE.
func (q *Queue) releaseReceipt(j *job) {
	if j.receipt != "" {
		q.prune = append(q.prune, j.receipt, j.receipt+storedSuffix, j.receipt+deniedSuffix)
		j.receipt = ""
	}
}

func validReceipt(name, id string) bool {
	suffix, ok := strings.CutPrefix(name, commitPrefix+id+"-")
	return ok && suffix != "" && !strings.ContainsAny(suffix, `./\:`)
}

// Scan even for a task whose first coalesced journal write never ran. Older
// receipts cannot replace a newer grant, nor resurrect removed history.
func (q *Queue) restoreCommit(path string, seq int) {
	base := strings.TrimSuffix(strings.TrimSuffix(path, storedSuffix), deniedSuffix)
	name := filepath.Base(base)
	id, _, _ := strings.Cut(strings.TrimPrefix(name, commitPrefix), "-")
	n := seqOf(id)
	if n <= 0 || !validReceipt(name, id) {
		return
	}
	j := q.jobs[id]
	if j == nil && n <= seq || j != nil && j.State == StateDone {
		q.prune = append(q.prune, path)
		return
	}
	data, err := os.ReadFile(path)
	if path == base && errors.Is(err, os.ErrNotExist) {
		// A timed-out worker can publish between ReadDir and ReadFile.
		path = base + storedSuffix
		data, err = os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			path = base + deniedSuffix
			data, err = os.ReadFile(path)
		}
	}
	var r record
	if err != nil || json.Unmarshal(data, &r) != nil || r.ID != id || r.Resume == nil || r.Resume.FileID == "" {
		// A concurrent completion may have renamed the file. Never interpret
		// an unreadable reservation as permission to trash its slot.
		if j != nil && j.receipt == "" {
			j.receipt = base
		}
		return
	}
	if j == nil {
		j = &job{Task: r.Task}
		j.Revision = revision.Add(1)
		q.addJob(j)
		q.seq = max(q.seq, n)
	}
	if r.Generation < j.generation || r.Generation == j.generation &&
		(j.receipt != "" && j.receipt != base || j.resume != nil && j.resume.FileID != r.Resume.FileID) {
		q.prune = append(q.prune, path)
		return
	}
	if j.receipt != "" && j.receipt != base {
		q.releaseReceipt(j)
	}
	if j.resume == nil || j.resume.FileID != r.Resume.FileID {
		j.resume, j.Size, j.cleanup = r.Resume, r.Resume.Size, r.Cleanup
		j.State, j.Error, j.Speed = StateInterrupted, "", 0
		if j.cleanup == "" {
			j.cleanup = cleanupReplace // a receipt contains no grant
		}
	}
	q.indexJob(j)
	j.receipt, j.generation = base, r.Generation
	if strings.HasSuffix(path, deniedSuffix) {
		q.prune = append(q.prune, path)
		j.receipt = ""
	}
}

// A matching acknowledgment is authoritative even if the drive metadata
// lags. Absent/corrupt receipts and unresolved requests fail closed on PENDING.
func (q *Queue) commitState(j *job, slot *resumeState) (slotStatus, error) {
	if j.receipt != "" {
		matches := func(suffix string) bool {
			data, err := os.ReadFile(j.receipt + suffix)
			var r record
			return err == nil && json.Unmarshal(data, &r) == nil && r.ID == j.ID &&
				r.Generation == j.generation && r.Resume != nil && r.Resume.FileID == slot.FileID
		}
		if matches(storedSuffix) {
			return slotComplete, nil
		}
		if matches(deniedSuffix) {
			q.mu.Lock()
			if !q.handedOff {
				q.prune = append(q.prune, j.receipt+deniedSuffix)
				j.receipt = ""
			}
			q.mu.Unlock()
			return slotPending, nil
		}
		return 0, errSlotUnknown
	}
	// Older releases put a success receipt inside the SDK directory.
	if dir := q.checkpointDir(j.ID); dir != "" {
		data, err := os.ReadFile(filepath.Join(dir, storedReceipt))
		if !os.IsNotExist(err) {
			var id string
			if err == nil && json.Unmarshal(data, &id) == nil && id == slot.FileID {
				return slotComplete, nil
			}
			return 0, errSlotUnknown
		}
	}
	return slotPending, nil
}

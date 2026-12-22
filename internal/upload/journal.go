package upload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// journalDelay coalesces a burst of state changes — a folder of small
	// files finishing one after another — into one write.
	journalDelay = time.Second
	// keepDone bounds the finished history kept across restarts. Failed,
	// cancelled and interrupted records stay until the user clears them.
	keepDone = 1000
	// journalVersion is bumped when the file's meaning changes.
	journalVersion = 1
)

type journalFile struct {
	Version int `json:"version"`
	// Seq is the last number the queue handed out. The surviving records
	// cannot say how far it got — they are removed, or dropped by keepDone —
	// so without it a restart would give a removed task's ID to a new one.
	Seq   int      `json:"seq,omitempty"`
	Tasks []record `json:"tasks"`
}

// record is one job as the journal keeps it: the task, and the slot an
// unfinished upload can continue in. The slot holds an OSS grant, which is
// why it lives here and not in the Task the webview gets.
type record struct {
	Task
	Resume     *resumeState  `json:"resume,omitempty"`
	Cleanup    cleanupIntent `json:"cleanup,omitempty"`
	Receipt    string        `json:"receipt,omitempty"`
	Generation uint64        `json:"generation,omitempty"`
}

// journal is where an opened queue keeps its records between sessions.
type journal struct {
	path    string
	log     *slog.Logger
	pending bool
	// closed is set by the queue's final write; nothing writes after it, so
	// a late job cannot clobber what the next session has already read.
	closed bool
}

// Open restores the records an earlier session saved at path and keeps the
// file current from now on. Uploads that were still queued or running when
// that session ended come back interrupted: nothing restarts on its own. A
// file that cannot be read is moved aside rather than overwritten. The OSS
// checkpoints of resumable uploads live in a directory beside it.
func (q *Queue) Open(path string, log *slog.Logger) {
	rs, seq, err := readJournal(path)
	if err != nil {
		log.Warn("upload: journal unreadable, starting empty", "path", path, "error", err)
		if err := os.Rename(path, path+".bad"); err != nil {
			log.Warn("upload: could not move the unreadable journal aside", "error", err)
		}
		rs, seq = nil, 0
	}

	q.jmu.Lock()
	defer q.jmu.Unlock()
	q.journal = &journal{path: path, log: log}
	q.mu.Lock()
	q.checkpoints = strings.TrimSuffix(path, filepath.Ext(path)) + ".resume"
	q.attachRetirements()
	q.seq = max(q.seq, seq)
	for _, r := range rs {
		t := r.Task
		n := seqOf(t.ID)
		if n == 0 || q.jobs[t.ID] != nil {
			continue
		}
		if t.Active() {
			t.State = StateInterrupted
		}
		if t.State == StateDone {
			r.Resume = nil
		}
		if r.Resume == nil {
			if r.Cleanup == cleanupRemove {
				continue
			}
			r.Cleanup = ""
		} else if t.State == StateCancelled && r.Cleanup == "" {
			r.Cleanup = cleanupCancel
		}
		t.Revision = revision.Add(1)
		j := &job{Task: t, resume: r.Resume, cleanup: r.Cleanup, generation: r.Generation, recoverable: r.Cleanup.stopped()}
		if r.Resume != nil && r.Receipt != "" {
			if validReceipt(r.Receipt, j.ID) {
				j.receipt = filepath.Join(q.checkpoints, r.Receipt)
			} else {
				j.receipt = filepath.Join(q.checkpoints, commitPrefix+j.ID+"-invalid")
			}
		}
		q.jobs[t.ID] = j
		q.seq = max(q.seq, n)
	}
	// Checkpoints of jobs without a kept slot are left over from a crash
	// or a removal that did not get to clean up.
	var stale []string
	if entries, err := os.ReadDir(q.checkpoints); err == nil {
		// A final OSS request can precede even the first coalesced journal
		// write. Restore its ID before assigning new IDs to late creates.
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), commitPrefix) {
				q.restoreCommit(filepath.Join(q.checkpoints, e.Name()), seq)
			}
		}
		for _, e := range entries {
			path := filepath.Join(q.checkpoints, e.Name())
			if !e.IsDir() {
				if strings.HasPrefix(e.Name(), latePrefix) {
					q.restoreLate(path)
				}
				continue
			}
			if _, busy := retiring.Load(path); busy {
				continue
			}
			if j := q.jobs[e.Name()]; j == nil || j.resume == nil {
				stale = append(stale, path)
			}
		}
	}
	consolidate := len(q.prune) > 0
	q.mu.Unlock()
	for _, dir := range stale {
		_ = os.RemoveAll(dir)
	}
	if consolidate {
		q.writeJournalLocked()
	}
}

// touchJournal schedules a write. It must not be called while holding mu:
// the write takes jmu, then mu.
func (q *Queue) touchJournal() {
	q.jmu.Lock()
	defer q.jmu.Unlock()
	if q.journal == nil || q.journal.closed || q.journal.pending {
		return
	}
	q.journal.pending = true
	time.AfterFunc(journalDelay, q.saveJournal)
}

func (q *Queue) saveJournal() {
	q.jmu.Lock()
	defer q.jmu.Unlock()
	q.journal.pending = false
	q.writeJournalLocked()
}

// A stop with a known file ID is a recovery boundary. Ordinary queued jobs
// have nothing to clean and can still coalesce their writes.
func (q *Queue) recordStop(hasSlot bool) error {
	if !hasSlot {
		q.touchJournal()
		return nil
	}
	q.jmu.Lock()
	defer q.jmu.Unlock()
	return q.writeJournalLocked()
}

// writeJournalLocked writes the records now; jmu must be held.
func (q *Queue) writeJournalLocked() error {
	jn := q.journal
	if jn == nil || jn.closed {
		return nil
	}
	rs, seq, prune := q.snapshot()
	sort.Slice(rs, func(a, b int) bool { return seqOf(rs[a].ID) < seqOf(rs[b].ID) })
	if err := writeJournal(jn.path, seq, records(rs, keepDone)); err != nil {
		q.mu.Lock()
		q.prune = append(prune, q.prune...)
		q.mu.Unlock()
		jn.log.Warn("upload: journal not saved", "path", jn.path, "error", err)
		return err
	}
	// Only retire evidence captured with this exact snapshot. A later
	// completion may have arrived while the rename was in progress.
	for _, path := range prune {
		_ = os.Remove(path)
	}
	return nil
}

// Copy under mu, sort and encode after unlocking. Published slots are immutable.
func (q *Queue) snapshot() ([]record, int, []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]record, 0, len(q.jobs))
	for _, j := range q.jobs {
		r := record{Task: q.view(j), Resume: j.resume, Cleanup: j.cleanup, Generation: j.generation}
		r.Revision = 0
		if j.receipt != "" {
			r.Receipt = filepath.Base(j.receipt)
		}
		// Never erase evidence merely because a stop was requested. The same
		// snapshot is used by the regular timer and by Close's final handoff.
		if j.Active() {
			switch context.Cause(j.ctx) {
			case errCancelled, errRemoved:
				r.State = StateCancelled
			case errClosed:
				r.State = StateInterrupted
				r.Resumable = j.keepSlot && q.resumableSlot(j)
			}
			if !j.keepSlot && r.Resume != nil && r.Cleanup == "" {
				r.Cleanup = cleanupReplace
			}
		}
		if r.Cleanup == cleanupRemove && r.Resume == nil {
			continue
		}
		out = append(out, r)
	}
	prune := q.prune
	q.prune = nil
	return out, q.seq, prune
}

// records compacts a private snapshot in place: each job's last state without the
// speed, and without the byte count unless a kept slot makes it mean
// something after a restart; only the newest keep finished uploads stay,
// so the file and the list remain bounded.
func records(rs []record, keep int) []record {
	var done []int
	for i := range rs {
		if rs[i].State == StateDone {
			done = append(done, i)
		}
	}
	var drop map[int]bool
	if len(done) > keep {
		// RFC 3339 in UTC, as stamp writes it, sorts as text.
		sort.SliceStable(done, func(a, b int) bool { return rs[done[a]].UpdatedAt > rs[done[b]].UpdatedAt })
		drop = make(map[int]bool, len(done)-keep)
		for _, i := range done[keep:] {
			drop[i] = true
		}
	}
	out := rs[:0]
	for i, r := range rs {
		if drop[i] {
			continue
		}
		r.Speed = 0
		if r.Resume == nil {
			r.Done = 0
		}
		out = append(out, r)
	}
	return out
}

func readJournal(path string) ([]record, int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var f journalFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, 0, err
	}
	if f.Version != journalVersion {
		return nil, 0, fmt.Errorf("upload: journal version %d is not %d", f.Version, journalVersion)
	}
	return f.Tasks, f.Seq, nil
}

// writeJournal replaces path atomically: a crash mid-write leaves the
// previous journal, never half of a new one. Owner-only: kept slots carry
// OSS grants.
func writeJournal(path string, seq int, rs []record) error {
	return saveRecord(path, journalFile{Version: journalVersion, Seq: seq, Tasks: rs})
}

// Upload journals, direct checkpoints and late receipts share the same durability
// boundary: flush file contents before publishing, then sync the rename.
func saveRecord(path string, value any) error {
	f, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	return commitJSON(f, path, value)
}

func commitJSON(f *os.File, path string, value any) error {
	err := json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = commitDirectRecord(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

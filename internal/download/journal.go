package download

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"time"

	"github.com/tonyflux/pkp/internal/transferhistory"
)

const (
	// journalDelay coalesces a burst of state changes — a folder of small
	// files finishing one after another — into one write.
	journalDelay = time.Second
	// keepDone bounds the finished history kept across restarts. Failed,
	// paused, cancelled and interrupted records stay until cleared.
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

// record is one job as the journal keeps it: the task, and the ranges an
// unfinished download still has to fetch.
type record struct {
	Task
	Parts []part `json:"parts,omitempty"`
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
// file current from now on. Downloads that were queued or running when that
// session ended come back interrupted, with what they had on disk: nothing
// restarts on its own. A file that cannot be read is moved aside rather than
// overwritten.
func (q *Queue) Open(path string, log *slog.Logger) {
	rs, seq, err := readJournal(path)
	if err != nil {
		log.Warn("download: journal unreadable, starting empty", "path", path, "error", err)
		if err := os.Rename(path, path+".bad"); err != nil {
			log.Warn("download: could not move the unreadable journal aside", "error", err)
		}
		rs, seq = nil, 0
	}

	q.mu.Lock()
	q.seq = max(q.seq, seq)
	if len(q.jobs) == 0 && len(rs) != 0 {
		q.jobs = make(map[string]*job, len(rs))
		q.order = make([]*job, 0, len(rs))
	}
	for i := range rs {
		r := &rs[i]
		t := &r.Task
		n := seqOf(t.ID)
		if n == 0 || q.jobs[t.ID] != nil {
			continue
		}
		if t.Active() {
			t.State = StateInterrupted
		}
		t.Speed, t.Threads, t.Resumable = 0, 0, false
		j := &job{Task: *t}
		if r.Parts != nil {
			j.parts = make([]*part, len(r.Parts))
			for i := range r.Parts {
				j.parts[i] = &r.Parts[i]
			}
		}
		q.addJob(j)
		q.indexJob(j)
		q.seq = max(q.seq, n)
	}
	jobs := q.orderedJobs()
	sort.Slice(jobs, func(a, b int) bool { return seqOf(jobs[a].ID) < seqOf(jobs[b].ID) })
	for i, j := range jobs {
		j.position = i
	}
	q.mu.Unlock()

	q.jmu.Lock()
	q.journal = &journal{path: path, log: log}
	q.jmu.Unlock()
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
	q.writeJournalLocked()
}

// writeJournalLocked writes the records now; jmu must be held.
func (q *Queue) writeJournalLocked() {
	jn := q.journal
	if jn == nil || jn.closed {
		return
	}
	jn.pending = false
	rs, seq := q.snapshot(keepDone)
	if err := writeJournal(jn.path, seq, rs); err != nil {
		jn.log.Warn("download: journal not saved", "path", jn.path, "error", err)
	}
}

// Copy only retained jobs in queue order, with the last number handed out.
func (q *Queue) snapshot(keep int) ([]record, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	jobs := transferhistory.Newest(q.orderedJobs(), keep, func(j *job) (string, bool) {
		return j.UpdatedAt, j.State == StateDone
	})
	out := make([]record, 0, len(jobs))
	for _, j := range jobs {
		r := record{Task: j.Task}
		r.Revision, r.Speed, r.Threads = 0, 0, 0
		j.pmu.Lock()
		if j.parts != nil {
			r.Parts = make([]part, len(j.parts))
			for i, p := range j.parts {
				r.Parts[i] = *p
			}
		}
		j.pmu.Unlock()
		out = append(out, r)
	}
	return out, q.seq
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
	// Capacity hint only: the encoder writes this key once per task. Older
	// or hand-edited files still go through the same JSON decoder.
	if n := bytes.Count(data, []byte(`"updatedAt":`)); n > 0 {
		f.Tasks = make([]record, 0, n)
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, 0, err
	}
	if f.Version != journalVersion {
		return nil, 0, fmt.Errorf("download: journal version %d is not %d", f.Version, journalVersion)
	}
	return f.Tasks, f.Seq, nil
}

// writeJournal replaces path atomically: a crash mid-write leaves the
// previous journal, never half of a new one. Owner-only, like the rest of
// the account's files.
func writeJournal(path string, seq int, rs []record) error {
	data, err := json.Marshal(journalFile{Version: journalVersion, Seq: seq, Tasks: rs})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

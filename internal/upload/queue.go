// Package upload pushes local files into the drive using an OSS grant and
// parallel multipart transfers. Each file is a job with its own context; a
// queue opened on a journal file keeps its records across restarts and, with
// Resumable upload on, what an unfinished upload had already sent. Every transfer
// goes through the app's Proxy setting.
package upload

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	osstransport "github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/transport"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/netproxy"
	"github.com/tonyflux/pkp/internal/transferstats"
)

// Task states, in the order a job passes through them.
const (
	StateQueued    = "queued"
	StateUploading = "uploading"
	StateDone      = "done"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
	// StateInterrupted is a job the app quit under: it was queued or
	// running when the session ended. Retrying continues it when it kept
	// its slot and starts it from the top otherwise.
	StateInterrupted = "interrupted"
)

const (
	// partSize and parallelParts shape the multipart transfer: four 8 MiB
	// parts in flight saturate a home uplink without holding much memory.
	partSize      = 8 << 20
	parallelParts = 4
	// emitInterval bounds how often a running job wakes the UI.
	emitInterval = 200 * time.Millisecond
	// speedWindow is how far back the rate is measured; parts complete in
	// bursts, so a shorter window would flicker.
	speedWindow = time.Second
	// closeGrace is how long Close waits for cancelled jobs to trash their
	// placeholders before writing the journal and returning.
	closeGrace = 3 * time.Second
	// trashTimeout bounds a placeholder check, trash and confirmation.
	trashTimeout = 10 * time.Second
	// grantMargin is how long a kept grant must still run for an upload to
	// continue under it. PikPak issues grants for 12 hours; with less than
	// this left, starting over under a fresh one beats sending parts the
	// deadline would refuse halfway.
	grantMargin = 10 * time.Minute
	// expirySkew allows for this computer's clock running ahead of OSS's
	// when deciding that a failure was the grant running out.
	expirySkew = 30 * time.Second
)

// The first stop request owns the attempt, even if Close follows it.
var (
	errCancelled = errors.New("upload: cancelled")
	errRemoved   = errors.New("upload: removed")
	errClosed    = errors.New("upload: the app is closing")
)

var revision atomic.Uint64

// CurrentRevision is the process-wide watermark for merging upload snapshots
// with changes that may reach the webview out of order across account sessions.
func CurrentRevision() uint64 { return revision.Load() }

// Task is one file's place in the queue, as the UI sees it.
type Task struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	ParentID string `json:"parentId"`
	// Dir is the folder path under ParentID the file goes into, "/"-joined
	// and relative, e.g. "photos/2024"; empty for a file dropped directly.
	// The folders are created on the server when the job runs.
	Dir   string `json:"dir"`
	Size  int64  `json:"size"`
	State string `json:"state"`
	// Done is bytes sent to OSS. A stopped upload that can resume keeps
	// it: that much is already there.
	Done int64 `json:"done"`
	// Speed is bytes per second over the last window, uploading only.
	Speed int64  `json:"speed"`
	Error string `json:"error"`
	// FileID is the drive file once the server has it.
	FileID string `json:"fileId"`
	// Resumable marks a stopped upload that retrying continues where it
	// stopped: resumable transfer is on, and the queue still holds its placeholder,
	// the part already sent and a grant with time left.
	Resumable bool `json:"resumable"`
	// CleanupPending allows Remove to retry cleanup but never a new upload.
	CleanupPending bool `json:"cleanupPending,omitempty"`
	// SavedTo names the destination for people, "All Files / Photos / 2024";
	// empty when it could not be named.
	SavedTo string `json:"savedTo"`
	// UpdatedAt is the RFC 3339 time of the last state change: when it was
	// queued, started, or finished, failed or was cancelled.
	UpdatedAt string `json:"updatedAt"`
	Revision  uint64 `json:"revision,omitempty"`
}

// Target is where a queued file lands: the folder it was dropped on, the
// relative folder path under it (made on the server when the job runs, ""
// for none), and how that destination reads in the list.
type Target struct {
	ParentID string
	Dir      string
	SavedTo  string
}

// Active is whether the job still has work ahead of it.
func (t Task) Active() bool {
	return t.State == StateQueued || t.State == StateUploading
}

// Backend is what the queue needs from the drive: a slot per file, and a
// way to discard the placeholder when the transfer does not finish.
type Backend interface {
	CreateUpload(ctx context.Context, params drive.UploadParams) (*drive.UploadSlot, error)
	EnsureFolder(ctx context.Context, parentID, name string) (*drive.File, error)
	GetFile(ctx context.Context, id string, params drive.GetFileParams) (*drive.File, error)
	Trash(ctx context.Context, ids []string) error
}

type job struct {
	Task
	position int // slot in Queue.order, independent of the scheduler FIFO
	ctx      context.Context
	cancel   context.CancelCauseFunc
	keepSlot bool // resumable setting when this attempt started
	// resume is the slot the job sends into: kept between attempts when
	// the queue resumes, nil when it has none.
	resume       *resumeState
	cleanup      cleanupIntent // persisted separately from the outcome of this attempt
	cleaning     bool          // a stopped job is being reconciled outside the queue lock
	recoverable  bool          // this cleanup was read from durable storage
	creating     bool          // CreateUpload hasn't yet returned an ID
	latePath     string        // reserved on handoff for a late create response
	receipt      string        // unique reservation for the final OSS request
	generation   uint64        // orders grant replacement and commit receipts for this ID
	stop         *stopBoundary // shared by workers cancelled in the same batch
	retirement   *retirement   // shared only while a timed-out worker is alive
	direct       *directJob
	// FIFO links let a cancelled attempt leave in constant time. ready is
	// allocated only if acquire actually has to wait.
	prev, next *job
	ready      chan struct{}
	// lastEmit throttles progress events; lastDone/lastAt are the previous
	// speed sample.
	lastEmit time.Time
	lastDone int64
	lastAt   time.Time
}

// resumeState is a job's slot on the drive: the placeholder file, the OSS
// grant for its object, and the local file as it was when the slot was
// made. A failed or interrupted upload keeps it, so the next attempt can
// continue in the same object. It goes into the journal and never to the
// webview: the grant is a credential.
type resumeState struct {
	FileID  string               `json:"fileId"`
	Grant   drive.OSSCredentials `json:"grant"`
	Size    int64                `json:"size"`
	ModTime time.Time            `json:"modTime"`
	// The server may choose a different name or create the file in a nested folder.
	Name     string `json:"name,omitempty"`
	ParentID string `json:"parentId,omitempty"`
	UserID   string `json:"userId,omitempty"`
	Created  string `json:"created,omitempty"`
}

// fresh says whether the grant still has grantMargin to run at now; a grant
// without a deadline is taken at its word.
func (r *resumeState) fresh(now time.Time) bool {
	return r.Grant.Expiration.IsZero() || r.Grant.Expiration.Sub(now) > grantMargin
}

// fits says whether the slot was made for the file as it is now: an edited
// file is a different upload.
func (r *resumeState) fits(info os.FileInfo) bool {
	return r.Size == info.Size() && r.ModTime.Equal(info.ModTime())
}

// expired tells a transfer that failed because its grant ran out: OSS says
// the token expired, or the failure came at the deadline or after it.
func expired(g drive.OSSCredentials, err error) bool {
	var se *oss.ServiceError
	if errors.As(err, &se) && se.Code == "SecurityTokenExpired" {
		return true
	}
	return !g.Expiration.IsZero() && !time.Now().Before(g.Expiration.Add(-expirySkew))
}

type folderKey struct{ parentID, name string }

// Queue runs uploads, a limited number of files at a time, and reports every
// change through onChange. Progress is coalesced to emitInterval per job;
// state changes go out at once.
type Queue struct {
	backend  Backend
	onChange func(Task)

	mu     sync.Mutex
	jobs   map[string]*job
	order  []*job
	direct map[*job]struct{}
	seq    int
	stats  transferstats.Index
	// OnRemove wakes status consumers when rows disappear without a task event.
	// Set before the queue is opened.
	OnRemove func()
	// closing gates new work before Close starts waiting. After a timed-out
	// handoff the next session may be using the same checkpoint paths.
	closing    bool
	handedOff  bool
	forgotten  bool
	recovering bool
	ownership  context.Context
	handoff    context.CancelFunc
	cleaners   chan struct{}
	// Files superseded by the next durable snapshot. Guarded by mu.
	prune []string
	// running counts job goroutines, so Close can let them wind down.
	running       sync.WaitGroup
	directRunning sync.WaitGroup
	// Only the head of the shared manual/direct FIFO can take a free slot.
	limit, active int
	head, tail    *job
	// folders memoises server folders made for Dir paths, keyed by
	// parent id and name. folderMu is held across the create call so two
	// files of one tree never race to make the same folder twice.
	folderMu sync.Mutex
	folders  map[folderKey]string

	// jmu guards journal; when both are needed it is taken before mu.
	jmu     sync.Mutex
	journal *journal

	// resumable is the resumable transfer setting. checkpoints is where the OSS SDK
	// records each job's multipart upload, one directory per job; Open sets
	// it, since a slot that cannot outlive the process is not worth keeping.
	resumable   bool
	checkpoints string

	// oss is the HTTP client every transfer hands the SDK. The SDK's own
	// default transport proxies nothing at all, so uploads would walk past
	// the app's proxy setting; this one keeps the SDK's tuning and asks
	// netproxy where to go. One per queue: a client per job would leave a
	// transport behind for every file.
	oss *http.Client
}

// New makes an idle queue that transfers up to parallel files at once.
// onChange may be nil.
func New(backend Backend, parallel int, onChange func(Task)) *Queue {
	if onChange == nil {
		onChange = func(Task) {}
	}
	ownership, handoff := context.WithCancel(context.Background())
	return &Queue{
		ownership: ownership,
		handoff:   handoff,
		cleaners:  make(chan struct{}, cleanupLimit),
		backend:   backend,
		onChange:  onChange,
		limit:     max(parallel, 1),
		jobs:      map[string]*job{},
		direct:    map[*job]struct{}{},
		folders:   map[folderKey]string{},
		oss:       osstransport.NewHttpClient(&osstransport.Config{}, func(t *http.Transport) { netproxy.Install(t) }),
	}
}

// SetParallel changes how many files transfer at once. Files already moving
// keep going; waiting ones start as soon as the count is under the new limit.
func (q *Queue) SetParallel(n int) {
	q.mu.Lock()
	q.limit = max(n, 1)
	q.wake()
	q.mu.Unlock()
}

// enqueue records arrival order before the worker starts. Hold mu.
func (q *Queue) enqueue(j *job) {
	j.prev = q.tail
	if q.tail == nil {
		q.head = j
	} else {
		q.tail.next = j
	}
	q.tail = j
}

// dequeue unlinks a cancelled or admitted job. Hold mu.
func (q *Queue) dequeue(j *job) {
	prev, next := j.prev, j.next
	j.prev, j.next, j.ready = nil, nil, nil
	if q.closing {
		return // Close detached the whole FIFO.
	}
	if next == nil {
		q.tail = prev
	} else {
		next.prev = prev
	}
	if prev == nil {
		q.head = next
		q.wake()
	} else {
		prev.next = next
	}
}

// wake signals only the head, which passes the turn on if more slots fit.
// Hold mu. A worker not yet waiting will check the limit itself.
func (q *Queue) wake() {
	if j := q.head; j != nil && q.active < q.limit && j.ready != nil {
		close(j.ready)
		j.ready = nil
	}
}

func (q *Queue) acquire(ctx context.Context, j *job) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	defer q.dequeue(j)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if q.head == j && q.active < q.limit {
			q.active++
			return nil
		}
		ready := make(chan struct{})
		j.ready = ready
		q.mu.Unlock()
		select {
		case <-ready:
		case <-ctx.Done():
		}
		q.mu.Lock()
	}
}

// release gives a slot back.
func (q *Queue) release() {
	q.mu.Lock()
	q.active--
	q.wake()
	q.mu.Unlock()
}

// SetResumable switches resumable transfer. On, an upload that fails or that a quit
// cuts short keeps its placeholder and the parts already sent, and retrying
// continues from there; off, every stop throws them away and a retry starts
// over. A cancel always throws them away. An upload already running keeps
// the setting it started with.
func (q *Queue) SetResumable(on bool) {
	q.mu.Lock()
	q.resumable = on
	q.mu.Unlock()
}

// canResume reports whether attempts starting now keep their slot; mu must
// be held.
func (q *Queue) canResume() bool {
	return q.resumable && q.checkpoints != ""
}

// checkpointDir is fixed by Open before use and empty without a journal.
func (q *Queue) checkpointDir(id string) string {
	if q.checkpoints == "" {
		return ""
	}
	return filepath.Join(q.checkpoints, id)
}

// view is the job as the webview sees it; mu must be held.
func (q *Queue) view(j *job) Task {
	t := j.Task
	t.Resumable = (t.State == StateFailed || t.State == StateInterrupted) && q.resumableSlot(j)
	t.CleanupPending = j.cleanup.stopped() && !t.Active() && j.resume != nil
	return t
}

func (q *Queue) resumableSlot(j *job) bool {
	return j.cleanup == "" && q.canResume() && j.resume != nil && j.receipt == "" && j.resume.fresh(time.Now())
}

// lockForWork returns with mu held on success. Register work with the wait
// groups before unlocking: once Close sets closing it can start waiting.
func (q *Queue) lockForWork() error {
	q.mu.Lock()
	if q.closing {
		q.mu.Unlock()
		return context.Canceled
	}
	return nil
}

// Add queues one regular file for to. It fails for anything that cannot be
// uploaded as is: a folder, an unreadable path.
func (q *Queue) Add(path string, to Target) (Task, error) {
	info, err := regularFile(path)
	if err != nil {
		return Task{}, err
	}

	if err := q.lockForWork(); err != nil {
		return Task{}, err
	}
	q.seq++
	j := &job{Task: Task{
		ID:        "u" + strconv.Itoa(q.seq),
		Name:      info.Name(),
		Path:      path,
		ParentID:  to.ParentID,
		Dir:       to.Dir,
		SavedTo:   to.SavedTo,
		Size:      info.Size(),
		State:     StateQueued,
		UpdatedAt: stamp(),
	}}
	q.addJob(j)
	return q.startAndUnlock(j), nil
}

// AddProgress reads only the bounded set of workers, not the backlog.
func (q *Queue) AddProgress(p *transferstats.Progress) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.stats.AddQueued(p)
	for _, id := range q.stats.Moving {
		j := q.jobs[id]
		p.AddLocal(j.Size, j.Done)
	}
}

// Summary returns the status counts and the best candidate for the menu.
func (q *Queue) Summary() (running, attention int, candidate Task) {
	q.mu.Lock()
	defer q.mu.Unlock()
	running, attention, id := q.stats.Summary()
	if id != "" {
		candidate = q.view(q.jobs[id])
	}
	return running, attention, candidate
}

func (q *Queue) indexJob(j *job) {
	if j.removing() {
		q.stats.Remove(j.ID)
		return
	}
	q.stats.Set(j.ID, seqOf(j.ID), j.State, j.UpdatedAt, j.Error, j.Size, j.Done)
}

// Manual jobs arrive in sequence order except during Open. Keep removal O(1)
// even for a large batch, and close the holes on the next scan. Hold mu.
func (q *Queue) addJob(j *job) {
	if len(q.order) == cap(q.order) && len(q.jobs) < len(q.order)/2 {
		q.orderedJobs()
	}
	j.position = len(q.order)
	q.order = append(q.order, j)
	q.jobs[j.ID] = j
}

func (q *Queue) deleteJob(j *job) {
	q.order[j.position] = nil
	delete(q.jobs, j.ID)
}

func (q *Queue) orderedJobs() []*job {
	if len(q.order) != len(q.jobs) {
		q.order = slices.DeleteFunc(q.order, func(j *job) bool { return j == nil })
		for i, j := range q.order {
			j.position = i
		}
	}
	return q.order
}

// List returns every job in the order it was added.
func (q *Queue) List() []Task { return q.ListTasks(true) }

// ListTasks can omit finished history before copying tasks for the webview.
func (q *Queue) ListTasks(includeDone bool) []Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	jobs := q.orderedJobs()
	visible := func(j *job) bool { return !j.removing() && (includeDone || j.State != StateDone) }
	n := 0
	for _, j := range jobs {
		if visible(j) {
			n++
		}
	}
	out := make([]Task, 0, n)
	for _, j := range jobs {
		if visible(j) {
			out = append(out, q.view(j))
		}
	}
	return out
}

// seqOf is the number in a job id ("u12" → 12); 0 for anything else.
func seqOf(id string) int {
	if len(id) < 2 || id[0] != 'u' {
		return 0
	}
	n, _ := strconv.Atoi(id[1:])
	return n
}

// regularFile is the check every upload passes before it is (re)queued.
func regularFile(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, i18n.Errorf("「%s」不是普通文件，不能上传", filepath.Base(path))
	}
	return info, nil
}

// Cancel stops a job that still has work ahead of it; finished jobs are
// left alone.
func (q *Queue) Cancel(id string) error {
	return q.CancelBatch([]string{id})[0]
}

// CancelBatch stops active jobs together. Results correspond to the input IDs.
func (q *Queue) CancelBatch(ids []string) []error {
	return q.stopBatch(ids, cleanupCancel)
}

// Retry puts a failed, cancelled or interrupted job back at the end of the
// queue. The file is looked at again first: it may have changed, or gone,
// since it was queued — perhaps in an earlier session. A job that kept its
// slot continues in it.
func (q *Queue) Retry(id string) error {
	q.mu.Lock()
	j, ok := q.jobs[id]
	if !ok {
		q.mu.Unlock()
		return i18n.New("上传列表里没有这一项")
	}
	if q.closing {
		q.mu.Unlock()
		return context.Canceled
	}
	path, hasSlot := j.Path, j.resume != nil
	if !hasSlot {
		if _, busy := retiring.Load(q.checkpointDir(id)); busy {
			q.mu.Unlock()
			return errSlotUnknown
		}
	}
	q.mu.Unlock()

	// A completed cloud upload can be recovered even if its source has gone.
	var info os.FileInfo
	if !hasSlot {
		var err error
		info, err = regularFile(path)
		if err != nil {
			return err
		}
	}

	if err := q.lockForWork(); err != nil {
		return err
	}
	if q.jobs[id] != j { // Removed while checking the file.
		q.mu.Unlock()
		return i18n.New("上传列表里没有这一项")
	}
	if j.cleaning || j.cleanup.stopped() {
		q.mu.Unlock()
		return errCleanupPending
	}
	if j.State != StateFailed && j.State != StateCancelled && j.State != StateInterrupted {
		q.mu.Unlock()
		return i18n.New("这一项还没有结束")
	}
	j.State, j.Done, j.Speed, j.Error, j.FileID, j.UpdatedAt = StateQueued, 0, 0, "", "", stamp()
	if info != nil && j.resume == nil {
		j.Size = info.Size()
	}
	q.startAndUnlock(j)
	return nil
}

// Remove hides a running job immediately. Its worker owns cleanup until OSS
// replies. For stopped jobs report the actual cleanup result to the caller.
func (q *Queue) Remove(id string) error {
	return q.RemoveBatch([]string{id})[0]
}

// RemoveBatch records one intent snapshot, then settles stopped slots with
// bounded concurrency. Running jobs keep ownership through their OSS reply.
func (q *Queue) RemoveBatch(ids []string) []error {
	return q.stopBatch(ids, cleanupRemove)
}

// Forget revokes even timed-out workers from previous sessions of this
// account. A parked queue is already closed but still identifies its journal.
func (q *Queue) Forget() { q.close(true) }

// Close stops the queue for good. Attempts stopped by Close are interrupted;
// earlier user cancellations still discard their slots.
func (q *Queue) Close() { q.close(false) }

func (q *Queue) close(forget bool) {
	q.mu.Lock()
	if forget {
		q.forgotten = true
		q.handoff()
	}
	q.closing = true
	q.head, q.tail = nil, nil // Each waiter wakes on its own cancellation below.
	for _, j := range q.jobs {
		if j.Active() && j.cancel != nil {
			j.cancel(errClosed)
		}
	}
	for j := range q.direct {
		j.cancel(errClosed)
	}
	q.mu.Unlock()
	q.detachRetirements(forget)
	q.directRunning.Wait()

	settled := make(chan struct{})
	go func() {
		q.running.Wait()
		close(settled)
	}()
	timedOut := false
	select {
	case <-settled:
	case <-time.After(closeGrace):
		timedOut = true
	}

	q.jmu.Lock()
	defer q.jmu.Unlock()
	if timedOut {
		q.endCheckpointOwnership()
	}
	q.handoff()
	q.writeJournalLocked()
	if q.journal != nil {
		q.journal.closed = true
	}
}

// Once the journal is handed off, only its new owner may clean up slots,
// touch checkpoints or publish changes. Hold jmu across the final snapshot.
func (q *Queue) endCheckpointOwnership() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.handedOff {
		return
	}
	q.handedOff = true
	for _, j := range q.jobs {
		if j.Active() || j.cleaning {
			q.retire(j)
		}
	}
}

// startAndUnlock makes the queued job cancellable before exposing it to Close.
func (q *Queue) startAndUnlock(j *job) Task {
	j.ctx, j.cancel = context.WithCancelCause(context.Background())
	j.keepSlot = q.canResume()
	q.enqueue(j)
	q.running.Add(1)
	queued := q.emitAndUnlock(j, true)
	go q.run(j)
	return queued
}

func (q *Queue) run(j *job) {
	defer q.running.Done()
	var fileID string
	err := q.acquire(j.ctx, j)
	if err == nil {
		defer q.release()
		q.setState(j, StateUploading)
		fileID, err = q.upload(j.ctx, j, j.keepSlot)
	}
	q.finish(j, fileID, err)
}

// upload makes the file's folders, then sends it into the job's slot: the
// kept one when it can continue there, a new one otherwise. A grant that
// runs out mid-transfer is replaced once and the file starts over, since a
// new grant comes with a new object and nothing sent to the old one counts.
func (q *Queue) upload(ctx context.Context, j *job, resumable bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	q.mu.Lock()
	slot, replace := j.resume, j.cleanup == cleanupReplace
	q.mu.Unlock()
	info, statErr := regularFile(j.Path)
	if slot != nil {
		// Never recreate folders or replace a grant before resolving its file.
		canReuse := !replace && resumable && slot.fresh(time.Now()) && statErr == nil && slot.fits(info)
		if canReuse || statErr != nil {
			state, err := q.slotState(ctx, j, slot)
			if err != nil {
				return "", err
			}
			switch state {
			case slotComplete:
				return slot.FileID, nil
			case slotGone:
				q.deleteCheckpoint(j)
				q.clearSlot(j)
				slot = nil
			}
		} else {
			if id, err := q.discard(j); err != nil || id != "" {
				return id, err
			}
			slot = nil
		}
	}
	if statErr != nil {
		return "", statErr
	}
	for renewed := false; ; renewed = true {
		if slot == nil {
			parent, err := q.folderFor(ctx, j.ParentID, j.Dir)
			if err != nil {
				return "", err
			}
			slot, err = q.createSlot(ctx, j, parent, info)
			if err != nil {
				return "", err
			}
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		err := q.transfer(ctx, j, slot, resumable)
		if err == nil {
			return slot.FileID, nil
		}
		if renewed || ctx.Err() != nil || !expired(slot.Grant, err) {
			return "", err
		}
		if id, err := q.discard(j); err != nil || id != "" {
			return id, err
		}
		slot = nil
		q.setState(j, StateUploading)
	}
}

func (q *Queue) createSlot(ctx context.Context, j *job, parent string, info os.FileInfo) (*resumeState, error) {
	q.mu.Lock()
	if err := ctx.Err(); err != nil {
		q.mu.Unlock()
		return nil, err
	}
	j.creating = true
	q.mu.Unlock()
	made, err := q.backend.CreateUpload(ctx, drive.UploadParams{ParentID: parent, Name: j.Name, Size: info.Size()})
	q.mu.Lock()
	j.creating = false
	if err != nil || made == nil || made.OSS == nil || made.File.ID == "" {
		q.mu.Unlock()
		if err == nil {
			err = errors.New("upload: server returned no resumable upload grant")
		}
		return nil, err
	}
	slot := &resumeState{FileID: made.File.ID, Grant: *made.OSS, Size: info.Size(), ModTime: info.ModTime(),
		Name: made.File.Name, ParentID: parent, UserID: made.File.UserID, Created: made.File.CreatedTime}
	if q.handedOff {
		q.mu.Unlock()
		// No bytes were sent and the final snapshot couldn't know this ID.
		q.lateGrant(j, slot)
		return nil, context.Canceled
	}
	j.resume, j.Size = slot, info.Size()
	j.generation++
	q.mu.Unlock()
	// A stop that preceded the grant has no batch boundary for this ID.
	// discard will persist it before the first cleanup request.
	q.touchJournal()
	return slot, nil
}

// folderFor returns the server folder for dir under parentID, creating the
// missing levels. Empty dir is parentID itself.
func (q *Queue) folderFor(ctx context.Context, parentID, dir string) (string, error) {
	if dir == "" {
		return parentID, nil
	}
	q.folderMu.Lock()
	defer q.folderMu.Unlock()
	for name := range strings.SplitSeq(dir, "/") {
		key := folderKey{parentID, name}
		if id, ok := q.folders[key]; ok {
			parentID = id
			continue
		}
		folder, err := q.backend.EnsureFolder(ctx, parentID, name)
		if err != nil {
			return "", err
		}
		q.folders[key] = folder.ID
		parentID = folder.ID
	}
	return parentID, nil
}

// transfer pushes the file to OSS under the slot's grant, parts in parallel.
// Resuming, the SDK records the multipart upload in the job's checkpoint
// directory and, the next time, asks OSS which parts arrived and sends only
// the rest; otherwise it aborts the upload on failure so no orphan parts
// are left behind.
func (q *Queue) transfer(ctx context.Context, j *job, slot *resumeState, resumable bool) error {
	grant := slot.Grant
	checkpoint := ""
	if resumable {
		if j.direct != nil {
			checkpoint = j.direct.checkpoint
		} else {
			checkpoint = q.checkpointDir(j.ID)
			q.jmu.Lock()
			if err := ctx.Err(); err != nil {
				q.jmu.Unlock()
				return err
			}
			err := os.MkdirAll(checkpoint, 0o700)
			q.jmu.Unlock()
			if err != nil {
				return err
			}
		}
	}
	var commit *ossCommit
	uploader := oss.NewUploader(newOSSClient(grant, q.oss), func(o *oss.UploaderOptions) {
		if j.direct == nil && q.checkpoints != "" {
			commit = &ossCommit{queue: q, job: j, slot: slot}
			o.ClientOptions = []func(*oss.Options){func(opts *oss.Options) { opts.HttpClient = commit }}
		}
		o.PartSize = partSize
		o.ParallelNum = parallelParts
		if checkpoint != "" {
			o.EnableCheckpoint = true
			// The SDK keeps its file in the parent of what it is given.
			o.CheckpointDir = checkpoint + string(filepath.Separator)
		}
	})
	_, err := uploader.UploadFile(ctx, &oss.PutObjectRequest{
		Bucket: oss.Ptr(grant.Bucket),
		Key:    oss.Ptr(grant.Key),
		ProgressFn: func(_, transferred, _ int64) {
			q.progress(j, transferred)
		},
	}, j.Path)
	if commit != nil {
		commit.settle(err)
	}
	return err
}

func (q *Queue) setState(j *job, state string) {
	q.mu.Lock()
	if q.handedOff {
		q.mu.Unlock()
		return
	}
	j.State, j.Done, j.Speed, j.UpdatedAt = state, 0, 0, stamp()
	j.lastDone, j.lastAt = 0, time.Now()
	q.emitAndUnlock(j, true)
}

func (q *Queue) progress(j *job, done int64) {
	q.mu.Lock()
	j.Done = done
	now := time.Now()
	if since := now.Sub(j.lastAt); j.State == StateUploading && since >= speedWindow {
		j.Speed = int64(float64(done-j.lastDone) / since.Seconds())
		j.lastDone, j.lastAt = done, now
	}
	// List and the journal need live bytes even between progress events.
	if now.Sub(j.lastEmit) < emitInterval {
		q.mu.Unlock()
		return
	}
	q.emitAndUnlock(j, false)
}

func (q *Queue) finish(j *job, fileID string, err error) {
	q.mu.Lock()
	cause := context.Cause(j.ctx)
	// Decide cleanup under mu, staying active until it settles so Retry and
	// Remove cannot race a worker that still owns the checkpoint.
	if j.direct == nil {
		if err != nil && j.resume != nil && (!j.keepSlot || j.cleanup.stopped()) && !errors.Is(err, errCleanupPending) && !errors.Is(err, errSlotUnknown) {
			q.mu.Unlock()
			id, cleanupErr := q.discard(j)
			q.mu.Lock()
			if cleanupErr != nil {
				err = cleanupErr
			} else if id != "" {
				fileID, err = id, nil
			}
			cause = context.Cause(j.ctx)
		}
		if err == nil && !q.handedOff {
			q.mu.Unlock()
			q.completeCheckpoint(j)
			q.mu.Lock()
		}
		if q.handedOff {
			q.mu.Unlock()
			q.retired(j)
			return
		}
		j.ctx, j.cancel, j.stop = nil, nil, nil
		if err == nil {
			q.releaseReceipt(j)
			j.Done, j.resume = j.Size, nil
		}
		if j.resume == nil {
			if j.cleanup == cleanupRemove {
				q.deleteJob(j)
				q.mu.Unlock()
				q.touchJournal()
				return
			}
			j.cleanup = ""
		}
	}
	j.Speed, j.UpdatedAt = 0, stamp()
	switch {
	case err == nil:
		j.State, j.FileID = StateDone, fileID
	case j.direct == nil && j.resume != nil && j.cleanup.stopped():
		j.State, j.Error = StateFailed, errCleanupPending.Error()
	case cause == errClosed:
		j.State = StateInterrupted
	case cause == errCancelled || cause == errRemoved,
		j.direct != nil && (j.ctx.Err() == context.Canceled || errors.Is(err, context.Canceled)):
		j.State = StateCancelled
	default:
		j.State, j.Error = StateFailed, err.Error()
	}
	q.emitAndUnlock(j, true)
}

// stamp is the time every state change records, in the form the UI parses.
func stamp() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// emitAndUnlock publishes the job. Only forced events (state changes)
// update the status index and schedule a journal write.
func (q *Queue) emitAndUnlock(j *job, force bool) Task {
	if j.direct == nil && (q.forgotten || q.handedOff || q.jobs[j.ID] != j || j.removing()) {
		q.mu.Unlock()
		return Task{}
	}
	j.lastEmit = time.Now()
	direct := j.direct
	if direct == nil {
		if force {
			q.indexJob(j)
		}
		j.Revision = revision.Add(1)
	}
	snapshot := q.view(j)
	q.mu.Unlock()
	if direct != nil {
		if direct.progress != nil {
			direct.progress(snapshot)
		}
		return snapshot
	}
	q.onChange(snapshot)
	if force {
		q.touchJournal()
	}
	return snapshot
}

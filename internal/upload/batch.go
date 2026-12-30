package upload

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/tonyflux/pkp/internal/i18n"
)

const cleanupLimit = 4

// Publish the result of one intent write to every cancelled worker. A worker
// may already be finishing when cancel wakes it; it must not race the write.
type stopBoundary struct {
	done chan struct{}
	err  error
}

type stoppedJob struct {
	index int
	job   *job
}

func (q *Queue) stopBatch(ids []string, intent cleanupIntent) []error {
	results := make([]error, len(ids))
	var boundary *stopBoundary
	var active []int
	var stopped []stoppedJob
	var changed bool
	q.mu.Lock()
	for i, id := range ids {
		j := q.jobs[id]
		switch {
		case intent == cleanupRemove && q.closing:
			results[i] = context.Canceled
			continue
		case j == nil || j.removing():
			results[i] = i18n.New("上传列表里没有这一项")
			continue
		case intent == cleanupCancel:
			if !j.Active() || j.ctx.Err() != nil {
				continue
			}
		case j.cleaning:
			results[i] = errCleanupPending
			continue
		}
		changed = true
		j.cleanup, j.recoverable = intent, false
		if intent == cleanupRemove {
			q.stats.Remove(id)
		}
		if j.Active() {
			if j.resume != nil {
				if boundary == nil {
					boundary = &stopBoundary{done: make(chan struct{})}
				}
				j.stop = boundary
				active = append(active, i)
			}
			if intent == cleanupCancel {
				j.cancel(errCancelled)
			} else {
				j.cancel(errRemoved)
			}
		} else if j.resume == nil {
			q.deleteJob(j)
		} else {
			j.cleaning = true
			stopped = append(stopped, stoppedJob{i, j})
		}
	}
	if len(stopped) != 0 {
		q.running.Add(1)
		defer q.running.Done()
	}
	q.mu.Unlock()
	if !changed {
		return results
	}
	if intent == cleanupRemove && q.OnRemove != nil {
		q.OnRemove()
	}
	err := q.recordStop(boundary != nil || len(stopped) != 0)
	if boundary != nil {
		boundary.err = err
		close(boundary.done)
		if err != nil {
			for _, i := range active {
				results[i] = err
			}
		}
	}
	if len(stopped) == 0 {
		return results
	}
	if err != nil {
		for _, s := range stopped {
			results[s.index] = q.finishCleanup(s.job, "", errCleanupPending)
		}
		return results
	}
	var next atomic.Int64
	worker := func() {
		for {
			i := int(next.Add(1)) - 1
			if i >= len(stopped) {
				return
			}
			s := stopped[i]
			id, err := q.discardRecorded(s.job, s.job.resume)
			results[s.index] = q.finishCleanup(s.job, id, err)
		}
	}
	var workers sync.WaitGroup
	for i := 1; i < min(len(stopped), cleanupLimit); i++ {
		workers.Go(worker)
	}
	worker()
	workers.Wait()
	return results
}

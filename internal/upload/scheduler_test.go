package upload

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/tonyflux/pkp/internal/drive"
)

// Count rechecks by the waiting worker, not time spent sleeping.
type observedWait struct {
	context.Context
	checks int
}

func (w *observedWait) Err() error {
	w.checks++
	return w.Context.Err()
}

func TestQueueCancelDoesNotWakeBlockedSuccessor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := New(nil, 1, nil)
		running := &job{ctx: t.Context()}
		q.enqueue(running)
		if err := q.acquire(running.ctx, running); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		waiting := &observedWait{Context: t.Context()}
		head, next := &job{ctx: ctx}, &job{ctx: waiting}
		q.enqueue(head)
		q.enqueue(next)
		done := make(chan error, 2)
		go func() { done <- q.acquire(head.ctx, head) }()
		go func() { done <- q.acquire(next.ctx, next) }()
		synctest.Wait()
		before := waiting.checks
		cancel()
		if err := <-done; err != context.Canceled {
			t.Fatalf("head acquired an occupied slot: %v", err)
		}
		synctest.Wait()
		if waiting.checks != before {
			t.Error("cancellation woke a waiter with no free slot")
		}
		q.release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		q.release()
	})
}

func TestQueueMixedWaitersCancelRetryAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		backend := &gateBackend{started: make(chan string, 8), release: make(chan struct{})}
		q := New(backend, 1, nil)
		add := func(name string) Task {
			t.Helper()
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
			task, err := q.Add(path, Target{})
			if err != nil {
				t.Fatal(err)
			}
			return task
		}
		first := add("first")
		send := func(ctx context.Context, name string) <-chan error {
			req := DirectRequest{ID: name, Path: first.Path, Name: name, Checkpoint: filepath.Join(dir, name),
				SaveSlot: func(*drive.UploadSlot) error { return nil }}
			done := make(chan error, 1)
			go func() { _, err := q.Send(ctx, req, nil); done <- err }()
			synctest.Wait()
			return done
		}
		expect := func(want string) {
			t.Helper()
			synctest.Wait()
			var got string
			select {
			case got = <-backend.started:
			default:
			}
			if got != want || len(backend.started) != 0 {
				t.Fatalf("started %q (+%d more), want %q", got, len(backend.started), want)
			}
		}

		head := add("head")
		direct := send(t.Context(), "direct")
		middle := add("middle")
		add("manual")
		ctx, cancel := context.WithCancel(t.Context())
		tail := send(ctx, "tail")
		expect("first")
		cancel()
		if err := <-tail; !errors.Is(err, context.Canceled) {
			t.Fatalf("queued direct cancellation: %v", err)
		}
		for _, task := range []Task{middle, head} {
			if err := q.Cancel(task.ID); err != nil {
				t.Fatal(err)
			}
		}
		expect("")
		if err := q.Retry(middle.ID); err != nil {
			t.Fatal(err)
		}
		last := send(t.Context(), "last")
		pending := add("pending")
		q.SetParallel(2)
		expect("direct")
		q.SetParallel(1)
		backend.release <- struct{}{}
		expect("")
		backend.release <- struct{}{}
		expect("manual")
		if err := <-direct; !errors.Is(err, ErrUnknown) {
			t.Fatalf("direct backend failure: %v", err)
		}
		backend.release <- struct{}{}
		expect("middle")

		q.Close()
		expect("")
		if err := <-last; !errors.Is(err, context.Canceled) {
			t.Fatalf("close left direct job running: %v", err)
		}
		if listed(q, head.ID).State != StateCancelled || listed(q, middle.ID).State != StateInterrupted || listed(q, pending.ID).State != StateInterrupted {
			t.Fatalf("wrong stop outcomes: %+v", q.List())
		}
	})
}

// Measure just the scheduler: one occupied slot, a batch of waiters whose
// contexts all ended before they could take it, no I/O or worker startup.
func BenchmarkQueueCancelBatch(b *testing.B) {
	for _, n := range []int{128, 512, 2048} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			q := New(nil, 1, nil)
			q.active = 1
			ctx, cancel := context.WithCancel(b.Context())
			cancel()
			jobs := make([]job, n)
			for i := range jobs {
				jobs[i].ctx = ctx
			}
			for b.Loop() {
				for i := range jobs {
					q.enqueue(&jobs[i])
				}
				for i := range jobs {
					if err := q.acquire(ctx, &jobs[i]); err != context.Canceled {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

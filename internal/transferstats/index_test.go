package transferstats

import "testing"

func TestQueueTransitions(t *testing.T) {
	var q Index
	check := func(running, attention int, id string, active, failed int, percent float64) {
		t.Helper()
		n, f, best := q.Summary()
		if n != running || f != attention || best != id {
			t.Fatalf("menu: %d/%d %q, want %d/%d %q", n, f, best, running, attention, id)
		}
		var p Progress
		q.AddQueued(&p)
		if p.Active != active || p.Failed != failed || p.Percent() != percent {
			t.Fatalf("edge: %+v (%g%%), want %d/%d %g%%", p, p.Percent(), active, failed, percent)
		}
	}
	q.Set("d2", 2, "queued", "", "", 300, 600)
	q.Set("d1", 1, "queued", "", "", 100, -1)
	check(2, 0, "d1", 2, 0, 75)
	q.Set("d3", 3, "queued", "", "", 0, 0)
	check(3, 0, "d1", 3, 0, 100.0/3)
	q.Set("d3", 3, "failed", "2026-10-16T10:00:00+08:00", "", 0, 0)
	q.Set("d4", 4, "interrupted", "2026-10-16T02:00:00Z", "", 0, 0)
	check(2, 2, "d3", 2, 2, 75)
	q.Set("d4", 4, "failed", "2026-10-16T02:00:01Z", "", 0, 0)
	check(2, 2, "d4", 2, 2, 75)
	q.Set("d4", 4, "cancelled", "", "old error", 0, 0)
	q.Set("d3", 3, "paused", "", "", 0, 0)
	q.Remove("d1")
	q.Set("d2", 2, "queued", "", "", 200, 100)
	check(2, 0, "d2", 1, 0, 50)
	var mixed Progress
	q.AddQueued(&mixed)
	mixed.AddLocal(100, 25)
	mixed.AddCloud(150)
	mixed.AddCloud(-1)
	if mixed.Percent() != 43.75 {
		t.Fatalf("mixed progress %g%%", mixed.Percent())
	}
	q.Set("d2", 2, "done", "", "", 200, 200)
	check(1, 0, "d3", 0, 0, 0)
}

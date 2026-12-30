package transferhistory

import (
	"cmp"
	"slices"
	"strconv"
	"testing"
)

// Use the journal's former stable sort as the reference for out-of-order
// completions, missing timestamps, and ties spanning the retention boundary.
func TestNewest(t *testing.T) {
	type task struct {
		id    int
		stamp string
		done  bool
	}
	var jobs, done []task
	for i := range 4096 {
		j := task{i, strconv.Itoa(100 + i*53%97), i%3 != 0}
		if i%5 == 0 {
			j.stamp = ""
		}
		jobs = append(jobs, j)
		if j.done {
			done = append(done, j)
		}
	}
	original := slices.Clone(jobs)
	slices.SortStableFunc(done, func(a, b task) int { return cmp.Compare(b.stamp, a.stamp) })
	for _, limit := range []int{0, 1, 1000, len(done) - 1, len(done), len(jobs)} {
		drop := make(map[int]bool)
		for _, j := range done[min(limit, len(done)):] {
			drop[j.id] = true
		}
		want := slices.DeleteFunc(slices.Clone(original), func(j task) bool { return drop[j.id] })
		got := Newest(jobs, limit, func(j task) (string, bool) { return j.stamp, j.done })
		if !slices.Equal(got, want) || !slices.Equal(jobs, original) {
			t.Fatalf("limit %d: wrong history or live queue changed (got %d, want %d)", limit, len(got), len(want))
		}
	}
}

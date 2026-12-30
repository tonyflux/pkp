// Package transferhistory selects the finished jobs kept in transfer journals.
package transferhistory

import "container/heap"

// Newest returns all unfinished jobs and the newest limit finished ones, in
// queue order. The result can alias jobs. UTC RFC 3339 stamps sort as text.
func Newest[T any](jobs []T, limit int, finished func(T) (string, bool)) []T {
	if len(jobs) <= limit {
		return jobs
	}
	// Start at the usually newest end. Once full, the heap only needs work
	// for out-of-order completions newer than its oldest stamp.
	var latest stamps
	done := 0
	for i := len(jobs) - 1; i >= 0; i-- {
		stamp, ok := finished(jobs[i])
		if !ok {
			continue
		}
		done++
		if limit == 0 {
			continue
		}
		if done <= limit {
			if latest == nil {
				latest = make(stamps, 0, limit)
			}
			latest = append(latest, stamp)
			continue
		}
		if done == limit+1 {
			heap.Init(&latest)
		}
		if stamp > latest[0] {
			latest[0] = stamp
			heap.Fix(&latest, 0)
		}
	}
	if done <= limit {
		return jobs
	}
	// Keep the earliest queue entries on a tie, just like a stable sort.
	var cutoff string
	ties := 0
	if limit > 0 {
		cutoff = latest[0]
		for _, stamp := range latest {
			if stamp == cutoff {
				ties++
			}
		}
	}
	out := make([]T, 0, len(jobs)-done+limit)
	for _, j := range jobs {
		if stamp, ok := finished(j); ok {
			if limit == 0 || stamp < cutoff || stamp == cutoff && ties == 0 {
				continue
			}
			if stamp == cutoff {
				ties--
			}
		}
		out = append(out, j)
	}
	return out
}

type stamps []string

func (s stamps) Len() int           { return len(s) }
func (s stamps) Less(i, j int) bool { return s[i] < s[j] }
func (s stamps) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }
func (s *stamps) Push(v any)        { *s = append(*s, v.(string)) }
func (s *stamps) Pop() any {
	last := len(*s) - 1
	v := (*s)[last]
	*s = (*s)[:last]
	return v
}

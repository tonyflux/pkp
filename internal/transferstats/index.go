// Package transferstats indexes the parts of a manual transfer queue used by
// the desktop indicators. The owning queue holds its lock for every operation.
package transferstats

import (
	"container/heap"
	"slices"
	"strings"
	"time"
)

// Progress is byte-weighted unless any active transfer has no known size.
type Progress struct {
	Active, Failed int
	unknown        int
	size, done     float64
	sum            float64
}

func (p *Progress) AddLocal(size, done int64) {
	p.local(size, done, 1)
}

func (p *Progress) local(size, done int64, delta int) {
	p.Active += delta
	if size <= 0 {
		p.unknown += delta
		return
	}
	n := float64(min(size, max(0, done)))
	p.size += float64(delta) * float64(size)
	p.done += float64(delta) * n
	p.sum += float64(delta) * (n / float64(size) * 100)
}

func (p *Progress) AddCloud(percent float64) {
	p.Active++
	p.unknown++
	p.sum += min(100, max(0, percent))
}

func (p Progress) Percent() float64 {
	if p.Active == 0 {
		return 0
	}
	if p.unknown == 0 && p.size > 0 {
		return min(100, max(0, p.done/p.size*100))
	}
	return p.sum / float64(p.Active)
}

// A queue only needs to offer its highest priority row to the menu. Within
// each group prefer the lowest original sequence, newest failure time first.
type Priority int

const (
	None Priority = iota
	Paused
	Waiting
	Attention
	Moving
)

func Group(state string) Priority {
	switch state {
	case "uploading", "downloading":
		return Moving
	case "failed", "interrupted":
		return Attention
	case "queued":
		return Waiting
	case "paused":
		return Paused
	}
	return None
}

type row struct {
	id         string
	seq        int
	group      Priority
	updated    time.Time
	index      int
	failed     bool
	size, done int64 // queued downloads may already have bytes on disk
}

type rows []*row

func (r rows) Len() int { return len(r) }
func (r rows) Less(i, j int) bool {
	a, b := r[i], r[j]
	if a.group != b.group {
		return a.group > b.group
	}
	if !a.updated.Equal(b.updated) {
		return a.updated.After(b.updated)
	}
	return a.seq < b.seq
}
func (r rows) Swap(i, j int) {
	r[i], r[j] = r[j], r[i]
	r[i].index, r[j].index = i, j
}
func (r *rows) Push(v any) {
	x := v.(*row)
	x.index = len(*r)
	*r = append(*r, x)
}
func (r *rows) Pop() any {
	n := len(*r) - 1
	x := (*r)[n]
	(*r)[n] = nil
	*r = (*r)[:n]
	return x
}

type Index struct {
	rows      rows
	byID      map[string]*row
	attention int
	queued    Progress
	// Moving is bounded by queue parallelism. Read live bytes from the jobs
	// rather than accumulating rounded deltas on every I/O callback.
	Moving []string
}

// Set records a state transition, not a progress event. Done and cancelled
// jobs have no index entry, even when they retain an old error message.
func (s *Index) Set(id string, seq int, state, updated, message string, size, done int64) {
	x := s.byID[id]
	if x != nil {
		s.Remove(id)
	}
	group := Group(state)
	if group == None {
		// Preserve the dock's extra statuses without counting them in the menu.
		if state == "done" || state == "cancelled" {
			return
		}
		if state != "error" && state != "preparing" && !(state == "hashing" && strings.HasPrefix(id, "u")) && message == "" {
			return
		}
	}
	if s.byID == nil {
		s.byID = make(map[string]*row)
	}
	if x == nil {
		x = new(row)
	}
	*x = row{id: id, seq: seq, group: group, failed: group == Attention || state == "error" || message != ""}
	if group == Attention {
		x.updated, _ = time.Parse(time.RFC3339, updated)
		s.attention++
	}
	if x.failed {
		s.queued.Failed++
	} else if group == Waiting || group == None {
		x.size, x.done = size, done
		s.queued.AddLocal(size, done)
	} else if group == Moving {
		// Keep the floating-point sum stable between consecutive reads.
		i := len(s.Moving)
		for i > 0 && s.byID[s.Moving[i-1]].seq > seq {
			i--
		}
		s.Moving = slices.Insert(s.Moving, i, id)
	}
	s.byID[id] = x
	if group != None {
		heap.Push(&s.rows, x)
	}
}

func (s *Index) Remove(id string) {
	x := s.byID[id]
	if x == nil {
		return
	}
	delete(s.byID, id)
	if x.group != None {
		heap.Remove(&s.rows, x.index)
	}
	if x.group == Attention {
		s.attention--
	}
	if x.failed {
		s.queued.Failed--
	} else if x.group == Waiting || x.group == None {
		s.queued.local(x.size, x.done, -1)
		if s.queued.Active == 0 {
			s.queued = Progress{Failed: s.queued.Failed}
		}
	} else if x.group == Moving {
		i := slices.Index(s.Moving, id)
		s.Moving = slices.Delete(s.Moving, i, i+1)
	}
}

func (s *Index) AddQueued(p *Progress) {
	p.Active += s.queued.Active
	p.Failed += s.queued.Failed
	p.unknown += s.queued.unknown
	p.size += s.queued.size
	p.done += s.queued.done
	p.sum += s.queued.sum
}

func (s *Index) Summary() (running, attention int, id string) {
	if len(s.rows) == 0 {
		return 0, 0, ""
	}
	return len(s.rows) - s.attention, s.attention, s.rows[0].id
}

package services

import (
	"path/filepath"
	"strings"
	"sync"
)

// A stalled Explorer call must not tie up more COM threads. Remember just
// one follow-up for batches that complete while a refresh is in flight.
type desktopRefresher struct {
	mu      sync.Mutex
	running bool
	pending bool
}

func (r *desktopRefresher) request(directory, desktop string, refresh func()) {
	if !strings.EqualFold(filepath.Clean(directory), filepath.Clean(desktop)) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		r.pending = true
		return
	}
	r.running = true
	go func() {
		for {
			refresh()
			r.mu.Lock()
			if !r.pending {
				r.running = false
				r.mu.Unlock()
				return
			}
			r.pending = false
			r.mu.Unlock()
		}
	}()
}

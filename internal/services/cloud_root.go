package services

import (
	"context"
	"errors"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

// Only successful, unique lookups are cached. Without a running index, the
// age limit still bounds how long a newly introduced duplicate goes unseen.
const cloudRootLifetime = 15 * time.Minute

type cloudRootLookup struct {
	done    chan struct{} // closed after a full walk; result is immutable thereafter
	id      string
	checked time.Time
	err     error
}

func (op *cloudOp) rootFolder(ctx context.Context, create bool) (string, error) {
	op.provenRoot = ""
	id, err := op.resolveRoot(ctx, false)
	if err != nil || id != "" || !create {
		return id, err
	}
	return op.ensureRootFolder(ctx)
}

// Credential creation and destructive writes need a complete walk in this
// operation. An ID lookup alone cannot rule out another same-name folder.
func (op *cloudOp) confirmRoot(ctx context.Context, folder string) error {
	if folder != "" && op.provenRoot == folder {
		return op.live(ctx)
	}
	id, err := op.resolveRoot(ctx, true)
	if err != nil {
		return err
	}
	if id == "" || id != folder {
		return errCloudConflict
	}
	return nil
}

func (op *cloudOp) resolveRoot(ctx context.Context, full bool) (string, error) {
	s := op.s
	for {
		if err := op.live(ctx); err != nil {
			return "", err
		}
		s.mu.Lock()
		if s.client != op.client || s.cloudGeneration != op.generation {
			s.mu.Unlock()
			return "", errLicenseIdentity
		}
		root := s.cloudRoot
		if root == nil {
			root = &cloudRootLookup{done: make(chan struct{})}
			s.cloudRoot = root
			s.mu.Unlock()
			file, err := op.find(ctx, "", ".pkp")
			if err == nil && file != nil {
				if !file.IsFolder() {
					err = errCloudConflict
				} else {
					root.id = file.ID
				}
			}
			s.mu.Lock()
			if s.cloudRoot == root && root.id == "" {
				s.cloudRoot = nil
			}
			root.err, root.checked = err, time.Now()
			close(root.done)
			s.mu.Unlock()
		} else if root.checked.IsZero() {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-root.done:
			}
			// A short playback deadline need not cancel a longer login.
			if errors.Is(root.err, context.Canceled) || errors.Is(root.err, context.DeadlineExceeded) {
				continue
			}
		} else {
			s.mu.Unlock()
			if !full && time.Since(root.checked) < cloudRootLifetime && !root.changed(s) {
				err := op.checkFolder(ctx, root.id)
				if err == nil {
					// A concurrent full recheck may have invalidated this ID.
					s.mu.RLock()
					current := s.cloudRoot == root
					s.mu.RUnlock()
					if !current {
						continue
					}
					return root.id, nil
				}
				if !errors.Is(err, errCloudConflict) && !drive.IsNotFound(err) && !drive.IsInRecycleBin(err) {
					return "", err
				}
			}
			s.mu.Lock()
			if s.cloudRoot == root {
				s.cloudRoot = nil
			}
			s.mu.Unlock()
			continue
		}
		if root.err != nil {
			return "", root.err
		}
		op.provenRoot = root.id
		return root.id, op.live(ctx)
	}
}

func (r *cloudRootLookup) changed(s *accountSession) bool {
	// Don't initialize a cold SQLite index just to get an invalidation hint.
	s.mu.RLock()
	idx := s.idx
	s.mu.RUnlock()
	if idx == nil || !idx.syncer.Ready() {
		return false
	}
	unique, err := idx.store.UniqueLiveFolder("", ".pkp", r.id)
	return err == nil && !unique
}

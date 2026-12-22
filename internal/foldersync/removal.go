package foldersync

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/tonyflux/pkp/internal/syncfs"
)

func (m *Manager) removePair(ctx context.Context, r *runtimePair) error {
	m.mu.Lock()
	id := r.record.Pair.ID
	if m.pairs[id] != r {
		m.mu.Unlock()
		return nil
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if m.closed {
		m.mu.Unlock()
		return context.Canceled
	}
	if r.cancel != nil && !(r.settling && r.record.Removing) {
		r.cancel()
	}
	retry := m.retry
	var err error
	if m.storeErr != nil {
		if retry == nil || retry.pair != r {
			err = m.storeErr
		}
	} else if !r.record.Removing || !r.record.Pair.Paused {
		r.record.Removing = true
		r.record.Pair.Paused = true
		err = m.writeManifestLocked(r, false)
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if err = lockPair(ctx, r); err != nil {
		return err
	}
	defer r.runMu.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	// Removing also survives failed attempts. Only a detached pair is done.
	m.mu.Lock()
	if m.pairs[id] != r {
		m.mu.Unlock()
		return nil
	}
	if m.closed {
		m.mu.Unlock()
		return context.Canceled
	}
	// Only an explicit retry that observed this particular failed write
	// may recover it. A waiter queued before the failure still reports it.
	if retry != nil && retry == m.retry {
		m.mu.Unlock()
		if err = syncfs.Validate(r.record.Identity); err != nil {
			return err
		}
		m.mu.Lock()
		if err = m.retryRemovalLocked(retry); err != nil {
			m.mu.Unlock()
			return err
		}
		if retry.final {
			m.detachLocked(r)
			m.mu.Unlock()
			m.notify()
			return nil
		}
	}
	err = m.storeErr
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if err = m.settlePending(ctx, r, true); err != nil {
		return err
	}
	if err = m.releaseStage(ctx, r); err != nil {
		return err
	}
	// Accepted writes are verified before releasing either root relationship.
	m.mu.Lock()
	if m.pairs[id] != r {
		m.mu.Unlock()
		return nil
	}
	if m.closed {
		m.mu.Unlock()
		return context.Canceled
	}
	if err = ctx.Err(); err == nil {
		err = m.storeErr
	}
	if err == nil {
		err = atomicJSON(filepath.Join(m.opts.Dir, id, "removed.json"), r.record)
	}
	if err == nil {
		err = m.writeManifestLocked(r, true)
	}
	if err == nil {
		m.detachLocked(r)
	}
	m.mu.Unlock()
	if err == nil {
		m.notify()
	}
	return err
}

func (m *Manager) detachLocked(r *runtimePair) {
	delete(m.pairs, r.record.Pair.ID)
	for key, p := range m.previews {
		if p.old == r {
			delete(m.previews, key)
		}
	}
	close(r.stop)
}

// Called with runMu held. Only an explicit removal may finish a paused pair;
// an edit being overtaken by removal is canceled like any other active run.
func (m *Manager) settlePending(ctx context.Context, r *runtimePair, removing bool) (err error) {
	m.mu.Lock()
	if m.closed || r.record.Removing != removing {
		m.mu.Unlock()
		return context.Canceled
	}
	var pending []*operation
	for _, op := range r.record.Operations {
		if op.started() {
			pending = append(pending, op)
		}
	}
	if len(pending) == 0 {
		m.mu.Unlock()
		return ctx.Err()
	}
	if !removing && r.record.Pair.Paused {
		m.mu.Unlock()
		return context.Canceled
	}
	ctx, cancel := context.WithCancel(ctx)
	if m.ctx != nil {
		stop := context.AfterFunc(m.ctx, cancel)
		defer stop()
	}
	r.settling = true
	r.cancel = cancel
	m.wg.Add(1)
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		r.settling = false
		r.cancel = nil
		r.record.Pair.Progress = Progress{}
		if err != nil {
			r.record.Pair.State = classify(err)
			r.record.Pair.Error = err.Error()
			_ = m.saveLocked()
		}
		m.mu.Unlock()
		m.wg.Done()
		if err != nil || !removing {
			m.notify()
		}
	}()
	v := &r.record
	if v.Repair {
		// A root mismatch and a damaged baseline shared the same on-disk flag.
		// Only this explicit settlement may use the original evidence again.
		base, e := m.readBaseline(v)
		if e != nil {
			return e
		}
		if r.broken || v.Owner == "" || v.Identity.Path != v.Pair.LocalPath || !v.Root.Directory || v.Root.ID != v.Pair.CloudID ||
			!cloudProof(&v.Root, &v.Snapshot.Root) || !equalStrings(v.Root.Ancestors, v.Snapshot.Root.Ancestors) {
			return ErrRepair
		}
		m.mu.Lock()
		v.Baseline = base
		m.mu.Unlock()
	}
	proof := configProof(v.Pair.Config)
	for _, op := range pending {
		// Legacy done records have no config proof and authorize no new writes.
		if op.ConfigVersion != proof && (op.Stage != done || op.ConfigVersion != "" || v.Repair) {
			return ErrRepair
		}
	}
	backend, _, err := m.roots(ctx, v.Pair.Config, v.Identity, v.Owner, &v.Root)
	if err != nil {
		return err
	}
	for _, op := range pending {
		if err = m.runOperation(ctx, r, backend, op, true); err != nil {
			return err
		}
	}
	if v.Repair && !removing {
		m.mu.Lock()
		defer m.mu.Unlock()
		if err = m.dispatchLocked(ctx, r); err != nil {
			return err
		}
		v.Repair = false
		v.Pair.State, v.Pair.Error = "idle", ""
		if err = m.saveLocked(); err != nil {
			v.Repair = true
			return err
		}
	}
	return ctx.Err()
}

func (m *Manager) releaseStage(ctx context.Context, r *runtimePair) error {
	stagePath := filepath.Join(r.record.Identity.Path, ".pkp-sync")
	if _, err := os.Lstat(stagePath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	stage, err := syncfs.EnsureStage(r.record.Identity, r.record.Pair.ID)
	if err != nil {
		return err
	}
	var clean func(*operation) error
	clean = func(o *operation) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Any started rename has already settled. A planned operation owns
		// no staged original and cannot authorize moving an unexpected file.
		if o.Action == "rename" && o.Direction == "download" {
			if _, err := os.Lstat(filepath.Join(stage, o.ID+".rename")); err == nil {
				return ErrUnknown
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		for _, suffix := range []string{".upload", ".part", ".part.pkpdownload"} {
			p := filepath.Join(stage, o.ID+suffix)
			if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() {
				if err = os.Remove(p); err != nil {
					return err
				}
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		for _, child := range o.Children {
			if err := clean(child); err != nil {
				return err
			}
		}
		return nil
	}
	for _, o := range r.record.Operations {
		if err = clean(o); err != nil {
			return err
		}
	}
	return releaseEmptyStage(stage)
}

func releaseEmptyStage(stage string) error {
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	if len(entries) == 1 && entries[0].Name() == "owner.json" {
		if err = os.Remove(filepath.Join(stage, "owner.json")); err != nil {
			return err
		}
		return os.Remove(stage)
	}
	// Unknown contents are never swept, even in an owned staging directory.
	return nil
}

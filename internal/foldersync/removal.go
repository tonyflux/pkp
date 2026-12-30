package foldersync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/tonyflux/pkp/internal/i18n"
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
	return m.finishRemoval(ctx, r, retry, "")
}

// ConfirmRemoval never queues behind a different removal or starts settlement.
func (m *Manager) ConfirmRemoval(ctx context.Context, id, reviewID string) error {
	m.mu.Lock()
	r := m.pairs[id]
	if r == nil || !r.record.Removing || !r.record.RemovalSettled || reviewID == "" ||
		r.record.Pair.RemovalReview == nil || r.record.Pair.RemovalReview.ID != reviewID || !r.runMu.TryLock() {
		m.mu.Unlock()
		return ErrChanged
	}
	retry := m.retry
	m.mu.Unlock()
	defer r.runMu.Unlock()
	if retry != nil && retry.pair != r {
		return ErrRepair
	}
	return m.finishRemoval(ctx, r, retry, reviewID)
}

func (m *Manager) finishRemoval(ctx context.Context, r *runtimePair, retry *removalWrite, reviewID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := r.record.Pair.ID
	var err error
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
	// An ordinary retry (including account withdrawal) cannot complete even
	// a failed final manifest write on behalf of a manual review.
	if r.record.Pair.RemovalReview != nil && reviewID == "" {
		m.mu.Unlock()
		return reviewRemovalError()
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
	if err = m.settlePending(ctx, r, true, reviewID); err != nil {
		return err
	}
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
func (m *Manager) settlePending(ctx context.Context, r *runtimePair, removing bool, reviewID string) (err error) {
	m.mu.Lock()
	if m.closed || r.record.Removing != removing {
		m.mu.Unlock()
		return context.Canceled
	}
	stageOnly := removing && r.record.RemovalSettled
	var review *RemovalReview
	var pending []*operation
	if !stageOnly {
		for _, op := range r.record.Operations {
			if op.started() || removing && op.hasSubmission() {
				pending = append(pending, op)
			}
		}
	}
	if !removing && len(pending) == 0 {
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
			if stageOnly {
				// Once the user is asked to recover staged files, a retry must
				// not recreate them, even after restart or restored cloud access.
				r.record.RemovalSettled = true
				if review != nil && (r.record.Pair.RemovalReview == nil || r.record.Pair.RemovalReview.ID != review.ID) {
					r.record.Pair.RemovalReview = review
					m.detailsChangedLocked(r)
				}
				if saveErr := m.writeManifestLocked(r, false); saveErr != nil {
					err = saveErr
				}
			} else {
				_ = m.saveLocked()
			}
		}
		m.mu.Unlock()
		m.wg.Done()
		if err != nil || !removing {
			m.notify()
		}
	}()
	if !removing {
		return m.settleOperations(ctx, r, pending, false)
	}
	// Keep private operations in the journal for the review below, never replay them.
	kept := pending[:0]
	for _, op := range pending {
		if !r.record.privateOperation(op) {
			kept = append(kept, op)
		}
	}
	if len(kept) != 0 {
		err = m.settleOperations(ctx, r, kept, true)
		if errors.Is(err, ErrPrivate) {
			return i18n.Errorf("%w。仍有操作未确认，已保留同步关系。请核对两端文件，待原同步位置可用后重试移除", err)
		}
		if err != nil {
			return err
		}
	} else if stageOnly || len(pending) != 0 {
		// A missing mount must not look like an empty private stage.
		if err = syncfs.Validate(r.record.Identity); err != nil {
			return err
		}
	}
	stageOnly = true
	// Public submissions are settled now. Check everything left, including
	// skipped children and pre-upgrade RemovalSettled records, before cleanup.
	review = r.record.removalReview()
	if review != nil && review.ID != reviewID {
		return reviewRemovalError()
	} else if review == nil && reviewID != "" {
		return ErrChanged
	}
	return m.releaseStage(ctx, r)
}

func (m *Manager) settleOperations(ctx context.Context, r *runtimePair, pending []*operation, removing bool) error {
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
	backend, _, rootErr := m.roots(ctx, v.Pair.Config, v.Identity, v.Owner, &v.Root)
	for _, op := range pending {
		err := rootErr
		if err == nil {
			err = m.runOperation(ctx, r, backend, op, true)
		}
		if err != nil {
			if removing && errors.Is(err, ErrPrivate) && op.unsubmitted(v) {
				continue
			}
			return err
		}
	}
	if v.Repair && !removing {
		m.mu.Lock()
		defer m.mu.Unlock()
		if err := m.dispatchLocked(ctx, r); err != nil {
			return err
		}
		v.Repair = false
		v.Pair.State, v.Pair.Error = "idle", ""
		if err := m.saveLocked(); err != nil {
			v.Repair = true
			return err
		}
	}
	return ctx.Err()
}

func reviewRemovalError() error {
	return i18n.Errorf("%w。涉及受保护路径，已保留同步关系。请在「同步与备份」中选择「核对并移除」", ErrUnknown)
}

// An inaccessible backend is not permission to abandon ordinary submissions.
// Private paths are reviewed separately even when the root is available.
func (o *operation) unsubmitted(v *pairRecord) bool {
	if o.hasSubmission() {
		return false
	}
	for _, child := range o.Children {
		if !child.Committed && !v.privateOperation(child) && !child.unsubmitted(v) {
			return false
		}
	}
	return true
}

// A one-sided restore only submits its children, never a parent write.
func (o *operation) hasSubmission() bool {
	if o.Committed || o.Stage == done || o.Action == "keep-both" && o.Stage == "keep-done" {
		return false
	}
	if o.New != nil || o.FileID != "" || len(o.Grant) != 0 {
		return true
	}
	if o.Stage == planned || o.Action == "keep-both" && o.Stage == "keep-directory" {
		return false
	}
	return !(o.Action == "upload" && o.Stage == uploadQueued || o.Action == "mkdir" && o.Stage == mkdirReady ||
		o.Action == "download" && (o.Stage == "download-intent" || o.Stage == "downloaded"))
}

func (v *pairRecord) removalReview() *RemovalReview {
	var items []RemovalItem
	var visit func([]*operation)
	visit = func(ops []*operation) {
		for _, o := range ops {
			if o.hasSubmission() {
				item := RemovalItem{Path: o.Path, Action: o.Action, Direction: o.Direction, From: o.From, Temp: o.Temp}
				if item.Temp == "" && (o.Action == "upload" || o.Action == "mkdir" && o.Direction == "upload") {
					item.Temp = ".pkp-sync-" + o.ID
				}
				if o.Action == "upload" && o.Cloud != nil && o.Stage != uploadIntent && o.Stage != uploaded {
					item.OldName = ".pkp-sync-old-" + o.ID
				}
				items = append(items, item)
			}
			visit(o.Children)
		}
	}
	visit(v.Operations)
	if len(items) == 0 {
		return nil
	}
	return &RemovalReview{ID: digest([]any{v.Pair.Config, v.Identity, v.Owner, v.Version, v.Operations}), Items: items}
}

func (m *Manager) releaseStage(ctx context.Context, r *runtimePair) error {
	if err := ctx.Err(); err != nil {
		return err
	}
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
	var proof string
	var clean func(*operation) error
	clean = func(o *operation) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, child := range o.Children {
			if err := clean(child); err != nil {
				return err
			}
		}
		// A skipped replacement may hold the only surviving copy. Remove
		// only a duplicate of a file that is still present outside staging.
		if o.Stage == planned || o.ID == "" || filepath.Base(o.ID) != o.ID {
			return nil
		}
		var suffix string
		switch o.Action {
		case "download":
			suffix = ".part"
		case "upload":
			suffix = ".upload"
		default:
			return nil
		}
		name := o.ID + suffix
		p := filepath.Join(stage, name)
		st, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) || err == nil && !st.Mode().IsRegular() {
			return nil
		}
		if err != nil {
			return err
		}
		if proof == "" {
			proof = configProof(r.record.Pair.Config)
		}
		first, _, _ := strings.Cut(o.Path, "/")
		if syncfs.CollisionKey(first, r.record.Identity) == ".pkp-sync" || o.ConfigVersion != proof {
			return nil
		}
		staged, err := m.local(ctx, r, ".pkp-sync/"+name)
		if err != nil || staged == nil {
			return ctx.Err()
		}
		local, err := m.local(ctx, r, o.Path)
		if err != nil || !same(local, staged) || local.ID == staged.ID {
			return ctx.Err()
		}
		fresh, err := os.Lstat(p)
		if err != nil || !os.SameFile(st, fresh) || st.Size() != fresh.Size() || !st.ModTime().Equal(fresh.ModTime()) {
			return ErrChanged
		}
		return os.Remove(p)
	}
	for _, o := range r.record.Operations {
		if err = clean(o); err != nil {
			return err
		}
	}
	return releaseEmptyStage(stage, true)
}

func releaseEmptyStage(stage string, final bool) error {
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
	// During ordinary cleanup another operation can still own these files.
	if final {
		return i18n.Errorf("%w。请将 %s 中除 owner.json 外的内容移到不参与同步或共享的安全位置，再重试", ErrUnknown, stage)
	}
	return nil
}

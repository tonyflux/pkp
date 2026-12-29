package foldersync

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"

	"github.com/tonyflux/pkp/internal/syncfs"
)

// A queued or rejected operation can be dropped by an edit or a new scan.
// Release its private staging files while we still hold the operation ID.
func (m *Manager) abandonUpload(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	if o.Stage != uploadQueued || o.FileID != "" || len(o.Grant) != 0 || o.New != nil || o.ID == "" || o.ID == "." || o.ID == ".." || filepath.Base(o.ID) != o.ID {
		return ErrUnknown
	}
	stage, err := syncfs.EnsureStage(r.record.Identity, r.record.Pair.ID)
	if err != nil {
		return err
	}
	p := filepath.Join(stage, o.ID+".upload")
	checkpoint := filepath.Join(m.opts.Dir, r.record.Pair.ID, "checkpoints", o.ID)
	receipt := filepath.Join(checkpoint, "direct.json")
	if _, err := os.Lstat(receipt); err == nil {
		if _, err = syncfs.ValidateRelative(r.record.Identity, ".pkp-sync/"+o.ID+".upload"); err != nil {
			return err
		}
		parent := r.record.Pair.CloudID
		if dir := path.Dir(o.Path); dir != "." {
			parent = r.record.Snapshot.Cloud[dir].ID
		}
		req := UploadRequest{ID: o.ID, Path: p, Name: o.Temp, ParentID: parent, Checkpoint: checkpoint,
			SaveSlot: func(string, json.RawMessage) error { return ErrUnknown }}
		if err = b.RecoverUpload(req); err != nil {
			return err
		}
		if err = os.Remove(receipt); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = os.Remove(checkpoint) // empty directories only
	if info, err := os.Lstat(p); err == nil {
		if !info.Mode().IsRegular() {
			return ErrUnknown
		}
		if err = os.Remove(p); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := releaseEmptyStage(stage, false); err != nil {
		return err
	}
	return m.journal(ctx, r, o, planned)
}

func (m *Manager) cleanupOperation(r *runtimePair, o *operation) {
	if !o.Committed {
		return
	}
	stage, err := syncfs.EnsureStage(r.record.Identity, r.record.Pair.ID)
	if err != nil {
		return
	}
	// Only exact committed operation names are ours; no glob or user-tree cleanup.
	for _, suffix := range []string{".upload", ".part", ".part.pkpdownload"} {
		p := filepath.Join(stage, o.ID+suffix)
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
			_ = os.Remove(p)
		}
	}
	_ = os.RemoveAll(filepath.Join(m.opts.Dir, r.record.Pair.ID, "checkpoints", o.ID))
	for _, child := range o.Children {
		m.cleanupOperation(r, child)
	}
}

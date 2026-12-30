package foldersync

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/tonyflux/pkp/internal/syncfs"
)

func splitPath(p string) []string { return strings.Split(p, "/") }

const (
	planned           = "planned"
	uploadQueued      = "upload-ready" // also the pre-submission stage in existing journals
	uploadIntent      = "upload-intent"
	uploaded          = "uploaded"
	oldRenameIntent   = "old-rename-intent"
	newRenameIntent   = "new-rename-intent"
	finalNamed        = "final-named"
	oldTrashIntent    = "old-trash-intent"
	trashUnknown      = "trash-unknown"
	mkdirReady        = "mkdir-ready"
	mkdirIntent       = "mkdir-intent"
	mkdirCreated      = "mkdir-created"
	mkdirNameIntent   = "mkdir-name-intent"
	renameIntent      = "rename-intent"
	renameStaged      = "rename-staged"
	renameFinalIntent = "rename-final-intent"
	done              = "done"
)

func (o *operation) started() bool { return o.Stage != planned || len(o.Children) != 0 }

func (o *operation) needsReceipt() bool {
	return o.Action == "upload" && o.Stage == uploadIntent && o.FileID == "" && o.New == nil && len(o.Grant) == 0
}

func (o *operation) ready() bool {
	return o.Stage == uploadQueued || o.Stage == mkdirReady
}

// runMu confines settlement to a previously started operation and its children.
// A scan interrupted by an edit or removal never inherits that permission.
func (m *Manager) dispatchLocked(ctx context.Context, r *runtimePair) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.ctx != nil && m.ctx.Err() != nil || m.pairs[r.record.Pair.ID] != r {
		return context.Canceled
	}
	if r.broken || r.record.Repair && !r.settling {
		return ErrRepair
	}
	if r.record.Removing && r.settling {
		// Still enforce manager shutdown and the storage failure latch.
		return m.editableLocked(nil)
	}
	if r.record.Pair.Paused || !r.settling && (r.editing || r.preparing) {
		return context.Canceled
	}
	return m.editableLocked(r)
}

func (m *Manager) journal(ctx context.Context, r *runtimePair, o *operation, stage string) error {
	intent := strings.HasSuffix(stage, "-intent") || stage == "keep-preserve"
	if intent {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, _, err := m.roots(ctx, r.record.Pair.Config, r.record.Identity, r.record.Owner, new(r.record.Root)); err != nil {
			return err
		}
		// Staging or waiting for a transfer slot can outlive the original scan.
		if err := r.record.checkOperation(o); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if intent || stage == uploadQueued && o.Stage != uploadIntent {
		if err := m.dispatchLocked(ctx, r); err != nil {
			return err
		}
	}
	// Retain a late completion even when persistence is blocked: a removal
	// retry must see that the operation evidence has changed.
	o.Stage = stage
	return m.saveLocked()
}
func (m *Manager) progress(r *runtimePair, o *operation) func(int64, int64) {
	return func(done, total int64) {
		m.mu.Lock()
		r.record.Pair.Progress.Path = o.Path
		r.record.Pair.Progress.Direction = o.Direction
		r.record.Pair.Progress.Done = done
		r.record.Pair.Progress.Total = total
		m.mu.Unlock()
		m.notify()
	}
}
func (m *Manager) local(ctx context.Context, r *runtimePair, rel string) (*Node, error) {
	e, err := syncfs.Inspect(ctx, r.record.Identity, rel)
	if err != nil || e == nil {
		return nil, err
	}
	return new(Node{Path: e.Path, Name: e.Name, ID: e.FileID, Hash: e.Hash, Modified: e.ModTime, Version: e.Version, Directory: e.Directory, Size: e.Size}), nil
}
func freshCloud(ctx context.Context, b Backend, n *Node) (*Node, error) {
	return readCloud(ctx, b, n, nil)
}

// verified is limited to bytes checked during this invocation. A persisted
// hash, a rename, or a missing version is never enough for reuse.
func readCloud(ctx context.Context, b Backend, n, verified *Node) (*Node, error) {
	if n == nil {
		return nil, nil
	}
	fresh, err := b.Get(ctx, n.ID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fresh.Path = n.Path
	if !fresh.Directory {
		if !complete(fresh) {
			return nil, ErrChanged
		}
		if verified != nil && verified.Version != "" && verified.Version == fresh.Version && verified.ID == fresh.ID &&
			verified.Name == fresh.Name && verified.ParentID == fresh.ParentID && verified.Size == fresh.Size &&
			verified.Modified == fresh.Modified && verified.Phase == fresh.Phase && len(verified.Hash) == 64 {
			fresh.Hash = verified.Hash
		} else {
			fresh.Hash, err = b.Hash(ctx, fresh)
			if err != nil {
				return nil, err
			}
		}
	}
	return new(fresh), nil
}
func cloudProof(a, b *Node) bool {
	if !same(a, b) {
		return false
	}
	if a == nil {
		return true
	}
	// The server may finalize GCID and timestamps after COMPLETE. Actual
	// content hashes plus stable identity/location prove the tracked version.
	return a.ID == b.ID && a.ParentID == b.ParentID && a.Name == b.Name
}

func (m *Manager) preflight(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	if o.ConfigVersion != configProof(r.record.Pair.Config) {
		return ErrRepair
	}
	if _, _, err := m.roots(ctx, r.record.Pair.Config, r.record.Identity, r.record.Owner, new(r.record.Root)); err != nil {
		return err
	}
	localPath := o.Path
	if o.Action == "rename" && o.Direction == "download" {
		localPath = o.From
	}
	l, err := m.local(ctx, r, localPath)
	if err != nil {
		return err
	}
	if (l != nil || o.Local != nil) && !sameIdentity(l, o.Local) {
		return ErrChanged
	}
	c, err := freshCloud(ctx, b, o.Cloud)
	if err != nil {
		return err
	}
	if !cloudProof(o.Cloud, c) {
		return ErrChanged
	}
	if o.Cloud == nil {
		parent, err := m.parent(ctx, r, b, o.Path)
		if err != nil {
			return err
		}
		if err = m.available(ctx, r, b, parent, path.Base(o.Path), ""); err != nil {
			return err
		}
	}
	return nil
}
func (m *Manager) parent(ctx context.Context, r *runtimePair, b Backend, rel string) (string, error) {
	parent := path.Dir(rel)
	if parent == "." {
		return r.record.Pair.CloudID, nil
	}
	if path.IsAbs(rel) || path.Clean(rel) != rel || containsTraversal(rel) {
		return "", ErrRepair
	}
	// A directory may still have the same immediate parent after an
	// ancestor was moved outside the sync root. Verify the entire chain.
	var target string
	for parent != "." {
		n, ok := r.record.Snapshot.Cloud[parent]
		if !ok || !n.Directory || n.ID == "" || n.Name != path.Base(parent) {
			return "", ErrChanged
		}
		if target == "" {
			target = n.ID
		}
		fresh, err := b.Get(ctx, n.ID)
		if err != nil {
			return "", err
		}
		parent = path.Dir(parent)
		want := r.record.Pair.CloudID
		if parent != "." {
			want = r.record.Snapshot.Cloud[parent].ID
		}
		if !fresh.Directory || fresh.ID != n.ID || fresh.ParentID != want || fresh.ParentID != n.ParentID || fresh.Name != n.Name {
			return "", ErrChanged
		}
	}
	return target, nil
}
func (m *Manager) available(ctx context.Context, r *runtimePair, b Backend, parent, name string, except string) error {
	children, err := b.List(ctx, parent)
	if err != nil {
		return err
	}
	reserved := parent == "" && credentialName(name, r.record.Identity)
	for _, n := range children {
		if n.ID != except && (n.Name == name || reserved && n.Directory && credentialName(n.Name, r.record.Identity)) {
			return ErrChanged
		}
	}
	return nil
}
func (m *Manager) stagePath(r *runtimePair, o *operation) (string, error) {
	stage, err := syncfs.EnsureStage(r.record.Identity, r.record.Pair.ID)
	if err != nil {
		return "", err
	}
	return filepath.Join(stage, o.ID+".part"), nil
}
func (m *Manager) execute(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	return m.runOperation(ctx, r, b, o, false)
}

// Independent operations may be abandoned before their first submission.
// A replacement that already preserved the old version needs its final steps.
func (m *Manager) runOperation(ctx context.Context, r *runtimePair, b Backend, o *operation, settleOnly bool) error {
	m.mu.Lock()
	err := m.dispatchLocked(ctx, r)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if err = r.record.checkOperation(o); err != nil {
		if !o.started() && privateError(err) {
			return ErrChanged
		}
		return err
	}
	if err = checkOccupant(ctx, r, b, o); err != nil {
		return err
	}
	if o.needsReceipt() {
		if o.ConfigVersion != configProof(r.record.Pair.Config) {
			return ErrRepair
		}
		if err = m.restoreUpload(ctx, r, b, o); err != nil {
			return err
		}
	}
	if settleOnly && !o.started() {
		return nil
	}
	if settleOnly && o.ready() {
		if len(o.Children) != 0 || o.New != nil || o.FileID != "" || len(o.Grant) != 0 {
			return ErrRepair
		}
		if o.Stage == uploadQueued && o.Action == "upload" {
			return m.abandonUpload(ctx, r, b, o)
		}
		if o.Stage == mkdirReady && o.Action == "mkdir" {
			return m.journal(ctx, r, o, planned)
		}
		return ErrRepair
	}
	if !o.started() || o.ready() {
		if err := m.preflight(ctx, r, b, o); err != nil {
			if o.Stage == uploadQueued && errors.Is(err, ErrChanged) {
				return errors.Join(err, m.abandonUpload(ctx, r, b, o))
			}
			return err
		}
	} else {
		if _, _, err = m.roots(ctx, r.record.Pair.Config, r.record.Identity, r.record.Owner, new(r.record.Root)); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if o.Stage == done {
			return m.commit(ctx, r, b, o)
		}
		if o.ConfigVersion != configProof(r.record.Pair.Config) {
			return ErrRepair
		}
	}
	switch o.Action {
	case "upload":
		err = m.executeUpload(ctx, r, b, o)
	case "download":
		err = m.executeDownload(ctx, r, b, o)
	case "mkdir":
		err = m.executeMkdir(ctx, r, b, o)
	case "rename":
		err = m.executeRename(ctx, r, b, o)
	case "trash":
		err = m.executeTrash(ctx, r, b, o)
	case "keep-both":
		return m.executeKeep(ctx, r, b, o)
	default:
		err = ErrRepair
	}
	if err != nil {
		return err
	}
	return m.commit(ctx, r, b, o)
}
func (m *Manager) recover(ctx context.Context, r *runtimePair, b Backend) error {
	if err := m.validatePending(ctx, r, b); err != nil {
		return err
	}
	for len(r.record.Operations) > 0 {
		o := r.record.Operations[0]
		if err := m.execute(ctx, r, b, o); err != nil {
			return err
		}
	}
	return nil
}
func (m *Manager) uploadStage(ctx context.Context, r *runtimePair, o *operation, source string) (string, error) {
	dir, err := syncfs.EnsureStage(r.record.Identity, r.record.Pair.ID)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(dir, o.ID+".upload")
	if info, err := os.Lstat(dest); err == nil {
		if !info.Mode().IsRegular() {
			return "", ErrUnknown
		}
		sum, err := syncfs.Hash(ctx, dest)
		if err != nil {
			return "", err
		}
		if sum == o.Local.Hash {
			return dest, nil
		}
		// A failed staging copy is replaceable only before submission.
		// Never truncate a possibly hard-linked file in place.
		if !o.ready() || o.FileID != "" || len(o.Grant) != 0 {
			return "", ErrUnknown
		}
		if err := os.Remove(dest); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if !o.ready() {
		return "", ErrUnknown
	}
	in, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer in.Close()
	before, err := in.Stat()
	if err != nil {
		return "", err
	}
	fresh, err := os.Lstat(source)
	if err != nil || !os.SameFile(before, fresh) || !before.Mode().IsRegular() {
		return "", ErrChanged
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	sum, err := syncfs.Hash(ctx, dest)
	if err != nil {
		return "", err
	}
	if sum != o.Local.Hash {
		return "", ErrChanged
	}
	return dest, nil
}

func findCreated(ctx context.Context, b Backend, parent string, o *operation) (Node, error) {
	children, err := b.List(ctx, parent)
	if err != nil {
		return Node{}, err
	}
	var found Node
	for _, n := range children {
		if n.Name == o.Temp {
			if found.ID != "" || n.ID == "" || n.Directory != (o.Action == "mkdir") || o.New != nil && n.ID != o.New.ID {
				return Node{}, ErrUnknown
			}
			found = n
		}
	}
	if found.ID == "" {
		return Node{}, ErrUnknown
	}
	return found, nil
}

func (m *Manager) uploadRequest(r *runtimePair, b Backend, o *operation, parent string) UploadRequest {
	return UploadRequest{
		ID: o.ID, ParentID: parent, Name: o.Temp,
		Path:       filepath.Join(r.record.Identity.Path, ".pkp-sync", o.ID+".upload"),
		Checkpoint: filepath.Join(m.opts.Dir, r.record.Pair.ID, "checkpoints", o.ID),
		BeforeCreate: func(ctx context.Context) error {
			if o.Stage != uploadQueued || o.FileID != "" {
				return ErrUnknown
			}
			// A queue wait can outlive the source, its parent, or the root.
			if _, err := syncfs.ValidateRelative(r.record.Identity, ".pkp-sync/"+o.ID+".upload"); err != nil {
				return err
			}
			current, err := m.local(ctx, r, o.Path)
			if err != nil {
				return err
			}
			if !sameIdentity(current, o.Local) {
				return ErrChanged
			}
			if _, err := m.parent(ctx, r, b, o.Path); err != nil {
				return err
			}
			return m.journal(ctx, r, o, uploadIntent)
		},
		SaveSlot: func(id string, grant json.RawMessage) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if o.Stage != uploadIntent || id == "" || o.FileID != "" && o.FileID != id {
				return ErrUnknown
			}
			o.FileID = id
			o.Grant = append(o.Grant[:0], grant...)
			return m.saveLocked()
		},
	}
}

// Missing evidence is not a rejection. Leave an ambiguous operation in
// uploadIntent so only a matching cloud object can advance it.
func (m *Manager) restoreUpload(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	if _, err := syncfs.ValidateRelative(r.record.Identity, ".pkp-sync/"+o.ID+".upload"); err != nil {
		return err
	}
	parent, err := m.parent(ctx, r, b, o.Path)
	if err != nil {
		return err
	}
	err = b.RecoverUpload(m.uploadRequest(r, b, o, parent))
	if errors.Is(err, ErrUnknown) {
		return nil
	}
	if err != nil || o.FileID != "" {
		return err
	}
	return m.journal(ctx, r, o, uploadQueued)
}

func (m *Manager) executeUpload(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	parent, err := m.parent(ctx, r, b, o.Path)
	if err != nil {
		return err
	}
	abs, err := syncfs.ValidateRelative(r.record.Identity, o.Path)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if o.Temp == "" {
		o.Temp = ".pkp-sync-" + o.ID
	}
	m.mu.Unlock()
	req := m.uploadRequest(r, b, o, parent)
	var verified *Node
	if o.Stage == planned || o.Stage == uploadQueued {
		if o.FileID != "" || len(o.Grant) != 0 || o.New != nil {
			return ErrRepair
		}
		if err = m.available(ctx, r, b, parent, o.Temp, ""); err != nil {
			return err
		}
	}
	if o.Stage == planned {
		if err = m.journal(ctx, r, o, uploadQueued); err != nil {
			return err
		}
	}
	if o.Stage == uploadIntent {
		// A late completion can outlive the grant. An unknown create must
		// be found by its unique temp name, never submitted a second time.
		var n Node
		if o.FileID == "" {
			n, err = findCreated(ctx, b, parent, o)
		} else {
			n, err = b.Get(ctx, o.FileID)
			if errors.Is(err, ErrNotFound) {
				// A pending upload may not be listed yet. The saved slot is
				// still the only one the direct transfer may use.
				err = nil
				n = Node{}
			}
		}
		if err != nil {
			return err
		}
		if n.ID != "" && (n.Directory || n.ParentID != parent || n.Name != o.Temp || o.FileID != "" && n.ID != o.FileID) {
			return ErrChanged
		}
		if n.ID != "" && complete(n) {
			n.Path = o.Path
			n.Hash, err = b.Hash(ctx, n)
			if err != nil {
				return err
			}
			if !same(o.Local, &n) {
				return ErrUnknown
			}
			m.mu.Lock()
			o.New = &n
			verified = o.New
			m.mu.Unlock()
			if err = m.journal(ctx, r, o, uploaded); err != nil {
				return err
			}
		} else if o.FileID == "" {
			return ErrUnknown
		}
	}
	if o.Stage == uploadQueued || o.Stage == uploadIntent {
		if o.Stage == uploadIntent {
			current, e := m.local(ctx, r, o.Path)
			if e != nil {
				return e
			}
			if !sameIdentity(current, o.Local) {
				return ErrChanged
			}
		}
		req.Path, err = m.uploadStage(ctx, r, o, abs)
		if err != nil {
			if o.Stage == uploadQueued && errors.Is(err, ErrChanged) {
				return errors.Join(err, m.abandonUpload(ctx, r, b, o))
			}
			return err
		}
		req.FileID, req.Grant = o.FileID, o.Grant
		n, e := b.Upload(ctx, req, m.progress(r, o))
		if e != nil {
			if o.FileID != "" || errors.Is(e, ErrUnknown) {
				return e
			}
			if o.Stage == uploadIntent {
				// Only a matching durable negative receipt permits another create.
				if recovery := b.RecoverUpload(req); recovery != nil || o.FileID != "" {
					return errors.Join(e, recovery)
				}
				// Persist the rejection before discarding the direct receipt,
				// even when the caller has cancelled the operation.
				if err = m.journal(ctx, r, o, uploadQueued); err != nil {
					return errors.Join(e, err)
				}
			}
			return errors.Join(e, m.abandonUpload(ctx, r, b, o))
		}
		n.Path = o.Path
		if o.Stage != uploadIntent || !complete(n) || n.ID == "" || n.Directory || n.ParentID != parent || n.Name != o.Temp || o.FileID != "" && o.FileID != n.ID {
			return ErrUnknown
		}
		if n.Hash == "" || n.Version == "" {
			n.Hash, e = b.Hash(ctx, n)
			if e != nil {
				return e
			}
		}
		if !same(o.Local, &n) || len(n.Hash) != 64 {
			return ErrChanged
		}
		m.mu.Lock()
		o.New = &n
		verified = o.New
		m.mu.Unlock()
		if err = m.journal(ctx, r, o, uploaded); err != nil {
			return err
		}
	}
	if o.New == nil {
		return ErrUnknown
	}
	if o.Stage == uploaded {
		intent := newRenameIntent
		if o.Cloud != nil {
			intent = oldRenameIntent
		}
		if err = m.journal(ctx, r, o, intent); err != nil {
			return err
		}
	}
	if o.Stage == oldRenameIntent {
		fresh, e := freshCloud(ctx, b, o.Cloud)
		if e != nil {
			return e
		}
		if fresh == nil || !same(fresh, o.Cloud) || fresh.ParentID != parent {
			return ErrChanged
		}
		oldName := ".pkp-sync-old-" + o.ID
		if fresh.Name == path.Base(o.Path) {
			// Never move the old version out of the way for a missing or
			// changed upload, even when the upload was previously verified.
			staged, e := readCloud(ctx, b, o.New, verified)
			if e != nil {
				return e
			}
			current, e := m.local(ctx, r, o.Path)
			if e != nil {
				return e
			}
			if !sameIdentity(current, o.Local) || !cloudProof(o.Cloud, fresh) || staged == nil || staged.ID != o.New.ID ||
				staged.ParentID != parent || staged.Name != o.Temp || !same(staged, o.Local) {
				return ErrChanged
			}
			verified = staged
			n, e := b.Rename(ctx, *fresh, oldName, o.ID+"-old")
			if e != nil {
				return e
			}
			n.Path = o.Path
			n.Hash = fresh.Hash
			fresh = new(n)
		} else if fresh.Name != oldName {
			return ErrUnknown
		}
		m.mu.Lock()
		o.Cloud = fresh
		m.mu.Unlock()
		if err = m.journal(ctx, r, o, newRenameIntent); err != nil {
			return err
		}
	}
	if o.Stage == newRenameIntent {
		fresh, e := readCloud(ctx, b, o.New, verified)
		if e != nil {
			return e
		}
		if fresh == nil || fresh.ID != o.New.ID || fresh.ParentID != parent || !same(fresh, o.Local) {
			return ErrUnknown
		}
		if fresh.Name == o.Temp {
			if o.Cloud == nil {
				current, e := m.local(ctx, r, o.Path)
				if e != nil {
					return e
				}
				if !sameIdentity(current, o.Local) {
					return ErrChanged
				}
			}
			if err = m.available(ctx, r, b, parent, path.Base(o.Path), fresh.ID); err != nil {
				return err
			}
			n, e := b.Rename(ctx, *fresh, path.Base(o.Path), o.ID+"-final")
			if e != nil {
				return e
			}
			n.Path = o.Path
			n.Hash = fresh.Hash
			fresh = new(n)
		} else if fresh.Name != path.Base(o.Path) {
			return ErrUnknown
		}
		m.mu.Lock()
		o.New = fresh
		m.mu.Unlock()
		if err = m.journal(ctx, r, o, finalNamed); err != nil {
			return err
		}
	}
	if o.Stage == finalNamed {
		if o.Cloud != nil {
			if err = m.journal(ctx, r, o, oldTrashIntent); err != nil {
				return err
			}
		} else {
			return m.journal(ctx, r, o, done)
		}
	}
	if o.Stage == oldTrashIntent || o.Stage == trashUnknown {
		final, e := freshCloud(ctx, b, o.New)
		if e != nil {
			return e
		}
		if !cloudProof(o.New, final) || final.ParentID != parent || final.Name != path.Base(o.Path) || !same(final, o.Local) {
			return ErrChanged
		}
		fresh, e := freshCloud(ctx, b, o.Cloud)
		if e != nil {
			return e
		}
		if fresh != nil {
			if !cloudProof(o.Cloud, fresh) || fresh.ParentID != parent || fresh.Name != ".pkp-sync-old-"+o.ID {
				return ErrChanged
			}
		}
		return m.trashCloud(ctx, r, b, o, fresh, o.ID+"-old-trash")
	}
	return nil
}

func (m *Manager) executeDownload(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	stage, err := m.stagePath(r, o)
	if err != nil {
		return err
	}
	dest, err := syncfs.ValidateRelative(r.record.Identity, o.Path)
	if err != nil {
		return err
	}
	if o.Stage == planned {
		if err = m.journal(ctx, r, o, "download-intent"); err != nil {
			return err
		}
	}
	if o.Stage == "download-intent" {
		if _, e := os.Lstat(stage); errors.Is(e, os.ErrNotExist) {
			fresh, e := freshCloud(ctx, b, o.Cloud)
			if e != nil {
				return e
			}
			if !cloudProof(o.Cloud, fresh) {
				return ErrChanged
			}
			if e = b.Download(ctx, *fresh, stage, filepath.Join(m.opts.Dir, r.record.Pair.ID, "checkpoints", o.ID), o.ID, m.progress(r, o)); e != nil {
				return e
			}
		} else if e != nil {
			return e
		}
	}
	installing := o.Stage == "local-trash-intent" || o.Stage == "local-install-intent"
	if !installing && o.Stage != "download-intent" && o.Stage != "downloaded" {
		return ErrUnknown
	}
	fresh, err := freshCloud(ctx, b, o.Cloud)
	if err != nil {
		return err
	}
	if !cloudProof(o.Cloud, fresh) {
		return ErrChanged
	}
	// A restart can leave either a gap after Trash or an already installed
	// file. Never discard an old file without a verified replacement.
	h, err := syncfs.Hash(ctx, stage)
	if installing && errors.Is(err, os.ErrNotExist) {
		current, e := m.local(ctx, r, o.Path)
		if e != nil {
			return e
		}
		if !same(current, o.Cloud) {
			return ErrUnknown
		}
		return m.journal(ctx, r, o, done)
	}
	if err != nil {
		return err
	}
	if h != o.Cloud.Hash {
		return ErrChanged
	}
	if !installing {
		intent := "local-install-intent"
		if o.Local != nil {
			current, e := m.local(ctx, r, o.Path)
			if e != nil {
				return e
			}
			if !versionSame(current, o.Local) {
				return ErrChanged
			}
			intent = "local-trash-intent"
		}
		if err = m.journal(ctx, r, o, intent); err != nil {
			return err
		}
	}
	current, err := m.local(ctx, r, o.Path)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if current != nil {
		if o.Stage != "local-trash-intent" || !versionSame(current, o.Local) {
			return ErrChanged
		}
		if err = m.trash(dest); err != nil {
			return err
		}
	}
	// The replacement intent covers both local steps. No network, journal
	// write or cancellation point belongs between trashing and installing.
	if err = syncfs.RenameNoReplace(stage, dest); err != nil {
		return err
	}
	return m.journal(ctx, r, o, done)
}

func (m *Manager) executeMkdir(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	if o.Direction == "download" {
		abs, err := syncfs.ValidateRelative(r.record.Identity, o.Path)
		if err != nil {
			return err
		}
		if o.Stage == planned {
			if err = m.journal(ctx, r, o, mkdirIntent); err != nil {
				return err
			}
		} else if o.Stage != mkdirIntent {
			return ErrUnknown
		} else if fresh, e := freshCloud(ctx, b, o.Cloud); e != nil {
			return e
		} else if !cloudProof(o.Cloud, fresh) {
			return ErrChanged
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		st, err := os.Lstat(abs)
		if errors.Is(err, os.ErrNotExist) {
			if err = os.Mkdir(abs, 0755); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return ErrChanged
		}
		return m.journal(ctx, r, o, done)
	}
	parent, err := m.parent(ctx, r, b, o.Path)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if o.Temp == "" {
		o.Temp = ".pkp-sync-" + o.ID
	}
	m.mu.Unlock()
	if o.Stage == planned || o.Stage == mkdirReady {
		if o.New != nil {
			return ErrRepair
		}
		if err = m.available(ctx, r, b, parent, o.Temp, ""); err != nil {
			return err
		}
	}
	if o.Stage == mkdirIntent {
		n, e := findCreated(ctx, b, parent, o)
		if e != nil {
			return e
		}
		m.mu.Lock()
		o.New = &n
		m.mu.Unlock()
		if err = m.journal(ctx, r, o, mkdirCreated); err != nil {
			return err
		}
	}
	if o.Stage == planned || o.Stage == mkdirReady {
		if err = m.journal(ctx, r, o, mkdirIntent); err != nil {
			return err
		}
		n, e := b.Mkdir(ctx, parent, o.Temp, o.ID)
		if e != nil {
			// Mkdir marks all ambiguous submissions ErrUnknown, including
			// missing or malformed success responses and HTTP 408.
			if !errors.Is(e, ErrUnknown) && n.ID == "" {
				return errors.Join(e, m.journal(ctx, r, o, planned))
			}
			return e
		}
		m.mu.Lock()
		o.New = new(n)
		m.mu.Unlock()
		if err = m.journal(ctx, r, o, mkdirCreated); err != nil {
			return err
		}
	}
	if o.Stage == mkdirCreated {
		if err = m.journal(ctx, r, o, mkdirNameIntent); err != nil {
			return err
		}
	}
	if o.Stage == mkdirNameIntent {
		if o.New == nil {
			return ErrUnknown
		}
		n, e := b.Get(ctx, o.New.ID)
		if e != nil {
			return e
		}
		if n.ParentID != parent || !n.Directory {
			return ErrChanged
		}
		if n.Name == o.Temp {
			current, e := m.local(ctx, r, o.Path)
			if e != nil {
				return e
			}
			if !sameIdentity(current, o.Local) {
				return ErrChanged
			}
			if e = m.available(ctx, r, b, parent, path.Base(o.Path), n.ID); e != nil {
				return e
			}
			n, e = b.Rename(ctx, n, path.Base(o.Path), o.ID+"-name")
			if e != nil {
				return e
			}
		} else if n.Name != path.Base(o.Path) {
			return ErrUnknown
		}
		n.Path = o.Path
		m.mu.Lock()
		o.New = new(n)
		m.mu.Unlock()
		return m.journal(ctx, r, o, done)
	}
	return nil
}

func (m *Manager) trashCloud(ctx context.Context, r *runtimePair, b Backend, o *operation, n *Node, id string) error {
	if n == nil {
		trashed, err := b.Trashed(ctx, o.Cloud.ID)
		if err != nil {
			return err
		}
		if !trashed {
			return ErrUnknown
		}
		return m.journal(ctx, r, o, done)
	}
	// A task can still be in flight while Get returns the original file.
	if o.Stage == trashUnknown {
		return ErrUnknown
	}
	if err := b.Trash(ctx, *n, id); err != nil {
		if errors.Is(err, ErrUnknown) {
			return errors.Join(err, m.journal(ctx, r, o, trashUnknown))
		}
		return err
	}
	return m.journal(ctx, r, o, done)
}

func (m *Manager) executeTrash(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	if o.Stage == planned {
		if err := m.journal(ctx, r, o, "trash-intent"); err != nil {
			return err
		}
	} else if o.Stage != "trash-intent" && o.Stage != trashUnknown {
		return ErrUnknown
	} else if o.Direction == "upload" {
		current, err := m.local(ctx, r, o.Path)
		if err != nil {
			return err
		}
		if current != nil {
			return ErrChanged
		}
	} else {
		parent, err := m.parent(ctx, r, b, o.Path)
		if err != nil {
			return err
		}
		if err = m.available(ctx, r, b, parent, path.Base(o.Path), ""); err != nil {
			return err
		}
	}
	if o.Direction == "upload" {
		fresh, err := freshCloud(ctx, b, o.Cloud)
		if err != nil {
			return err
		}
		if fresh != nil {
			if !cloudProof(o.Cloud, fresh) {
				return ErrChanged
			}
			if fresh.Directory {
				children, e := b.List(ctx, fresh.ID)
				if e != nil {
					return e
				}
				if len(children) > 0 {
					return ErrChanged
				}
			}
		}
		return m.trashCloud(ctx, r, b, o, fresh, o.ID)
	} else {
		current, err := m.local(ctx, r, o.Path)
		if err != nil {
			return err
		}
		if current == nil {
			return ErrUnknown
		}
		if !sameIdentity(current, o.Local) {
			return ErrChanged
		}
		abs, err := syncfs.ValidateRelative(r.record.Identity, o.Path)
		if err != nil {
			return err
		}
		if current.Directory {
			entries, e := os.ReadDir(abs)
			if e != nil {
				return e
			}
			if len(entries) > 0 {
				return ErrChanged
			}
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = m.trash(abs); err != nil {
			return err
		}
	}
	return m.journal(ctx, r, o, done)
}
func (m *Manager) commit(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	if o.Stage != done {
		return ErrUnknown
	}
	if o.Committed {
		return nil
	}
	// Only affected paths advance. Failed/unrelated entries retain their old evidence.
	if o.Action == "rename" {
		moved := map[string]baseline{}
		if _, err := m.renameProof(ctx, r, b, o, o.Path, o.Path, moved); err != nil {
			return err
		}
		m.mu.Lock()
		for rel := range moved {
			old := o.From + strings.TrimPrefix(rel, o.Path)
			delete(r.record.Baseline, old)
			delete(r.record.Snapshot.Local, old)
			delete(r.record.Snapshot.Cloud, old)
		}
		for rel, base := range moved {
			r.record.Baseline[rel] = base
			r.record.Snapshot.Local[rel] = *base.Local
			r.record.Snapshot.Cloud[rel] = *base.Cloud
		}
	} else {
		rel := o.Path
		l, err := m.local(ctx, r, rel)
		if err != nil {
			return err
		}
		var c *Node
		if o.Action != "trash" {
			parent, err := m.parent(ctx, r, b, rel)
			if err != nil {
				return err
			}
			children, err := b.List(ctx, parent)
			if err != nil {
				return err
			}
			for _, n := range children {
				if n.Name == path.Base(rel) {
					if c != nil {
						return ErrChanged
					}
					n.Path = rel
					if !n.Directory {
						n.Hash, err = b.Hash(ctx, n)
						if err != nil {
							return err
						}
					}
					c = new(n)
				}
			}
		}
		if o.Action == "upload" && (o.New == nil || !cloudProof(c, o.New) || !sameIdentity(l, o.Local)) {
			return ErrChanged
		}
		if o.Action != "trash" && !same(l, c) {
			return ErrChanged
		}
		m.mu.Lock()
		if l == nil && c == nil {
			delete(r.record.Baseline, rel)
			delete(r.record.Snapshot.Local, rel)
			delete(r.record.Snapshot.Cloud, rel)
		} else {
			r.record.Baseline[rel] = baseline{Local: l, Cloud: c}
			if l != nil {
				r.record.Snapshot.Local[rel] = *l
			}
			if c != nil {
				r.record.Snapshot.Cloud[rel] = *c
			}
		}
	}
	o.Committed = true
	r.record.Pair.Activities = append(r.record.Pair.Activities, Activity{ID: o.ID, At: stamp(), Path: o.Path, Direction: o.Direction, Action: o.Action, Result: "complete"})
	if len(r.record.Pair.Activities) > 1000 {
		r.record.Pair.Activities = r.record.Pair.Activities[len(r.record.Pair.Activities)-1000:]
	}
	for i, op := range r.record.Operations {
		if op == o {
			r.record.Operations = append(r.record.Operations[:i], r.record.Operations[i+1:]...)
			break
		}
	}
	r.record.Pair.Progress.Completed++
	m.detailsChangedLocked(r)
	err := m.saveBaselineLocked(r)
	m.mu.Unlock()
	if err == nil {
		m.cleanupOperation(r, o)
	}
	return err
}

func (m *Manager) KeepBoth(ctx context.Context, pairID, issueID string) error {
	m.mu.Lock()
	r := m.pairs[pairID]
	if r == nil {
		m.mu.Unlock()
		return ErrNotFound
	}
	if err := m.editableLocked(r); err != nil {
		m.mu.Unlock()
		return err
	}
	var issue *Issue
	for _, i := range r.record.Pair.Issues {
		if i.ID == issueID {
			issue = new(i)
		}
	}
	m.mu.Unlock()
	if issue == nil || issue.KeepName == "" {
		return ErrNotFound
	}
	r.runMu.Lock()
	defer r.runMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	b, _, err := m.roots(ctx, r.record.Pair.Config, r.record.Identity, r.record.Owner, new(r.record.Root))
	if err != nil {
		return err
	}
	o := &operation{ID: issue.ID, Action: "keep-both", Path: issue.Path, From: issue.KeepName, Local: issue.Local, Cloud: issue.Cloud, Stage: "planned", ConfigVersion: configProof(r.record.Pair.Config)}
	if err = r.record.checkOperation(o); err != nil {
		return err
	}
	if err = checkOccupant(ctx, r, b, o); err != nil {
		return err
	}
	if err = m.preflight(ctx, r, b, o); err != nil {
		return err
	}
	m.mu.Lock()
	if err = m.dispatchLocked(ctx, r); err != nil {
		m.mu.Unlock()
		return err
	}
	for _, existing := range r.record.Operations {
		if existing.ID == o.ID {
			m.mu.Unlock()
			return ErrUnknown
		}
	}
	r.record.Operations = append(r.record.Operations, o)
	err = m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if err = m.executeKeep(ctx, r, b, o); err != nil {
		return err
	}
	m.signal(r)
	m.notify()
	return nil
}

func (m *Manager) executeKeep(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	mode := r.record.Pair.Mode
	keep := path.Join(path.Dir(o.Path), o.From)
	if o.Local != nil && o.Local.Directory || o.Cloud != nil && o.Cloud.Directory {
		return m.keepDirectory(ctx, r, b, o)
	}
	if o.Local == nil || o.Cloud == nil {
		if mode == Backup && o.Local == nil || mode == Download && o.Cloud == nil {
			return m.preserveTargetOnly(ctx, r, b, o)
		}
		if len(o.Children) != 0 {
			return m.restoreChildren(ctx, r, b, o)
		}
		direction := "upload"
		if o.Local == nil {
			direction = "download"
		}
		child := &operation{ID: o.ID + "-restore", Action: direction, Direction: direction, Path: o.Path, Local: o.Local, Cloud: o.Cloud, Stage: planned, ConfigVersion: o.ConfigVersion}
		if err := m.child(ctx, r, b, o, child); err != nil {
			return err
		}
		return m.finishKeep(r, o)
	}
	if o.Stage == planned {
		if err := m.journal(ctx, r, o, "keep-preserve"); err != nil {
			return err
		}
	}
	if o.Stage == "keep-preserve" {
		if mode == Download {
			if o.Local != nil {
				from, err := syncfs.ValidateRelative(r.record.Identity, o.Path)
				if err != nil {
					return err
				}
				to, err := syncfs.ValidateRelative(r.record.Identity, keep)
				if err != nil {
					return err
				}
				if _, err = os.Lstat(from); err == nil {
					if err = m.preflight(ctx, r, b, o); err != nil {
						return err
					}
					if err = syncfs.RenameNoReplace(from, to); err != nil {
						return err
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					return err
				} else {
					n, e := m.local(ctx, r, keep)
					if e != nil {
						return e
					}
					if !sameIdentity(n, o.Local) {
						return ErrUnknown
					}
				}
			}
		} else if o.Cloud != nil {
			n, err := b.Get(ctx, o.Cloud.ID)
			if err != nil {
				return err
			}
			if n.ParentID != o.Cloud.ParentID {
				return ErrChanged
			}
			if n.Name != o.From {
				if err = m.preflight(ctx, r, b, o); err != nil {
					return err
				}
				n, err = b.Rename(ctx, n, o.From, o.ID+"-keep")
				if err != nil {
					return err
				}
			}
			n.Path = keep
			n.Hash = o.Cloud.Hash
			m.mu.Lock()
			o.New = new(n)
			m.mu.Unlock()
		}
		m.recordTargetKeep(r, o, keep)
		if err := m.journal(ctx, r, o, "keep-source"); err != nil {
			return err
		}
	}
	if o.Stage == "keep-source" {
		if mode == Download {
			if o.Cloud != nil {
				child := &operation{ID: o.ID + "-source", Action: "download", Direction: "download", Path: o.Path, Cloud: o.Cloud, Stage: "planned", ConfigVersion: o.ConfigVersion}
				if err := m.child(ctx, r, b, o, child); err != nil {
					return err
				}
			}
		} else if o.Local != nil {
			child := &operation{ID: o.ID + "-source", Action: "upload", Direction: "upload", Path: o.Path, Local: o.Local, Stage: "planned", ConfigVersion: o.ConfigVersion}
			if err := m.child(ctx, r, b, o, child); err != nil {
				return err
			}
		}
		if err := m.journal(ctx, r, o, "keep-copy"); err != nil {
			return err
		}
	}
	if o.Stage == "keep-copy" {
		if mode == Bidirectional && o.New != nil {
			cloud := *o.New
			cloud.Path = keep
			child := &operation{ID: o.ID + "-copy", Action: "download", Direction: "download", Path: keep, Cloud: new(cloud), Stage: "planned", ConfigVersion: o.ConfigVersion}
			if err := m.child(ctx, r, b, o, child); err != nil {
				return err
			}
		}
		if err := m.journal(ctx, r, o, "keep-done"); err != nil {
			return err
		}
	}
	if o.Stage == "keep-done" {
		return m.finishKeep(r, o)
	}
	return ErrUnknown
}

// Nested operations are journaled before dispatch and retained within the parent
// so a crash cannot create a second conflict copy with a different identity.
func (m *Manager) child(ctx context.Context, r *runtimePair, b Backend, parent, child *operation) error {
	m.mu.Lock()
	for _, saved := range parent.Children {
		if saved.ID == child.ID {
			m.mu.Unlock()
			if saved.Committed {
				return nil
			}
			return m.execute(ctx, r, b, saved)
		}
	}
	if err := m.dispatchLocked(ctx, r); err != nil {
		m.mu.Unlock()
		return err
	}
	parent.Children = append(parent.Children, child)
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return m.execute(ctx, r, b, child)
}

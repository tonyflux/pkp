package foldersync

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/tonyflux/pkp/internal/syncfs"
)

// The root's ctime and cloud version can change on rename. Its identity and
// content cannot. Check both trees, including untracked or replaced children,
// before moving anything and before publishing a recovered result.
func (m *Manager) renameProof(ctx context.Context, r *runtimePair, b Backend, o *operation, localPath, cloudPath string, result map[string]baseline) (*Node, error) {
	if o.Cloud == nil || o.Local == nil || !same(o.Local, o.Cloud) || o.From == "" || o.From == o.Path {
		return nil, ErrRepair
	}
	if base, ok := r.record.Baseline[o.From]; ok && (!sameIdentity(base.Local, o.Local) || !sameIdentity(base.Cloud, o.Cloud)) {
		return nil, ErrChanged
	}
	parent, err := m.parent(ctx, r, b, cloudPath)
	if err != nil {
		return nil, err
	}
	cloud, err := freshCloud(ctx, b, o.Cloud)
	if err != nil {
		return nil, err
	}
	if !sameIdentity(cloud, o.Cloud) || cloud.ParentID != parent || cloud.Name != path.Base(cloudPath) {
		return nil, ErrChanged
	}
	children, err := b.List(ctx, parent)
	if err != nil {
		return nil, err
	}
	found := false
	for _, child := range children {
		if child.Name == cloud.Name {
			if found || child.ID != cloud.ID || child.ParentID != parent || child.Directory != cloud.Directory || !complete(child) {
				return nil, ErrChanged
			}
			found = true
		}
	}
	if !found {
		return nil, ErrChanged
	}
	if err = m.renameEntry(ctx, r, b, localPath, o.From, o.Path, o.Local, cloud, result); err != nil {
		return nil, err
	}
	if o.Local.Directory {
		for rel := range r.record.Baseline {
			if under(rel, o.From) && rel != o.From {
				if _, ok := result[o.Path+strings.TrimPrefix(rel, o.From)]; !ok {
					return nil, ErrChanged
				}
			}
		}
	}
	return cloud, nil
}

func (m *Manager) renameEntry(ctx context.Context, r *runtimePair, b Backend, localPath, old, dest string, want, cloud *Node, result map[string]baseline) error {
	// An old journal may move an entire directory containing a hidden mirror.
	if cloud.Directory {
		for _, rel := range []string{old, dest} {
			if err := syncfs.CheckSyncPath(r.record.Identity, rel, true, r.record.Pair.CloudID == ""); err != nil {
				return err
			}
		}
	}
	local, err := m.local(ctx, r, localPath)
	if err != nil {
		return err
	}
	if !sameIdentity(local, want) || !same(local, cloud) {
		return ErrChanged
	}
	if local.Directory {
		children, err := b.List(ctx, cloud.ID)
		if err != nil {
			return err
		}
		abs, err := syncfs.ValidateRelative(r.record.Identity, localPath)
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		byName := make(map[string]Node, len(children))
		for _, child := range children {
			if _, duplicate := byName[child.Name]; duplicate {
				return ErrChanged
			}
			byName[child.Name] = child
		}
		for _, entry := range entries {
			name := entry.Name()
			if syncfs.SystemMetadata(name) {
				file, err := syncfs.ValidateRelative(r.record.Identity, path.Join(localPath, name))
				if err != nil {
					return err
				}
				info, err := os.Lstat(file)
				if err != nil || !info.Mode().IsRegular() {
					return ErrChanged
				}
				continue
			}
			rel := path.Join(old, name)
			base := r.record.Baseline[rel]
			child, ok := byName[name]
			if !ok || child.ParentID != cloud.ID || base.Preserved != "" || base.Cloud == nil || child.ID == "" || child.ID != base.Cloud.ID || !complete(child) {
				return ErrChanged
			}
			if !child.Directory {
				child.Hash, err = b.Hash(ctx, child)
				if err != nil {
					return err
				}
			}
			if !same(&child, base.Cloud) {
				return ErrChanged
			}
			if err = m.renameEntry(ctx, r, b, path.Join(localPath, name), rel, path.Join(dest, name), base.Local, &child, result); err != nil {
				return err
			}
			delete(byName, name)
		}
		if len(byName) != 0 {
			return ErrChanged
		}
		current, err := m.local(ctx, r, localPath)
		if err != nil {
			return err
		}
		if !versionSame(current, local) {
			return ErrChanged
		}
	}
	local.Path, cloud.Path = dest, dest
	result[dest] = baseline{Local: local, Cloud: cloud}
	return nil
}

func (m *Manager) executeRename(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	if o.Stage != planned && o.Stage != renameIntent && o.Stage != renameStaged && o.Stage != renameFinalIntent {
		return ErrUnknown
	}
	if o.Local == nil || o.Cloud == nil || o.From == "" || o.From == o.Path {
		return ErrRepair
	}
	if o.Direction == "upload" {
		parent, err := m.parent(ctx, r, b, o.Path)
		if err != nil {
			return err
		}
		n, err := b.Get(ctx, o.Cloud.ID)
		if err != nil {
			return err
		}
		if n.ParentID != parent || n.Name != path.Base(o.Path) {
			// BatchMove keeps the original name until a separate rename. If
			// interrupted between the calls, verify the intermediate location
			// and finish just the rename, never repeat the move.
			from := o.From
			if o.Stage == renameIntent && n.ParentID == parent && parent != o.Cloud.ParentID && n.Name == o.Cloud.Name {
				from = path.Join(path.Dir(o.Path), n.Name)
			}
			fresh, err := m.renameProof(ctx, r, b, o, o.Path, from, map[string]baseline{})
			if err != nil {
				return err
			}
			if from == o.From && !cloudProof(fresh, o.Cloud) {
				return ErrChanged
			}
			if o.Stage == planned {
				if err = m.journal(ctx, r, o, renameIntent); err != nil {
					return err
				}
			}
			if from != o.From {
				if err = m.available(ctx, r, b, parent, path.Base(o.Path), fresh.ID); err != nil {
					return err
				}
				_, err = b.Rename(ctx, *fresh, path.Base(o.Path), o.ID)
			} else {
				_, err = b.Move(ctx, *fresh, parent, path.Base(o.Path), o.ID)
			}
			if err != nil {
				return err
			}
		}
	} else {
		if err := m.renameLocal(ctx, r, b, o); err != nil {
			return err
		}
	}
	return m.journal(ctx, r, o, done)
}

func (m *Manager) renameLocal(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	id := r.record.Identity
	move := func(from, to string) error {
		if _, err := m.renameProof(ctx, r, b, o, from, o.Path, map[string]baseline{}); err != nil {
			return err
		}
		if o.Stage == planned {
			if err := m.journal(ctx, r, o, renameIntent); err != nil {
				return err
			}
			// Root verification may have waited on the network.
			current, err := m.local(ctx, r, from)
			if err != nil {
				return err
			}
			if !sameIdentity(current, o.Local) {
				return ErrChanged
			}
		}
		src, err := syncfs.ValidateRelative(id, from)
		if err != nil {
			return err
		}
		dst, err := syncfs.ValidateRelative(id, to)
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		return syncfs.RenameNoReplace(src, dst)
	}
	from := o.From
	if collisionPath(from, id) == collisionPath(o.Path, id) {
		stage, err := syncfs.EnsureStage(id, r.record.Pair.ID)
		if err != nil {
			return err
		}
		from = ".pkp-sync/" + o.ID + ".rename"
		if o.Stage == planned || o.Stage == renameIntent {
			if _, err = os.Lstat(filepath.Join(stage, o.ID+".rename")); errors.Is(err, os.ErrNotExist) {
				if err = move(o.From, from); err != nil {
					return err
				}
			} else if err != nil {
				return err
			} else if o.Stage == planned {
				return ErrChanged
			}
			if err = m.journal(ctx, r, o, renameStaged); err != nil {
				return err
			}
		}
		if o.Stage == renameStaged {
			if err = m.journal(ctx, r, o, renameFinalIntent); err != nil {
				return err
			}
		}
	} else if o.Stage != planned && o.Stage != renameIntent {
		return ErrUnknown
	}
	src, err := syncfs.ValidateRelative(id, from)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(src); errors.Is(err, os.ErrNotExist) {
		// An interrupted move is only complete if this very object arrived.
		current, err := m.local(ctx, r, o.Path)
		if err != nil {
			return err
		}
		if !sameIdentity(current, o.Local) {
			return ErrUnknown
		}
		return nil
	} else if err != nil {
		return err
	}
	return move(from, o.Path)
}

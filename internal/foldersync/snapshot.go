package foldersync

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/syncfs"
)

func (m *Manager) backend(c Config, owner string) (Backend, error) {
	b, err := m.opts.Backend(c.Account)
	if err != nil {
		return nil, err
	}
	if b == nil || b.AccountID() == "" {
		return nil, ErrAuth
	}
	if owner != "" && b.AccountID() != owner {
		return nil, ErrRepair
	}
	return b, nil
}

func (m *Manager) roots(ctx context.Context, c Config, id syncfs.Identity, owner string, oldRoot *Node) (Backend, Node, error) {
	if err := syncfs.Validate(id); err != nil {
		return nil, Node{}, err
	}
	b, err := m.backend(c, owner)
	if err != nil {
		return nil, Node{}, err
	}
	r, err := b.Root(ctx, c.CloudID)
	if err != nil {
		return nil, Node{}, err
	}
	if !r.Directory || r.ID != c.CloudID {
		return nil, Node{}, ErrRepair
	}
	if oldRoot != nil && (oldRoot.ParentID != r.ParentID || !equalStrings(oldRoot.Ancestors, r.Ancestors)) {
		return nil, Node{}, ErrRepair
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, other := range m.pairs {
		if key == c.ID {
			continue
		}
		o := other.record
		if syncfs.Overlaps(id, o.Identity) {
			return nil, Node{}, i18n.Errorf("本地同步文件夹与现有任务重叠：%s", o.Pair.Name+" · "+o.Pair.LocalPath)
		}
		if c.Account == o.Pair.Account && cloudOverlap(r, o.Root) {
			return nil, Node{}, i18n.Errorf("云端同步文件夹与现有任务重叠：%s", o.Pair.Name+" · "+o.Pair.CloudPath)
		}
	}
	return b, r, nil
}
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func cloudOverlap(a, b Node) bool {
	if a.ID == b.ID {
		return true
	}
	for _, x := range a.Ancestors {
		if x == b.ID {
			return true
		}
	}
	for _, x := range b.Ancestors {
		if x == a.ID {
			return true
		}
	}
	return false
}

func localCache(s *snapshot) map[string]syncfs.Entry {
	if s == nil {
		return nil
	}
	out := make(map[string]syncfs.Entry, len(s.Local))
	for p, n := range s.Local {
		out[p] = syncfs.Entry{Path: p, Name: n.Name, Directory: n.Directory, Size: n.Size, ModTime: n.Modified, FileID: n.ID, Hash: n.Hash, Version: n.Version}
	}
	return out
}
func localNodes(entries []syncfs.Entry) map[string]Node {
	out := make(map[string]Node, len(entries))
	for _, e := range entries {
		out[e.Path] = Node{Path: e.Path, Name: e.Name, ID: e.FileID, Hash: e.Hash, Modified: e.ModTime, Version: e.Version, Directory: e.Directory, Size: e.Size}
	}
	return out
}

func (m *Manager) collect(ctx context.Context, c Config, id syncfs.Identity, owner string, oldRoot *Node, previous *snapshot) (*snapshot, Backend, error) {
	b, root, err := m.roots(ctx, c, id, owner, oldRoot)
	if err != nil {
		return nil, nil, err
	}
	var mirrors privatePaths
	if previous != nil {
		mirrors = previous.private
		if mirrors == nil {
			mirrors = privateRoots(previous.Skipped, id)
		}
	}
	entries, skipped, err := syncfs.Scan(ctx, id, localCache(previous), c.CloudID == "", mirrors)
	if err != nil {
		return nil, nil, err
	}
	if _, err := os.Lstat(filepath.Join(id.Path, ".pkp-sync")); err == nil {
		if _, err = syncfs.EnsureStage(id, c.ID); err != nil {
			return nil, nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	s := &snapshot{ID: uid(), Root: root, Local: localNodes(entries), Cloud: map[string]Node{}, Skipped: skipped, At: stamp()}
	s.private = privateRoots(skipped, id)
	// Retain a known mirror even while absent on both sides. Ordinary skips
	// and staging directories are rediscovered from the current trees only.
	if len(mirrors) != 0 {
		for _, sk := range previous.Skipped {
			if sk.Private && credentialName(path.Base(sk.Path), id) {
				s.skipPrivate(sk.Path, ErrPrivate.Error(), id)
			}
		}
	}
	// Retain only the proof of each page set, not a second copy of the tree.
	listings := map[string]string{}
	reservedIDs, reservedNames := m.reservations(c.ID)
	var walk func(string, string) error
	walk = func(parent, rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, seen := listings[parent]; seen {
			return ErrRepair
		}
		children, err := b.List(ctx, parent)
		if err != nil {
			return err
		}
		listings[parent] = listingProof(children)
		if credentialName(path.Base(rel), id) || rel == "" && credentialName(filepath.Base(id.Path), id) {
			for _, n := range children {
				if !n.Directory && syncfs.IsCredentialFile(syncfs.CollisionKey(n.Name, id)) {
					if rel == "" {
						return ErrPrivate
					}
					delete(s.Cloud, rel)
					s.skipPrivate(rel, ErrPrivate.Error(), id)
					return nil
				}
			}
		}
		for _, n := range children {
			if n.ParentID != parent || n.Name == "" || strings.ContainsAny(n.Name, "/\\") || n.Name == "." || n.Name == ".." || n.ID == "" {
				return ErrRepair
			}
			n.Path = path.Join(rel, n.Name)
			// Reserve the name without ever listing the credentials. A regular
			// local file is not private, but cannot replace the folder either.
			if n.Directory && parent == "" && credentialName(n.Name, id) {
				for p, local := range s.Local {
					if !local.Directory && !strings.Contains(p, "/") && credentialName(p, id) {
						s.Issues = append(s.Issues, Issue{ID: digest([]string{p, local.ID, n.ID})[:24], Path: p, Kind: "name", Reason: i18n.T("同一路径同时存在文件和文件夹"), Local: new(local), Cloud: new(n)})
					}
				}
				s.skipPrivate(n.Path, ErrPrivate.Error(), id)
				continue
			}
			if len(s.private) != 0 && strings.HasPrefix(n.Name, ".") && s.private[syncfs.CollisionKey(n.Path, id)] {
				continue
			}
			if n.Directory && strings.HasPrefix(n.Name, ".") && syncfs.IsStageDir(syncfs.CollisionKey(n.Name, id)) {
				s.skipPrivate(n.Path, i18n.T("临时文件或系统文件"), id)
				continue
			}
			if old, exists := s.Cloud[n.Path]; exists && old.ID != n.ID {
				s.Issues = append(s.Issues, Issue{ID: digest([]string{n.Path, old.ID, n.ID})[:24], Path: n.Path, Kind: "name", Reason: i18n.F("云端存在重名项目，无法一一对应：%s", n.Path), Cloud: new(n)})
				continue
			}
			if reservedIDs[n.ID] || reservedNames[n.Name] {
				continue
			}
			if !n.Directory && complete(n) {
				if previous != nil {
					old := previous.Cloud[n.Path]
					if old.ID == n.ID && n.Version != "" && old.Version == n.Version {
						n.Hash = old.Hash
					}
				}
				if n.Hash == "" {
					n.Hash, err = b.Hash(ctx, n)
					if err != nil {
						return err
					}
					if len(n.Hash) != 64 {
						return ErrRepair
					}
				}
			}
			s.Cloud[n.Path] = n
			if n.Directory {
				if err = walk(n.ID, n.Path); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err = walk(c.CloudID, ""); err != nil {
		return nil, nil, err
	}
	// Closing every listing rejects changes during pagination, not only root changes.
	for parent, before := range listings {
		after, e := b.List(ctx, parent)
		if e != nil {
			return nil, nil, e
		}
		if before != listingProof(after) {
			return nil, nil, ErrChanged
		}
	}
	after, afterSkipped, err := syncfs.Scan(ctx, id, localCache(s), c.CloudID == "", mirrors)
	if err != nil {
		return nil, nil, err
	}
	// Scan sorts by relative path. Compare all fields, including file IDs
	// and versions, without rebuilding and serializing two Node maps.
	if !slices.Equal(after, entries) || !slices.Equal(afterSkipped, skipped) {
		return nil, nil, ErrChanged
	}
	_, fresh, err := m.roots(ctx, c, id, owner, oldRoot)
	if err != nil {
		return nil, nil, err
	}
	if root.ParentID != fresh.ParentID || !equalStrings(root.Ancestors, fresh.Ancestors) {
		return nil, nil, ErrRepair
	}
	s.prunePrivate(id)
	s.Root = fresh
	s.Complete = true
	return s, b, nil
}
func complete(n Node) bool {
	return n.Phase == "" || n.Phase == "PHASE_TYPE_COMPLETE" || n.Phase == "COMPLETE"
}
func listingProof(nodes []Node) string {
	copyNodes := append([]Node(nil), nodes...)
	for i := range copyNodes {
		copyNodes[i].Hash = ""
		copyNodes[i].Path = ""
	}
	sort.Slice(copyNodes, func(i, j int) bool { return copyNodes[i].ID < copyNodes[j].ID })
	return treeDigest(copyNodes)
}

// The pair's runMu excludes changes to pending operations during collect.
func (m *Manager) reservations(pair string) (ids, names map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.pairs[pair]
	if r == nil || len(r.record.Operations) == 0 {
		return nil, nil
	}
	ids, names = map[string]bool{}, map[string]bool{}
	for _, o := range r.record.Operations {
		if o.Temp != "" {
			names[o.Temp] = true
		}
		if o.New != nil {
			ids[o.New.ID] = true
		}
		if o.FileID != "" {
			ids[o.FileID] = true
		}
	}
	return ids, names
}
func classify(err error) string {
	switch {
	case errors.Is(err, ErrAuth):
		return "auth"
	case errors.Is(err, ErrOffline):
		return "offline"
	case errors.Is(err, ErrPermission), errors.Is(err, syncfs.ErrPermission), errors.Is(err, ErrPrivate):
		return "permission"
	case errors.Is(err, ErrUnknown):
		return "unknown"
	case errors.Is(err, ErrRepair), errors.Is(err, syncfs.ErrRootChanged):
		return "repair"
	case errors.Is(err, syncfs.ErrUnavailable):
		return "disk"
	default:
		return "failed"
	}
}

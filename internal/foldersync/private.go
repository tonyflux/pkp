package foldersync

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"strings"

	"github.com/tonyflux/pkp/internal/syncfs"
)

// True entries are excluded trees. False entries are their ancestors: ordinary
// siblings still sync, but a rename or trash must not carry the tree with it.
type privatePaths map[string]bool

func (roots *privatePaths) add(rel string, id syncfs.Identity) {
	if *roots == nil {
		*roots = make(privatePaths)
	}
	key := syncfs.CollisionKey(rel, id)
	(*roots)[key] = true
	for dir := path.Dir(key); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if _, ok := (*roots)[dir]; ok {
			break
		}
		(*roots)[dir] = false
	}
}

func privateRoots(skipped []syncfs.Skipped, id syncfs.Identity) privatePaths {
	var roots privatePaths
	for _, sk := range skipped {
		if sk.Private {
			roots.add(sk.Path, id)
		}
	}
	return roots
}

func (roots privatePaths) blocks(rel string, id syncfs.Identity, tree bool) bool {
	if len(roots) == 0 {
		return false
	}
	if roots["."] {
		return true
	}
	if !tree && !strings.HasPrefix(rel, ".") && !strings.Contains(rel, "/.") {
		return false
	}
	p := syncfs.CollisionKey(rel, id)
	if _, ok := roots[p]; tree && ok {
		return true
	}
	for ; p != "." && p != "/"; p = path.Dir(p) {
		if roots[p] {
			return true
		}
	}
	return false
}

func (s *snapshot) skipPrivate(rel, reason string, id syncfs.Identity) {
	if s.private.blocks(rel, id, false) {
		return
	}
	s.private.add(rel, id)
	s.Skipped = append(s.Skipped, syncfs.Skipped{Path: rel, Reason: reason, Private: true})
}

// The cloud can reveal a mirror after the local scan. Keep its contents out
// of subtree comparisons, conflict restores and approval fingerprints alike.
func (s *snapshot) prunePrivate(id syncfs.Identity) {
	if len(s.private) == 0 {
		return
	}
	for _, nodes := range []map[string]Node{s.Local, s.Cloud} {
		for rel := range nodes {
			if s.private.blocks(rel, id, false) {
				delete(nodes, rel)
			}
		}
	}
	kept := s.Skipped[:0]
	for _, sk := range s.Skipped {
		rel := sk.Path
		if sk.Private {
			rel = path.Dir(rel)
		}
		if !s.private.blocks(rel, id, false) {
			kept = append(kept, sk)
		}
	}
	if len(kept) != len(s.Skipped) {
		s.Skipped = kept
		s.private = privateRoots(kept, id)
	}
}

// Recover exclusions from the verified generation before replay. A marker
// might have disappeared while a sibling or its staged copy is still pending.
func (v *pairRecord) excludeLegacyMirrors(s *snapshot, base map[string]baseline) {
	id := v.Identity
	s.private = privateRoots(s.Skipped, id)
	selectedMirror := credentialName(filepath.Base(id.Path), id)
	remember := func(rel string, directory bool) {
		if !selectedMirror && !strings.HasPrefix(rel, ".") && !strings.Contains(rel, "/.") {
			return
		}
		first, _, nested := strings.Cut(rel, "/")
		var dir string
		switch {
		case v.Pair.CloudID == "" && (nested || directory) && credentialName(first, id):
			dir = first
		case directory:
			if !syncfs.IsStageDir(syncfs.CollisionKey(path.Base(rel), id)) {
				return
			}
			dir = rel
		default:
			dir = path.Dir(rel)
			if !(dir == "." && selectedMirror || credentialName(path.Base(dir), id)) ||
				!syncfs.IsCredentialFile(syncfs.CollisionKey(path.Base(rel), id)) {
				return
			}
		}
		s.skipPrivate(dir, ErrPrivate.Error(), id)
	}
	for rel, entry := range base {
		remember(rel, entry.Local != nil && entry.Local.Directory || entry.Cloud != nil && entry.Cloud.Directory)
	}
	for rel, n := range s.Local {
		remember(rel, n.Directory)
	}
	for rel, n := range s.Cloud {
		remember(rel, n.Directory)
	}
	var pending func([]*operation)
	pending = func(ops []*operation) {
		for _, o := range ops {
			remember(o.Path, o.directory())
			if o.Action == "rename" {
				remember(o.From, o.directory())
			}
			pending(o.Children)
		}
	}
	pending(v.Operations)
}

func privateError(err error) bool {
	return errors.Is(err, ErrPrivate) || errors.Is(err, syncfs.ErrStageOccupied)
}

func (v *pairRecord) privateOperation(o *operation) bool {
	return privateError(v.checkOperation(o))
}

func (o *operation) directory() bool {
	return o.Action == "mkdir" || o.Local != nil && o.Local.Directory || o.Cloud != nil && o.Cloud.Directory
}

func (v *pairRecord) checkOperation(o *operation) error {
	check := func(rel string) error {
		tree := o.directory() && (o.Action == "trash" || o.Action == "rename")
		if v.Snapshot != nil && v.Snapshot.private.blocks(rel, v.Identity, tree) {
			return ErrPrivate
		}
		return syncfs.CheckSyncPath(v.Identity, rel, o.directory(), v.Pair.CloudID == "")
	}
	if err := check(o.Path); err != nil {
		return err
	}
	switch o.Action {
	case "rename":
		return check(o.From)
	case "keep-both":
		if o.From != "" {
			return check(path.Join(path.Dir(o.Path), o.From))
		}
	}
	return nil
}

func credentialName(name string, id syncfs.Identity) bool {
	return strings.HasPrefix(name, ".") && syncfs.IsCredentialDir(syncfs.CollisionKey(name, id))
}

// A pre-upgrade journal may have treated the filtered cloud folder as absent.
// Recheck only root-file operations that can collide with that folder.
func checkOccupant(ctx context.Context, r *runtimePair, b Backend, o *operation) error {
	id := r.record.Identity
	if r.record.Pair.CloudID != "" || !credentialName(o.Path, id) && (o.Action != "rename" || !credentialName(o.From, id)) {
		return nil
	}
	children, err := b.List(ctx, "")
	if err != nil {
		return err
	}
	for _, n := range children {
		if n.Directory && credentialName(n.Name, id) {
			if o.started() {
				return ErrPrivate
			}
			return ErrChanged
		}
	}
	return nil
}

package foldersync

import (
	"iter"
	"maps"
	"path"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/syncfs"
)

type plan struct {
	preview     Preview
	operations  []*operation
	observed    map[string]baseline
	issues      []Issue
	fingerprint string
}

func nodeAt(nodes map[string]Node, p string) *Node {
	n, ok := nodes[p]
	if !ok {
		return nil
	}
	return new(n)
}
func same(a, b *Node) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.Directory != b.Directory {
		return false
	}
	if a.Directory {
		return true
	}
	return a.Hash != "" && b.Hash != "" && a.Size == b.Size && a.Hash == b.Hash
}
func sameIdentity(a, b *Node) bool {
	return a != nil && b != nil && a.ID != "" && a.ID == b.ID && same(a, b)
}

func versionSame(a, b *Node) bool {
	if !same(a, b) {
		return false
	}
	if a == nil {
		return true
	}
	return a.ID == b.ID && a.Modified == b.Modified && a.Version == b.Version
}
func under(p, parent string) bool { return p == parent || strings.HasPrefix(p, parent+"/") }

// One sorted union keeps the order of previews, conflicts and moves stable.
// Test the root separately: "a.txt" sorts between "a" and "a/b".
type planPaths []string

func orderedKeys(a, b map[string]Node, base map[string]baseline) planPaths {
	out := make(planPaths, 0, max(len(a), len(b), len(base)))
	for p := range a {
		out = append(out, p)
	}
	for p := range b {
		if _, ok := a[p]; !ok {
			out = append(out, p)
		}
	}
	for p := range base {
		if _, ok := a[p]; ok {
			continue
		}
		if _, ok := b[p]; !ok {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (paths planPaths) tree(root string) iter.Seq[string] {
	return func(yield func(string) bool) {
		if !yield(root) {
			return
		}
		prefix := root + "/"
		for _, rel := range paths[sort.SearchStrings(paths, prefix):] {
			if !strings.HasPrefix(rel, prefix) || !yield(rel) {
				return
			}
		}
	}
}

type pathSet map[string]bool

func (set pathSet) covers(rel string) bool {
	if len(set) == 0 {
		return false
	}
	for !set[rel] {
		slash := strings.LastIndexByte(rel, '/')
		if slash < 0 {
			return false
		}
		rel = rel[:slash]
	}
	return true
}

// Build an identity index only if a tracked path disappeared. A duplicate
// (e.g. a hard link) is ambiguous, even if its content matches.
type renameIndex map[string]string

func (idx *renameIndex) find(nodes map[string]Node, id string) string {
	if *idx == nil {
		paths := make(renameIndex, len(nodes))
		for rel, n := range nodes {
			if _, exists := paths[n.ID]; exists {
				rel = ""
			}
			paths[n.ID] = rel
		}
		*idx = paths
	}
	return (*idx)[id]
}

func makePlan(c Config, id syncfs.Identity, s *snapshot, base map[string]baseline) *plan {
	p := &plan{preview: Preview{Config: c, Changes: []Change{}}, observed: make(map[string]baseline, min(len(s.Local), len(s.Cloud))), issues: []Issue{}}
	private := s.private
	if len(private) != 0 && len(base) != 0 {
		// A newly excluded tree must not participate even in rename matching
		// or the denominator for the mass-deletion guard.
		for rel := range base {
			if private.blocks(rel, id, false) {
				if len(p.observed) == 0 {
					base = maps.Clone(base)
				}
				delete(base, rel)
				p.observed[rel] = baseline{}
			}
		}
	}
	paths := orderedKeys(s.Local, s.Cloud, base)
	for _, b := range base {
		if (b.Local != nil && !b.Local.Directory) || (b.Cloud != nil && !b.Cloud.Directory) {
			p.preview.Tracked++
		}
	}
	blocked := pathSet{}
	keys := make(map[string]string, max(len(s.Local), len(s.Cloud)))
	issue := func(rel, kind, reason string, l, r *Node) {
		i := Issue{ID: digest([]string{rel, kind, nodeProof(l), nodeProof(r)})[:24], Path: rel, Kind: kind, Reason: reason, Local: l, Cloud: r}
		if kind == "conflict" || kind == "target-edited" {
			// Conflicts are planned after the full name collision pass.
			i.KeepName = keepName(rel, i.ID, keys, id)
		}
		p.issues = append(p.issues, i)
		blocked[rel] = true
		p.preview.Changes = append(p.preview.Changes, Change{ID: i.ID, Path: rel, Action: map[bool]string{true: "conflict", false: "blocked"}[kind == "conflict" || kind == "target-edited"], Reason: reason, KeepName: i.KeepName})
		if kind == "conflict" || kind == "target-edited" {
			p.preview.Conflicts++
		} else {
			p.preview.Blocked = true
		}
	}
	for _, i := range s.Issues {
		// Keep the root file/folder occupancy conflict, not duplicate names
		// from inside an excluded mirror on a colliding cloud path.
		if i.Local == nil && private.blocks(i.Path, id, false) {
			continue
		}
		p.issues = append(p.issues, i)
		blocked[i.Path] = true
		p.preview.Blocked = true
		p.preview.Changes = append(p.preview.Changes, Change{ID: i.ID, Path: i.Path, Action: "blocked", Reason: i.Reason})
	}
	// Collision checks use actual destination volume semantics without rewriting names.
	for _, rel := range paths {
		l, r := nodeAt(s.Local, rel), nodeAt(s.Cloud, rel)
		if l == nil && r == nil || private.blocks(rel, id, false) {
			continue
		}
		for _, n := range []*Node{l, r} {
			if n == nil {
				continue
			}
			if err := syncfs.NameError(n.Name, runtime.GOOS); err != nil {
				issue(rel, "name", err.Error(), nodeAt(s.Local, rel), nodeAt(s.Cloud, rel))
				break
			}
			if n.Phase != "" && n.Phase != "PHASE_TYPE_COMPLETE" && n.Phase != "COMPLETE" {
				issue(rel, "blocked", i18n.T("云端文件尚未处理完成，暂不同步"), nodeAt(s.Local, rel), nodeAt(s.Cloud, rel))
				break
			}
		}
		key := collisionPath(rel, id)
		if old, ok := keys[key]; ok && old != rel {
			if !caseRenameProof(old, rel, s, base) && !caseRenameProof(rel, old, s, base) {
				issue(old, "name", i18n.T("目标磁盘不区分大小写或字符编码重名，有文件名冲突"), nodeAt(s.Local, old), nodeAt(s.Cloud, old))
				issue(rel, "name", i18n.T("目标磁盘不区分大小写或字符编码重名，有文件名冲突"), nodeAt(s.Local, rel), nodeAt(s.Cloud, rel))
			}
		} else {
			keys[key] = rel
		}
	}
	var metadata map[string]bool
	for _, sk := range s.Skipped {
		if sk.Private && blocked[sk.Path] {
			continue
		}
		if sk.Reason == syncfs.ErrCollision.Error() || syncfs.NameError(path.Base(sk.Path), runtime.GOOS) != nil {
			issue(sk.Path, "name", sk.Reason, nodeAt(s.Local, sk.Path), nodeAt(s.Cloud, sk.Path))
		} else {
			p.preview.Changes = append(p.preview.Changes, Change{Path: sk.Path, Action: "skip", Reason: sk.Reason})
			p.preview.Skipped++
		}
		if sk.Private {
			continue
		}
		if sk.Metadata && !blocked[sk.Path] {
			if metadata == nil {
				metadata = make(map[string]bool)
			}
			metadata[sk.Path] = true
		}
		blocked[sk.Path] = true
	}
	add := func(rel, action, direction, from string, l, r *Node) {
		o := &operation{ID: digest([]string{c.ID, rel, action, direction, from, nodeProof(l), nodeProof(r)})[:32], Action: action, Direction: direction, Path: rel, From: from, Local: l, Cloud: r, Stage: "planned"}
		p.operations = append(p.operations, o)
		ch := Change{ID: o.ID, Path: rel, Action: action, Direction: direction}
		if l != nil {
			ch.Directory = l.Directory
		} else if r != nil {
			ch.Directory = r.Directory
		}
		if action == "upload" && l != nil {
			ch.Size = l.Size
		} else if action == "download" && r != nil {
			ch.Size = r.Size
		}
		p.preview.Changes = append(p.preview.Changes, ch)
	}
	handled := pathSet{}
	var localIDs, cloudIDs renameIndex
	// Identity alone is only a hint: require a unique identity AND unchanged content/subtree.
	for _, old := range paths {
		b, tracked := base[old]
		if !tracked || handled.covers(old) {
			continue
		}
		for _, direction := range []string{"upload", "download"} {
			if c.Mode == Backup && direction == "download" || c.Mode == Download && direction == "upload" {
				continue
			}
			before, current, other := b.Local, s.Local, s.Cloud
			target, ids := b.Cloud, &localIDs
			if direction == "download" {
				before, current, other, target, ids = b.Cloud, s.Cloud, s.Local, b.Local, &cloudIDs
			}
			if _, present := current[old]; before == nil || present || before.ID == "" {
				continue
			}
			found := ids.find(current, before.ID)
			if found == "" || handled.covers(found) || !same(before, nodeAt(current, found)) || nodeAt(other, found) != nil ||
				private.blocks(found, id, before.Directory) || private.blocks(old, id, before.Directory) {
				continue
			}
			if !sameIdentity(target, nodeAt(other, old)) || before.Directory && !paths.renameTreeProof(old, found, s, base, direction) {
				// A replacement is neither the target of this move nor a copy
				// that can safely be deleted as a fallback.
				if nodeAt(other, old) != nil {
					issue(old, "conflict", i18n.T("两端均有变化，或删除与编辑冲突"), nodeAt(s.Local, old), nodeAt(s.Cloud, old))
					blocked[found] = true
				}
				continue
			}
			l, r := nodeAt(s.Local, found), nodeAt(s.Cloud, old)
			if direction == "download" {
				l, r = nodeAt(s.Local, old), nodeAt(s.Cloud, found)
			}
			add(found, "rename", direction, old, l, r)
			handled[old], handled[found] = true, true
			break
		}
	}
	for _, rel := range paths {
		if handled.covers(rel) || blocked.covers(rel) || private.blocks(rel, id, false) {
			continue
		}
		l, r := nodeAt(s.Local, rel), nodeAt(s.Cloud, rel)
		b, tracked := base[rel]
		if l != nil && r != nil && l.Directory != r.Directory {
			issue(rel, "name", i18n.T("同一路径同时存在文件和文件夹"), l, r)
			continue
		}
		if tracked && l == nil && r != nil && r.Directory && paths.subtreeChanged(rel, s.Cloud, base, "cloud") || tracked && r == nil && l != nil && l.Directory && paths.subtreeChanged(rel, s.Local, base, "local") {
			issue(rel, "conflict", i18n.T("两端均有变化，或删除与编辑冲突"), l, r)
			continue
		}
		if same(l, r) {
			if l != nil {
				p.observed[rel] = baseline{Local: l, Cloud: r}
			} else if tracked {
				p.observed[rel] = baseline{}
			}
			continue
		}
		if !tracked {
			if l != nil && r != nil {
				issue(rel, "conflict", i18n.T("两端内容不同，保留双方后才能继续"), l, r)
				continue
			}
			if l != nil && c.Mode != Download {
				a := "upload"
				if l.Directory {
					a = "mkdir"
				}
				add(rel, a, "upload", "", l, r)
			} else if r != nil && c.Mode != Backup {
				a := "download"
				if r.Directory {
					a = "mkdir"
				}
				add(rel, a, "download", "", l, r)
			} else {
				p.preview.Changes = append(p.preview.Changes, Change{Path: rel, Action: "keep", Reason: i18n.T("保留仅存在于目标端的文件")})
			}
			continue
		}
		if b.Preserved != "" {
			if b.Preserved == "local" && l == nil || b.Preserved == "cloud" && r == nil {
				changed := b.Preserved == "local" && !same(r, b.Cloud) || b.Preserved == "cloud" && !same(l, b.Local)
				if changed {
					issue(rel, "conflict", i18n.T("本地已删除但另一端随后有修改，请确认保留版本"), l, r)
				} else {
					p.observed[rel] = baseline{Local: b.Local, Cloud: b.Cloud, Preserved: b.Preserved}
				}
				continue
			}
			// A restored/new entry is a new event; never reuse old deletion approval.
			if l != nil && r != nil {
				issue(rel, "conflict", i18n.T("已删除的文件重新出现，请先核对两端内容"), l, r)
				continue
			}
		}
		lc, rc := !same(l, b.Local), !same(r, b.Cloud)
		if c.Mode == Backup {
			rc = !versionSame(r, b.Cloud)
		}
		if c.Mode == Download {
			lc = !versionSame(l, b.Local)
		}
		if c.Mode == Backup && !lc || c.Mode == Download && !rc {
			issue(rel, "target-edited", i18n.T("目标文件已被修改，保留目标端版本，不覆盖源端"), l, r)
			continue
		}
		if lc && rc {
			issue(rel, "conflict", i18n.T("两端均有变化，或删除与编辑冲突"), l, r)
			continue
		}
		direction := "upload"
		source, target := l, r
		if rc {
			direction = "download"
			source, target = r, l
		}
		if c.Mode == Backup && direction != "upload" || c.Mode == Download && direction != "download" {
			continue
		}
		if source == nil {
			if target == nil {
				p.observed[rel] = baseline{}
				continue
			}
			if c.Deletes[c.Mode] {
				add(rel, "trash", direction, "", l, r)
			} else {
				preserved := "local"
				if direction == "download" {
					preserved = "cloud"
				}
				p.observed[rel] = baseline{Local: b.Local, Cloud: b.Cloud, Preserved: preserved}
				p.preview.Changes = append(p.preview.Changes, Change{Path: rel, Action: "keep", Direction: direction, Reason: i18n.T("已记住这次删除并保留了另一端，不会自动恢复源端")})
			}
		} else if target == nil || !source.Directory {
			a := direction
			if source.Directory {
				a = "mkdir"
			}
			add(rel, a, direction, "", l, r)
		}
	}
	// A blocked child must not be removed by a parent's directory operation.
	var parents map[string]bool
	kept := p.operations[:0]
	rejected := map[string]bool{}
	for _, o := range p.operations {
		if parents == nil && len(blocked) != 0 && (o.Action == "trash" || o.Action == "rename") {
			parents = blocked.parents(metadata)
		}
		if blocked.rejects(o, parents) || o.Action == "trash" && o.directory() && private.blocks(o.Path, id, true) {
			rejected[o.ID] = true
			continue
		}
		kept = append(kept, o)
	}
	clear(p.operations[len(kept):])
	p.operations = kept
	changes := p.preview.Changes[:0]
	for _, ch := range p.preview.Changes {
		if rejected[ch.ID] {
			continue
		}
		switch ch.Action {
		case "upload":
			p.preview.Uploads++
		case "download":
			p.preview.Downloads++
		case "mkdir":
			p.preview.Directories++
		}
		p.preview.Bytes += ch.Size
		changes = append(changes, ch)
	}
	clear(p.preview.Changes[len(changes):])
	p.preview.Changes = changes
	sort.SliceStable(p.operations, func(i, j int) bool {
		a, b := p.operations[i], p.operations[j]
		rank := func(o *operation) int {
			if o.Action == "mkdir" {
				return 0
			}
			if o.Action == "rename" {
				return 1
			}
			if o.Action == "trash" {
				return 3
			}
			return 2
		}
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		if a.Action == "trash" {
			return strings.Count(a.Path, "/") > strings.Count(b.Path, "/")
		}
		return strings.Count(a.Path, "/") < strings.Count(b.Path, "/")
	})
	files, dirs, rootEmpty := deletionCounts(p.operations, base)
	p.preview.Deletes, p.preview.DeleteDirectories = files, dirs
	if deleteGuard(files, p.preview.Tracked, rootEmpty) {
		p.preview.Blocked = true
		p.preview.Error = i18n.T("本次删除数量较多，已触发防误删保护，请确认后继续")
	}
	p.fingerprint = treeDigest(struct {
		Config       Config
		Local, Cloud map[string]Node
		Base         map[string]baseline
		Issues       []Issue
		Private      privatePaths
	}{c, s.Local, s.Cloud, base, p.issues, private})
	p.preview.ID = p.fingerprint[:32]
	return p
}

// All blocked children veto trash. Only regular local metadata can travel
// with a rename, so record whether a parent has any other blocked child.
func (blocked pathSet) parents(metadata map[string]bool) map[string]bool {
	parents := make(map[string]bool)
	for rel := range blocked {
		other := !metadata[rel]
		for {
			slash := strings.LastIndexByte(rel, '/')
			if slash < 0 {
				break
			}
			rel = rel[:slash]
			if parents[rel] {
				break
			}
			parents[rel] = other
		}
	}
	return parents
}

func (blocked pathSet) rejects(o *operation, parents map[string]bool) bool {
	if blocked.covers(o.Path) {
		return true
	}
	switch o.Action {
	case "trash":
		_, hasBlockedChild := parents[o.Path]
		return hasBlockedChild
	case "rename":
		return blocked.covers(o.From) || parents[o.From] || parents[o.Path]
	}
	return false
}

// A folder and its children may all have trash operations. Count each path
// once, but check for an emptied root independently on each side.
func deletionCounts(ops []*operation, base map[string]baseline) (files, dirs int, rootEmpty bool) {
	local, cloud := pathSet{}, pathSet{}
	for _, o := range ops {
		if o.Action == "trash" {
			if o.Direction == "download" {
				local[o.Path] = true
			} else {
				cloud[o.Path] = true
			}
		}
	}
	if len(local)+len(cloud) == 0 {
		return 0, 0, false
	}
	var localTotal, cloudTotal, localGone, cloudGone int
	for rel, b := range base {
		l, r := b.Local, b.Cloud
		if l != nil {
			localTotal++
			if local.covers(rel) {
				localGone++
			} else {
				l = nil
			}
		}
		if r != nil {
			cloudTotal++
			if cloud.covers(rel) {
				cloudGone++
			} else {
				r = nil
			}
		}
		if l != nil && !l.Directory || r != nil && !r.Directory {
			files++
		}
		if l != nil && l.Directory || r != nil && r.Directory {
			dirs++
		}
	}
	return files, dirs, localTotal > 0 && localTotal == localGone || cloudTotal > 0 && cloudTotal == cloudGone
}

func deleteGuard(d, n int, rootEmpty bool) bool {
	return rootEmpty || d >= 100 || d >= 20 && n > 0 && d*5 >= n
}
func nodeProof(n *Node) string {
	if n == nil {
		return "absent"
	}
	return digest(n)
}
func collisionPath(rel string, id syncfs.Identity) string {
	parts := strings.Split(rel, "/")
	for i := range parts {
		parts[i] = syncfs.CollisionKey(parts[i], id)
	}
	return strings.Join(parts, "/")
}
func keepName(rel, id string, keys map[string]string, root syncfs.Identity) string {
	ext := path.Ext(rel)
	stem := strings.TrimSuffix(path.Base(rel), ext)
	if len([]rune(stem)) > 100 {
		stem = string([]rune(stem)[:100])
	}
	if len([]rune(ext)) > 40 {
		ext = ""
	}
	for n := 0; ; n++ {
		suffix := ""
		if n > 0 {
			suffix = "-" + strconv.Itoa(n)
		}
		name := stem + " (PKP conflict " + id[:10] + suffix + ")" + ext
		candidate := path.Join(path.Dir(rel), name)
		if _, taken := keys[collisionPath(candidate, root)]; !taken && syncfs.NameError(name, runtime.GOOS) == nil {
			return name
		}
	}
}
func (paths planPaths) renameTreeProof(old, moved string, s *snapshot, base map[string]baseline, direction string) bool {
	local, cloud := moved, old
	if direction == "download" {
		local, cloud = old, moved
	}
	count := 0
	for rel := range paths.tree(old) {
		b, ok := base[rel]
		if !ok {
			continue
		}
		suffix := strings.TrimPrefix(rel, old)
		if b.Preserved != "" || !sameIdentity(b.Local, nodeAt(s.Local, local+suffix)) || !sameIdentity(b.Cloud, nodeAt(s.Cloud, cloud+suffix)) {
			return false
		}
		count++
	}
	for rel := range paths.tree(local) {
		if _, ok := s.Local[rel]; ok {
			count--
		}
	}
	if count != 0 {
		return false
	}
	for rel := range paths.tree(cloud) {
		if _, ok := s.Cloud[rel]; ok && base[old+strings.TrimPrefix(rel, cloud)].Cloud == nil {
			return false
		}
	}
	return true
}

func caseRenameProof(old, newPath string, s *snapshot, base map[string]baseline) bool {
	b, ok := base[old]
	if !ok {
		return false
	}
	if b.Local != nil && b.Cloud != nil && nodeAt(s.Local, old) == nil && nodeAt(s.Cloud, newPath) == nil {
		n := nodeAt(s.Local, newPath)
		if sameIdentity(n, b.Local) && sameIdentity(nodeAt(s.Cloud, old), b.Cloud) {
			return true
		}
	}
	if b.Local != nil && b.Cloud != nil && nodeAt(s.Cloud, old) == nil && nodeAt(s.Local, newPath) == nil {
		n := nodeAt(s.Cloud, newPath)
		if sameIdentity(n, b.Cloud) && sameIdentity(nodeAt(s.Local, old), b.Local) {
			return true
		}
	}
	return false
}

func (paths planPaths) subtreeChanged(root string, current map[string]Node, base map[string]baseline, side string) bool {
	for rel := range paths.tree(root) {
		b := base[rel]
		before := b.Cloud
		if side == "local" {
			before = b.Local
		}
		if !same(nodeAt(current, rel), before) {
			return true
		}
	}
	return false
}

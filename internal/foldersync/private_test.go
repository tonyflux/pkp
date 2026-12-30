package foldersync

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tonyflux/pkp/internal/syncfs"
)

func TestCredentialMirrorSurvivesRebindAndReselection(t *testing.T) {
	m, cloud, parent := newTestManager(t)
	root := filepath.Join(parent, "old")
	mirror := filepath.Join(root, ".pkp")
	inside := filepath.Join(mirror, "other")
	if err := os.MkdirAll(inside, 0700); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, mirror, "login.json", "credential")
	writeSyncFile(t, inside, "notes", "also private")
	c := previewConfig(root)
	c.CloudID = ""
	pair := pairFromPreview(t, m, c)
	c = pair.Config
	c.CloudID = "backup"
	m.ctx = nil // Start must not launch the background loop during the edit.
	pair = pairFromPreview(t, m, c)
	m.reconcile(m.pairs[pair.ID])
	if cloud.writes != 0 || m.List()[0].State != "idle" {
		t.Fatalf("rebind published a credential: %+v", m.List())
	}
	if err := m.Remove(t.Context(), pair.ID); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, parent} {
		p, err := m.Preview(t.Context(), previewConfig(dir))
		if err != nil || p.Blocked || p.Uploads != 0 || p.Skipped != 1 || p.Deletes != 0 || p.DeleteDirectories != 0 {
			t.Fatalf("new pair at %s: %+v %v", dir, p, err)
		}
	}
	for _, dir := range []string{mirror, inside} {
		if _, err := m.Preview(t.Context(), previewConfig(dir)); !errors.Is(err, ErrPrivate) {
			t.Fatalf("selected a private root %s: %v", dir, err)
		}
	}
}

func TestCredentialFolderOccupiesRootFileName(t *testing.T) {
	m, cloud, root := newTestManager(t)
	c := previewConfig(root)
	c.CloudID = ""
	writeSyncFile(t, root, ".pkp", "ordinary file")
	pair := pairFromPreview(t, m, c)
	r := m.pairs[pair.ID]
	if len(r.record.Operations) != 1 || r.record.Operations[0].Action != "upload" {
		t.Fatal("ordinary root file excluded without an occupant")
	}
	cloud.nodes["private"] = Node{ID: "private", Name: ".pkp", Directory: true}
	// No content for this node: entering the folder would fail Hash.
	cloud.nodes["hidden"] = Node{ID: "hidden", Name: "secret", ParentID: "private"}
	m.reconcile(r)
	if cloud.writes != 0 || len(r.record.Operations) != 0 {
		t.Fatal("old upload ran after the name was taken")
	}
	r.record.Baseline[".pkp"] = baseline{Local: nodeAt(r.record.Snapshot.Local, ".pkp"), Cloud: new(file(".pkp", "old", "a"))}
	p, err := m.Preview(t.Context(), pair.Config)
	if err != nil || !p.Blocked || p.Uploads != 0 || p.Downloads != 0 || p.Deletes != 0 || p.DeleteDirectories != 0 {
		t.Fatalf("missed folder collision: %+v %v", p, err)
	}
	// The confirmation scan inherits the skip but must still see the occupant.
	if _, next, err := m.Start(t.Context(), p.ID); !errors.Is(err, ErrChanged) || next == nil || !next.Blocked {
		t.Fatalf("inherited exclusion hid a root name conflict: %+v %v", next, err)
	}
	for _, ch := range p.Changes {
		if ch.Path == ".pkp" && ch.Action == "blocked" && ch.Reason != "" && ch.KeepName == "" {
			return
		}
	}
	t.Fatalf("missing name conflict: %+v", p)
}

func TestNestedCredentialExclusionKeepsOrdinarySiblings(t *testing.T) {
	m, cloud, root := newTestManager(t)
	for _, name := range []string{"archive", "project"} {
		cloud.nodes[name] = Node{ID: name, Name: name, ParentID: "root", Directory: true}
		cloud.nodes[name+"-folder"] = Node{ID: name + "-folder", Name: ".pkp", ParentID: name, Directory: true}
	}
	cloud.nodes["credential"] = Node{ID: "credential", Name: "login.json", ParentID: "archive-folder"}
	cloud.nodes["sibling"] = Node{ID: "sibling", Name: "ordinary", ParentID: "archive", Size: 1}
	cloud.nodes["notes"] = Node{ID: "notes", Name: "notes", ParentID: "project-folder", Size: 1}
	cloud.bytes["notes"], cloud.bytes["sibling"] = []byte("n"), []byte("s")
	p, err := m.Preview(t.Context(), previewConfig(root))
	if err != nil || p.Blocked || p.Downloads != 2 || p.Skipped != 1 || p.Directories != 3 {
		t.Fatalf("unexpected mirror preview: %+v %v", p, err)
	}
	for _, ch := range p.Changes {
		if ch.Path == "archive/.pkp" && ch.Action == "skip" {
			return
		}
	}
	t.Fatalf("missing mirror exclusion: %+v", p)
}

func TestLegacyReboundCredentialJournalCannotReplay(t *testing.T) {
	m, cloud, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	const dir = "old/.pkp"
	const marker = dir + "/identity.json"
	const sibling = dir + "/archive"
	// Prior client synced both files. Only the staged sibling remains.
	r.record.Baseline[marker] = tracked(file(marker, "secret", "a"))
	r.record.Baseline[sibling] = tracked(file(sibling, "sibling", "b"))
	r.record.Operations = []*operation{{ID: uid(), Path: sibling, Action: "upload", Direction: "upload", Stage: uploaded, ConfigVersion: configProof(pair.Config)}}
	if err := m.saveBaselineLocked(r); err != nil {
		t.Fatal(err)
	}
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	loaded.ctx = t.Context()
	r = loaded.pairs[pair.ID]
	if r.record.privateOperation(&operation{Path: "old/ordinary", Action: "upload"}) ||
		!r.record.privateOperation(&operation{Path: "new", From: dir, Action: "rename", Local: &Node{Directory: true}}) {
		t.Fatal("legacy exclusion affected an ordinary sibling or permitted a move")
	}
	loaded.reconcile(r)
	if r.record.Pair.State != "permission" || len(r.record.Baseline) != 0 || cloud.writes != 0 || len(r.record.Operations) != 1 {
		t.Fatalf("legacy sibling escaped exclusion: %+v", r.record)
	}
}

func TestLegacyMirrorSurvivesRescansAndCloudRebind(t *testing.T) {
	m, cloud, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	// A completed pre-upgrade sync: no pending journal and no live marker.
	const marker = ".pkp/login.json"
	r.record.Baseline[marker] = tracked(file(marker, "secret", "a"))
	if err := m.saveBaselineLocked(r); err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(root, ".pkp")
	if err := os.Mkdir(mirror, 0700); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, mirror, "login.json.bak", "private")
	rescan := func() {
		t.Helper()
		loaded, err := New(m.opts)
		if err != nil {
			t.Fatal(err)
		}
		m = loaded
		m.ctx = t.Context()
		r = m.pairs[pair.ID]
		m.reconcile(r)
		if r.record.Pair.State != "idle" || len(r.record.Pair.Issues) != 0 || len(r.record.Baseline) != 0 || cloud.writes != 0 {
			t.Fatalf("rescan synced a legacy mirror: %+v, writes=%d", r.record.Pair, cloud.writes)
		}
	}
	rescan()
	if err := os.RemoveAll(mirror); err != nil {
		t.Fatal(err)
	}
	rescan() // Neither side has the directory; the marker is gone from the new baseline too.
	if err := os.MkdirAll(filepath.Join(mirror, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, mirror, "nested/copy", "private")
	rescan()

	c := pair.Config
	c.CloudID = "other"
	cloud.nodes["folder"] = Node{ID: "folder", ParentID: c.CloudID, Name: ".pkp", Directory: true}
	// Missing content makes Hash fail if a scan enters this directory.
	cloud.nodes["copy"] = Node{ID: "copy", ParentID: "folder", Name: "backup"}
	m.ctx = nil
	pair = pairFromPreview(t, m, c)
	rescan()

	// Neither a different path nor a replacement at the old path may inherit skips.
	clear(cloud.nodes)
	if err := os.Rename(root, filepath.Join(t.TempDir(), "original")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{t.TempDir(), root} {
		c.LocalPath = dir
		if err := os.MkdirAll(filepath.Join(dir, ".pkp"), 0700); err != nil {
			t.Fatal(err)
		}
		writeSyncFile(t, dir, ".pkp/notes", "ordinary")
		p, err := m.Preview(t.Context(), c)
		if err != nil || p.Blocked || p.Uploads != 1 || p.Skipped != 0 {
			t.Fatalf("new local directory inherited a mirror: %+v %v", p, err)
		}
	}
}

func TestCloudMirrorDoesNotAffectApprovalOrParentConflict(t *testing.T) {
	m, cloud, root := newTestManager(t)
	mirror := filepath.Join(root, "archive", ".pkp")
	if err := os.MkdirAll(filepath.Join(mirror, ".pkp-sync"), 0700); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, mirror, "backup", "private")
	cloud.nodes["dir"] = Node{ID: "dir", Name: "archive", ParentID: "root", Directory: true}
	cloud.nodes["private"] = Node{ID: "private", Name: ".pkp", ParentID: "dir", Directory: true}
	cloud.nodes["marker"] = Node{ID: "marker", Name: "login.json", ParentID: "private"}
	p, err := m.Preview(t.Context(), previewConfig(root))
	if err != nil || p.Skipped != 1 || p.Uploads != 0 || p.Blocked {
		t.Fatalf("cloud exclusion exposed local descendants: %+v %v", p, err)
	}
	writeSyncFile(t, mirror, "backup", "changed in private")
	pair, changed, err := m.Start(t.Context(), p.ID)
	if err != nil || changed != nil {
		t.Fatalf("private changes invalidated approval: %+v %v", changed, err)
	}
	clear(cloud.nodes)
	p, err = m.Preview(t.Context(), pair.Config)
	if err != nil || p.Blocked || p.Conflicts != 0 || p.DeleteDirectories != 0 || p.Uploads != 0 || p.Skipped != 1 {
		t.Fatalf("private subtree caused a parent conflict or deletion: %+v %v", p, err)
	}
	writeSyncFile(t, root, "archive/public", "public")
	p, err = m.Preview(t.Context(), pair.Config)
	if err != nil || p.Conflicts != 1 || p.Skipped != 1 {
		t.Fatalf("real sibling edit was ignored: %+v %v", p, err)
	}
}

func TestLegacyMirrorSelectedAsRootStaysPrivate(t *testing.T) {
	m, cloud, parent := newTestManager(t)
	root := filepath.Join(parent, ".pkp")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	r.record.Baseline["login.json"] = tracked(file("login.json", "secret", "a"))
	if err := m.saveBaselineLocked(r); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, root, "login.json.bak", "private")
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loaded.Preview(t.Context(), pair.Config); !errors.Is(err, ErrPrivate) || cloud.writes != 0 {
		t.Fatalf("selected legacy mirror: %v, writes=%d", err, cloud.writes)
	}
}

func TestNewCredentialSkipForgetsAliasesAndBlocksParentTrash(t *testing.T) {
	dir := tracked(Node{ID: "dir", Path: "old", Name: "old", Directory: true})
	const rel = "old/.pkp/previous"
	base := map[string]baseline{"old": dir, rel: tracked(file(rel, "old-file", "a"))}
	s := &snapshot{Local: map[string]Node{"old": *dir.Local}, Cloud: map[string]Node{}, Skipped: []syncfs.Skipped{{Path: "old/.PKP", Private: true}}}
	c := Config{Mode: Bidirectional, Deletes: map[string]bool{Bidirectional: true}}
	s.private = privateRoots(s.Skipped, syncfs.Identity{})
	p := makePlan(c, syncfs.Identity{}, s, base)
	if _, forgotten := p.observed[rel]; !forgotten || p.preview.Tracked != 0 || p.preview.Deletes != 0 || p.preview.DeleteDirectories != 0 || len(p.operations) != 0 {
		t.Fatalf("credential exclusion became a delete: %+v", p.preview)
	}
	for _, ch := range p.preview.Changes {
		if ch.Action == "trash" {
			t.Fatalf("preview offered a protected deletion: %+v", ch)
		}
	}
}

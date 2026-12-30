package foldersync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/syncfs"
)

type memoryCloud struct {
	nodes      map[string]Node
	bytes      map[string][]byte
	writes     int
	failList   error
	loseUpload bool
}

func (b *memoryCloud) AccountID() string { return "server-owner" }
func (b *memoryCloud) Root(_ context.Context, id string) (Node, error) {
	return Node{ID: id, Name: id, Path: id, Directory: true}, nil
}
func (b *memoryCloud) List(_ context.Context, id string) ([]Node, error) {
	if b.failList != nil {
		return nil, b.failList
	}
	out := []Node{}
	for _, n := range b.nodes {
		if n.ParentID == id {
			out = append(out, n)
		}
	}
	return out, nil
}
func (b *memoryCloud) Hash(_ context.Context, n Node) (string, error) {
	v, ok := b.bytes[n.ID]
	if !ok {
		return "", ErrNotFound
	}
	h := sha256.Sum256(v)
	return hex.EncodeToString(h[:]), nil
}
func (b *memoryCloud) Mkdir(_ context.Context, parent, name, id string) (Node, error) {
	b.writes++
	n := Node{ID: id, ParentID: parent, Name: name, Directory: true}
	b.nodes[id] = n
	return n, nil
}
func (b *memoryCloud) RecoverUpload(UploadRequest) error { return ErrUnknown }
func (b *memoryCloud) Upload(ctx context.Context, r UploadRequest, _ func(int64, int64)) (Node, error) {
	if r.FileID == "" {
		if err := r.BeforeCreate(ctx); err != nil {
			return Node{}, err
		}
	}
	b.writes++
	if b.loseUpload {
		return Node{}, ErrUnknown
	}
	data, err := os.ReadFile(r.Path)
	if err != nil {
		return Node{}, err
	}
	n := Node{ID: r.ID, ParentID: r.ParentID, Name: r.Name, Size: int64(len(data)), Version: r.ID}
	b.nodes[n.ID] = n
	b.bytes[n.ID] = data
	return n, nil
}
func (b *memoryCloud) Download(_ context.Context, n Node, p, _, _ string, _ func(int64, int64)) error {
	b.writes++
	return os.WriteFile(p, b.bytes[n.ID], 0600)
}
func (b *memoryCloud) Rename(_ context.Context, n Node, name, _ string) (Node, error) {
	b.writes++
	n.Name = name
	n.Version += "r"
	b.nodes[n.ID] = n
	return n, nil
}
func (b *memoryCloud) Move(_ context.Context, n Node, parent, name, _ string) (Node, error) {
	b.writes++
	n.ParentID = parent
	n.Name = name
	b.nodes[n.ID] = n
	return n, nil
}
func (b *memoryCloud) Trash(_ context.Context, n Node, _ string) error {
	b.writes++
	delete(b.nodes, n.ID)
	return nil
}
func (b *memoryCloud) Trashed(_ context.Context, id string) (bool, error) {
	_, ok := b.nodes[id]
	return !ok, nil
}
func (b *memoryCloud) Get(_ context.Context, id string) (Node, error) {
	n, ok := b.nodes[id]
	if !ok {
		return Node{}, ErrNotFound
	}
	return n, nil
}
func newTestManager(t *testing.T) (*Manager, *memoryCloud, string) {
	t.Helper()
	root := t.TempDir()
	cloud := &memoryCloud{nodes: map[string]Node{}, bytes: map[string][]byte{}}
	m, err := New(Options{Dir: t.TempDir(), Backend: func(string) (Backend, error) { return cloud, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return m, cloud, root
}
func previewConfig(root string) Config {
	return Config{Account: "account", LocalPath: root, CloudID: "root", Mode: Bidirectional, Deletes: map[string]bool{Bidirectional: true}}
}
func pairFromPreview(t *testing.T, m *Manager, c Config) Pair {
	t.Helper()
	p, err := m.Preview(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	pair, changed, err := m.Start(context.Background(), p.ID)
	if err != nil || changed != nil {
		t.Fatalf("start: %v %+v", err, changed)
	}
	m.ctx = context.Background()
	return pair
}

func TestDriveRootSyncPreservesLegacyCredentialMirror(t *testing.T) {
	m, cloud, root := newTestManager(t)
	c := previewConfig(root)
	c.CloudID = ""
	if err := os.Mkdir(filepath.Join(root, ".pkp"), 0700); err != nil {
		t.Fatal(err)
	}
	const path = ".pkp/login.json"
	login := filepath.Join(root, path)
	if err := os.WriteFile(login, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, c)
	r := m.pairs[pair.ID]
	if len(r.record.Operations) != 0 || len(r.record.Snapshot.Local) != 0 {
		t.Fatal("proposed uploading a private mirror")
	}
	// Model a version that already tracked the local copy with deletes enabled.
	r.record.Baseline[path] = tracked(file(path, "key", "a"))
	r.record.Operations = []*operation{{ID: uid(), Action: "download", Direction: "download", Path: path, Stage: planned, ConfigVersion: configProof(pair.Config)}}
	if err := m.saveBaselineLocked(r); err != nil {
		t.Fatal(err)
	}
	m, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	m.ctx = t.Context()
	r = m.pairs[pair.ID]
	m.reconcile(r)
	m.reconcile(r)
	if r.record.Pair.State != "idle" || r.record.Pair.DeletePlan != nil || cloud.writes != 0 || len(r.record.Operations) != 0 {
		t.Fatalf("credential recovery changed normal sync: %+v", r.record.Pair)
	}
	if data, err := os.ReadFile(login); err != nil || string(data) != "secret" {
		t.Fatalf("mirror changed: %q %v", data, err)
	}
}

func TestDriveRootPrivateDownloadCannotResumeDuringRemoval(t *testing.T) {
	m, cloud, root := newTestManager(t)
	c := previewConfig(root)
	c.CloudID = ""
	pair := pairFromPreview(t, m, c)
	r := m.pairs[pair.ID]
	r.record.Operations = []*operation{{ID: uid(), Action: "download", Direction: "download", Path: ".pkp/login.json", Stage: "download-intent", ConfigVersion: configProof(pair.Config)}}
	m.reconcile(r)
	if r.record.Pair.State != "permission" || cloud.writes != 0 {
		t.Fatalf("replayed private operation: %+v", r.record.Pair)
	}
	if err := m.Remove(t.Context(), pair.ID); err != nil || len(m.List()) != 0 || cloud.writes != 0 {
		t.Fatalf("failed to remove revoked pair without replay: %v", err)
	}
}

func TestPreviewReadsOnlyAndStartRejectsStalePlan(t *testing.T) {
	m, b, root := newTestManager(t)
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := m.Preview(context.Background(), previewConfig(root))
	if err != nil {
		t.Fatal(err)
	}
	if b.writes != 0 || len(m.List()) != 0 {
		t.Fatal("preview performed writes")
	}
	if _, err = os.Lstat(filepath.Join(root, ".pkp-sync")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview created staging")
	}
	if err = os.WriteFile(filepath.Join(root, "x"), []byte("b"), 0600); err != nil {
		t.Fatal(err)
	}
	_, changed, err := m.Start(context.Background(), p.ID)
	if err != nil || changed == nil || len(m.List()) != 0 || b.writes != 0 {
		t.Fatalf("stale plan executed: %v %+v", err, changed)
	}
}

func TestSyncSummariesKeepOrderAndConflictAttention(t *testing.T) {
	m := Manager{pairs: map[string]*runtimePair{}}
	for _, p := range []Pair{
		{Config: Config{ID: "z", Account: "second"}, State: "idle", Issues: []Issue{{Path: "changed"}}},
		{Config: Config{ID: "a", Account: "first"}, State: "syncing", Progress: Progress{Done: 25, Total: 100, Completed: 1, Files: 2}},
	} {
		m.pairs[p.ID] = &runtimePair{record: pairRecord{Pair: p}}
	}
	rows := m.Summaries()
	if len(rows) != 2 || rows[0].Account != "first" || rows[0].State != "syncing" || rows[0].HasIssues || rows[0].Progress != m.pairs["a"].record.Pair.Progress || rows[1].Account != "second" || !rows[1].HasIssues {
		t.Fatalf("wrong native indicators: %+v", rows)
	}
}

func TestSyncProgressSnapshotsCannotChangeOwnedData(t *testing.T) {
	config := previewConfig("path")
	config.ID = "sync"
	p := Pair{Config: config, Activities: []Activity{{Path: "done"}},
		Issues:     []Issue{{Local: &Node{ID: "local"}, Cloud: &Node{Ancestors: []string{"root"}}}},
		DeletePlan: &Preview{Config: previewConfig("path"), Changes: []Change{{Path: "delete"}}}}
	r := &runtimePair{record: pairRecord{Pair: p}}
	m := &Manager{pairs: map[string]*runtimePair{"sync": r}}
	var state Overview
	m.opts.OnChange = func(s Overview) { state = s }
	update := m.progress(r, &operation{Path: "copy", Direction: "upload"})
	update(10, 100)
	first := state
	got := first.Pairs[0]
	if got.ActivityCount != 1 || got.IssueCount != 1 || !got.HasDeletePlan || m.Details("other", got.ID) != nil {
		t.Fatalf("invalid overview or account isolation: %+v", got)
	}
	got.Deletes[Bidirectional] = false
	details := m.Details(got.Account, got.ID)
	details.Activities[0].Path = "mutated"
	details.Issues[0].Local.ID = "unrelated"
	details.Issues[0].Cloud.Ancestors[0] = "other"
	details.DeletePlan.Config.Deletes[Bidirectional] = false
	details.DeletePlan.Changes[0].Path = "other"
	update(50, 100)
	row := state.Pairs[0]
	if first.Revision >= state.Revision || row.DetailsVersion != details.Version || got.Progress.Done != 10 || row.Progress.Done != 50 || !row.Deletes[Bidirectional] {
		t.Fatalf("inconsistent progress: %+v", state)
	}
	fresh := m.Details(row.Account, row.ID)
	if fresh.Activities[0].Path != "done" || fresh.Issues[0].Local.ID != "local" || fresh.Issues[0].Cloud.Ancestors[0] != "root" || !fresh.DeletePlan.Config.Deletes[Bidirectional] || fresh.DeletePlan.Changes[0].Path != "delete" {
		t.Fatalf("event changed subsequent snapshot: %+v", fresh)
	}
}

type changingListing struct {
	*memoryCloud
	change func()
}

func (b *changingListing) List(ctx context.Context, id string) ([]Node, error) {
	rows, err := b.memoryCloud.List(ctx, id)
	if b.change != nil {
		b.change()
		b.change = nil
	}
	return rows, err
}

func TestPreviewRejectsChangesDuringClosingScan(t *testing.T) {
	for _, side := range []string{"local", "cloud", "skipped"} {
		t.Run(side, func(t *testing.T) {
			m, cloud, root := newTestManager(t)
			writeSyncFile(t, root, "local", "one")
			cloud.nodes["file"] = Node{ID: "file", Name: "file", ParentID: "root", Size: 3, Version: "first"}
			cloud.bytes["file"] = []byte("two")
			backend := &changingListing{memoryCloud: cloud, change: func() {
				switch side {
				case "local":
					writeSyncFile(t, root, "local", "new")
				case "cloud":
					n := cloud.nodes["file"]
					n.Version = "second"
					cloud.nodes[n.ID] = n
				case "skipped":
					writeSyncFile(t, root, "new.part", "partial")
				}
			}}
			m.opts.Backend = func(string) (Backend, error) { return backend, nil }
			if p, err := m.Preview(t.Context(), previewConfig(root)); !errors.Is(err, ErrChanged) || p.ID != "" || cloud.writes != 0 {
				t.Fatalf("published a changed tree: %+v %v", p, err)
			}
		})
	}
}

func TestSuccessfulFileCommitsBaselineAndNoNormalHistory(t *testing.T) {
	m, b, root := newTestManager(t)
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("actual bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	before := m.Overview().Pairs[0]
	m.reconcile(m.pairs[pair.ID])
	row := m.Overview().Pairs[0]
	details := m.Details(pair.Account, pair.ID)
	if row.DetailsVersion == before.DetailsVersion || details.Version != row.DetailsVersion || row.ActivityCount != 1 || details.Activities[0].Path != "x" {
		t.Fatalf("committed activity not published: %+v %+v", row, details)
	}
	p := m.List()[0]
	if p.State != "idle" || p.LastSuccess == "" || len(p.Activities) != 1 {
		t.Fatalf("untrue completion: %+v", p)
	}
	if len(b.nodes) != 1 || m.pairs[p.ID].record.Baseline["x"].Cloud == nil {
		t.Fatal("verified baseline missing")
	}
	reloaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.List()[0].State == "repair" {
		t.Fatal("committed baseline not reloadable")
	}
}
func TestUnknownUploadIsNotBlindlyCreatedAgain(t *testing.T) {
	m, b, root := newTestManager(t)
	b.loseUpload = true
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	m.reconcile(r)
	first := b.writes
	if r.record.Pair.State != "unknown" {
		t.Fatalf("unknown hidden: %+v", r.record.Pair)
	}
	m.reconcile(r)
	if b.writes != first {
		t.Fatal("unknown creation retried without proof")
	}
}
func TestCorruptBaselineSurvivesAsRepairWithoutWrites(t *testing.T) {
	m, b, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	p := filepath.Join(m.opts.Dir, pair.ID, "baseline-"+r.record.Version+".json")
	if err := os.WriteFile(p, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.List()) != 1 || loaded.List()[0].State != "repair" {
		t.Fatal("corrupt baseline erased pair")
	}
	loaded.ctx = context.Background()
	loaded.reconcile(loaded.pairs[pair.ID])
	if b.writes != 0 {
		t.Fatal("corrupt baseline allowed writes")
	}
}
func TestIncompleteListingNeverDeletesTrackedFiles(t *testing.T) {
	m, b, root := newTestManager(t)
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	m.reconcile(r)
	if err := os.Remove(filepath.Join(root, "x")); err != nil {
		t.Fatal(err)
	}
	before := b.writes
	b.failList = ErrOffline
	m.reconcile(r)
	if b.writes != before || r.record.Pair.State != "offline" {
		t.Fatal("partial listing became deletion")
	}
}
func TestPausedPairAndRemoveRetainData(t *testing.T) {
	m, b, root := newTestManager(t)
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	if err := m.Pause(context.Background(), pair.ID, true); err != nil {
		t.Fatal(err)
	}
	m.reconcile(m.pairs[pair.ID])
	if b.writes != 0 {
		t.Fatal("manual pause dispatched work")
	}
	if err := m.Remove(context.Background(), pair.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(filepath.Join(root, "x")); err != nil {
		t.Fatal("remove deleted user's file")
	}
	if len(m.List()) != 0 {
		t.Fatal("relationship retained")
	}
}
func TestDifferentDiskIdentityStopsWrites(t *testing.T) {
	m, b, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	r.record.Identity.Volume = "different"
	m.reconcile(r)
	if b.writes != 0 || r.record.Pair.State != "repair" {
		t.Fatal("replaced disk accepted")
	}
}
func TestLocalRootOverlapKeepsPausedOwnership(t *testing.T) {
	m, _, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	m.pairs[pair.ID].record.Pair.Paused = true
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	_, err := m.Preview(context.Background(), previewConfig(child))
	if err == nil {
		t.Fatal("paused pair released root ownership")
	}
}
func TestCompletedDownloadStageRecoversWithoutSecondTransfer(t *testing.T) {
	m, b, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	n := Node{ID: "cloud", ParentID: "root", Name: "x", Path: "x", Size: 1}
	b.nodes[n.ID] = n
	b.bytes[n.ID] = []byte("x")
	n.Hash, _ = b.Hash(context.Background(), n)
	o := &operation{ID: uid(), Action: "download", Direction: "download", Path: "x", Cloud: new(n), Stage: "download-intent", ConfigVersion: configProof(r.record.Pair.Config)}
	r.record.Operations = append(r.record.Operations, o)
	stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(stage, o.ID+".part"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = m.execute(context.Background(), r, b, o); err != nil {
		t.Fatal(err)
	}
	if b.writes != 0 {
		t.Fatal("completed staged download transferred twice")
	}
	if data, err := os.ReadFile(filepath.Join(root, "x")); err != nil || string(data) != "x" {
		t.Fatal("staged content not installed")
	}
}

// Hold an active scan until each removal has selected the same relationship.
func queueRemovals(t *testing.T, m *Manager, pair Pair) (<-chan error, func()) {
	t.Helper()
	r := m.pairs[pair.ID]
	r.runMu.Lock()
	done := make(chan error, 3)
	cancelled := make(chan struct{}, cap(done))
	r.cancel = func() { cancelled <- struct{}{} }
	go func() { done <- m.Remove(t.Context(), pair.ID) }()
	go func() { done <- m.RemoveAccount(t.Context(), pair.Account) }()
	go func() { done <- m.Remove(t.Context(), pair.ID) }()
	for range cap(done) {
		select {
		case <-cancelled:
		case err := <-done:
			t.Fatalf("removal returned while scan was still running: %v", err)
		}
	}
	m.mu.Lock()
	r.cancel = nil
	m.mu.Unlock()
	return done, r.runMu.Unlock
}

func TestConcurrentRemoveAndRemoveAccountKeepReplacement(t *testing.T) {
	original, cloud, pair, node, local := completedFixture(t)
	// Hold the first successful removal inside its notification, before it
	// releases runMu, so the waiting removers encounter a reused ID.
	removed, resume := make(chan struct{}), make(chan struct{})
	opts := original.opts
	opts.OnChange = func(state Overview) {
		if len(state.Pairs) == 0 {
			close(removed)
			select {
			case <-resume:
			case <-t.Context().Done():
			}
		}
	}
	m, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	done, release := queueRemovals(t, m, pair)
	release()
	select {
	case <-removed:
	case err := <-done:
		t.Fatalf("removal returned before detaching the relationship: %v", err)
	}
	replacement := pair.Config
	if p, err := m.Preview(t.Context(), replacement); !errors.Is(err, ErrAuth) || p.ID != "" {
		t.Fatalf("same-account replacement admitted during withdrawal: %+v %v", p, err)
	}
	replacement.Account = "other"
	pairFromPreview(t, m, replacement)
	stage, err := syncfs.EnsureStage(m.pairs[pair.ID].record.Identity, pair.ID)
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	for range cap(done) {
		if err = <-done; err != nil {
			t.Fatal(err)
		}
	}
	if pairs := m.List(); len(pairs) != 1 || pairs[0].Account != replacement.Account || pairs[0].Paused {
		t.Fatalf("replacement changed by stale removal: %+v", pairs)
	}
	if _, err = os.Stat(stage); err != nil {
		t.Fatalf("replacement staging directory removed: %v", err)
	}
	if body, err := os.ReadFile(local); err != nil || string(body) != "verified sync original" || string(cloud.bytes[node.ID]) != string(body) || cloud.writes != 0 {
		t.Fatalf("removal changed completed files: %q %v", body, err)
	}
}

func TestConcurrentRemovePropagatesManifestFailure(t *testing.T) {
	m, _, pair, _, _ := completedFixture(t)
	done, release := queueRemovals(t, m, pair)
	// Only the final manifest update fails, after the removal intent was saved.
	path := filepath.Join(m.opts.Dir, "pairs.json")
	err := os.Rename(path, path+".saved")
	if err == nil {
		err = os.Mkdir(path, 0700)
	}
	release()
	if err != nil {
		t.Fatal(err)
	}
	for range cap(done) {
		if err = <-done; err == nil {
			t.Error("undurable removal reported success")
		}
	}
	if len(m.List()) != 1 {
		t.Fatal("failed removal released root ownership")
	}
	if err = m.RemoveAccount(t.Context(), pair.Account); err == nil || len(m.List()) != 1 {
		t.Fatalf("persistent failure released the pair: %v", err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if err = m.RemoveAccount(t.Context(), pair.Account); err != nil || len(m.List()) != 0 {
		t.Fatalf("retry after manifest repair: %v", err)
	}
	reloaded, err := New(m.opts)
	if err != nil || len(reloaded.List()) != 0 {
		t.Fatalf("removal was not durable: %v", err)
	}
}

// Block replacement without relying on chmod, which can be ignored by root.
func blockManifest(t *testing.T, m *Manager) func() {
	t.Helper()
	path := filepath.Join(m.opts.Dir, "pairs.json")
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".saved", path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRemovalRetryAfterReplaceRequiresRecognizedManifest(t *testing.T) {
	for _, phase := range []string{"intent", "detach"} {
		t.Run(phase, func(t *testing.T) {
			m, b, pair, _, path := completedFixture(t)
			r := m.pairs[pair.ID]
			if phase == "detach" {
				r.record.Removing, r.record.Pair.Paused = true, true
				if err := m.saveLocked(); err != nil {
					t.Fatal(err)
				}
			}
			manifestPath := filepath.Join(m.opts.Dir, "pairs.json")
			restore := blockManifest(t, m)
			remove := func() error { return m.Remove(t.Context(), pair.ID) }
			if err := remove(); err == nil || len(m.List()) != 1 {
				t.Fatalf("failed %s released the relationship: %v", phase, err)
			}
			restore()
			foreign := []byte(`{"version":1,"pairs":[{"pair":{"id":"other"}}]}`)
			if err := os.WriteFile(manifestPath, foreign, 0600); err != nil {
				t.Fatal(err)
			}
			if err := remove(); !errors.Is(err, ErrRepair) || len(m.List()) != 1 {
				t.Fatalf("accepted another manager's journal: %v", err)
			}
			if data, err := os.ReadFile(manifestPath); err != nil || string(data) != string(foreign) {
				t.Fatalf("overwrote unrelated evidence: %v", err)
			}
			// Simulate a successful replacement followed by a failed directory sync.
			attempt := manifest{Version: 1, Pairs: []pairRecord{}}
			if phase == "intent" {
				attempt.Pairs = append(attempt.Pairs, r.record)
			}
			if err := atomicJSON(manifestPath, attempt); err != nil {
				t.Fatal(err)
			}
			// A skipped write would retain this timestamp.
			stamp := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			if err := os.Chtimes(manifestPath, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			if err := m.Pause(t.Context(), pair.ID, false); err == nil || !m.List()[0].Paused {
				t.Fatal("ordinary writes resumed without an explicit retry")
			}
			root, moved := filepath.Dir(path), filepath.Join(t.TempDir(), "moved")
			if err := os.Rename(root, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := remove(); !errors.Is(err, syncfs.ErrRootChanged) || len(m.List()) != 1 {
				t.Fatalf("retry accepted a replacement root: %v", err)
			}
			if err := os.Remove(root); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(moved, root); err != nil {
				t.Fatal(err)
			}
			if err := remove(); err != nil || len(m.List()) != 0 {
				t.Fatalf("retry after replacement: %v", err)
			}
			if phase == "detach" {
				if committed, err := os.Stat(manifestPath); err != nil || committed.ModTime().Equal(stamp) {
					t.Fatalf("uncertain final write did not get a fresh durable replacement: %v", err)
				}
			}
			if body, err := os.ReadFile(path); err != nil || string(body) != "verified sync original" || b.writes != 0 {
				t.Fatalf("retry modified user files: %q %v", body, err)
			}
			reloaded, err := New(m.opts)
			if err != nil || len(reloaded.List()) != 0 {
				t.Fatalf("retry not committed: %v", err)
			}
		})
	}
}

func TestRemovalIntentRetryKeepsUnknownWrite(t *testing.T) {
	m, b, root := newTestManager(t)
	b.loseUpload = true
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	m.reconcile(m.pairs[pair.ID])
	writes := b.writes
	restore := blockManifest(t, m)
	if err := m.RemoveAccount(t.Context(), pair.Account); err == nil || len(m.List()) != 1 {
		t.Fatalf("failed intent dropped the relationship: %v", err)
	}
	restore()
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || b.writes != writes {
		t.Fatalf("retry lost or replayed an unknown upload: %v, writes %d -> %d", err, writes, b.writes)
	}
	loaded, err := New(m.opts)
	if err != nil || len(loaded.List()) != 1 || !loaded.List()[0].Paused || len(loaded.pairs[pair.ID].record.Operations) != 1 {
		t.Fatalf("retry lost durable pending evidence: %v", err)
	}
}

func TestRemovalRetryRefusesDirtyOperationEvidence(t *testing.T) {
	m, b, pair, _, _ := completedFixture(t)
	r := m.pairs[pair.ID]
	r.record.Operations = []*operation{{ID: "running", Action: "download", Path: "film.bin", Stage: "local-install-intent"}}
	if err := m.saveLocked(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.opts.Dir, "pairs.json")
	restore := blockManifest(t, m)
	if err := m.Remove(t.Context(), pair.ID); err == nil {
		t.Fatal("undurable intent accepted")
	}
	restore()
	// An already dispatched operation reported completion after the failed write.
	err := m.journal(t.Context(), r, r.record.Operations[0], "done")
	if err == nil {
		t.Fatal("ordinary save bypassed the write failure")
	}
	if err = m.RemoveAccount(t.Context(), pair.Account); !errors.Is(err, ErrRepair) || len(m.List()) != 1 || b.writes != 0 {
		t.Fatalf("dirty operation was dropped or replayed: %v", err)
	}
	var saved manifest
	if err = readJSON(path, &saved); err != nil || len(saved.Pairs) != 1 || saved.Pairs[0].Removing || len(saved.Pairs[0].Operations) != 1 || saved.Pairs[0].Operations[0].Stage != "local-install-intent" {
		t.Fatalf("dirty recovery rewrote the last committed manifest: %v", err)
	}
}

func TestAccountRetryRecoversPendingRemovalFirst(t *testing.T) {
	m, _, root := newTestManager(t)
	create := func(id, account, local string) {
		t.Helper()
		c := previewConfig(local)
		c.ID, c.CloudID, c.Account = id, id, account
		preview, err := m.Preview(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		if pair, _, err := m.Start(t.Context(), preview.ID); err != nil || pair.ID != id {
			t.Fatalf("start %s: %v", id, err)
		}
	}
	create("first", "one", root)
	create("second", "one", t.TempDir())
	create("third", "two", t.TempDir())
	restore := blockManifest(t, m)
	if err := m.Remove(t.Context(), "second"); err == nil {
		t.Fatal("undurable removal accepted")
	}
	restore()
	if err := m.RemoveAccount(t.Context(), "one"); err != nil {
		t.Fatal(err)
	}
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.List(); len(got) != 1 || got[0].ID != "third" || got[0].Paused || got[0].State == "repair" {
		t.Fatalf("unrelated committed relationship changed: %+v", got)
	}
}

func TestRemovalCannotRecoverUnrelatedManifestFailure(t *testing.T) {
	m, _, pair, _, _ := completedFixture(t)
	restore := blockManifest(t, m)
	if err := m.Pause(t.Context(), pair.ID, true); err == nil {
		t.Fatal("pause did not report the storage failure")
	}
	restore()
	if err := m.Remove(t.Context(), pair.ID); err == nil || len(m.List()) != 1 {
		t.Fatalf("removal bypassed an unrelated failed write: %v", err)
	}
	reloaded, err := New(m.opts)
	if err != nil || len(reloaded.List()) != 1 || reloaded.List()[0].Paused {
		t.Fatalf("removal flushed uncommitted changes: %v", err)
	}
}

// Only the tested scan uses this backend until it is released.
func holdScan(t *testing.T, m *Manager, cloud *memoryCloud) (<-chan struct{}, chan<- struct{}) {
	t.Helper()
	entered, resume := make(chan struct{}), make(chan struct{})
	m.opts.Backend = func(string) (Backend, error) {
		select {
		case <-entered:
			return cloud, nil
		default:
			close(entered)
		}
		select {
		case <-resume:
			return cloud, nil
		case <-t.Context().Done():
			return nil, context.Canceled
		}
	}
	return entered, resume
}

func TestRebindReleasesOnlyAnEmptyOwnedStage(t *testing.T) {
	m, cloud, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	m.ctx = nil // Drive the lifecycle explicitly without a background scan.
	original := m.pairs[pair.ID].record.Identity
	stage, err := syncfs.EnsureStage(original, pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := pair.Config
	cfg.LocalPath = t.TempDir()
	p, err := m.Preview(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, stage, "unexpected", "only copy")
	if _, _, err = m.Start(t.Context(), p.ID); !errors.Is(err, ErrUnknown) || m.List()[0].LocalPath != original.Path {
		t.Fatalf("abandoned non-empty stage: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(stage, "unexpected")); err != nil || string(data) != "only copy" {
		t.Fatalf("lost unknown file: %q %v", data, err)
	}
	if err = os.Rename(filepath.Join(stage, "unexpected"), filepath.Join(t.TempDir(), "saved")); err != nil {
		t.Fatal(err)
	}
	if next, changed, err := m.Start(t.Context(), p.ID); err != nil || changed != nil || next.LocalPath == original.Path || cloud.writes != 0 {
		t.Fatalf("rebind: %+v %+v %v", next, changed, err)
	}
	if _, err = syncfs.EnsureStage(original, "new-pair"); err != nil {
		t.Fatalf("old folder cannot be reused: %v", err)
	}
}

func TestRebindDoesNotAbandonDisconnectedRoot(t *testing.T) {
	m, _, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	m.ctx = nil
	original := m.pairs[pair.ID].record.Identity
	if _, err := syncfs.EnsureStage(original, pair.ID); err != nil {
		t.Fatal(err)
	}
	cfg := pair.Config
	cfg.LocalPath = t.TempDir()
	p, err := m.Preview(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "unmounted")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	if _, _, err = m.Start(t.Context(), p.ID); !errors.Is(err, syncfs.ErrUnavailable) || m.List()[0].LocalPath != original.Path {
		t.Fatalf("released a disconnected root: %v", err)
	}
	if err := os.Rename(moved, root); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := m.Start(t.Context(), p.ID); err != nil || changed != nil {
		t.Fatalf("retry after reconnect: %v %+v", err, changed)
	}
	if _, err := syncfs.EnsureStage(original, "next"); err != nil {
		t.Fatalf("stale owner after reconnect: %v", err)
	}
}

func TestRebindRejectsForeignOwnerAndStalePreview(t *testing.T) {
	m, _, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	m.ctx = nil
	original := m.pairs[pair.ID].record.Identity
	stage, err := syncfs.EnsureStage(original, "foreign")
	if err != nil {
		t.Fatal(err)
	}
	cfg := pair.Config
	cfg.LocalPath = t.TempDir()
	p, err := m.Preview(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, cfg.LocalPath, "late", "new")
	_, fresh, err := m.Start(t.Context(), p.ID)
	if err != nil || fresh == nil {
		t.Fatalf("stage touched before accepting refreshed plan: %v", err)
	}
	if _, _, err = m.Start(t.Context(), fresh.ID); !errors.Is(err, syncfs.ErrStageOccupied) {
		t.Fatalf("foreign stage: %v", err)
	}
	if _, err = os.Stat(filepath.Join(stage, "owner.json")); err != nil || m.List()[0].LocalPath != original.Path {
		t.Fatalf("abandoned original directory: %v", err)
	}
}

func TestWithdrawalCancelsInFlightReplacement(t *testing.T) {
	m, cloud, pair, _, _ := completedFixture(t)
	cfg := pair.Config
	cfg.LocalPath = t.TempDir()
	replacement, err := m.Preview(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Stop Start inside its scan while it owns the original pair's runMu.
	entered, resume := holdScan(t, m, cloud)
	published := make(chan bool, 1)
	go func() {
		p, fresh, err := m.Start(t.Context(), replacement.ID)
		published <- err == nil || p.ID != "" || fresh != nil
	}()
	select {
	case <-entered:
	case <-published:
		t.Fatal("replacement did not reach its scan")
	}
	withdrawn := make(chan struct{})
	m.mu.Lock()
	m.pairs[pair.ID].cancel = func() { close(withdrawn) }
	m.mu.Unlock()
	removed := make(chan error, 1)
	go func() { removed <- m.RemoveAccount(t.Context(), pair.Account) }()
	select {
	case <-withdrawn:
	case err := <-removed:
		t.Fatalf("withdrawal did not wait for replacement: %v", err)
	}
	close(resume)
	if <-published {
		t.Error("in-flight edit replaced a withdrawing pair")
	}
	if err := <-removed; err != nil || len(m.List()) != 0 {
		t.Fatalf("withdrawal left a replacement: %v", err)
	}
}

func TestWithdrawalInvalidatesInFlightPublication(t *testing.T) {
	for _, action := range []string{"preview", "start", "changed-plan"} {
		t.Run(action, func(t *testing.T) {
			m, cloud, root := newTestManager(t)
			c := previewConfig(root)
			c.ID = "same-id"
			issued, err := m.Preview(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			if action == "changed-plan" {
				if err = os.WriteFile(filepath.Join(root, "x"), []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			entered, release := holdScan(t, m, cloud)
			published := make(chan bool, 1)
			go func() {
				if action == "preview" {
					p, err := m.Preview(t.Context(), c)
					published <- err == nil || p.ID != ""
					return
				}
				pair, p, err := m.Start(t.Context(), issued.ID)
				published <- err == nil || pair.ID != "" || p != nil
			}()
			select {
			case <-entered:
			case <-published:
				t.Fatal("scan ended before reaching the account backend")
			}
			if err = m.RemoveAccount(t.Context(), c.Account); err != nil {
				t.Fatal(err)
			}
			if p, err := m.Preview(t.Context(), c); !errors.Is(err, ErrAuth) || p.ID != "" {
				t.Fatalf("admitted a removed account: %+v %v", p, err)
			}
			m.AccountAvailable(c.Account)
			close(release)
			if <-published || len(m.List()) != 0 || len(m.previews) != 0 {
				t.Fatal("previous account generation published a pair or preview")
			}
			fresh, err := m.Preview(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = m.Start(t.Context(), issued.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("old token was revived on re-add: %v", err)
			}
			if p, _, err := m.Start(t.Context(), fresh.ID); err != nil || p.ID != c.ID {
				t.Fatalf("fresh relationship refused after re-add: %+v %v", p, err)
			}
		})
	}
}

func TestRemoveAccountPropagatesMissingBackendFileAndAllowsRetry(t *testing.T) {
	m, cloud, pair, node, _ := completedFixture(t)
	r := m.pairs[pair.ID]
	r.record.Operations = []*operation{{ID: uid(), Action: "download", Direction: "download", Path: node.Name, Stage: "done"}}
	cloud.failList = ErrNotFound
	if err := m.RemoveAccount(t.Context(), pair.Account); !errors.Is(err, ErrNotFound) || len(m.List()) != 1 {
		t.Fatalf("lost pending write after backend failure: %v", err)
	}
	cloud.failList = nil
	cfg := previewConfig(t.TempDir())
	cfg.CloudID = "sibling"
	preview, err := m.Preview(t.Context(), cfg)
	if err != nil {
		t.Fatalf("failed account removal did not restore admission: %v", err)
	}
	if err := m.RemoveAccount(t.Context(), pair.Account); err != nil || len(m.List()) != 0 {
		t.Fatalf("retry failed: %v", err)
	}
	if _, _, err = m.Start(t.Context(), preview.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("preview survived the account removal: %v", err)
	}
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("initially missing relationship: %v", err)
	}
}

func TestRemoveKeepsUnknownWriteEvidenceAndRootOwnership(t *testing.T) {
	m, cloud, root := newTestManager(t)
	cloud.loseUpload = true
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	m.reconcile(r)
	writes := cloud.writes
	if err := m.Remove(context.Background(), pair.ID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown accepted write was discarded: %v", err)
	}
	if len(m.List()) != 1 || len(r.record.Operations) != 1 || cloud.writes != writes {
		t.Fatal("removal lost evidence or blindly retried an accepted create")
	}
	if got, err := os.ReadFile(filepath.Join(root, "x")); err != nil || string(got) != "original" {
		t.Fatal("removal changed source content")
	}
}

func TestMetadataChangeSchedulesReadOnlyReconciliation(t *testing.T) {
	m, cloud, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	cloud.failList = ErrChanged
	m.reconcile(r)
	if r.record.Pair.State != "scanning" || cloud.writes != 0 {
		t.Fatalf("changed snapshot should be rechecked without writes: %+v", r.record.Pair)
	}
	select {
	case <-r.hints:
	default:
		t.Fatal("changed snapshot was not scheduled for fresh reconciliation")
	}
}

func TestCloudMetadataFinalizationDoesNotInvalidateVerifiedContent(t *testing.T) {
	before := file("document", "stable-id", "a")
	before.ParentID, before.Version, before.Modified = "root", "placeholder-hash", "before"
	after := before
	after.Version, after.Modified = "final-gcid", "after"
	if !cloudProof(&before, &after) {
		t.Fatal("same verified bytes and identity rejected because metadata finalized")
	}
	after.Hash = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if cloudProof(&before, &after) {
		t.Fatal("different actual content accepted")
	}
}

func TestReadOnlyHashCacheDoesNotCreateOrphanRelationship(t *testing.T) {
	m, _, _ := newTestManager(t)
	if err := os.Mkdir(filepath.Join(m.opts.Dir, "checks"), 0700); err != nil {
		t.Fatal(err)
	}
	loaded, err := New(m.opts)
	if err != nil || len(loaded.List()) != 0 {
		t.Fatalf("read-only hash cache prevented clean startup: %v", err)
	}
}

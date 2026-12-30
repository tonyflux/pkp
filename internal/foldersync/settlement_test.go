package foldersync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tonyflux/pkp/internal/syncfs"
)

func writeSyncFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSettlementPrivateStageAllowsRelinking(t *testing.T) {
	for _, action := range []string{"upload", "download"} {
		t.Run(action, func(t *testing.T) {
			m, b, root := newTestManager(t)
			c := previewConfig(root)
			c.CloudID = ""
			if err := os.Mkdir(filepath.Join(root, ".pkp"), 0700); err != nil {
				t.Fatal(err)
			}
			const path = ".pkp/login.json"
			writeSyncFile(t, root, path, "secret")
			pair := pairFromPreview(t, m, c)
			r := m.pairs[pair.ID]
			stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
			if err != nil {
				t.Fatal(err)
			}
			op := &operation{ID: uid(), ConfigVersion: configProof(pair.Config), Action: action, Direction: action, Path: path, Stage: action + "-intent"}
			r.record.Operations = []*operation{op}
			suffix := ".upload"
			if action == "download" {
				suffix = ".part"
			} else {
				op.Stage = uploadQueued
			}
			writeSyncFile(t, stage, op.ID+suffix, "secret")
			backend := m.opts.Backend
			m.opts.Backend = func(string) (Backend, error) {
				t.Fatal("retried private operation")
				return nil, ErrPrivate
			}
			if err := m.Remove(t.Context(), pair.ID); err != nil || len(m.List()) != 0 {
				t.Fatalf("remove: %v", err)
			}
			if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("old owner or duplicate retained: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(data) != "secret" {
				t.Fatalf("private original changed: %q %v", data, err)
			}
			m.opts.Backend = backend
			m.ctx = nil
			relinked := pairFromPreview(t, m, c)
			if relinked.ID == pair.ID || b.writes != 0 || len(m.pairs[relinked.ID].record.Operations) != 0 {
				t.Fatal("replacement inherited private work")
			}
		})
	}
}

func TestSettlementMixedPrivateAndSubmitted(t *testing.T) {
	for _, nested := range []bool{false, true} {
		m, b, root := newTestManager(t)
		c := previewConfig(root)
		c.CloudID = ""
		writeSyncFile(t, root, "public", "data")
		pair := pairFromPreview(t, m, c)
		r := m.pairs[pair.ID]
		op := r.record.Operations[0]
		op.Stage, op.Temp = uploaded, ".pkp-sync-"+op.ID
		op.New = &Node{ID: op.ID, Name: op.Temp, Size: 4, Hash: op.Local.Hash}
		b.nodes[op.ID], b.bytes[op.ID] = *op.New, []byte("data")
		secret := &operation{ID: uid(), ConfigVersion: op.ConfigVersion, Action: "download", Direction: "download", Path: ".pkp/login.json", Stage: "download-intent"}
		r.record.Operations = []*operation{secret, op}
		if nested {
			r.record.Operations = []*operation{{ID: uid(), Action: "keep-both", Local: &Node{Directory: true}, Stage: "keep-directory", ConfigVersion: op.ConfigVersion, Children: r.record.Operations}}
		}
		if err := m.Remove(t.Context(), pair.ID); err != nil || len(m.List()) != 0 || b.writes != 1 || b.nodes[op.ID].Name != "public" || !op.Committed || secret.Committed {
			t.Fatalf("nested=%t: mixed settlement: %v writes=%d", nested, err, b.writes)
		}
		if _, err := os.Lstat(filepath.Join(root, ".pkp-sync")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old staging retained: %v", err)
		}
		var archived pairRecord
		if err := readJSON(filepath.Join(m.opts.Dir, pair.ID, "removed.json"), &archived); err != nil || len(archived.Operations) != 1 || archived.Operations[0].Committed {
			t.Fatalf("private operation recorded as completed: %v", err)
		}
	}
}

func TestSettlementSubmittedPrivateRequiresReview(t *testing.T) {
	for _, stage := range []string{uploadIntent, uploaded, oldRenameIntent, newRenameIntent} {
		t.Run(stage, func(t *testing.T) {
			m, b, root := newTestManager(t)
			c := previewConfig(root)
			c.CloudID = ""
			pair := pairFromPreview(t, m, c)
			r := m.pairs[pair.ID]
			op := &operation{ID: uid(), Path: ".pkp/login.json", Action: "upload", Direction: "upload", Stage: stage, ConfigVersion: configProof(pair.Config)}
			op.Temp = ".pkp-sync-" + op.ID
			if stage != uploadIntent {
				op.New = &Node{ID: "new", Name: op.Temp}
				b.nodes["new"] = *op.New
			}
			if stage == oldRenameIntent || stage == newRenameIntent {
				op.Cloud = &Node{ID: "old", Name: "login.json"}
				b.nodes["old"] = Node{ID: "old", Name: ".pkp-sync-old-" + op.ID}
			}
			r.record.Operations = []*operation{op, {ID: uid(), Path: op.Path, Action: "upload", Stage: done, FileID: "completed"}}
			m.opts.Backend = func(string) (Backend, error) { return nil, ErrOffline }
			results, release := queueRemovals(t, m, pair)
			release()
			for range cap(results) {
				if err := <-results; !errors.Is(err, ErrUnknown) {
					t.Fatalf("queued removal confirmed an unsettled write: %v", err)
				}
			}
			review := m.List()[0].RemovalReview
			if review == nil || review.ID == "" || len(review.Items) != 1 || review.Items[0].Path != op.Path || review.Items[0].Temp != op.Temp || review.Items[0].OldName != b.nodes["old"].Name {
				t.Fatalf("missing recovery names or an already finished write: %+v", review)
			}
			loaded, err := New(m.opts)
			if err != nil || !loaded.List()[0].Paused || loaded.List()[0].RemovalReview == nil || loaded.List()[0].RemovalReview.ID != review.ID {
				t.Fatalf("review not durable: %v", err)
			}
			if err = loaded.RemoveAccount(t.Context(), pair.Account); !errors.Is(err, ErrUnknown) {
				t.Fatalf("withdrawal bypassed review: %v", err)
			}
			r = loaded.pairs[pair.ID]
			r.runMu.Lock()
			err = loaded.ConfirmRemoval(t.Context(), pair.ID, review.ID)
			r.runMu.Unlock()
			if !errors.Is(err, ErrChanged) {
				t.Fatalf("accepted concurrent confirmation: %v", err)
			}
			r.record.Operations[0].FileID = "late-slot"
			if err = loaded.ConfirmRemoval(t.Context(), pair.ID, review.ID); !errors.Is(err, ErrUnknown) {
				t.Fatalf("accepted stale evidence: %v", err)
			}
			current := loaded.List()[0].RemovalReview
			row := loaded.Overview().Pairs[0]
			details := loaded.Details(pair.Account, pair.ID)
			if row.RemovalReviewID != current.ID || row.DetailsVersion == 0 || row.DetailsVersion != details.Version || details.RemovalReview == nil || details.RemovalReview.ID != current.ID || !loaded.Summaries()[0].HasIssues {
				t.Fatalf("replacement review not published: %+v %+v", row, details)
			}
			details.RemovalReview.Items[0].Path = "unrelated"
			if loaded.List()[0].RemovalReview.Items[0].Path != op.Path {
				t.Fatal("review snapshot changed the owned recovery evidence")
			}
			if err = loaded.ConfirmRemoval(t.Context(), pair.ID, review.ID); !errors.Is(err, ErrChanged) {
				t.Fatalf("accepted superseded review: %v", err)
			}
			if err = loaded.ConfirmRemoval(t.Context(), pair.ID, current.ID); err != nil || len(loaded.List()) != 0 || b.writes != 0 {
				t.Fatalf("manual removal: %v writes=%d", err, b.writes)
			}
			var archived pairRecord
			if err = readJSON(filepath.Join(m.opts.Dir, pair.ID, "removed.json"), &archived); err != nil || archived.Operations[0].Committed || archived.Operations[0].FileID != "late-slot" {
				t.Fatalf("manual removal lost evidence: %v", err)
			}
		})
	}
}

func TestSettlementLegacyStageStillRequiresReview(t *testing.T) {
	m, b, root := newTestManager(t)
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".pkp"), 0700); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, root, ".pkp/login.json", "secret")
	writeSyncFile(t, stage, "pending.upload", "secret")
	// A previous client may already have prompted for an unrelated staged file.
	r.record.Pair.Paused, r.record.Removing, r.record.RemovalSettled = true, true, true
	r.record.Operations = []*operation{{ID: "pending", Path: ".pkp/login.json", Action: "upload", Stage: uploadQueued, FileID: "accepted-slot", ConfigVersion: configProof(pair.Config)}}
	if err := m.saveLocked(); err != nil {
		t.Fatal(err)
	}
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || loaded.List()[0].RemovalReview == nil {
		t.Fatalf("legacy marker bypassed review: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(stage, "pending.upload")); err != nil || string(data) != "secret" {
		t.Fatalf("pre-confirmation evidence removed: %v", err)
	}
	id := loaded.List()[0].RemovalReview.ID
	restore := blockManifest(t, loaded)
	err = loaded.ConfirmRemoval(t.Context(), pair.ID, id)
	restore()
	if err == nil || len(loaded.List()) != 1 {
		t.Fatal("failed detach released the relationship")
	}
	if err = loaded.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("ordinary retry acknowledged failed detach: %v", err)
	}
	if err = loaded.ConfirmRemoval(t.Context(), pair.ID, id); err != nil || len(loaded.List()) != 0 || b.writes != 0 {
		t.Fatalf("confirmed retry: %v writes=%d", err, b.writes)
	}
	if data, err := os.ReadFile(filepath.Join(root, ".pkp/login.json")); err != nil || string(data) != "secret" {
		t.Fatalf("lost local original: %v", err)
	}
}

func TestSettlementPrivateChildDoesNotBlockSubmittedSibling(t *testing.T) {
	m, b, root := newTestManager(t)
	writeSyncFile(t, root, "public", "data")
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	public := r.record.Operations[0]
	public.Stage, public.Temp = uploaded, ".pkp-sync-"+public.ID
	public.New = &Node{ID: public.ID, ParentID: pair.CloudID, Name: public.Temp, Size: 4, Hash: public.Local.Hash}
	b.nodes[public.ID], b.bytes[public.ID] = *public.New, []byte("data")
	private := &operation{ID: uid(), Path: ".pkp/login.json", Action: "upload", Direction: "upload", Stage: uploaded, FileID: "private-slot", ConfigVersion: public.ConfigVersion}
	parent := &operation{ID: uid(), Action: "keep-both", Local: &Node{Directory: true}, Stage: "keep-directory", ConfigVersion: public.ConfigVersion, Children: []*operation{private, public}}
	r.record.Operations = []*operation{parent}
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || parent.Committed || private.Committed || !public.Committed || b.nodes[public.ID].Name != "public" {
		t.Fatalf("mixed child removal: %v writes=%d", err, b.writes)
	}
	review := m.List()[0].RemovalReview
	if review == nil || len(review.Items) != 1 || review.Items[0].Path != private.Path {
		t.Fatalf("unexpected review: %+v", review)
	}
	if err := m.ConfirmRemoval(t.Context(), pair.ID, review.ID); err != nil || len(m.List()) != 0 || b.writes != 1 {
		t.Fatalf("sibling repeated or private child replayed: %v writes=%d", err, b.writes)
	}
}

type restrictedSyncRoot struct{ *memoryCloud }

func (restrictedSyncRoot) Root(context.Context, string) (Node, error) { return Node{}, ErrPrivate }

func TestSettlementRestrictedRoot(t *testing.T) {
	for _, phase := range []string{uploadQueued, uploaded} {
		t.Run(phase, func(t *testing.T) {
			m, b, root := newTestManager(t)
			writeSyncFile(t, root, "public", "data")
			pair := pairFromPreview(t, m, previewConfig(root))
			r := m.pairs[pair.ID]
			op := r.record.Operations[0]
			op.Stage, op.Temp = phase, ".pkp-sync-"+op.ID
			stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
			if err != nil {
				t.Fatal(err)
			}
			writeSyncFile(t, stage, op.ID+".upload", "data")
			m.opts.Backend = func(string) (Backend, error) { return restrictedSyncRoot{b}, nil }
			if phase == uploadQueued {
				if err := m.Remove(t.Context(), pair.ID); err != nil || b.writes != 0 || len(m.List()) != 0 {
					t.Fatalf("unsent request blocked removal: %v", err)
				}
			} else {
				op.New = &Node{ID: op.ID, Name: op.Temp, ParentID: pair.CloudID, Size: 4, Hash: op.Local.Hash}
				b.nodes[op.ID], b.bytes[op.ID] = *op.New, []byte("data")
				if err := m.RemoveAccount(t.Context(), pair.Account); !errors.Is(err, ErrPrivate) || len(m.List()) != 1 || b.writes != 0 || r.record.Pair.Error == ErrPrivate.Error() {
					t.Fatalf("unconfirmed write abandoned: %v", err)
				}
				if data, err := os.ReadFile(filepath.Join(stage, op.ID+".upload")); err != nil || string(data) != "data" {
					t.Fatalf("staged upload lost before confirmation: %q %v", data, err)
				}
				m.opts.Backend = func(string) (Backend, error) { return b, nil }
				loaded, err := New(m.opts)
				if err != nil {
					t.Fatal(err)
				}
				if err = loaded.Remove(t.Context(), pair.ID); err != nil || len(loaded.List()) != 0 || b.writes != 1 || b.nodes[op.ID].Name != "public" {
					t.Fatalf("retry after restoring access: %v writes=%d", err, b.writes)
				}
			}
			if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("old staging retained: %v", err)
			}
		})
	}
}

func TestSettlementPreservesUnconfirmedStageUntilRecovered(t *testing.T) {
	m, b, root := newTestManager(t)
	c := previewConfig(root)
	c.CloudID = ""
	pair := pairFromPreview(t, m, c)
	r := m.pairs[pair.ID]
	stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	proof := configProof(pair.Config)
	r.record.Operations = []*operation{
		{ID: "one", Action: "rename", Direction: "download", From: ".pkp/key", Path: ".pkp/KEY", Stage: renameStaged, ConfigVersion: proof},
		{ID: "two", Action: "download", Direction: "download", Path: ".pkp/login.json", Stage: "local-trash-intent", ConfigVersion: proof},
		{ID: "three", Action: "upload", Direction: "upload", Path: ".pkp/identity.json", Stage: uploadIntent, ConfigVersion: proof},
	}
	names := []string{"one.rename", "two.part", "two.part.pkpdownload", "three.upload", "other"}
	for _, name := range names {
		writeSyncFile(t, stage, name, "only copy: "+name)
	}
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || r.record.Pair.RemovalReview == nil || len(r.record.Pair.RemovalReview.Items) != 3 {
		t.Fatalf("missing private recovery review: %v", err)
	}
	confirm := func(m *Manager) error { return m.ConfirmRemoval(t.Context(), pair.ID, r.record.Pair.RemovalReview.ID) }
	if err := confirm(m); !errors.Is(err, ErrUnknown) || len(m.List()) != 1 || !strings.Contains(r.record.Pair.Error, stage) || !strings.Contains(r.record.Pair.Error, "owner.json") {
		t.Fatalf("lost recovery entry: %v", err)
	}
	loaded, err := New(m.opts)
	if err != nil || len(loaded.List()) != 1 || !loaded.List()[0].Paused || !strings.Contains(loaded.List()[0].Error, stage) {
		t.Fatalf("recovery entry missing after restart: %v", err)
	}
	safe := t.TempDir()
	for _, name := range names {
		if name == "other" {
			if err := confirm(loaded); !errors.Is(err, ErrUnknown) || len(loaded.List()) != 1 {
				t.Fatalf("unknown file alone did not prevent releasing the stage: %v", err)
			}
		}
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(safe, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := loaded.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("ordinary retry treated as confirmation: %v", err)
	}
	if err := confirm(loaded); err != nil || len(loaded.List()) != 0 || b.writes != 0 {
		t.Fatalf("retry after recovery: %v", err)
	}
	for _, name := range names {
		if data, err := os.ReadFile(filepath.Join(safe, name)); err != nil || string(data) != "only copy: "+name {
			t.Fatalf("staged original lost: %q %v", data, err)
		}
	}
	pairFromPreview(t, loaded, c)
}

func TestSettlementRequiresOriginalStageOwner(t *testing.T) {
	m, b, root := newTestManager(t)
	c := previewConfig(root)
	c.CloudID = ""
	pair := pairFromPreview(t, m, c)
	r := m.pairs[pair.ID]
	r.record.Operations = []*operation{{ID: uid(), Action: "download", Path: ".pkp/login.json", Stage: "download-intent", ConfigVersion: configProof(pair.Config)}}
	stage, err := syncfs.EnsureStage(r.record.Identity, "foreign")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, syncfs.ErrStageOccupied) || len(m.List()) != 1 {
		t.Fatalf("foreign stage adopted: %v", err)
	}
	if _, err = os.Stat(filepath.Join(stage, "owner.json")); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "unmounted")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, syncfs.ErrRootChanged) || len(m.List()) != 1 || b.writes != 0 {
		t.Fatalf("missing stage on wrong volume treated as settled: %v", err)
	}
}

func TestSettlementRestrictedDownloadRetainsOnlyCopy(t *testing.T) {
	m, b, root := newTestManager(t)
	b.nodes["new"] = Node{ID: "new", ParentID: "root", Name: "new", Size: 3}
	b.bytes["new"] = []byte("new")
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	op := r.record.Operations[0]
	op.Stage = "downloaded"
	stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, stage, op.ID+".part", "new")
	writeSyncFile(t, root, "new", "old")
	m.opts.Backend = func(string) (Backend, error) { return restrictedSyncRoot{b}, nil }
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || len(m.List()) != 1 {
		t.Fatalf("same size misidentified as a duplicate: %v", err)
	}
	if err := os.Rename(filepath.Join(stage, op.ID+".part"), filepath.Join(t.TempDir(), "saved")); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m.opts.Backend = func(string) (Backend, error) { return b, nil }
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.Remove(t.Context(), pair.ID); err != nil || len(loaded.List()) != 0 || b.writes != 0 {
		t.Fatalf("read-only download prevented recovery: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "new")); err != nil || string(data) != "old" {
		t.Fatalf("published a restricted download: %q %v", data, err)
	}
}

func TestSettlementDownload(t *testing.T) {
	for _, phase := range []string{"download-intent", "downloaded", "local-trash-intent", "local-install-intent"} {
		t.Run(phase, func(t *testing.T) {
			m, b, root := newTestManager(t)
			b.nodes["file"] = Node{ID: "file", ParentID: "root", Name: "file", Size: 3}
			b.bytes["file"] = []byte("new")
			writeSyncFile(t, root, "waiting", "must not upload")
			pair := pairFromPreview(t, m, previewConfig(root))
			r := m.pairs[pair.ID]
			var op *operation
			for _, o := range r.record.Operations {
				if o.Action == "download" {
					op = o
				}
			}
			op.Stage = phase
			if phase != "download-intent" {
				stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
				if err != nil {
					t.Fatal(err)
				}
				writeSyncFile(t, stage, op.ID+".part", "new")
			}
			if phase == "local-trash-intent" || phase == "local-install-intent" {
				// The old file was already moved away when the process stopped.
				op.Local = new(file("file", "old-id", "a"))
			}
			r.record.Pair.Paused, r.record.Removing = true, true
			if err := m.saveLocked(); err != nil {
				t.Fatal(err)
			}
			m, err := New(m.opts)
			if err != nil {
				t.Fatal(err)
			}
			if err = m.RemoveAccount(t.Context(), pair.Account); err != nil || len(m.List()) != 0 {
				t.Fatalf("remove with pending %s: %v", phase, err)
			}
			if data, err := os.ReadFile(filepath.Join(root, "file")); err != nil || string(data) != "new" {
				t.Fatalf("missing replacement: %q %v", data, err)
			}
			if len(b.nodes) != 1 || phase == "download-intent" && b.writes != 1 || phase != "download-intent" && b.writes != 0 {
				t.Fatalf("started a pending upload or repeated the download: %+v writes=%d", b.nodes, b.writes)
			}
		})
	}
}

func TestSettlementRejectsDamagedReplacement(t *testing.T) {
	m, b, pair, node, local := completedFixture(t)
	r := m.pairs[pair.ID]
	before := r.record.Baseline[node.Name]
	b.bytes[node.ID] = []byte("new")
	node.Size, node.Version, node.Path = 3, "new-version", node.Name
	node.Hash, _ = b.Hash(t.Context(), node)
	b.nodes[node.ID] = node
	op := &operation{ID: uid(), ConfigVersion: configProof(pair.Config), Action: "download", Direction: "download", Stage: "downloaded", Path: node.Name, Local: before.Local, Cloud: &node}
	r.record.Operations = []*operation{op}
	stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	trash := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.trash = func(name string) error {
		if err := os.Rename(name, filepath.Join(trash, node.Name)); err != nil {
			return err
		}
		cancel()
		return nil
	}
	writeSyncFile(t, stage, op.ID+".part", "bad")
	if err = m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrChanged) || len(m.List()) != 1 || b.writes != 0 {
		t.Fatalf("unverified replacement accepted: %v", err)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "verified sync original" {
		t.Fatalf("original moved before stage verification: %q %v", data, err)
	}
	writeSyncFile(t, stage, op.ID+".part", "new")
	if err = m.Remove(ctx, pair.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation after moving old version: %v", err)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "new" {
		t.Fatalf("cancellation left the destination empty: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(trash, node.Name)); err != nil || string(data) != "verified sync original" {
		t.Fatalf("prior version lost: %q %v", data, err)
	}
	if err = m.Remove(t.Context(), pair.ID); err != nil || len(m.List()) != 0 || b.writes != 0 {
		t.Fatalf("replacement retry: %v", err)
	}
}

type slotCloud struct {
	*memoryCloud
	slot string
}

func (b *slotCloud) Upload(ctx context.Context, req UploadRequest, progress func(int64, int64)) (Node, error) {
	if req.FileID != b.slot || string(req.Grant) != `{"slot":true}` {
		return Node{}, ErrUnknown
	}
	req.ID = req.FileID
	return b.memoryCloud.Upload(ctx, req, progress)
}

func TestSettlementUploadAndMkdir(t *testing.T) {
	for _, phase := range []string{"upload-ready", "upload-intent", "late-completion", "uploaded", "mkdir-ready", "mkdir-intent", "mkdir-created"} {
		t.Run(phase, func(t *testing.T) {
			m, b, root := newTestManager(t)
			dir := phase == "mkdir-ready" || phase == "mkdir-intent" || phase == "mkdir-created"
			if dir {
				if err := os.Mkdir(filepath.Join(root, "x"), 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				writeSyncFile(t, root, "x", "data")
			}
			pair := pairFromPreview(t, m, previewConfig(root))
			r := m.pairs[pair.ID]
			op := r.record.Operations[0]
			op.Temp, op.Stage = ".pkp-sync-"+op.ID, phase
			n := Node{ID: "slot", Directory: dir, ParentID: pair.CloudID, Name: op.Temp, Path: op.Path, Size: op.Local.Size, Hash: op.Local.Hash}
			writes := 1
			switch phase {
			case "upload-ready", "mkdir-ready":
				if err := m.Remove(t.Context(), pair.ID); err != nil || len(m.List()) != 0 || b.writes != 0 || len(b.nodes) != 0 {
					t.Fatalf("removal submitted a previously unsent create: %v writes=%d", err, b.writes)
				}
				return
			case "upload-intent", "late-completion":
				op.Stage, op.FileID, op.Grant = "upload-intent", n.ID, []byte(`{"slot":true}`)
				m.opts.Backend = func(string) (Backend, error) { return &slotCloud{b, n.ID}, nil }
				if phase == "upload-intent" {
					stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
					if err != nil {
						t.Fatal(err)
					}
					writeSyncFile(t, stage, op.ID+".upload", "data")
					n.Phase = "PENDING"
					writes = 2
				}
				b.nodes[n.ID], b.bytes[n.ID] = n, []byte("data")
			case "mkdir-intent":
				if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || b.writes != 0 {
					t.Fatalf("unknown directory creation replayed: %v", err)
				}
				b.nodes[n.ID] = n
			default:
				op.New = &n
				b.nodes[n.ID], b.bytes[n.ID] = n, []byte("data")
			}
			if err := m.Remove(t.Context(), pair.ID); err != nil || len(m.List()) != 0 {
				t.Fatalf("failed to settle %s: %v", phase, err)
			}
			if len(b.nodes) != 1 || b.writes != writes {
				t.Fatalf("unexpected replay: %+v, writes=%d", b.nodes, b.writes)
			}
			for _, node := range b.nodes {
				if node.Name != "x" || node.Directory != dir || !dir && string(b.bytes[node.ID]) != "data" {
					t.Fatalf("wrong published object: %+v", node)
				}
			}
		})
	}
}

func TestSettlementCloudReplacementChecksBeforeMove(t *testing.T) {
	m, b, pair, old, local := completedFixture(t)
	r := m.pairs[pair.ID]
	writeSyncFile(t, filepath.Dir(local), old.Name, "new")
	current, err := m.local(t.Context(), r, old.Name)
	if err != nil {
		t.Fatal(err)
	}
	newFile := Node{ID: "new", ParentID: pair.CloudID, Name: ".pkp-sync-next", Path: old.Name, Size: current.Size, Hash: current.Hash}
	op := &operation{ID: "next", Temp: newFile.Name, ConfigVersion: configProof(pair.Config), Action: "upload", Direction: "upload", Stage: "uploaded", Path: old.Name, Local: current, Cloud: r.record.Baseline[old.Name].Cloud, New: &newFile}
	r.record.Operations = []*operation{op}
	b.nodes[newFile.ID], b.bytes[newFile.ID] = newFile, []byte("bad")
	if err := m.RemoveAccount(t.Context(), pair.Account); !errors.Is(err, ErrChanged) || b.writes != 0 || b.nodes[old.ID].Name != old.Name {
		t.Fatalf("moved original for a damaged upload: %v, %+v", err, b.nodes)
	}
	b.bytes[newFile.ID] = []byte("new")
	if err := m.RemoveAccount(t.Context(), pair.Account); err != nil || len(m.List()) != 0 {
		t.Fatalf("retry: %v", err)
	}
	if len(b.nodes) != 1 || b.nodes[newFile.ID].Name != old.Name || b.writes != 3 {
		t.Fatalf("replacement not published exactly once: %+v, writes=%d", b.nodes, b.writes)
	}
}

type uncertainDelete struct{ *memoryCloud }

func (b uncertainDelete) Trashed(context.Context, string) (bool, error) { return false, nil }
func (b uncertainDelete) Trash(context.Context, Node, string) error {
	b.writes++
	return ErrUnknown
}

func TestSettlementUnconfirmedTrash(t *testing.T) {
	m, b, pair, node, local := completedFixture(t)
	r := m.pairs[pair.ID]
	r.record.Operations = []*operation{{ID: uid(), Action: "trash", Direction: "upload", ConfigVersion: configProof(pair.Config), Path: node.Name, Cloud: r.record.Baseline[node.Name].Cloud, Stage: "trash-intent"}}
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrChanged) || b.writes != 0 {
		t.Fatalf("ignored a restored source: %v", err)
	}
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	m.opts.Backend = func(string) (Backend, error) { return uncertainDelete{b}, nil }
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || b.writes != 1 {
		t.Fatalf("expected uncertain deletion: %v, writes=%d", err, b.writes)
	}
	m, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || b.writes != 1 {
		t.Fatalf("replayed an unconfirmed deletion: %v, writes=%d", err, b.writes)
	}
	delete(b.nodes, node.ID)
	if err = m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || b.writes != 1 || len(m.List()) != 1 {
		t.Fatalf("lost evidence for an unconfirmed deletion: %v", err)
	}
	m.opts.Backend = func(string) (Backend, error) { return b, nil }
	if err := m.RemoveAccount(t.Context(), pair.Account); err != nil || b.writes != 1 || len(m.List()) != 0 {
		t.Fatalf("confirmed deletion was not reconciled: %v, writes=%d", err, b.writes)
	}
}

func TestSettlementUnknownLocalDeletion(t *testing.T) {
	m, b, pair, node, local := completedFixture(t)
	r := m.pairs[pair.ID]
	r.record.Operations = []*operation{{ID: uid(), Action: "trash", Direction: "download", ConfigVersion: configProof(pair.Config), Path: node.Name, Local: r.record.Baseline[node.Name].Local, Stage: "trash-intent"}}
	delete(b.nodes, node.ID)
	m.trash = func(string) error { t.Fatal("replayed a local deletion"); return nil }
	if err := os.Rename(local, filepath.Join(t.TempDir(), "trashed")); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || len(m.List()) != 1 {
		t.Fatalf("absence alone treated as a successful trash: %v", err)
	}
	writeSyncFile(t, filepath.Dir(local), node.Name, "verified sync original")
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrChanged) || len(m.List()) != 1 {
		t.Fatalf("accepted a replacement with identical bytes: %v", err)
	}
}

func TestSettlementRemovalDoesNotStartSingleFileRestore(t *testing.T) {
	for _, stage := range []string{planned, uploadQueued, uploadIntent} {
		t.Run(stage, func(t *testing.T) {
			m, b, root := newTestManager(t)
			writeSyncFile(t, root, "waiting", "local")
			pair := pairFromPreview(t, m, previewConfig(root))
			r := m.pairs[pair.ID]
			child := r.record.Operations[0]
			parent := &operation{ID: uid(), Action: "keep-both", Path: child.Path, Local: child.Local, Stage: planned, ConfigVersion: child.ConfigVersion, Children: []*operation{child}}
			child.ID, child.Stage = parent.ID+"-restore", stage
			child.Temp = ".pkp-sync-" + child.ID
			r.record.Operations = []*operation{parent}
			m.opts.Backend = func(string) (Backend, error) { return uploadReceipt{memoryCloud: b}, nil }
			if err := m.Remove(t.Context(), pair.ID); err != nil || b.writes != 0 || len(m.List()) != 0 || parent.Committed {
				t.Fatalf("started or committed an unsent restore: %v writes=%d", err, b.writes)
			}
		})
	}
}

func TestSettlementDirectoryRemovalOnlyFinishesSubmittedChildren(t *testing.T) {
	m, b, root := newTestManager(t)
	for _, name := range []string{"published", "waiting", "unsent"} {
		writeSyncFile(t, root, name, "data")
	}
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	dir := &operation{ID: uid(), Action: "keep-both", Stage: "keep-directory", Local: &Node{Directory: true}, ConfigVersion: configProof(pair.Config), Children: r.record.Operations}
	for _, child := range dir.Children {
		child.Temp = ".pkp-sync-" + child.ID
		switch child.Path {
		case "published":
			child.Stage = uploaded
			child.New = &Node{ID: child.ID, Name: child.Temp, ParentID: pair.CloudID, Size: 4, Hash: child.Local.Hash}
			b.nodes[child.ID], b.bytes[child.ID] = *child.New, []byte("data")
		case "waiting":
			child.Stage = uploadQueued
		}
	}
	r.record.Operations = []*operation{dir}
	if err := m.RemoveAccount(t.Context(), pair.Account); err != nil {
		t.Fatal(err)
	}
	var archived pairRecord
	if err := readJSON(filepath.Join(m.opts.Dir, pair.ID, "removed.json"), &archived); err != nil {
		t.Fatal(err)
	}
	if len(archived.Operations) != 1 || archived.Operations[0].Committed || len(b.nodes) != 1 || b.writes != 1 {
		t.Fatalf("replayed unfinished directory or recorded false success: %+v writes=%d", archived.Operations, b.writes)
	}
	for _, n := range b.nodes {
		if n.Name != "published" {
			t.Fatalf("wrong child published: %+v", n)
		}
	}
}

func TestSettlementKeepBothAfterPreserve(t *testing.T) {
	m, b, root := newTestManager(t)
	writeSyncFile(t, root, "x", "local")
	b.nodes["cloud"], b.bytes["cloud"] = Node{ID: "cloud", ParentID: "root", Name: "x", Size: 5}, []byte("cloud")
	pair := pairFromPreview(t, m, previewConfig(root))
	issue := pair.Issues[0]
	r := m.pairs[pair.ID]
	preserved := *issue.Cloud
	preserved.Path, preserved.Name = issue.KeepName, issue.KeepName
	b.nodes[preserved.ID] = preserved
	op := &operation{ID: issue.ID, Action: "keep-both", Path: issue.Path, From: issue.KeepName, Local: issue.Local, Cloud: issue.Cloud, New: &preserved, Stage: "keep-source", ConfigVersion: configProof(pair.Config)}
	r.record.Operations = []*operation{op}
	if err := m.BeginEdit(t.Context(), pair.ID); err != nil {
		t.Fatal(err)
	}
	if len(r.record.Operations) != 0 || len(m.List()[0].Issues) != 0 || b.nodes[op.ID+"-source"].Name != "x" || string(b.bytes[op.ID+"-source"]) != "local" {
		t.Fatalf("conflict was not resolved: %+v", b.nodes)
	}
	if data, err := os.ReadFile(filepath.Join(root, issue.KeepName)); err != nil || string(data) != "cloud" {
		t.Fatalf("missing preserved version: %q %v", data, err)
	}
}

func TestSettlementCaseRename(t *testing.T) {
	m, b, pair, node, local := completedFixture(t)
	r := m.pairs[pair.ID]
	// Canonically equivalent spellings collide under both case policies.
	from, to := "e\u0301", "é"
	stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(local, filepath.Join(stage, "case.rename")); err != nil {
		t.Fatal(err)
	}
	base := r.record.Baseline[node.Name]
	cloud := *base.Cloud
	cloud.Name, cloud.Path = to, to
	b.nodes[node.ID] = cloud
	r.record.Operations = []*operation{{ID: "case", ConfigVersion: configProof(pair.Config), Action: "rename", Direction: "download", Stage: "rename-staged", Path: to, From: from, Local: base.Local, Cloud: &cloud}}
	if err = m.Remove(t.Context(), pair.ID); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(local), to)); err != nil || string(data) != "verified sync original" || b.writes != 0 {
		t.Fatalf("rename lost staged version: %q %v", data, err)
	}
}

func TestSettlementEditReleasesOnlyFailedHold(t *testing.T) {
	m, b, root := newTestManager(t)
	writeSyncFile(t, root, "x", "data")
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	op := r.record.Operations[0]
	op.Stage, op.Temp = "upload-intent", ".pkp-sync-"+op.ID
	if err := m.BeginEdit(t.Context(), pair.ID); !errors.Is(err, ErrUnknown) || b.writes != 0 {
		t.Fatalf("unknown upload repeated: %v", err)
	}
	b.nodes[op.ID] = Node{ID: op.ID, ParentID: "root", Name: op.Temp, Size: 4}
	b.bytes[op.ID] = []byte("data")
	m.reconcile(r)
	if b.nodes[op.ID].Name != op.Path || b.writes != 1 {
		t.Fatalf("failed edit blocked recovery or repeated upload: %+v, writes=%d", b.nodes, b.writes)
	}
	if err := m.BeginEdit(t.Context(), pair.ID); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, root, "waiting", "data")
	b.failList = ErrOffline
	if _, err := m.Preview(t.Context(), pair.Config); !errors.Is(err, ErrOffline) {
		t.Fatalf("expected offline edit preview: %v", err)
	}
	b.failList = nil
	m.reconcile(r)
	if b.writes != 1 {
		t.Fatal("failed rescan released an existing edit")
	}
	m.CancelPreview(pair.ID)
	m.reconcile(r)
	if len(b.nodes) != 2 {
		t.Fatal("cancel did not resume the edited relationship")
	}
}

func TestSettlementWithdrawalKeepsSiblingEdit(t *testing.T) {
	m, b, root := newTestManager(t)
	first := previewConfig(root)
	first.ID = "a"
	writeSyncFile(t, root, "x", "data")
	pairFromPreview(t, m, first)
	m.ctx = nil // Do not start a background loop for the second test pair.
	other := previewConfig(t.TempDir())
	other.ID, other.CloudID = "b", "other"
	pairFromPreview(t, m, other)
	if err := m.BeginEdit(t.Context(), other.ID); err != nil {
		t.Fatal(err)
	}
	preview, err := m.Preview(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	op := m.pairs[first.ID].record.Operations[0]
	op.Stage, op.Temp = "upload-intent", ".pkp-sync-"+op.ID
	if err = m.RemoveAccount(t.Context(), first.Account); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown operation did not block account withdrawal: %v", err)
	}
	if _, _, err = m.Start(t.Context(), preview.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("preview from withdrawn generation survived: %v", err)
	}
	writeSyncFile(t, other.LocalPath, "waiting", "data")
	m.reconcile(m.pairs[other.ID])
	if b.writes != 0 || len(m.List()) != 2 {
		t.Fatal("withdrawal released the sibling's edit")
	}
	m.CancelPreview(other.ID)
	m.reconcile(m.pairs[other.ID])
	if b.writes != 2 || len(b.nodes) != 1 {
		t.Fatal("canceling invalidated preview by pair did not release the edit")
	}
}

func TestSettlementAbortedSiblingPreview(t *testing.T) {
	m, b, root := newTestManager(t)
	first := previewConfig(root)
	first.ID = "a"
	writeSyncFile(t, root, "x", "data")
	pairFromPreview(t, m, first)
	m.ctx = nil
	other := previewConfig(t.TempDir())
	other.ID, other.CloudID = "b", "other"
	pairFromPreview(t, m, other)
	op := m.pairs[first.ID].record.Operations[0]
	op.Stage, op.Temp = "upload-intent", ".pkp-sync-"+op.ID
	entered, resume := holdScan(t, m, b)
	result := make(chan error, 1)
	go func() { _, err := m.Preview(t.Context(), other); result <- err }()
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("preview did not start: %v", err)
	}
	err := m.RemoveAccount(t.Context(), first.Account)
	close(resume)
	if !errors.Is(err, ErrUnknown) || !errors.Is(<-result, context.Canceled) {
		t.Fatalf("did not invalidate previous edit: %v", err)
	}
	writeSyncFile(t, other.LocalPath, "waiting", "data")
	m.reconcile(m.pairs[other.ID])
	if b.writes != 2 || len(b.nodes) != 1 {
		t.Fatal("aborted preview left sibling editing")
	}
}

func TestSettlementWithdrawalDuringEdit(t *testing.T) {
	m, b, root := newTestManager(t)
	writeSyncFile(t, root, "x", "data")
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	op := r.record.Operations[0]
	op.Stage, op.Temp = uploaded, ".pkp-sync-"+op.ID
	op.New = &Node{ID: op.ID, ParentID: pair.CloudID, Name: op.Temp, Path: op.Path, Size: op.Local.Size, Hash: op.Local.Hash}
	b.nodes[op.ID], b.bytes[op.ID] = *op.New, []byte("data")
	entered, resume := holdScan(t, m, b)
	result := make(chan error, 1)
	go func() { result <- m.BeginEdit(t.Context(), pair.ID) }()
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("edit never reached pending work: %v", err)
	}
	m.mu.Lock()
	cancel := r.cancel
	withdrawn := make(chan struct{})
	r.cancel = func() { cancel(); close(withdrawn) }
	m.mu.Unlock()
	removed := make(chan error, 1)
	go func() { removed <- m.RemoveAccount(t.Context(), pair.Account) }()
	select {
	case <-withdrawn:
	case err := <-removed:
		t.Fatalf("removal did not cancel the edit: %v", err)
	}
	close(resume)
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("edit published during removal: %v", err)
	}
	if err := <-removed; err != nil || len(m.List()) != 0 || b.writes != 1 || b.nodes[op.ID].Name != "x" {
		t.Fatalf("pending upload not settled exactly once: %v, %+v, writes=%d", err, b.nodes, b.writes)
	}
}

type blockingSyncRoot struct {
	*memoryCloud
	entered chan struct{}
}

func (b *blockingSyncRoot) Root(ctx context.Context, id string) (Node, error) {
	close(b.entered)
	<-ctx.Done()
	return Node{}, ctx.Err()
}

func TestSettlementRespectsPauseAndClose(t *testing.T) {
	m, b, root := newTestManager(t)
	writeSyncFile(t, root, "x", "data")
	pair := pairFromPreview(t, m, previewConfig(root))
	r := m.pairs[pair.ID]
	op := r.record.Operations[0]
	op.Stage, op.Temp = uploaded, ".pkp-sync-"+op.ID
	op.New = &Node{ID: op.ID, ParentID: pair.CloudID, Name: op.Temp, Path: op.Path, Size: op.Local.Size, Hash: op.Local.Hash}
	b.nodes[op.ID], b.bytes[op.ID] = *op.New, []byte("data")
	if err := m.Pause(t.Context(), pair.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := m.BeginEdit(t.Context(), pair.ID); !errors.Is(err, context.Canceled) || b.writes != 0 {
		t.Fatalf("edit dispatched while paused: %v, writes=%d", err, b.writes)
	}
	backend := &blockingSyncRoot{b, make(chan struct{})}
	m.opts.Backend = func(string) (Backend, error) { return backend, nil }
	result := make(chan error, 1)
	go func() { result <- m.Remove(t.Context(), pair.ID) }()
	select {
	case <-backend.entered:
	case err := <-result:
		t.Fatalf("removal never reached root validation: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) || b.writes != 0 {
		t.Fatalf("shutdown did not cancel settlement: %v", err)
	}
	m.opts.Backend = func(string) (Backend, error) { return b, nil }
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if err = loaded.Remove(t.Context(), pair.ID); err != nil || b.writes != 1 || b.nodes[op.ID].Name != "x" {
		t.Fatalf("failed to resume after shutdown: %v, %+v", err, b.nodes)
	}
}

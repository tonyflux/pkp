package foldersync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tonyflux/pkp/internal/syncfs"
)

func TestSyncRenameFinishesInterruptedCloudMove(t *testing.T) {
	for _, changed := range []bool{false, true} {
		m, b, pair, node, source := completedFixture(t)
		r := m.pairs[pair.ID]
		base := r.record.Baseline[node.Name]
		folder := Node{ID: "dest", Name: "folder", Path: "folder", ParentID: pair.CloudID, Directory: true}
		b.nodes[folder.ID], r.record.Snapshot.Cloud[folder.Path] = folder, folder
		if err := os.Mkdir(filepath.Join(pair.LocalPath, "folder"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(source, filepath.Join(pair.LocalPath, "folder", "new.bin")); err != nil {
			t.Fatal(err)
		}
		node.ParentID = folder.ID
		b.nodes[node.ID] = node
		if changed {
			b.bytes[node.ID] = []byte("different")
		}
		r.record.Operations = []*operation{{ID: uid(), Action: "rename", Direction: "upload", From: node.Name, Path: "folder/new.bin", Local: base.Local, Cloud: base.Cloud, ConfigVersion: configProof(pair.Config), Stage: renameIntent}}
		err := m.BeginEdit(t.Context(), pair.ID)
		if changed {
			if !errors.Is(err, ErrChanged) || b.writes != 0 || b.nodes[node.ID].Name != node.Name {
				t.Fatalf("renamed modified intermediate object: %v %+v", err, b.nodes)
			}
		} else if err != nil || b.writes != 1 || b.nodes[node.ID].Name != "new.bin" || r.record.Baseline["folder/new.bin"].Cloud == nil {
			t.Fatalf("move did not settle: %v %+v", err, b.nodes)
		}
	}
}

func TestSyncRenameRejectsSameBytesReplacement(t *testing.T) {
	for _, phase := range []string{"original", "case", "staged", "recovered", "done"} {
		t.Run(phase, func(t *testing.T) {
			m, b, pair, node, local := completedFixture(t)
			r := m.pairs[pair.ID]
			base := r.record.Baseline[node.Name]
			cloud := *base.Cloud
			cloud.Name, cloud.Path = "renamed", "renamed"
			op := &operation{ID: uid(), Action: "rename", Direction: "download", From: node.Name, Path: cloud.Name, Local: base.Local, Cloud: &cloud, ConfigVersion: configProof(pair.Config), Stage: renameIntent}
			root := filepath.Dir(local)
			if err := os.Rename(local, filepath.Join(t.TempDir(), "saved")); err != nil {
				t.Fatal(err)
			}
			where := local
			switch phase {
			case "case", "staged":
				op.From, op.Path = "e\u0301", "é"
				cloud.Name, cloud.Path = op.Path, op.Path
				where = filepath.Join(root, op.From)
				if phase == "staged" {
					stage, err := syncfs.EnsureStage(r.record.Identity, pair.ID)
					if err != nil {
						t.Fatal(err)
					}
					where, op.Stage = filepath.Join(stage, op.ID+".rename"), renameStaged
				}
			case "done", "recovered":
				where = filepath.Join(root, op.Path)
				if phase == "done" {
					op.Stage = done
				}
			}
			writeSyncFile(t, filepath.Dir(where), filepath.Base(where), "verified sync original")
			b.nodes[node.ID] = cloud
			r.record.Operations = []*operation{op}
			if err := m.BeginEdit(t.Context(), pair.ID); !errors.Is(err, ErrChanged) && !errors.Is(err, ErrUnknown) {
				t.Fatalf("accepted a replacement: %v", err)
			}
			if _, err := os.Stat(where); err != nil || b.writes != 0 || len(r.record.Operations) != 1 || r.record.Baseline[node.Name].Local == nil {
				t.Fatal("moved an unrelated file or advanced the original baseline")
			}
		})
	}
}

func TestSyncRenameDirectoryChecksBothTrees(t *testing.T) {
	for _, change := range []string{"none", "root", "child", "additional", "cloud", "missing"} {
		t.Run(change, func(t *testing.T) {
			m, b, root := newTestManager(t)
			original := filepath.Join(root, "before")
			if err := os.Mkdir(original, 0700); err != nil {
				t.Fatal(err)
			}
			writeSyncFile(t, original, "item", "data")
			dir := Node{ID: "dir", Name: "before", ParentID: "root", Directory: true}
			b.nodes[dir.ID] = dir
			b.nodes["item"] = Node{ID: "item", Name: "item", ParentID: "dir", Size: 4}
			b.bytes["item"] = []byte("data")
			pair := pairFromPreview(t, m, previewConfig(root))
			r := m.pairs[pair.ID]
			dir.Name, dir.Path = "after", "after"
			b.nodes[dir.ID] = dir
			r.record.Operations = []*operation{{ID: uid(), Action: "rename", Direction: "download", From: "before", Path: "after", Stage: renameIntent, Local: r.record.Baseline["before"].Local, Cloud: &dir, ConfigVersion: configProof(pair.Config)}}
			switch change {
			case "root":
				backup := filepath.Join(t.TempDir(), "backup")
				if err := os.Rename(original, backup); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(original, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(filepath.Join(backup, "item"), filepath.Join(original, "item")); err != nil {
					t.Fatal(err)
				}
			case "child":
				if err := os.Rename(filepath.Join(original, "item"), filepath.Join(t.TempDir(), "backup")); err != nil {
					t.Fatal(err)
				}
				writeSyncFile(t, original, "item", "data")
			case "additional":
				writeSyncFile(t, original, "new", "different")
			case "cloud":
				b.bytes["item"] = []byte("edit")
			case "missing":
				delete(b.nodes, "item")
				if err := os.Remove(filepath.Join(original, "item")); err != nil {
					t.Fatal(err)
				}
			}
			err := m.BeginEdit(t.Context(), pair.ID)
			if change == "none" {
				if err != nil || r.record.Baseline["after/item"].Cloud == nil || r.record.Baseline["before/item"].Local != nil {
					t.Fatalf("valid directory rename refused: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrChanged) || b.writes != 0 {
				t.Fatalf("accepted changed tree: %v", err)
			}
			if _, err = os.Stat(original); err != nil || r.record.Baseline["before/item"].Local == nil {
				t.Fatal("moved or committed a changed tree")
			}
		})
	}
}

func TestSyncRenameSkipsOnlyRegularSystemMetadata(t *testing.T) {
	for _, extra := range []string{".DS_Store", "user.part", "metadata-directory"} {
		t.Run(extra, func(t *testing.T) {
			m, b, root := newTestManager(t)
			original := filepath.Join(root, "before")
			if err := os.Mkdir(original, 0700); err != nil {
				t.Fatal(err)
			}
			if extra == "metadata-directory" {
				if err := os.Mkdir(filepath.Join(original, ".DS_Store"), 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				writeSyncFile(t, original, extra, "metadata")
			}
			dir := Node{ID: "dir", Name: "before", ParentID: "root", Directory: true}
			b.nodes[dir.ID] = dir
			pair := pairFromPreview(t, m, previewConfig(root))
			r := m.pairs[pair.ID]
			dir.Name = "after"
			b.nodes[dir.ID] = dir
			m.reconcile(r)
			if extra == ".DS_Store" {
				data, err := os.ReadFile(filepath.Join(root, "after", extra))
				if err != nil || string(data) != "metadata" || r.record.Baseline["after"].Local == nil {
					t.Fatalf("directory with metadata failed to move: %v %+v", err, m.List())
				}
			} else if _, err := os.Stat(original); err != nil {
				t.Fatal("moved an excluded user entry")
			}
			for _, op := range r.record.Operations {
				if op.started() {
					t.Fatal("ignored content left a started move blocking edits")
				}
			}
		})
	}
}

type verifiedUpload struct {
	*memoryCloud
	change bool
	hashes int
}

func (b *verifiedUpload) Hash(ctx context.Context, n Node) (string, error) {
	b.hashes++
	return b.memoryCloud.Hash(ctx, n)
}

func (b *verifiedUpload) Upload(ctx context.Context, req UploadRequest, progress func(int64, int64)) (Node, error) {
	n, err := b.memoryCloud.Upload(ctx, req, progress)
	if err != nil {
		return Node{}, err
	}
	n.Hash, err = b.Hash(ctx, n)
	if b.change {
		updated := n
		updated.Version += "changed"
		b.nodes[n.ID], b.bytes[n.ID] = updated, []byte("edit")
	}
	return n, err
}

func TestSyncUploadReusesVerifiedVersionUntilRename(t *testing.T) {
	for _, change := range []bool{false, true} {
		m, b, root := newTestManager(t)
		writeSyncFile(t, root, "item", "data")
		pair := pairFromPreview(t, m, previewConfig(root))
		r := m.pairs[pair.ID]
		backend := &verifiedUpload{memoryCloud: b, change: change}
		err := m.execute(t.Context(), r, backend, r.record.Operations[0])
		if change {
			if !errors.Is(err, ErrUnknown) || b.writes != 1 || backend.hashes != 2 {
				t.Fatalf("new version not rechecked: %v writes=%d hashes=%d", err, b.writes, backend.hashes)
			}
		} else if err != nil || backend.hashes != 2 || r.record.Baseline["item"].Cloud == nil {
			t.Fatalf("expected verification on upload and after rename only: %v hashes=%d", err, backend.hashes)
		}
	}
}

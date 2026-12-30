package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/foldersync"
	"github.com/tonyflux/pkp/internal/lanshare"
)

func TestSyncPrivateRootSkippedBeforeHashAndDownload(t *testing.T) {
	files := map[string]drive.File{
		"private": {ID: "private", Name: ".pkp", Kind: drive.KindFolder},
		"backup":  {ID: "backup", Name: "backup", Kind: drive.KindFolder, ParentID: "private"},
		"key":     {ID: "key", Name: "login.json", Kind: drive.KindFile, ParentID: "backup", Phase: drive.PhaseComplete},
		"safe":    {ID: "safe", Name: ".pkp-archive", Kind: drive.KindFolder},
		"other":   {ID: "other", Name: ".pkp", Kind: drive.KindFolder, ParentID: "safe"},
	}
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		q := r.URL.Query()
		if r.URL.Path == "/drive/v1/files:batchGet" {
			var page drive.FileList
			for _, id := range q["ids"] {
				page.Files = append(page.Files, files[id])
			}
			_ = json.NewEncoder(w).Encode(page)
			return
		}
		if r.URL.Path == "/drive/v1/files" {
			parent := q.Get("parent_id")
			if parent == "private" || parent == "backup" || parent == drive.WholeTree {
				t.Errorf("scanned unauthorized parent %q", parent)
			}
			var page drive.FileList
			for _, file := range files {
				if file.ParentID == parent {
					page.Files = append(page.Files, file)
				}
			}
			_ = json.NewEncoder(w).Encode(page)
			return
		}
		file, ok := files[strings.TrimPrefix(r.URL.Path, "/drive/v1/files/")]
		if !ok || q.Get("usage") != "" {
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(file)
	})
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	s, _ := svc.active()
	for _, id := range []string{"private", "backup"} {
		if _, err := svc.SyncFolders(s.key, id); !errors.Is(err, foldersync.ErrPrivate) {
			t.Fatalf("private sync root %q: %v", id, err)
		}
		if _, err := svc.SyncFolderTrail(s.key, id); !errors.Is(err, foldersync.ErrPrivate) {
			t.Fatalf("private trail %q: %v", id, err)
		}
	}
	preview, err := svc.SyncPreview("private", foldersync.Config{Account: s.key, LocalPath: t.TempDir(), Mode: foldersync.Download})
	if err != nil || preview.Directories != 2 || preview.Downloads != 0 || preview.Blocked {
		t.Fatalf("whole-drive sync: %+v %v", preview, err)
	}
	b, err := svc.syncBackend(s.key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if nodes, err := b.List(ctx, ""); err != nil || len(nodes) != 2 || nodes[0].Name != ".pkp" && nodes[1].Name != ".pkp" {
		t.Fatalf("lost credential directory name reservation: %+v %v", nodes, err)
	}
	if choices, err := svc.SyncFolders(s.key, ""); err != nil || len(choices) != 1 || choices[0].ID != "safe" {
		t.Fatalf("picker exposed credentials: %+v %v", choices, err)
	}
	if choices, err := svc.SyncFolders(s.key, "safe"); err != nil || len(choices) != 1 || choices[0].ID != "other" {
		t.Fatalf("picker hid nested namesake: %+v %v", choices, err)
	}
	if _, err := b.List(ctx, "backup"); !errors.Is(err, foldersync.ErrPrivate) {
		t.Fatalf("listed descendants: %v", err)
	}
	key := syncNode(files["key"])
	if _, err := b.Hash(ctx, key); !errors.Is(err, foldersync.ErrPrivate) {
		t.Fatalf("hash bypassed private ancestor: %v", err)
	}
	if _, err := b.Mkdir(ctx, "backup", "unsafe", "op"); !errors.Is(err, foldersync.ErrPrivate) {
		t.Fatalf("mkdir bypassed private ancestor: %v", err)
	}
	if _, err := b.Rename(ctx, key, "unsafe", "op"); !errors.Is(err, foldersync.ErrPrivate) {
		t.Fatalf("rename bypassed private ancestor: %v", err)
	}
	if _, err := b.Move(ctx, syncNode(files["safe"]), "backup", "unsafe", "op"); !errors.Is(err, foldersync.ErrPrivate) {
		t.Fatalf("move bypassed private destination: %v", err)
	}
	if err := b.Trash(ctx, key, "op"); !errors.Is(err, foldersync.ErrPrivate) {
		t.Fatalf("trash bypassed private ancestor: %v", err)
	}
}

func TestSyncDeepDownloadsBatchLiveAncestors(t *testing.T) {
	body := []byte("verified contents")
	var moved, moveDuringDownload atomic.Bool
	var batches, singles, transfers atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		transfers.Add(1)
		if moveDuringDownload.Load() {
			moved.Store(true)
		}
		http.ServeContent(w, r, "file", time.Unix(1, 0), bytes.NewReader(body))
	}))
	t.Cleanup(cdn.Close)
	files := map[string]drive.File{
		"private": {ID: "private", Name: ".pkp", Kind: drive.KindFolder},
	}
	parent := ""
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		files[id] = drive.File{ID: id, ParentID: parent, Name: id, Kind: drive.KindFolder}
		parent = id
	}
	for _, id := range []string{"one", "two"} {
		files[id] = drive.File{ID: id, ParentID: parent, Name: id, Kind: drive.KindFile, Size: drive.Int64(len(body)), Phase: drive.PhaseComplete, ModifiedTime: "v1"}
	}
	get := func(id string) drive.File {
		f := files[id]
		if id == "a" && moved.Load() {
			f.ParentID = "private"
		}
		return f
	}
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		q := r.URL.Query()
		if r.URL.Path == "/drive/v1/files:batchGet" {
			batches.Add(1)
			var page drive.FileList
			for _, id := range q["ids"] {
				page.Files = append(page.Files, get(id))
			}
			_ = json.NewEncoder(w).Encode(page)
			return
		}
		f := get(strings.TrimPrefix(r.URL.Path, "/drive/v1/files/"))
		if q.Get("usage") == string(drive.UsageFetch) {
			f.WebContentLink = cdn.URL
		} else {
			singles.Add(1)
		}
		_ = json.NewEncoder(w).Encode(f)
	})
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	s, _ := svc.active()
	b, err := svc.syncBackend(s.key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := b.Root(ctx, parent); err != nil || singles.Swap(0) != 5 {
		t.Fatalf("cold folder discovery: %v", err)
	}
	dir := t.TempDir()
	download := func(id string) error {
		return b.Download(ctx, syncNode(files["one"]), filepath.Join(dir, id), filepath.Join(dir, id+"-checkpoint"), id, nil)
	}
	if err := download("first"); err != nil {
		t.Fatal(err)
	}
	if n := batches.Swap(0); n != 2 || singles.Load() != 0 {
		t.Fatalf("five-level download: batches=%d singles=%d", n, singles.Load())
	}
	want := sha256.Sum256(body)
	if sum, err := b.Hash(ctx, syncNode(files["two"])); err != nil || sum != hex.EncodeToString(want[:]) {
		t.Fatalf("sibling hash: %s %v", sum, err)
	}
	if n := batches.Swap(0); n != 3 || singles.Load() != 0 {
		t.Fatalf("sibling hash: batches=%d singles=%d", n, singles.Load())
	}
	moveDuringDownload.Store(true)
	if err := download("moved"); !errors.Is(err, foldersync.ErrPrivate) {
		t.Fatalf("move during transfer: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "moved")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published unauthorized staged file: %v", err)
	}
	before := transfers.Load()
	if _, err := b.Hash(ctx, syncNode(files["two"])); !errors.Is(err, foldersync.ErrPrivate) || transfers.Load() != before {
		t.Fatalf("stale authorization downloaded a sibling: err=%v transfers=%d", err, transfers.Load()-before)
	}
}

func TestLANCloudReusesPublishedSyncOriginalWithoutNewTransfers(t *testing.T) {
	body := bytes.Repeat([]byte("verified synchronized original\x00"), 256)
	var transfers atomic.Int64
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		transfers.Add(1)
		http.ServeContent(w, r, "clip.bin", time.Unix(1, 0), bytes.NewReader(body))
	}))
	defer cdn.Close()
	var mu sync.Mutex
	files := map[string]drive.File{
		"root":    {ID: "root", Kind: drive.KindFolder, Name: "Shared", UserID: "u"},
		"private": {ID: "private", Kind: drive.KindFolder, Name: "Private", UserID: "u"},
		// Deliberately no server MD5: the committed sync baseline supplies SHA-256 proof.
		"clip": {ID: "clip", ParentID: "root", Kind: drive.KindFile, Name: "clip.bin", UserID: "u", Size: drive.Int64(len(body)), Phase: drive.PhaseComplete, ModifiedTime: "2026-11-01T00:00:00Z"},
	}
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/drive/v1/files" {
			page := drive.FileList{Files: []drive.File{}}
			for _, file := range files {
				if file.ParentID == r.URL.Query().Get("parent_id") {
					page.Files = append(page.Files, file)
				}
			}
			_ = json.NewEncoder(w).Encode(page)
			return
		}
		file, ok := files[strings.TrimPrefix(r.URL.Path, "/drive/v1/files/")]
		if !ok {
			http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
			return
		}
		if file.ID == "clip" {
			file.Links = map[string]drive.Link{"application/octet-stream": {URL: cdn.URL, Expire: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}
		}
		_ = json.NewEncoder(w).Encode(file)
	})
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	account, _ := svc.active()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.SyncPreview("lan-original", foldersync.Config{Account: account.key, LocalPath: root, CloudID: "root", Mode: foldersync.Download, Name: "LAN originals"})
	if err != nil {
		t.Fatal(err)
	}
	started, err := svc.SyncStart(preview.ID)
	if err != nil || started.Pair == nil || started.Preview != nil {
		t.Fatalf("sync start: %+v %v", started, err)
	}
	pairID := started.Pair.ID
	deadline := time.Now().Add(20 * time.Second)
	for {
		state, err := svc.SyncOverview()
		pairs := state.Pairs
		if err != nil {
			t.Fatal(err)
		}
		if len(pairs) == 1 && pairs[0].State == "idle" && pairs[0].LastSuccess != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sync did not publish the original: %+v", pairs)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := svc.SyncPause(pairID, true); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(root, "clip.bin")
	if got, err := os.ReadFile(local); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("sync original differs: %v", err)
	}
	beforeTransfers := transfers.Load()
	cloud := &lanCloud{drive: svc}
	ctx := context.Background()
	listed, err := cloud.List(ctx, account.key, "root", "", "u")
	if err != nil || len(listed) != 1 || !listed[0].NeedsVerification || listed[0].Ready {
		t.Fatalf("unverified sync original listed incorrectly: %+v %v", listed, err)
	}
	original, err := cloud.Resolve(ctx, account.key, "root", "clip", "u")
	if err != nil || !original.Entry.Ready || original.LocalPath != local || original.LocalVersion == "" {
		t.Fatalf("published sync original not reused: %+v %v", original, err)
	}
	if transfers.Load() != beforeTransfers {
		t.Fatal("sharing downloaded an original already supplied by synchronization")
	}
	if len(account.downloadQueue().List()) != 0 {
		t.Fatal("sync/share reuse created an ordinary desktop download")
	}
	state, _ := svc.SyncOverview()
	if len(state.Pairs) != 1 || !state.Pairs[0].Paused {
		t.Fatal("shared access changed the owner's paused synchronization")
	}
	// An unchanged mtime and size must not allow a modified local original through the proof cache.
	info, err := os.Stat(local)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, bytes.Repeat([]byte{'x'}, len(body)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(local, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if changed, err := cloud.Resolve(ctx, account.key, "root", "clip", "u"); err != nil || changed.Entry.Ready {
		t.Fatalf("modified sync bytes remained ready: %+v %v", changed, err)
	}
	if err := os.WriteFile(local, body, 0600); err != nil {
		t.Fatal(err)
	}
	if restored, err := cloud.Resolve(ctx, account.key, "root", "clip", "u"); err != nil || !restored.Entry.Ready {
		t.Fatalf("restored original was not reverified: %+v %v", restored, err)
	}
	other := seedSession(t, svc, "other@example.com")
	if source, err := cloud.Resolve(ctx, other.key, "root", "clip", "u"); err != nil || source.Entry.Ready {
		t.Fatalf("different account borrowed sync originals: %+v %v", source, err)
	}
	if source, err := cloud.Resolve(ctx, account.key, "root", "clip", "u"); err != nil || !source.Entry.Ready {
		t.Fatalf("foreground account switch changed the shared source: %+v %v", source, err)
	}
	mu.Lock()
	changed := files["clip"]
	changed.ModifiedTime = "2026-11-02T00:00:00Z"
	files["clip"] = changed
	mu.Unlock()
	if source, err := cloud.Resolve(ctx, account.key, "root", "clip", "u"); err != nil || source.Entry.Ready {
		t.Fatalf("stale cloud generation borrowed a previous sync original: %+v %v", source, err)
	}
	mu.Lock()
	changed.ParentID = "private"
	files["clip"] = changed
	mu.Unlock()
	if _, err := cloud.Resolve(ctx, account.key, "root", "clip", "u"); !errors.Is(err, errLANScope) {
		t.Fatalf("local sync copy bypassed live scope revocation: %v", err)
	}
	if err := svc.SyncRemove(pairID); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(local); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("removing sync deleted the original: %v", err)
	}
	if token, err := lanshare.LocalVersion(local); err != nil || token == "" {
		t.Fatalf("retained original became inaccessible: %v", err)
	}
}

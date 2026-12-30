package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tonyflux/pkp/internal/drive"
	"golang.org/x/text/unicode/norm"
)

func shortcutLookupID(r *http.Request) string {
	q := r.URL.Query()
	var filters drive.Filters
	if r.Method != http.MethodGet || r.URL.Path != "/drive/v1/files" || q.Get("parent_id") != drive.WholeTree ||
		json.Unmarshal([]byte(q.Get("filters")), &filters) != nil || filters["trashed"]["eq"] != false {
		return ""
	}
	id, _ := filters["id"]["eq"].(string)
	return id
}

func shortcutFixture(t *testing.T, lookup func(string) drive.File) (*DriveService, *accountSession) {
	t.Helper()
	d := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		id := shortcutLookupID(r)
		if id == "" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(drive.FileList{Files: []drive.File{lookup(id)}})
	})
	d.vault = &memoryVault{}
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	s, _ := d.active()
	return d, s
}

func shortcutVideo(id string) drive.File {
	return drive.File{ID: id, UserID: "u", Kind: drive.KindFile, Name: "film.mkv", Phase: drive.PhaseComplete}
}

func exportOne(ctx context.Context, d *DriveService, account, id, dir string) (string, error) {
	d.mu.RLock()
	seq := d.shortcutID + 1
	d.mu.RUnlock()
	r, err := d.ExportShortcuts(ctx, seq, []ShortcutItem{{account, id}}, dir)
	if err == nil && r.Error != "" {
		err = errors.New(r.Error)
	}
	if err == nil && r.Stopped != "" {
		err = errors.New(r.Stopped)
	}
	return r.Filename, err
}

type shortcutEvents struct {
	previewTestWindow
	steps []ShortcutProgress
}

func (w *shortcutEvents) EmitEvent(name string, args ...any) bool {
	if name == EventShortcutProgress {
		w.steps = append(w.steps, args[0].(ShortcutProgress))
	}
	return false
}

func TestShortcutBatchSharedAncestors(t *testing.T) {
	var calls atomic.Int32
	d, s := shortcutFixture(t, func(id string) drive.File {
		calls.Add(1)
		if parent, ok := map[string]string{"a": "b", "b": "c", "c": "d", "d": ""}[id]; ok {
			return drive.File{ID: id, Kind: drive.KindFolder, Name: id, ParentID: parent}
		}
		f := shortcutVideo(id)
		f.Name, f.ParentID = id+".bin", "a"
		return f
	})
	items := make([]ShortcutItem, 100)
	for i := range items {
		items[i] = ShortcutItem{s.key, fmt.Sprint(i)}
	}
	dir := t.TempDir()
	r, err := d.ExportShortcuts(t.Context(), 1, items, dir)
	if err != nil || r.Created != len(items) || r.FailedIndex != -1 || calls.Load() != 104 {
		t.Fatalf("%+v err=%v requests=%d", r, err, calls.Load())
	}
	t.Logf("%d shortcuts, %d live metadata requests", r.Created, calls.Load())
	if _, err := exportOne(t.Context(), d, s.key, "new", dir); err != nil || calls.Load() != 109 {
		t.Fatalf("ancestry leaked into a later batch: %v requests=%d", err, calls.Load())
	}
}

func TestShortcutBatchProofAndProgress(t *testing.T) {
	var parents, targets atomic.Int32
	d, a := shortcutFixture(t, func(id string) drive.File {
		if id == "shared" {
			return drive.File{ID: id, Name: id, Kind: drive.KindFolder, Trashed: parents.Add(1) > 2}
		}
		targets.Add(1)
		f := shortcutVideo(id)
		f.ParentID = "shared"
		return f
	})
	b := seedSession(t, d, "other@example.com")
	w := &shortcutEvents{}
	dir := t.TempDir()
	items := []ShortcutItem{{a.key, "one"}, {b.key, "one"}, {a.key, "two"}, {a.key, "shared"}, {a.key, "three"}}
	r, err := d.ExportShortcuts(previewTestContext(w), 1, items, dir)
	if err != nil || r.Created != 3 || r.FailedIndex != 3 || r.Error == "" || r.Filename != "film (2).mkv"+shortcutExtension("video") {
		t.Fatalf("partial result: %+v, %v", r, err)
	}
	if r.Processed != 5 || r.Stopped != "" || len(w.steps) == 0 || w.steps[0].Done != 1 || parents.Load() != 4 || targets.Load() != 4 {
		t.Fatalf("events=%v ancestor requests=%d targets=%d", w.steps, parents.Load(), targets.Load())
	}
	for i, p := range w.steps {
		if p.ID != 1 || p.Done >= len(items) || i > 0 && p.Done <= w.steps[i-1].Done {
			t.Fatalf("progress: %+v", w.steps)
		}
	}
	if _, err := d.ResolveShortcut(t.Context(), filepath.Join(dir, r.Filename)); err == nil {
		t.Fatal("reused proof after export")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 3 {
		t.Fatalf("unexpected published files: %v %v", files, err)
	}
}

func TestShortcutPublishRejectsLateCollision(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	stage, dest := t.TempDir(), t.TempDir()
	from, err := os.Open(stage)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	to, err := os.Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer to.Close()
	name, key := "kept.pkp", randomLocalID()
	path := filepath.Join(dest, name)
	if err := os.WriteFile(filepath.Join(stage, key), []byte("staged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	b := shortcutBatch{config: shortcutPath(d.configDir), directory: shortcutPath(dest), src: from, dst: to}
	b.private, err = shortcutRoot(b.config)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if b.records != nil {
			b.records.Close()
		}
		b.private.Close()
	}()
	record := shortcutRecord{Key: key, Account: s.key, Owner: "u", ID: "one", Kind: drive.KindFile, Location: shortcutLocation(path)}
	if err := d.saveShortcut(t.Context(), &b, shortcutAccount(s), record, name); !errors.Is(err, os.ErrExist) {
		t.Fatalf("publish collision: %v", err)
	}
	if _, err := os.Stat(filepath.Join(d.configDir, "shortcuts-"+s.key, key)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan record: %v", err)
	}
	removeStageDir(to, name)
	if body, err := os.ReadFile(path); err != nil || string(body) != "keep" {
		t.Fatalf("replacement lost: %q %v", body, err)
	}
}

func TestShortcutBatchNoPublishOnRecordFailure(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	if err := os.WriteFile(filepath.Join(d.configDir, "shortcuts-"+s.key), []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	r, err := d.ExportShortcuts(t.Context(), 1, []ShortcutItem{{s.key, "one"}, {s.key, "two"}}, dir)
	if err != nil || r.Created != 0 || r.FailedIndex != 0 || r.Error == "" {
		t.Fatalf("failure not reported: %+v %v", r, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("orphan files: %v %v", files, err)
	}
}

func TestShortcutLiveAccountAndLocation(t *testing.T) {
	ctx := t.Context()
	var moved atomic.Bool
	d, s := shortcutFixture(t, func(id string) drive.File {
		if id == "folder" {
			return drive.File{ID: id, Kind: drive.KindFolder, Name: "New", UserID: "u"}
		}
		f := shortcutVideo(id)
		if moved.Load() {
			f.Name, f.ParentID = "renamed.mkv", "folder"
		}
		return f
	})
	other := seedSession(t, d, "second@example.com")
	dir := t.TempDir()
	suffix := shortcutExtension("video")
	if err := os.WriteFile(filepath.Join(dir, "film.mkv"+suffix), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := exportOne(ctx, d, s.key, "private-object", dir)
	if err != nil || name != "film (1).mkv"+suffix {
		t.Fatalf("export: %q, %v", name, err)
	}
	if old, err := os.ReadFile(filepath.Join(dir, "film.mkv"+suffix)); err != nil || string(old) != "keep" {
		t.Fatalf("overwrote existing file: %q %v", old, err)
	}
	path := filepath.Join(dir, name)
	body, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(body), s.key) || strings.Contains(string(body), "private-object") || strings.Contains(string(body), dir) {
		t.Fatalf("non-opaque export: %q %v", body, err)
	}
	moved.Store(true)
	got, err := d.ResolveShortcut(ctx, path)
	if err != nil || got.Account != s.key || got.Confirm || got.Entry.ID != "private-object" || got.Entry.Name != "renamed.mkv" || got.Entry.ParentID != "folder" || !got.Entry.Playable || !d.isCurrent(other) {
		t.Fatalf("live target: %+v %v", got, err)
	}
	copyPath := filepath.Join(dir, "copy"+suffix)
	if err := os.WriteFile(copyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ResolveShortcut(ctx, copyPath); err != nil || !got.Confirm || got.Account != s.key {
		t.Fatalf("unconfirmed copy: %+v %v", got, err)
	}
	foreign := &DriveService{configDir: t.TempDir(), accounts: []*accountSession{s}}
	if _, err := foreign.ResolveShortcut(ctx, copyPath); !errors.Is(err, errShortcutInvalid) {
		t.Fatalf("other computer accepted reference: %v", err)
	}
	folder, err := exportOne(ctx, d, s.key, "folder", dir)
	if err != nil {
		t.Fatal(err)
	}
	if target, err := d.ResolveShortcut(ctx, filepath.Join(dir, folder)); err != nil || !target.Entry.Folder {
		t.Fatalf("folder: %+v, %v", target, err)
	}
	client, _ := s.api()
	d.expire(s, client)
	if target, err := d.ResolveShortcut(ctx, path); err != nil || target.Account != s.key || target.Entry.ID != "" || !d.isCurrent(other) {
		t.Fatalf("expected reauth for original account only: %+v %v", target, err)
	}
	s.mu.Lock()
	s.rec.UserID = "different-owner"
	s.mu.Unlock()
	if _, err := d.ResolveShortcut(ctx, path); !errors.Is(err, errShortcutInvalid) {
		t.Fatalf("different owner offered reauth: %v", err)
	}
	seedSession(t, d, "user@example.com")
	if got, err := d.ResolveShortcut(ctx, path); err != nil || got.Entry.ID != "private-object" {
		t.Fatalf("same owner after reauthentication: %+v %v", got, err)
	}
	if _, err := d.RemoveAccount(s.key); err != nil {
		t.Fatal(err)
	}
	seedSession(t, d, "user@example.com")
	if _, err := d.ResolveShortcut(ctx, path); !errors.Is(err, errShortcutInvalid) {
		t.Fatalf("removed account's reference revived: %v", err)
	}
}

func TestShortcutRename(t *testing.T) {
	d, s := shortcutFixture(t, func(id string) drive.File {
		if id == "folder" {
			return drive.File{ID: id, Name: "Original", Kind: drive.KindFolder, UserID: "u"}
		}
		return shortcutVideo(id)
	})
	other := seedSession(t, d, "second@example.com")
	for _, id := range []string{"movie", "folder"} {
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			name, err := exportOne(t.Context(), d, s.key, id, dir)
			if err != nil {
				t.Fatal(err)
			}
			original := filepath.Join(dir, name)
			path := original
			check := func(file string, confirm bool) {
				t.Helper()
				q := NewExternalOpenService()
				q.OpenArgs([]string{"pkp", file}, dir)
				pending := q.Pending(t.Context(), 0)
				if len(pending) != 1 || pending[0].Kind != "shortcut" {
					t.Fatalf("lost shortcut launch: %+v", pending)
				}
				got, err := d.ResolveShortcut(t.Context(), pending[0].Value)
				if err != nil || got.Confirm != confirm || got.Remember != "" || got.Account != s.key || !d.isCurrent(other) ||
					got.Entry.ID != id || got.Entry.Folder != (id == "folder") || got.Entry.Playable != (id == "movie") {
					t.Fatalf("%s: %+v %v", file, got, err)
				}
			}
			for _, base := range []string{"自定义 01 # Café", "又改名了 (2)"} {
				next := filepath.Join(dir, base+filepath.Ext(name))
				if err := os.Rename(path, next); err != nil {
					t.Fatal(err)
				}
				path = next
				check(path, false)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(original, data, 0o600); err != nil {
				t.Fatal(err)
			}
			check(original, true) // A copy reusing the old name isn't the original.
			moved := filepath.Join(t.TempDir(), filepath.Base(path))
			if err := os.Rename(path, moved); err != nil {
				t.Fatal(err)
			}
			check(moved, true)
		})
	}
}

func TestShortcutExportNameCanBeReopened(t *testing.T) {
	d, s := shortcutFixture(t, func(id string) drive.File {
		f := shortcutVideo(id)
		f.Name = "A\u2028B\u007fC.mkv"
		return f
	})
	dir := t.TempDir()
	name, err := exportOne(t.Context(), d, s.key, "film", dir)
	if err != nil || !NewExternalOpenService().OpenFile(name, dir) {
		t.Fatalf("unopenable export: %q, %v", name, err)
	}
	if got, err := d.ResolveShortcut(t.Context(), filepath.Join(dir, name)); err != nil || got.Entry.ID != "film" {
		t.Fatalf("could not reopen export: %+v %v", got, err)
	}
}

func TestShortcutFinderSpelling(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Finder document events")
	}
	d, s := shortcutFixture(t, func(id string) drive.File {
		return drive.File{ID: id, Kind: drive.KindFolder, Name: "ビデオ · Café", UserID: "u"}
	})
	dir := t.TempDir()
	name, err := exportOne(t.Context(), d, s.key, "folder", dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	finder := filepath.Join(dir, norm.NFD.String(name))
	if _, err := os.Stat(finder); errors.Is(err, os.ErrNotExist) {
		t.Skip("normalization-sensitive filesystem")
	}
	if target, err := d.ResolveShortcut(t.Context(), finder); err != nil || target.Confirm || target.Entry.ID != "folder" {
		t.Fatalf("Finder spelling was treated as a copy: %+v %v", target, err)
	}
	moved := filepath.Join(t.TempDir(), name)
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if target, err := d.ResolveShortcut(t.Context(), moved); err != nil || !target.Confirm {
		t.Fatalf("real location change ignored: %+v %v", target, err)
	}
}

func TestShortcutDesktopFolderWithoutDetail(t *testing.T) {
	d := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		folder := drive.File{ID: "folder", Kind: drive.KindFolder, UserID: "u", Name: "Season 1", Phase: drive.PhaseComplete}
		film := shortcutVideo("film")
		film.ParentID = folder.ID
		var page drive.FileList
		switch shortcutLookupID(r) {
		case "folder":
			page.Files = []drive.File{folder}
		case "film":
			page.Files = []drive.File{film}
		case "ambiguous":
			page.Files = []drive.File{shortcutVideo("ambiguous"), film}
		case "paginated":
			page.Files, page.NextPageToken = []drive.File{shortcutVideo("paginated")}, "more"
		case "gone":
			page.Files = []drive.File{}
		case "busy":
			http.Error(w, `{"error":"rate_limited"}`, http.StatusTooManyRequests)
			return
		default:
			http.Error(w, `{"error":"internal","error_code":13}`, http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(page)
	})
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	s, _ := d.active()
	dir := filepath.Join(t.TempDir(), "Desktop")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name, err := exportOne(t.Context(), d, s.key, "folder", dir)
	if err != nil || name != "Season 1"+shortcutExtension("folder") {
		t.Fatalf("export: %q %v", name, err)
	}
	got, err := d.ResolveShortcut(t.Context(), filepath.Join(dir, name))
	if err != nil || got.Confirm || !got.Entry.Folder || got.Entry.ID != "folder" {
		t.Fatalf("resolve: %+v %v", got, err)
	}
	main, browser := shortcutWindows(d, s, got.Entry.ID)
	if child, err := d.ShortcutChild(previewTestContext(main), browser.ID(), got.Entry.ID, "film"); err != nil || child.Account != s.key || !child.Entry.Playable {
		t.Fatalf("child: %+v %v", child, err)
	}
	for _, id := range []string{"gone", "ambiguous", "paginated", "busy", "unavailable"} {
		_, err := exportOne(t.Context(), d, s.key, id, dir)
		if err == nil || (id == "busy" || id == "unavailable") && err.Error() == errShortcutCloud.Error() {
			t.Fatalf("%s: %v", id, err)
		}
		if id == "unavailable" && !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("missing service status: %v", err)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != name {
		t.Fatalf("desktop: %v %v", files, err)
	}
}

func TestShortcutLiveRevalidation(t *testing.T) {
	var state atomic.Value
	state.Store("")
	d, s := shortcutFixture(t, func(id string) drive.File {
		f := shortcutVideo(id)
		f.ParentID = "parent"
		if id == "parent" {
			f.ParentID, f.Kind = "", drive.KindFolder
			switch state.Load() {
			case "parent deleted":
				f.Trashed = true
			case "parent cycle":
				f.ParentID = "file"
			case "foreign parent":
				f.UserID = "foreign"
			}
			return f
		}
		switch state.Load() {
		case "replacement":
			f.ID = "another"
		case "trashed":
			f.Trashed = true
		case "changed kind":
			f.Kind = drive.KindFolder
		case "another owner":
			f.UserID = "foreign"
		case "unfinished":
			f.Phase = drive.PhaseRunning
		case "nested":
			f.Name = "hidden.PKP"
		case "shell link":
			f.Name = "nested.LNK. "
		}
		return f
	})
	dir := t.TempDir()
	name, err := exportOne(t.Context(), d, s.key, "file", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, situation := range []string{"parent deleted", "parent cycle", "foreign parent", "replacement", "trashed", "changed kind", "another owner", "unfinished", "nested", "shell link"} {
		state.Store(situation)
		if target, err := d.ResolveShortcut(t.Context(), filepath.Join(dir, name)); err == nil || target.Entry.ID != "" {
			t.Fatalf("%s was accepted: %+v %v", situation, target, err)
		}
	}
}

func TestShortcutRejectsUntrustedInput(t *testing.T) {
	var calls atomic.Int32
	d, s := shortcutFixture(t, func(id string) drive.File {
		calls.Add(1)
		return shortcutVideo(id)
	})
	dir := t.TempDir()
	name, err := exportOne(t.Context(), d, s.key, "movie", dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	calls.Store(0)
	for _, file := range []string{dir, "file://" + filepath.ToSlash(path), `\\server\share\test.pkp`, "//example.com/file.pkp", "../movie.pkp", dir + "/../" + filepath.Base(dir) + "/" + name} {
		if _, err := d.ResolveShortcut(t.Context(), file); err == nil {
			t.Fatalf("unsafe path accepted: %q", file)
		}
	}
	bad := filepath.Join(dir, "bad.pkp")
	for _, raw := range []string{string(data) + "\n", "https://example.com", shortcutMagic + strings.Repeat("../", 10) + "aa", shortcutMagic + strings.Repeat("0", 32), strings.Repeat("x", 65536)} {
		if err := os.WriteFile(bad, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := d.ResolveShortcut(t.Context(), bad); err == nil {
			t.Fatal("accepted forged shortcut")
		}
	}
	link := filepath.Join(dir, "link"+filepath.Ext(name))
	if err := os.Symlink(path, link); err == nil {
		if _, err := d.ResolveShortcut(t.Context(), link); err == nil {
			t.Fatal("followed symlink")
		}
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err == nil {
		if _, err := d.ResolveShortcut(t.Context(), filepath.Join(alias, name)); err == nil {
			t.Fatal("followed parent symlink")
		}
		if _, err := exportOne(t.Context(), d, s.key, "movie", alias); err == nil {
			t.Fatal("exported through parent symlink")
		}
	}
	if err := os.Link(path, filepath.Join(dir, "hard.pkp")); err == nil {
		if _, err := d.ResolveShortcut(t.Context(), path); err == nil {
			t.Fatal("accepted hard link")
		}
	}
	for _, id := range []string{"", "*", "..", "../movie", "https://example.com"} {
		if _, err := exportOne(t.Context(), d, s.key, id, dir); err == nil {
			t.Fatalf("unsafe id accepted: %q", id)
		}
	}
	if _, err := exportOne(t.Context(), d, "", "movie", dir); err == nil {
		t.Fatal("fell back to foreground account")
	}
	d.appLock = &AppLockService{locked: true}
	if _, err := d.ResolveShortcut(t.Context(), path); !errors.Is(err, errAppLocked) {
		t.Fatalf("locked resolve: %v", err)
	}
	if _, err := exportOne(t.Context(), d, s.key, "movie", dir); !errors.Is(err, errAppLocked) {
		t.Fatalf("locked export: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("untrusted input reached the cloud %d times", calls.Load())
	}
}

func TestShortcutRemovalDuringExport(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	d, s := shortcutFixture(t, func(id string) drive.File {
		close(started)
		<-release
		return shortcutVideo(id)
	})
	dir := t.TempDir()
	done := make(chan error, 1)
	go func(ctx context.Context) {
		_, err := exportOne(ctx, d, s.key, "movie", dir)
		done <- err
	}(t.Context())
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("export ended before metadata verification: %v", err)
	}
	_, err := d.RemoveAccount(s.key)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("pending export survived account removal")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("stale shortcut: %v %v", files, err)
	}
}

func TestShortcutCategories(t *testing.T) {
	for _, tc := range []struct{ name, category string }{
		{"folder.mp4", "folder"}, {"photo.jpg", "image"}, {"film.mkv", "video"}, {"song.flac", "audio"},
		{"book.pdf", "document"}, {"data.zip", "archive"}, {"data.bin", "other"},
	} {
		file := shortcutVideo("id")
		file.Name = tc.name
		if tc.category == "folder" {
			file.Kind = drive.KindFolder
		}
		entry := toEntry(file)
		if got := shortcutCategory(&entry); got != tc.category {
			t.Errorf("%s classified as %s", tc.name, got)
		}
		if runtime.GOOS == "linux" && shortcutExtension(tc.category) != "."+tc.category+".pkp" {
			t.Errorf("missing Linux icon suffix: %s", tc.category)
		}
	}
}

func TestShortcutLegacyFile(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	path := shortcutPath(filepath.Join(t.TempDir(), "old.mkv.pkp"))
	key := randomLocalID()
	dir := filepath.Join(d.configDir, "shortcuts-"+s.key)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(shortcutRecord{Key: key, Account: s.key, Owner: "u", ID: "old", Kind: drive.KindFile, Location: shortcutLocation(path)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, key), body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("PKP1:"+key), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ResolveShortcut(t.Context(), path); err != nil || got.Confirm || got.Account != s.key || got.Entry.ID != "old" {
		t.Fatalf("legacy file: %+v %v", got, err)
	}
	renamed := filepath.Join(filepath.Dir(path), "新名字.pkp")
	if err := os.Rename(path, renamed); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ResolveShortcut(t.Context(), renamed); err != nil || got.Confirm || got.Entry.ID != "old" {
		t.Fatalf("legacy file did not upgrade on original open: %+v %v", got, err)
	}
}

func TestShortcutApprovalExpiresWithLogin(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	dir := t.TempDir()
	name, err := exportOne(t.Context(), d, s.key, "movie", dir)
	if err != nil {
		t.Fatal(err)
	}
	path := shortcutPath(filepath.Join(dir, name))
	_, old, _, err := d.localShortcut(path)
	if err != nil {
		t.Fatal(err)
	}
	old.Location, old.Origin = shortcutLocation(filepath.Join(dir, "previous.pkp")), ""
	body, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.configDir, "shortcuts-"+s.key, old.Key), body, 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := d.ResolveShortcut(t.Context(), path)
	if err != nil || first.Remember == "" {
		t.Fatalf("missing original review: %+v %v", first, err)
	}
	client, _ := s.api()
	signIn(t, d, SignInRequest{Login: "user@example.com", Password: "pw"})
	if live, _ := s.api(); live != client {
		t.Fatal("expected online sign-in to reuse the current client")
	}
	if _, err := d.RememberShortcut(t.Context(), path, first.Remember); err != errShortcutInvalid {
		t.Fatalf("approval survived online sign-in: %v", err)
	}
	first, err = d.ResolveShortcut(t.Context(), path)
	if err != nil || first.Remember == "" {
		t.Fatalf("missing review after sign-in: %+v %v", first, err)
	}
	d.expire(s, client)
	if got, err := d.ResolveShortcut(t.Context(), path); err != nil || got.Account != s.key || got.Entry.ID != "" || got.Confirm {
		t.Fatalf("opening should request login for owner: %+v %v", got, err)
	}
	if got, err := d.RememberShortcut(t.Context(), path, first.Remember); err != nil || got.Account != s.key || got.Entry.ID != "" || got.Remember != "" || got.Confirm {
		t.Fatalf("binding should request login for owner: %+v %v", got, err)
	}
	seedSession(t, d, "user@example.com")
	if _, err := d.RememberShortcut(t.Context(), path, first.Remember); err != errShortcutInvalid {
		t.Fatalf("approval survived session expiry: %v", err)
	}
	fresh, err := d.ResolveShortcut(t.Context(), path)
	if err != nil || !fresh.Confirm || fresh.Remember == "" {
		t.Fatalf("missing fresh confirmation: %+v %v", fresh, err)
	}
	if got, err := d.RememberShortcut(t.Context(), path, fresh.Remember); err != nil || got.Confirm || got.Entry.ID != old.ID {
		t.Fatalf("fresh approval failed: %+v %v", got, err)
	}
}

func TestShortcutLegacyRenameApproval(t *testing.T) {
	d, s := shortcutFixture(t, shortcutVideo)
	dir := t.TempDir()
	path := filepath.Join(dir, "自定义.pkp")
	key := randomLocalID()
	private := filepath.Join(d.configDir, "shortcuts-"+s.key)
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(shortcutRecord{Key: key, Account: s.key, Owner: "u", ID: "old", Kind: drive.KindFile, Location: shortcutLocation(filepath.Join(dir, "old.pkp"))})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(private, key), body, 0o600); err != nil {
		t.Fatal(err)
	}
	data := []byte(shortcutMagic + key)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := d.ResolveShortcut(t.Context(), path)
	if err != nil || !got.Confirm || got.Remember == "" || got.Entry.ID != "old" {
		t.Fatalf("legacy rename not reviewed: %+v %v", got, err)
	}
	kept := filepath.Join(dir, "kept.pkp")
	if err := os.Rename(path, kept); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RememberShortcut(t.Context(), path, got.Remember); !errors.Is(err, errShortcutInvalid) {
		t.Fatalf("approved a swapped file: %v", err)
	}
	got, err = d.ResolveShortcut(t.Context(), path)
	if err != nil || !got.Confirm || got.Remember == "" {
		t.Fatalf("review was bypassed: %+v %v", got, err)
	}
	if accepted, err := d.RememberShortcut(t.Context(), path, got.Remember); err != nil || accepted.Confirm || accepted.Entry.ID != "old" {
		t.Fatalf("approval failed: %+v %v", accepted, err)
	}
	newPath := filepath.Join(dir, "再改一次.pkp")
	if err := os.Rename(path, newPath); err != nil {
		t.Fatal(err)
	}
	if got, err := d.ResolveShortcut(t.Context(), newPath); err != nil || got.Confirm || got.Entry.ID != "old" {
		t.Fatalf("approval was not remembered: %+v %v", got, err)
	}
	if got, err := d.ResolveShortcut(t.Context(), kept); err != nil || !got.Confirm || got.Remember != "" {
		t.Fatalf("approval extended to a second file: %+v %v", got, err)
	}
}

// Local lookup only: no HTTP, index, application startup, or background jobs.
func BenchmarkShortcutLocalResolve(b *testing.B) {
	d := &DriveService{configDir: b.TempDir(), accounts: []*accountSession{{key: "account"}}}
	key := "0123456789abcdef0123456789abcdef"
	path := filepath.Join(b.TempDir(), "film.mkv.pkp")
	dir := filepath.Join(d.configDir, "shortcuts-account")
	if err := os.Mkdir(dir, 0o700); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(shortcutMagic+key), 0o600); err != nil {
		b.Fatal(err)
	}
	path = shortcutPath(path)
	body, err := json.Marshal(shortcutRecord{Key: key, Account: "account", Owner: "user", ID: "movie", Kind: drive.KindFile, Location: shortcutLocation(path)})
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, key), body, 0o600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		_, record, _, err := d.localShortcut(path)
		if err != nil || record.Location != shortcutLocation(path) {
			b.Fatalf("local lookup: %+v %v", record, err)
		}
	}
}

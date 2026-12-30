package services

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/upload"
)

func BenchmarkTransferHistory(b *testing.B) {
	const rows = 3000
	home := b.TempDir()
	b.Setenv("HOME", home)
	journal := func(name string, tasks any) string {
		path := filepath.Join(home, name+".json")
		data, err := json.Marshal(map[string]any{"version": 1, "tasks": tasks})
		if err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			b.Fatal(err)
		}
		return path
	}
	up, down := make([]upload.Task, rows), make([]download.Task, rows)
	for i := range up {
		id := strconv.Itoa(i + 1)
		name := "recording-" + id + ".mkv"
		path := filepath.Join(home, "Downloads", name)
		const date = "2026-12-01T10:35:22Z"
		up[i] = upload.Task{ID: "u" + id, Name: name, Path: path, Size: 123456, State: upload.StateFailed, UpdatedAt: date}
		down[i] = download.Task{ID: "d" + id, FileID: id, Name: name, Path: path, Size: 123456, State: download.StatePaused, UpdatedAt: date}
		if i%3 == 0 {
			up[i].State, down[i].State = upload.StateDone, download.StateDone
		}
	}
	u, d := journal("uploads", up), journal("downloads", down)
	log := quiet()
	openUpload := func() *upload.Queue {
		q := upload.New(parkedBackend{}, 1, nil)
		q.Open(u, log)
		return q
	}
	openDownload := func() *download.Queue {
		q := download.New(parkedBackend{}, download.Options{})
		q.Open(d, log)
		return q
	}
	s := &accountSession{key: "test", uploads: openUpload(), downloads: openDownload()}
	svc := &DriveService{accounts: []*accountSession{s}}
	b.Run("OpenUploads", func(b *testing.B) {
		for b.Loop() {
			openUpload()
		}
	})
	b.Run("OpenDownloads", func(b *testing.B) {
		for b.Loop() {
			openDownload()
		}
	})
	b.Run("UploadSnapshot", func(b *testing.B) {
		for b.Loop() {
			if len(svc.UploadSnapshot().Tasks) != rows {
				b.Fatal("missing uploads")
			}
		}
	})
	b.Run("Downloads", func(b *testing.B) {
		for b.Loop() {
			if len(svc.Downloads()) != rows {
				b.Fatal("missing downloads")
			}
		}
	})
	b.Run("IncompleteUploads", func(b *testing.B) {
		for b.Loop() {
			svc.uploads(false)
		}
	})
	b.Run("IncompleteDownloads", func(b *testing.B) {
		for b.Loop() {
			svc.downloads(false)
		}
	})
}

func TestFilteredTransferHistoryKeepsAccountAndSequence(t *testing.T) {
	home := filepath.Join(t.TempDir(), "profile")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	account := func(key string) *accountSession {
		s := &accountSession{key: key, needsPassword: true, uploads: upload.New(parkedBackend{}, 1, nil), downloads: download.New(parkedBackend{}, download.Options{})}
		s.uploads.Open(assistantJournalTasks(t, []upload.Task{
			{ID: "u10", Name: "photo.jpg", State: upload.StateCancelled},
			{ID: "u2", State: upload.StateDone},
			{ID: "u1", State: upload.StateQueued},
			{ID: "u10", State: upload.StateDone},
		}), quiet())
		s.downloads.Open(assistantJournalTasks(t, []download.Task{
			{ID: "d10", State: download.StateFailed, Path: filepath.Join(home+"-other", "a")},
			{ID: "d3", State: download.StatePaused, Path: filepath.Join(home, "Movies", "a")},
			{ID: "d2", State: download.StateDone, Path: filepath.Join(home, "a")},
			{ID: "d1", State: download.StateCancelled, Path: filepath.Join(home, "Movies", "b")},
		}), quiet())
		t.Cleanup(s.uploads.Close)
		t.Cleanup(s.downloads.Close)
		return s
	}
	a, b := account("a"), account("b")
	svc := &DriveService{accounts: []*accountSession{b, {key: "empty"}, a}}
	up, down := svc.UploadSnapshot().Tasks, svc.Downloads()
	if len(up) != 6 || len(down) != 8 || up[1].ID != "u2" || down[1].SavedTo != "~" {
		t.Fatalf("full history: %+v / %+v", up, down)
	}
	u, d := svc.uploads(false), svc.downloads(false)
	if len(u) != 4 || u[0] != up[0] || u[1] != up[2] || u[2] != up[3] || u[3] != up[5] ||
		u[0].Account != "b" || u[0].State != upload.StateInterrupted || u[1].ID != "u10" || u[1].Category != "image" || u[2].Account != "a" {
		t.Fatalf("filtered uploads: %+v", u)
	}
	if len(d) != 6 || d[0] != down[0] || d[1] != down[2] || d[2] != down[3] || d[3] != down[4] ||
		d[0].Account != "b" || d[0].ID != "d1" || d[1].ID != "d3" || d[2].ID != "d10" || d[3].Account != "a" ||
		d[1].SavedTo != filepath.Join("~", "Movies") || d[2].SavedTo != home+"-other" {
		t.Fatalf("filtered downloads: %+v", d)
	}
	// A list between removals compacts the ordering index; later removals must
	// still find the original job and not its former neighbour.
	for _, id := range []string{"1", "10"} {
		if err := b.uploads.Remove("u" + id); err != nil {
			t.Fatal(err)
		}
		if err := b.downloads.Remove("d" + id); err != nil {
			t.Fatal(err)
		}
		svc.uploads(false)
		svc.downloads(false)
	}
	if left := svc.Uploads(); len(left) != 4 || left[0] != up[1] || left[1] != up[3] {
		t.Fatalf("uploads after removal: %+v", left)
	}
	if left := svc.Downloads(); len(left) != 6 || left[0] != down[1] || left[1] != down[2] || left[2] != down[4] {
		t.Fatalf("downloads after removal: %+v", left)
	}
}

// What the user reported: quit the app, open it again, and the local upload
// list was empty. Records are per account and must come back on the next
// start, from the stored session alone.
func TestUploadRecordsSurviveRestart(t *testing.T) {
	oss := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("ETag", `"stored"`)
	}))
	defer oss.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/drive/v1/files" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"upload_type": "UPLOAD_TYPE_RESUMABLE",
				"file":        map[string]string{"id": "f1"},
				"resumable": map[string]any{"provider": "PROVIDER_ALIYUN", "params": map[string]string{
					"endpoint": oss.URL, "bucket": "bucket", "key": "object", "access_key_id": "x", "access_key_secret": "y",
				}},
			})
			return
		}
		io.WriteString(w, `{}`)
	}))
	defer api.Close()

	config := t.TempDir()
	start := func() *DriveService {
		svc := NewDriveService(DriveOptions{ConfigDir: config, APIBaseURL: api.URL, AuthBaseURL: api.URL, NoIndexSync: true, Logger: quiet()}, nil)
		if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
			t.Fatalf("startup: %v", err)
		}
		return svc
	}

	first := start()
	seedSession(t, first, "user@example.com")
	photo := filepath.Join(t.TempDir(), "photo.jpg")
	if err := os.WriteFile(photo, []byte("pixels"), 0o600); err != nil {
		t.Fatal(err)
	}
	batch, err := first.UploadFiles("", []string{photo}, "")
	if err != nil || len(batch.Tasks) != 1 || len(batch.Failed) != 0 {
		t.Fatalf("upload: %+v, error %v", batch, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for first.Uploads()[0].Active() {
		if time.Now().After(deadline) {
			t.Fatalf("upload never finished: %+v", first.Uploads()[0])
		}
		time.Sleep(20 * time.Millisecond)
	}
	if done := first.Uploads()[0]; done.State != upload.StateDone {
		t.Fatalf("upload ended %q: %s", done.State, done.Error)
	}
	if err := first.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}

	second := start()
	defer second.ServiceShutdown()
	got := second.Uploads()
	if len(got) != 1 || got[0].Name != "photo.jpg" || got[0].State != upload.StateDone || got[0].FileID != "f1" || got[0].SavedTo != "全部文件" {
		t.Fatalf("after restart the list is %+v", got)
	}
	if got[0].Category != "image" {
		t.Errorf("restored record lost its icon bucket: %q", got[0].Category)
	}
}

func TestUploadFilesRetainsQueuedTasksWithMissingInput(t *testing.T) {
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		// Queue retention does not depend on whether the remote transfer succeeds.
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":"upload_unavailable"}`)
	})
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	dir := t.TempDir()
	photo := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(photo, []byte("pixels"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.jpg")
	batch, err := svc.UploadFiles("", []string{photo, missing}, "")
	if err != nil {
		t.Fatalf("partial batch rejected: %v", err)
	}
	if len(batch.Tasks) != 1 || batch.Tasks[0].Name != "photo.jpg" || batch.Tasks[0].ID == "" {
		t.Fatalf("queued tasks = %+v", batch.Tasks)
	}
	if len(batch.Failed) != 1 || batch.Failed[0].Name != "missing.jpg" || batch.Failed[0].Error == "" {
		t.Fatalf("failed inputs = %+v", batch.Failed)
	}
	queued := svc.Uploads()
	if len(queued) != 1 || queued[0].ID != batch.Tasks[0].ID || queued[0].Path != photo || queued[0].Account != batch.Tasks[0].Account {
		t.Fatalf("successful input missing from real queue: %+v", queued)
	}
	for _, account := range []string{"", "missing-account"} {
		empty, err := svc.UploadFiles(account, nil, "")
		if (err != nil) != (account != "") || empty.Tasks == nil || empty.Failed == nil {
			t.Errorf("empty batch for %q: %+v, error %v", account, empty, err)
		}
	}
}

func TestUploadBatchIsPinnedAndReportsEachResult(t *testing.T) {
	api := newAccountsAPI(t)
	svc := startAccounts(t, t.TempDir(), api, &memoryVault{})
	login := func(name string) string {
		api.add(name, "pw", "user-"+name)
		id := signIn(t, svc, SignInRequest{Login: name, Password: "pw"}).Account.ID
		svc.byKey(id).queue().Open(assistantJournalTasks(t, []upload.Task{
			{ID: "u1", Name: name, State: upload.StateDone},
			{ID: "u2", Name: name, State: upload.StateFailed},
		}), quiet())
		return id
	}
	a, b := login("first@example.com"), login("second@example.com")
	before := svc.UploadSnapshot()
	if len(before.Tasks) != 4 || before.Tasks[0].Revision == 0 || before.Tasks[0].Revision > before.Revision {
		t.Fatalf("unversioned restore: %+v", before)
	}
	if _, err := svc.StopUploads("", []string{"u1"}, true); err == nil {
		t.Fatal("unscoped batch allowed to target the current account")
	}
	messages, err := svc.StopUploads(a, []string{"u2", "u0", "u1"}, true)
	if err != nil || len(messages) != 3 || messages[0] != "" || messages[1] == "" || messages[2] != "" {
		t.Fatalf("outcomes out of order: %v, %v", messages, err)
	}
	if left := svc.UploadSnapshot().Tasks; len(left) != 2 || left[0].Account != b || left[1].Account != b {
		t.Fatalf("changed the wrong queue: %+v", left)
	}
}

// The upload settings start at their defaults, keep what was chosen across a
// restart, and never leave their range — not even from a hand-edited file.
func TestUploadSettingsPersistWithinBounds(t *testing.T) {
	config := t.TempDir()
	open := func() *DriveService {
		return NewDriveService(DriveOptions{ConfigDir: config, NoIndexSync: true, Logger: quiet()}, nil)
	}
	if s := open().LocalSettings(); !s.ResumableUploads || s.ParallelUploads != 2 {
		t.Fatalf("defaults = %+v; want resumable uploads on and 2 files at once", s)
	}
	svc := open()
	if err := svc.SetResumableUploads(false); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 6} {
		if err := svc.SetParallelUploads(n); err == nil {
			t.Errorf("%d files at once was accepted", n)
		}
	}
	if err := svc.SetParallelUploads(5); err != nil {
		t.Fatal(err)
	}
	if s := open().LocalSettings(); s.ResumableUploads || s.ParallelUploads != 5 {
		t.Fatalf("after a restart = %+v; want resumable uploads off and 5 files at once", s)
	}
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(`{"parallelUploads": 64}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := open().LocalSettings(); s.ParallelUploads != 5 || !s.ResumableUploads {
		t.Fatalf("a hand-edited file reads as %+v; want 5 at most, and resumable uploads back at its default", s)
	}
}

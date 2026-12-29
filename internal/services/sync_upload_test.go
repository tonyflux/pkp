package services

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/foldersync"
	"github.com/tonyflux/pkp/internal/upload"
)

type syncSlotBackend struct {
	parkedBackend
	status int
	calls  int
}

func (b *syncSlotBackend) CreateUpload(_ context.Context, params drive.UploadParams) (*drive.UploadSlot, error) {
	b.calls++
	if b.status != 0 {
		return nil, &drive.APIError{Status: b.status}
	}
	return &drive.UploadSlot{File: drive.File{ID: "slot", Name: params.Name, ParentID: params.ParentID}, OSS: &drive.OSSCredentials{Key: "object"}}, nil
}

func syncSlotService(t *testing.T, q *upload.Queue) *syncDriveBackend {
	t.Helper()
	b := metadataBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/drive/v1/files/folder" {
			t.Fatalf("unexpected request: %s", r.URL)
		}
		_ = json.NewEncoder(w).Encode(drive.File{ID: "folder", Name: "Folder", Kind: drive.KindFolder})
	})
	b.s.uploads = q
	return b
}

func TestSyncUploadWaitDoesNotAuthorizeCreation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slots := &syncSlotBackend{status: http.StatusForbidden}
		q := upload.New(slots, 1, nil)
		defer q.Close()
		b := syncSlotService(t, q)
		dir := t.TempDir()
		path := filepath.Join(dir, "stage")
		if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		busy, release := context.WithCancel(t.Context())
		defer release()
		done := make(chan error, 2)
		go func() {
			_, err := q.Send(busy, upload.DirectRequest{ID: "busy", Path: path, Name: "busy", Checkpoint: filepath.Join(dir, "busy"),
				BeforeCreate: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
				SaveSlot:     func(*drive.UploadSlot) error { return errors.New("unexpected slot") }}, nil)
			done <- err
		}()
		synctest.Wait()
		admitted := 0
		req := foldersync.UploadRequest{ID: "waiting", Path: path, Name: "sync", Checkpoint: filepath.Join(dir, "waiting"),
			BeforeCreate: func(context.Context) error { admitted++; return nil }}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { _, err := b.Upload(ctx, req, nil); done <- err }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || errors.Is(err, foldersync.ErrUnknown) || admitted != 0 || slots.calls != 0 {
			t.Fatalf("waiting sync marked as submitted: %v admitted=%d creates=%d", err, admitted, slots.calls)
		}
		release()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected busy job result: %v", err)
		}
		if _, err := b.Upload(t.Context(), req, nil); !errors.Is(err, foldersync.ErrPermission) || admitted != 1 || slots.calls != 1 {
			t.Fatalf("sync retry did not submit exactly once: %v admitted=%d creates=%d", err, admitted, slots.calls)
		}
	})
}

func TestSyncUploadRefusesPrivateDestinationBeforeSending(t *testing.T) {
	b := metadataBackend(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/files/slot":
			_ = json.NewEncoder(w).Encode(drive.File{ID: "slot", Name: "temp", Kind: drive.KindFile, ParentID: "folder"})
		case "/drive/v1/files/folder":
			_ = json.NewEncoder(w).Encode(drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder})
		default:
			t.Fatalf("unexpected request: %s", r.URL)
		}
	})
	slots := &syncSlotBackend{}
	b.s.uploads = upload.New(slots, 1, nil)
	defer b.s.uploads.Close()
	path := filepath.Join(t.TempDir(), "stage")
	if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	admitted := false
	for _, id := range []string{"", "slot"} {
		req := foldersync.UploadRequest{ID: "op", Name: "temp", ParentID: "folder", Path: path, Checkpoint: t.TempDir(), FileID: id,
			BeforeCreate: func(context.Context) error { admitted = true; return nil },
			SaveSlot:     func(string, json.RawMessage) error { admitted = true; return nil }}
		if id != "" {
			req.Grant = json.RawMessage(`{}`)
		}
		if _, err := b.Upload(t.Context(), req, nil); !errors.Is(err, foldersync.ErrPrivate) || admitted || slots.calls != 0 {
			t.Fatalf("slot %q: err=%v admitted=%v creates=%d", id, err, admitted, slots.calls)
		}
	}
}

func TestSyncUploadRecoversDirectCreationEvidence(t *testing.T) {
	for _, status := range []int{0, http.StatusForbidden, http.StatusRequestTimeout, http.StatusServiceUnavailable} {
		slots := &syncSlotBackend{status: status}
		q := upload.New(slots, 1, nil)
		b := syncSlotService(t, q)
		dir := t.TempDir()
		journalErr := errors.New("owner journal interrupted")
		req := foldersync.UploadRequest{ID: "op", Name: "temp", ParentID: "folder", Path: filepath.Join(dir, "stage"), Checkpoint: filepath.Join(dir, "checkpoint"),
			BeforeCreate: func(context.Context) error { return nil },
			SaveSlot:     func(string, json.RawMessage) error { return journalErr }}
		if err := os.WriteFile(req.Path, []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := b.Upload(t.Context(), req, nil)
		q.Close()
		if err == nil || status == 0 && !errors.Is(err, journalErr) || status == http.StatusForbidden && !errors.Is(err, foldersync.ErrPermission) {
			t.Fatalf("status %d: %v", status, err)
		}
		var recovered string
		req.SaveSlot = func(id string, grant json.RawMessage) error {
			var oss drive.OSSCredentials
			if err := json.Unmarshal(grant, &oss); err != nil {
				return err
			}
			recovered = id + "/" + oss.Key
			return nil
		}
		err = b.RecoverUpload(req)
		switch status {
		case 0:
			if err != nil || recovered != "slot/object" {
				t.Fatalf("missing stored slot: %v %q", err, recovered)
			}
		case http.StatusForbidden:
			if err != nil || recovered != "" {
				t.Fatalf("rejection not recognized: %v %q", err, recovered)
			}
		default:
			if !errors.Is(err, foldersync.ErrUnknown) || !errors.Is(b.mutationError(&drive.APIError{Status: status}), foldersync.ErrUnknown) {
				t.Fatalf("ambiguous response admitted for retry: %d %v", status, err)
			}
		}
		if slots.calls != 1 {
			t.Fatalf("recovery reissued creation %d times", slots.calls)
		}
	}
}

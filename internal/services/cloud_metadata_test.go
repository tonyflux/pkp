package services

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/foldersync"
)

// In-process HTTP keeps the drive client's retry backoff on synctest's clock.
func metadataBackend(t *testing.T, handler http.HandlerFunc) *syncDriveBackend {
	t.Helper()
	transport := lanThumbnailTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Result(), nil
	})
	client, err := drive.New(drive.Config{DeviceID: "test", APIBaseURL: "https://drive.invalid", HTTPClient: &http.Client{Transport: transport}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &accountSession{key: "account", client: client, rec: accountRecord{UserID: "u"}}
	d := &DriveService{accounts: []*accountSession{s}, current: s, log: quiet()}
	b, err := d.syncBackend(s.key)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCloudMetadataFolder500AcrossSyncLANAndSharing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := map[string]drive.File{
			"top":    {ID: "top", Name: "Photos", Kind: drive.KindFolder, UserID: "u"},
			"folder": {ID: "folder", Name: "Album", Kind: drive.KindFolder, ParentID: "top", UserID: "u"},
			"file":   {ID: "file", Name: "photo", Kind: drive.KindFile, ParentID: "folder", UserID: "u", ModifiedTime: "v1", Phase: drive.PhaseComplete},
		}
		lists, published := 0, 0
		b := metadataBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/drive/v1/files/top", "/drive/v1/files:batchGet":
				http.Error(w, `{"error":"internal_error"}`, http.StatusInternalServerError)
			case "/drive/v1/files/folder", "/drive/v1/files/file":
				_ = json.NewEncoder(w).Encode(files[strings.TrimPrefix(r.URL.Path, "/drive/v1/files/")])
			case "/drive/v1/files":
				lists++
				q := r.URL.Query()
				var filter struct {
					ID      map[string]string `json:"id"`
					Trashed map[string]bool   `json:"trashed"`
				}
				if err := json.Unmarshal([]byte(q.Get("filters")), &filter); err != nil {
					t.Fatal(err)
				}
				f, ok := files[filter.ID["eq"]]
				trashed, filtered := filter.Trashed["eq"]
				if !ok || !filtered || trashed || q.Get("parent_id") != drive.WholeTree || q.Get("limit") != "1" || q.Has("page_token") {
					t.Fatalf("not an exact live lookup: %s", r.URL)
				}
				_ = json.NewEncoder(w).Encode(drive.FileList{Files: []drive.File{f}})
			case "/drive/v1/share":
				published++
				_, _ = w.Write([]byte(`{"share_id":"ok"}`))
			default:
				t.Fatalf("unexpected request: %s", r.URL)
			}
		})
		ctx := t.Context()
		lan := &lanCloud{drive: b.d}
		if root, err := b.Root(ctx, "folder"); err != nil || root.Path != "全部文件 / Photos / Album" || len(root.Ancestors) != 2 || root.Ancestors[0] != "top" {
			t.Fatalf("sync root: %+v, %v", root, err)
		}
		if trail, err := b.d.SyncFolderTrail(b.s.key, "folder"); err != nil || len(trail) != 2 || trail[0].Name != "Photos" {
			t.Fatalf("sync picker trail: %+v, %v", trail, err)
		}
		if err := lan.ValidateRoot(ctx, b.s.key, "folder", "u"); err != nil {
			t.Fatal(err)
		}
		share := ShareRequest{FileIDs: []string{"file", "folder"}}
		if _, err := b.d.CreateShare(share); err != nil || published != 1 || lists != 6 {
			t.Fatalf("share: published=%d exact lookups=%d err=%v", published, lists, err)
		}
		top := files["top"]
		top.Name = ".pkp"
		files["top"] = top
		if _, err := b.Root(ctx, "folder"); !errors.Is(err, foldersync.ErrPrivate) {
			t.Fatalf("warm sync proof: %v", err)
		}
		if err := lan.ValidateRoot(ctx, b.s.key, "folder", "u"); !errors.Is(err, errLANScope) {
			t.Fatalf("warm LAN proof: %v", err)
		}
		if _, err := b.d.CreateShare(share); !errors.Is(err, foldersync.ErrPrivate) || published != 1 {
			t.Fatalf("shared revoked folder: %v publications=%d", err, published)
		}
	})
}

func TestCloudMetadataUnsupportedBatchReprovesLivePath(t *testing.T) {
	for _, status := range []int{http.StatusMethodNotAllowed, http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			for _, useLAN := range []bool{false, true} {
				top := drive.File{ID: "top", Name: "Photos", Kind: drive.KindFolder}
				batches, singles := 0, 0
				b := metadataBackend(t, func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/drive/v1/files:batchGet":
						batches++
						http.Error(w, `{}`, status)
					case "/drive/v1/files/folder":
						singles++
						_ = json.NewEncoder(w).Encode(drive.File{ID: "folder", Name: "Album", Kind: drive.KindFolder, ParentID: "top"})
					case "/drive/v1/files/top":
						singles++
						_ = json.NewEncoder(w).Encode(top)
					default:
						t.Fatalf("unexpected request: %s", r.URL.Path)
					}
				})
				lan := &lanCloud{drive: b.d}
				proof := func() error {
					if useLAN {
						return lan.ValidateRoot(t.Context(), b.s.key, "folder", "u")
					}
					_, err := b.Root(t.Context(), "folder")
					return err
				}
				if err := proof(); err != nil {
					t.Fatal(err)
				}
				singles = 0
				err := proof()
				if status != http.StatusMethodNotAllowed {
					if err == nil || singles != 0 || batches == 0 {
						t.Fatalf("LAN=%t: bypassed refusal: %v (%d singles, %d batches)", useLAN, err, singles, batches)
					}
					continue
				}
				if err != nil || singles != 2 || batches != 1 {
					t.Fatalf("LAN=%t: unsupported batch: %v (%d singles, %d batches)", useLAN, err, singles, batches)
				}
				top.Name = ".pkp"
				if err := proof(); !errors.Is(err, foldersync.ErrPrivate) && !errors.Is(err, errLANScope) {
					t.Fatalf("LAN=%t: accepted a moved folder: %v", useLAN, err)
				}
			}
		})
	}
}

func TestSyncMetadataRejectsSessionChangeDuringProof(t *testing.T) {
	var b *syncDriveBackend
	b = metadataBackend(t, func(w http.ResponseWriter, r *http.Request) {
		b.s.mu.Lock()
		b.s.client = &drive.Client{}
		b.s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(drive.File{ID: "folder", Name: "Folder", Kind: drive.KindFolder})
	})
	if _, err := b.Root(t.Context(), "folder"); !errors.Is(err, foldersync.ErrAuth) {
		t.Fatalf("accepted metadata from a replaced client: %v", err)
	}
}

func TestCloudMetadataRefusesUnprovenFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		good := drive.File{ID: "folder", Name: "Folder", Kind: drive.KindFolder, UserID: "u"}
		status, lookups := http.StatusInternalServerError, 0
		var page drive.FileList
		b := metadataBackend(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/drive/v1/files/folder":
				http.Error(w, `{}`, status)
			case "/drive/v1/files":
				lookups++
				_ = json.NewEncoder(w).Encode(page)
			default:
				t.Fatalf("unexpected request: %s", r.URL)
			}
		})
		for _, change := range []func(*drive.File){
			func(f *drive.File) { f.ID = "another" },
			func(f *drive.File) { f.ParentID = drive.WholeTree },
			func(f *drive.File) { f.Name = "" },
			func(f *drive.File) { f.Kind = drive.KindFile },
			func(f *drive.File) { f.UserID = "foreign" },
			func(f *drive.File) { f.DeleteTime = "yesterday" },
			func(f *drive.File) { f.Trashed = true },
		} {
			bad := good
			change(&bad)
			page = drive.FileList{Files: []drive.File{bad}}
			if _, err := b.Get(t.Context(), "folder"); !errors.Is(err, foldersync.ErrChanged) {
				t.Fatalf("unproven metadata treated as live or absent: %+v, %v", bad, err)
			}
		}
		for _, p := range []drive.FileList{{}, {Files: []drive.File{good, good}}, {Files: []drive.File{good}, NextPageToken: "more"}} {
			page = p
			before := lookups
			if _, err := b.Get(t.Context(), "folder"); !errors.Is(err, foldersync.ErrChanged) || lookups != before+1 {
				t.Fatalf("ambiguous fallback: %+v, %v, extra calls=%d", p, err, lookups-before)
			}
		}
		page = drive.FileList{Files: []drive.File{good}}
		lookups = 0
		for _, code := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
			status = code
			if _, err := b.Get(t.Context(), "folder"); err == nil || lookups != 0 {
				t.Fatalf("unexpected fallback on %d: %v, lookups=%d", code, err, lookups)
			}
		}
	})
}

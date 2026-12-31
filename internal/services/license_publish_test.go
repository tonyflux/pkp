package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/drive"
)

func TestLicensePublishProtectsUnrecognizedFiles(t *testing.T) {
	for _, problem := range []string{"foreign", "tampered", "damaged", "folder", "duplicate", "backup conflict", "unknown backup"} {
		t.Run(problem, func(t *testing.T) {
			f, srv := newLicenseFixture(t)
			d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
			owner := "user-a"
			if problem == "foreign" {
				owner = "user-b"
			}
			old := f.signDoc(owner, "old", f.now.Add(-2*time.Hour), f.now.Add(time.Hour), nil)
			if problem == "tampered" {
				old.Tier = "other"
			}
			id := f.seedCloudLicense("user-a", old)
			files := f.files["user-a"]
			file := files[id]
			switch problem {
			case "damaged":
				f.data[id] = []byte("important user data")
			case "folder":
				file.Kind = drive.KindFolder
			case "unknown backup":
				file.Name = licenseBackupName
				f.data[id] = []byte("important user data")
			case "duplicate", "backup conflict":
				other := file
				other.ID = "other"
				if problem == "backup conflict" {
					other.Name = licenseBackupName
				}
				files[other.ID] = other
				f.data[other.ID] = f.data[id]
			}
			files[id] = file
			st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", true)
			if err != nil || !st.Active || st.CloudSaved || st.CloudError == "" || len(f.writes) != 0 || f.trashCalls != 0 {
				t.Fatalf("unsafe replacement: status=%+v err=%v writes=%v trash=%d", st, err, f.writes, f.trashCalls)
			}
		})
	}
}

func TestLicensePublishRecoveryFromSoleBackup(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	old := f.signDoc("user-a", "original-token", f.now.Add(-2*time.Hour), f.now.Add(-time.Hour), nil)
	id := f.seedCloudLicense("user-a", old)
	backup := f.files["user-a"][id]
	backup.Name = licenseBackupName
	f.files["user-a"][id] = backup
	if st, err := d.CheckLicense(t.Context(), key); st.Active || !errors.Is(err, errLicenseExpired) {
		t.Fatalf("expired backup granted entitlement: %+v %v", st, err)
	}
	old.ExpiresAt = f.now.Add(time.Hour).Format(time.RFC3339)
	f.data[id], _ = json.Marshal(f.signLicense(old))
	st, err := d.CheckLicense(t.Context(), key)
	if err != nil || !st.Active || st.CloudSaved || st.CloudError == "" || len(f.writes) != 0 || f.trashCalls != 0 {
		t.Fatalf("read-only recovery rewrote or ignored the sole signed copy: %+v %v", st, err)
	}
	st, err = d.SyncLicenseToCloud(t.Context(), key)
	if err != nil || !st.CloudSaved || f.files["user-a"][id].Name != licenseFileName || len(f.writes) != 1 || f.trashCalls != 0 {
		t.Fatalf("explicit sync did not restore the sole signed copy in place: %+v %v", st, err)
	}
}

func TestLicensePublishRollbackAndRestart(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		name := "immediate"
		if interrupted {
			name = "restart"
		}
		t.Run(name, func(t *testing.T) {
			f, srv := newLicenseFixture(t)
			old := f.signDoc("user-a", "original-token", f.now.Add(-2*time.Hour), f.now.Add(time.Hour), nil)
			id := f.seedCloudLicense("user-a", old)
			var blocked atomic.Bool
			blocked.Store(true)
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if blocked.Load() && r.Method == http.MethodPatch {
					f.mu.Lock()
					parked := f.files["user-a"][id].Name == licenseBackupName
					f.mu.Unlock()
					if parked && (interrupted || strings.HasPrefix(r.URL.Path, "/drive/v1/files/temp-")) {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
				}
				f.serveDrive(w, r)
			})
			d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
			st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", true)
			if err != nil || !st.Active || st.CloudSaved || st.CloudError == "" {
				t.Fatalf("lost local activation on failed publication: %+v %v", st, err)
			}
			path := d.accountFile(key, "license-stage-", ".json")
			if interrupted {
				if err := d.ServiceShutdown(); err != nil {
					t.Fatal(err)
				}
				journal, err := os.ReadFile(path)
				if err != nil || bytes.Contains(journal, []byte(old.RoamToken)) || bytes.Contains(journal, []byte("pkp_roam_")) {
					t.Fatalf("missing or unsafe replacement record: %v", err)
				}
				before, trashed := len(f.writes), f.trashCalls
				if f.files["user-a"][id].Name != licenseBackupName || len(f.files["user-a"]) != 2 {
					t.Fatal("interrupted replacement lost its backup or leaked the temporary credential")
				}
				other, otherKey, _ := startLicenseService(t, f, srv.URL, f.pub)
				checked, err := other.CheckLicense(t.Context(), otherKey)
				if err != nil || !checked.Active || checked.IssuedAt != old.IssuedAt || len(f.writes) != before || f.trashCalls != trashed {
					t.Fatalf("second device could not recover read-only: %+v %v", checked, err)
				}
				blocked.Store(false)
				d = NewDriveService(d.opts, nil)
				d.licenseNow = func() time.Time { return f.now }
				if err := d.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = d.ServiceShutdown() })
				for _, s := range d.sessions() {
					s.pkpWG.Wait()
				}
				// If the next upload also fails, recovery must already have
				// restored the old canonical file before trying it.
				f.mu.Lock()
				f.failUpload = true
				f.mu.Unlock()
				st, err = d.SyncLicenseToCloud(t.Context(), key)
				if err != nil || st.CloudSaved || !st.Active || st.CloudError == "" {
					t.Fatalf("unexpected recovery result: %+v %v", st, err)
				}
				f.mu.Lock()
				f.failUpload = false
				f.mu.Unlock()
			}
			if len(f.files["user-a"]) != 2 || f.files["user-a"][id].Name != licenseFileName || !bytes.Contains(f.data[id], []byte(old.RoamToken)) {
				t.Fatal("rollback did not restore the original or left a temporary upload")
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stale journal after rollback: %v", err)
			}
			blocked.Store(false)
			st, err = d.SyncLicenseToCloud(t.Context(), key)
			if err != nil || !st.CloudSaved || len(f.files["user-a"]) != 2 || f.files["user-a"][id].ID != "" {
				t.Fatalf("retry did not replace the old license: %+v %v", st, err)
			}
		})
	}
}

func TestLicensePublishDeferredRetirement(t *testing.T) {
	for _, problem := range []string{"readback", "trash"} {
		t.Run(problem, func(t *testing.T) {
			f, srv := newLicenseFixture(t)
			old := f.signDoc("user-a", "original-token", f.now.Add(-2*time.Hour), f.now.Add(time.Hour), nil)
			id := f.seedCloudLicense("user-a", old)
			var blocked atomic.Bool
			blocked.Store(true)
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if blocked.Load() {
					if problem == "trash" && r.URL.Path == "/drive/v1/files:batchTrash" {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					if problem == "readback" && strings.HasPrefix(r.URL.Path, "/cloud-content/temp-") {
						f.mu.Lock()
						file := f.files["user-a"][strings.TrimPrefix(r.URL.Path, "/cloud-content/")]
						f.mu.Unlock()
						if file.Name == licenseFileName {
							_, _ = w.Write([]byte("corrupt readback"))
							return
						}
					}
				}
				f.serveDrive(w, r)
			})
			d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
			st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", true)
			if err != nil || !st.Active || st.CloudSaved || st.CloudError == "" || f.trashCalls != 0 || f.files["user-a"][id].Name != licenseBackupName {
				t.Fatalf("unconfirmed receipt retired old license: %+v %v", st, err)
			}
			blocked.Store(false)
			writes := len(f.writes)
			checked, err := d.CheckLicense(t.Context(), key)
			if err != nil || !checked.Active || checked.CloudSaved || checked.CloudError == "" || len(f.writes) != writes || f.trashCalls != 0 {
				t.Fatalf("read-only check hid or mutated a pending replacement: %+v %v", checked, err)
			}
			st, err = d.SyncLicenseToCloud(t.Context(), key)
			if err != nil || !st.CloudSaved || len(f.writes) != writes || f.trashCalls != 1 || f.files["user-a"][id].ID != "" {
				t.Fatalf("retry republished or failed to complete retirement: %+v %v, writes=%v", st, err, f.writes)
			}
		})
	}
}

func TestLicensePublishFencesChangedSession(t *testing.T) {
	f, srv := newLicenseFixture(t)
	id := f.seedCloudLicense("user-a", f.signDoc("user-a", "old", f.now.Add(-2*time.Hour), f.now.Add(time.Hour), nil))
	var session atomic.Pointer[accountSession]
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && r.URL.Path == "/drive/v1/files/"+id {
			if s := session.Swap(nil); s != nil {
				f.serveDrive(httptest.NewRecorder(), r)
				s.mu.Lock()
				s.cloudGeneration++
				s.mu.Unlock()
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		}
		f.serveDrive(w, r)
	})
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	session.Store(d.byKey(key))
	st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", true)
	if !errors.Is(err, errLicenseIdentity) || st.Active || f.trashCalls != 0 || f.files["user-a"][id].Name != licenseBackupName || len(f.files["user-a"]) != 3 {
		t.Fatalf("stale session mutated pending swap: %+v %v, writes=%v", st, err, f.writes)
	}
	st, err = d.SyncLicenseToCloud(t.Context(), key)
	if err != nil || !st.CloudSaved || len(f.files["user-a"]) != 2 || f.files["user-a"][id].ID != "" {
		t.Fatalf("fresh session could not finish pending replacement: %+v %v", st, err)
	}
}

func TestLicensePublishMovedFolderAfterBackup(t *testing.T) {
	f, srv := newLicenseFixture(t)
	id := f.seedCloudLicense("user-a", f.signDoc("user-a", "old", f.now.Add(-2*time.Hour), f.now.Add(time.Hour), nil))
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && r.URL.Path == "/drive/v1/files/"+id {
			result := httptest.NewRecorder()
			f.serveDrive(result, r)
			f.mu.Lock()
			root := f.files["user-a"]["folder"]
			root.ParentID = "moved"
			f.files["user-a"][root.ID] = root
			f.mu.Unlock()
			_, _ = w.Write(result.Body.Bytes())
			return
		}
		f.serveDrive(w, r)
	})
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", true)
	if err != nil || !st.Active || st.CloudSaved || st.CloudError == "" || len(f.files["user-a"]) != 2 || f.files["user-a"][id].Name != licenseBackupName {
		t.Fatalf("published or left a staged credential outside the root: %+v %v, writes=%v", st, err, f.writes)
	}
}

func TestLicensePublishConcurrentWinner(t *testing.T) {
	f, srv := newLicenseFixture(t)
	id := f.seedCloudLicense("user-a", f.signDoc("user-a", "old", f.now.Add(-2*time.Hour), f.now.Add(time.Hour), nil))
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/drive/v1/files/temp-") {
			f.mu.Lock()
			other := f.files["user-a"][id]
			other.ID, other.Name = "winner", licenseFileName
			f.files["user-a"][other.ID] = other
			f.data[other.ID] = []byte("another device")
			f.mu.Unlock()
		}
		f.serveDrive(w, r)
	})
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", true)
	if err != nil || !st.Active || st.CloudSaved || st.CloudError == "" {
		t.Fatalf("unexpected concurrent result: %+v %v", st, err)
	}
	files := f.files["user-a"]
	if len(files) != 3 || files[id].Name != licenseBackupName || files["winner"].Name != licenseFileName || string(f.data["winner"]) != "another device" {
		t.Fatalf("winner or backup modified, or temp not reclaimed: %+v", files)
	}
}

func TestLicensePublishRenewalLostReceipts(t *testing.T) {
	f, srv := newLicenseFixture(t)
	old := f.signDoc("user-a", "expired", f.now.Add(-2*time.Hour), f.now.Add(-time.Hour), nil)
	id := f.seedCloudLicense("user-a", old)
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			f.serveDrive(httptest.NewRecorder(), r)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		f.serveDrive(w, r)
	})
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", true)
	if err != nil || !st.CloudSaved || f.trashCalls != 1 || len(f.files["user-a"]) != 2 || f.files["user-a"][id].ID != "" {
		t.Fatalf("lost PATCH receipt lost publication: %+v %v, writes=%v trash=%d", st, err, f.writes, f.trashCalls)
	}
	cached, err := d.readLocalLicense(key)
	if err != nil || cached == nil {
		t.Fatal("missing renewed cache")
	}
	for _, file := range f.files["user-a"] {
		if file.ID == "folder" {
			continue
		}
		var doc LicenseDocument
		if file.Name != licenseFileName || json.Unmarshal(f.data[file.ID], &doc) != nil || doc.Signature != cached.Signature {
			t.Fatal("wrong published credential")
		}
	}
}

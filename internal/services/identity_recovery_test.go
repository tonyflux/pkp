package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/index"
)

func signInIdentity(t *testing.T, d *DriveService) string {
	t.Helper()
	key := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	approveIdentity(t, d, key)
	return key
}

func (f *licenseFixture) cloudRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int
	for path, count := range f.requests {
		if strings.Contains(path, " /drive/v1/files") || strings.Contains(path, " /cloud-content/") || strings.Contains(path, " /bucket/") {
			n += count
		}
	}
	return n
}

func TestPKPIdentityCacheAndRenewal(t *testing.T) {
	f, _ := newLicenseFixture(t)
	var logins atomic.Int32
	endpoint := identityServer(t, func(w http.ResponseWriter, r *http.Request, login identityLogin) {
		writeLicenseJSON(w, pkpSession{ID: login.ID, Token: fmt.Sprintf("%064x", logins.Add(1)), ExpiresAt: time.Now().Add(24 * time.Hour).Unix()})
	})
	dir := t.TempDir()
	d := startIdentity(t, f, dir, endpoint, "")
	key := signInIdentity(t, d)
	account := identityState(t, d, key, "ready")
	cacheKey := d.identityKey(key, "user-a")
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	initial := f.cloudRequests()
	t.Logf("first device: %d cloud + 1 claim + %d login", initial, logins.Load())
	d = startIdentity(t, f, dir, endpoint, "")
	if got := identityState(t, d, key, "ready"); got.PKPID != account.PKPID || logins.Load() != 1 || f.cloudRequests() != initial {
		t.Fatal("live session did not restore locally")
	}
	t.Log("warm start: 0 cloud, 0 login")
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	raw, err := f.vault.Password(cacheKey)
	if err != nil {
		t.Fatal(err)
	}
	var cache identityCache
	if err := json.Unmarshal([]byte(raw), &cache); err != nil {
		t.Fatal(err)
	}
	cache.Session.ExpiresAt = time.Now().Add(-time.Second).Unix()
	data, _ := json.Marshal(cache)
	if err := f.vault.SetPassword(cacheKey, string(data)); err != nil {
		t.Fatal(err)
	}
	d = startIdentity(t, f, dir, endpoint, "")
	if got := identityState(t, d, key, "ready"); got.PKPID != account.PKPID || logins.Load() != 2 || f.cloudRequests() != initial {
		t.Fatal("expired session not renewed using only the issuer")
	}
	t.Log("expired session: 0 cloud, 1 login")
	if _, err := d.RemoveAccount(key); err != nil {
		t.Fatal(err)
	}
	if _, err := f.vault.Password(cacheKey); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("removal left a credential in the vault")
	}
}

func TestPKPIdentityRechecksStaleVaultAndChangedIssuer(t *testing.T) {
	for _, kind := range []string{"week", "issuer", "malformed"} {
		t.Run(kind, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			dir := t.TempDir()
			endpoint := identityServer(t, nil)
			d := startIdentity(t, f, dir, endpoint, "")
			key := signInIdentity(t, d)
			orig := identityState(t, d, key, "ready").PKPID
			if err := d.ServiceShutdown(); err != nil {
				t.Fatal(err)
			}
			vaultKey := d.identityKey(key, "user-a")
			raw, err := f.vault.Password(vaultKey)
			if err != nil {
				t.Fatal(err)
			}
			var cache identityCache
			if err := json.Unmarshal([]byte(raw), &cache); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "week":
				cache.Checked = time.Now().Add(-7 * 24 * time.Hour).Unix()
			case "issuer":
				endpoint = identityServer(t, nil)
			case "malformed":
				cache.Login.Credential = "not a credential"
			}
			data, _ := json.Marshal(cache)
			if err := f.vault.SetPassword(vaultKey, string(data)); err != nil {
				t.Fatal(err)
			}
			before := f.cloudRequests()
			d = startIdentity(t, f, dir, endpoint, "")
			if kind == "issuer" {
				st, err := d.PersonalState(t.Context(), key)
				if err != nil || st.Choice != "ask" || d.Status().IdentityEndpoint != endpoint+"/v1/identity" || d.byKey(key).view(false).PKPState != "" || f.cloudRequests() != before {
					t.Fatalf("changed issuer reused consent: %+v %v", st, err)
				}
				approveIdentity(t, d, key)
			}
			if got := identityState(t, d, key, "ready"); got.PKPID != orig || f.cloudRequests()-before != 4 {
				t.Fatal("stale or unbound cache bypassed cloud revalidation")
			}
		})
	}
}

func TestPKPIdentityWarmMultiAccount(t *testing.T) {
	f, _ := newLicenseFixture(t)
	var calls atomic.Int32
	server := identityServer(t, func(w http.ResponseWriter, r *http.Request, login identityLogin) {
		calls.Add(1)
		writeLicenseJSON(w, pkpSession{ID: login.ID, Token: strings.Repeat("d", 64), ExpiresAt: time.Now().Add(24 * time.Hour).Unix()})
	})
	dir := t.TempDir()
	d := startIdentity(t, f, dir, server, "")
	ids := map[string]string{}
	for i := range 10 {
		login, user := fmt.Sprintf("warm%d@example.com", i), fmt.Sprintf("user-%d", i)
		f.api.add(login, "pw", user)
		f.files[user] = map[string]drive.File{}
		key := signIn(t, d, SignInRequest{Login: login, Password: "pw"}).Account.ID
		approveIdentity(t, d, key)
		ids[key] = identityState(t, d, key, "ready").PKPID
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	before := f.cloudRequests()
	d = startIdentity(t, f, dir, server, "")
	for key, id := range ids {
		if got := identityState(t, d, key, "ready"); got.PKPID != id {
			t.Fatal("cross-account session")
		}
	}
	if calls.Load() != 10 || f.cloudRequests() != before {
		t.Fatalf("warm requests: %d cloud, %d login", f.cloudRequests()-before, calls.Load()-10)
	}
	t.Log("10 cached accounts: 0 cloud, 0 login")
}
func TestPKPIdentitySimultaneousDevices(t *testing.T) {
	f, _ := newLicenseFixture(t)
	f.files["user-a"]["folder"] = drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder}
	// Hold both initial empty listings until neither client can see the
	// other's upload. The winner publishes; the loser only reads.
	var listings atomic.Int32
	barrier := make(chan struct{})
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/drive/v1/files" && r.URL.Query().Get("parent_id") == "folder" {
			if n := listings.Add(1); n <= 2 {
				if n == 2 {
					close(barrier)
				}
				select {
				case <-barrier:
				case <-r.Context().Done():
					return
				}
				writeLicenseJSON(w, drive.FileList{Files: []drive.File{}})
				return
			}
		}
		f.serveDrive(w, r)
	})
	server := identityServer(t, nil)
	a, b := startIdentity(t, f, t.TempDir(), server, ""), startIdentity(t, f, t.TempDir(), server, "")
	ka, kb := signInIdentity(t, a), signInIdentity(t, b)
	first, second := identityState(t, a, ka, "ready"), identityState(t, b, kb, "ready")
	if first.PKPID == "" || first.PKPID != second.PKPID || len(f.files["user-a"]) != 2 || len(f.writes) != 3 || f.trashCalls != 0 {
		t.Fatalf("competing first devices did not converge: %v", f.writes)
	}
}

func TestPKPIdentityStageCleanup(t *testing.T) {
	for _, mode := range []string{"create response", "upload", "corrupt", "rename", "rename transport", "lost rename response", "cleanup offline"} {
		t.Run(mode, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			var healthy atomic.Bool
			f.files["user-a"]["folder"] = drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder}
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !healthy.Load() {
					switch {
					case mode == "create response" && r.Method == "POST" && r.URL.Path == "/drive/v1/files":
						f.serveDrive(httptest.NewRecorder(), r)
						w.WriteHeader(502)
						return
					case mode == "upload" && r.Method == "PUT":
						w.WriteHeader(403)
						return
					case mode == "corrupt" && strings.HasPrefix(r.URL.Path, "/cloud-content/"):
						_, _ = w.Write([]byte("bad content"))
						return
					case mode == "cleanup offline" && r.URL.Path == "/drive/v1/files:batchTrash":
						w.WriteHeader(403)
						return
					case r.Method == "PATCH":
						if mode == "rename transport" {
							panic(http.ErrAbortHandler)
						}
						if mode == "lost rename response" {
							f.serveDrive(httptest.NewRecorder(), r)
						}
						w.WriteHeader(502)
						return
					}
				}
				f.serveDrive(w, r)
			})
			dir := t.TempDir()
			d := startIdentity(t, f, dir, identityServer(t, nil), "")
			key := signInIdentity(t, d)
			if mode == "lost rename response" {
				identityState(t, d, key, "ready")
				if f.trashCalls != 0 || len(f.files["user-a"]) != 2 {
					t.Fatal("cleaned a published identity")
				}
				return
			}
			want := "drive"
			if mode == "corrupt" {
				want = "offline"
			}
			identityState(t, d, key, want)
			if mode == "cleanup offline" {
				if err := d.ServiceShutdown(); err != nil {
					t.Fatal(err)
				}
				healthy.Store(true)
				d = startIdentity(t, f, dir, identityServer(t, nil), "")
				approveIdentity(t, d, key)
				identityState(t, d, key, "ready")
			}
			for _, file := range f.files["user-a"] {
				if strings.HasSuffix(file.Name, ".tmp") {
					t.Fatalf("unclaimed temporary file: %q", file.Name)
				}
			}
			if _, err := os.Stat(d.accountFile(key, "pkp-stage-", ".json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("pending upload record was not cleared")
			}
		})
	}
}

func TestPKPIdentityMovedFolderDuringUpload(t *testing.T) {
	f, _ := newLicenseFixture(t)
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/bucket/") {
			f.mu.Lock()
			root := f.files["user-a"]["folder"]
			root.ParentID = "shared"
			f.files["user-a"][root.ID] = root
			f.mu.Unlock()
		}
		f.serveDrive(w, r)
	})
	d := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
	key := signInIdentity(t, d)
	identityState(t, d, key, "conflict")
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.files["user-a"]) != 1 || f.files["user-a"]["folder"].ParentID != "shared" || f.trashCalls != 1 {
		t.Fatal("credential published outside the root or upload not reclaimed")
	}
}

func TestPKPIdentityRejectsInsecureTransfers(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer other.Close()
	f, _ := newLicenseFixture(t)
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/redirect":
			http.Redirect(w, r, other.URL, http.StatusFound)
		case r.Method == http.MethodPost && r.URL.Path == "/drive/v1/files":
			result := httptest.NewRecorder()
			f.serveDrive(result, r)
			_, _ = w.Write(bytes.ReplaceAll(result.Body.Bytes(), []byte(f.api.URL), []byte(other.URL)))
		default:
			f.serveDrive(w, r)
		}
	})
	d := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
	key := signInIdentity(t, d)
	identityState(t, d, key, "offline")
	s := d.byKey(key)
	op := cloudOp{d: d, s: s, client: s.client, user: s.rec.UserID, generation: s.cloudGeneration}
	for _, link := range []string{other.URL, f.api.URL + "/redirect"} {
		if _, err := op.download(t.Context(), &drive.File{Phase: drive.PhaseComplete, WebContentLink: link}); !errors.Is(err, errCloudUnconfirmed) {
			t.Fatalf("accepted insecure read: %v", err)
		}
	}
	if hits.Load() != 0 || len(f.files["user-a"]) != 1 || f.trashCalls != 1 {
		t.Fatal("sent a request to an insecure endpoint or left a temporary upload")
	}
}

func TestPKPIdentityCleanupDoesNotTrashRepurposedFiles(t *testing.T) {
	f, _ := newLicenseFixture(t)
	d := startIdentity(t, f, t.TempDir(), "", "")
	s := d.byKey(signInIdentity(t, d))
	op := cloudOp{d: d, s: s, client: s.client, user: s.rec.UserID, generation: s.cloudGeneration}
	for _, name := range []string{identityFile, "other.txt", ".identity-" + strings.Repeat("b", 32) + ".tmp"} {
		f.files["user-a"]["item"] = drive.File{ID: "item", ParentID: "folder", Name: name, Kind: drive.KindFile}
		op.stage = pendingStage{ID: "item", Folder: "folder", Name: ".identity-" + strings.Repeat("a", 32) + ".tmp"}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		op.finishStage(ctx)
		if f.trashCalls != 0 {
			t.Fatal("trashed a file not matching the recorded slot")
		}
	}
}

func TestPKPIdentityDriveUnavailable(t *testing.T) {
	f, _ := newLicenseFixture(t)
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/drive/v1/files" {
			writeLicenseJSON(w, map[string]string{"error": "file_invalid_file_filters"})
			return
		}
		f.serveDrive(w, r)
	})
	d := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
	a := identityState(t, d, signInIdentity(t, d), "drive")
	if a.PKPID != "" || a.NeedsPassword || len(f.writes) != 0 || f.trashCalls != 0 {
		t.Fatal("failed listing changed identity, drive files or the PikPak session")
	}
}

func TestPKPIdentityClassifiesPikPakExpiry(t *testing.T) {
	f, _ := newLicenseFixture(t)
	var once sync.Once
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/drive/v1/files" {
			once.Do(func() { f.api.kill("a@example.com") })
		}
		f.serveDrive(w, r)
	})
	d := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
	key := signInIdentity(t, d)
	waitFor(t, 3*time.Second, "PikPak reauthentication", func() bool { return d.byKey(key).view(false).NeedsPassword })
	if a := d.byKey(key).view(false); a.PKPState != "" || a.PKPID != "" {
		t.Fatal("retrying PKP instead of ending PikPak session")
	}
}

func TestPKPIdentityServiceErrors(t *testing.T) {
	for _, tc := range []struct{ kind, state string }{{"403", "refused"}, {"clock", "service"}, {"malformed", "service"}, {"address", "config"}, {"429", "offline"}} {
		t.Run(tc.kind, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			server := identityServer(t, func(w http.ResponseWriter, _ *http.Request, login identityLogin) {
				switch tc.kind {
				case "403":
					w.WriteHeader(403)
				case "429":
					w.WriteHeader(429)
				case "clock":
					writeLicenseJSON(w, pkpSession{ID: login.ID, Token: strings.Repeat("a", 64), ExpiresAt: time.Now().Unix()})
				default:
					_, _ = w.Write([]byte("{"))
				}
			})
			if tc.kind == "address" {
				server = "http://untrusted.invalid"
			}
			d := startIdentity(t, f, t.TempDir(), server, "")
			if a := identityState(t, d, signInIdentity(t, d), tc.state); a.PKPID != "" || a.NeedsPassword || f.trashCalls != 0 || (tc.kind == "address" && f.cloudRequests() != 0) {
				t.Fatal("misclassified login failure or changed files")
			}
		})
	}
}

func TestPKPIdentityIndexInvalidatesSession(t *testing.T) {
	for _, kind := range []string{"deleted", "replaced"} {
		t.Run(kind, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			f.files["user-a"]["folder"] = drive.File{ID: "folder", Kind: drive.KindFolder, Name: ".pkp"}
			file := drive.File{ID: "first", ParentID: "folder", Kind: drive.KindFile, Name: identityFile, Phase: drive.PhaseComplete}
			seed := func(file drive.File, b byte) string {
				secret := bytes.Repeat([]byte{b}, 32)
				id := identityFor(secret, "user-a").ID
				f.files["user-a"][file.ID] = file
				f.data[file.ID], _ = json.Marshal(identityDocument{Version: 1, Secret: secret, ID: id})
				return id
			}
			old := seed(file, 1)
			d := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
			key := signInIdentity(t, d)
			if identityState(t, d, key, "ready").PKPID != old {
				t.Fatal("initial identity not restored")
			}
			s := d.byKey(key)
			delete(f.files["user-a"], file.ID)
			var replacement string
			if kind == "replaced" {
				file.ID = "next"
				replacement = seed(file, 2)
			}
			if err := s.index().store.SetMeta(index.MetaFullAt, time.Now().UTC().Format(time.RFC3339)); err != nil {
				t.Fatal(err)
			}
			s.pkpSync <- struct{}{}
			waitFor(t, 3*time.Second, "fresh identity", func() bool { a := s.view(false); return a.PKPState == "ready" && a.PKPID != "" && a.PKPID != old })
			if kind == "replaced" && (s.view(false).PKPID != replacement || len(f.writes) != 0) {
				t.Fatal("existing replacement overwritten")
			}
		})
	}
}

func TestPKPIdentityCreationRequiresUniqueRoot(t *testing.T) {
	f, _ := newLicenseFixture(t)
	files := f.files["user-a"]
	files["folder"] = drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder}
	d := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
	key := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	if _, err := d.CheckLicense(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	// A cached folder still exists and is empty, but it is no longer unique.
	files["duplicate"] = drive.File{ID: "duplicate", Name: ".pkp", Kind: drive.KindFolder}
	approveIdentity(t, d, key)
	identityState(t, d, key, "conflict")
	if len(f.writes) != 0 || f.trashCalls != 0 {
		t.Fatal("created a credential in an ambiguous directory")
	}
}

func TestPKPIdentityRecheck(t *testing.T) {
	for _, state := range []string{"conflict", "invalid"} {
		t.Run(state, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			files := f.files["user-a"]
			files["folder"] = drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder}
			file := drive.File{ID: "id", ParentID: "folder", Kind: drive.KindFile, Name: identityFile, Phase: drive.PhaseComplete}
			if state == "conflict" {
				file.Kind = drive.KindFolder
			}
			files[file.ID] = file
			f.data[file.ID] = make([]byte, cloudDocLimit+1)
			d := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
			key := signInIdentity(t, d)
			identityState(t, d, key, state)
			s := d.byKey(key)
			s.pkpWG.Wait()
			other := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
			if err := d.RecheckPKPIdentity(t.Context(), other); err == nil {
				t.Fatal("recheck granted consent")
			}
			d.appLock = &AppLockService{locked: true}
			if err := d.RecheckPKPIdentity(t.Context(), key); !errors.Is(err, errAppLocked) {
				t.Fatalf("locked recheck: %v", err)
			}
			d.appLock = nil
			d.menu = &MenuBarService{}
			if err := d.RecheckPKPIdentity(t.Context(), key); err == nil {
				t.Fatal("accepted a caller outside the main window")
			}
			d.menu = nil
			secret := bytes.Repeat([]byte{42}, 32)
			id := identityFor(secret, "user-a").ID
			f.mu.Lock()
			file.Kind = drive.KindFile
			files[file.ID] = file
			f.data[file.ID], _ = json.Marshal(identityDocument{Version: 1, ID: id, Secret: secret})
			files["duplicate"] = drive.File{ID: "duplicate", Name: ".pkp", Kind: drive.KindFolder}
			f.mu.Unlock()
			if err := d.RecheckPKPIdentity(t.Context(), key); err != nil {
				t.Fatal(err)
			}
			identityState(t, d, key, "conflict") // A cached directory ID must not hide the duplicate.
			f.mu.Lock()
			delete(files, "duplicate")
			f.mu.Unlock()
			var accepted atomic.Int32
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					if d.RecheckPKPIdentity(t.Context(), key) == nil {
						accepted.Add(1)
					}
				})
			}
			wg.Wait()
			if a := identityState(t, d, key, "ready"); accepted.Load() != 1 || a.PKPID != id || d.Status().AccountID != other || len(f.writes) != 0 {
				t.Fatalf("rechecks = %d; wrong identity, switched accounts or wrote cloud data", accepted.Load())
			}
			if _, err := d.SwitchAccount(key); err != nil {
				t.Fatal(err)
			}
			if _, err := d.SetPersonalLogin(t.Context(), key, false); err != nil {
				t.Fatal(err)
			}
			s.pkpWG.Wait()
			if err := d.RecheckPKPIdentity(t.Context(), key); err == nil || s.view(false).PKPState != "" {
				t.Fatal("recheck revived an opted-out account")
			}
		})
	}
}

func TestPKPIdentityStartupLicenseRetry(t *testing.T) {
	for _, mode := range []string{"shared", "cached", "license only", "conflict", "opt out during read", "rate limited", "denied"} {
		t.Run(mode, func(t *testing.T) {
			f, lic := newLicenseFixture(t)
			endpoint, dir := identityServer(t, nil), t.TempDir()
			var failed atomic.Bool
			if mode == "rate limited" {
				lic.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if !failed.Swap(true) {
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					f.serveLicense(w, r)
				})
			}
			reading := make(chan struct{})
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "shared" && r.URL.Path == "/drive/v1/files" && !failed.Swap(true) {
					writeLicenseJSON(w, map[string]string{"error": "file_invalid_file_filters"})
					return
				}
				if mode != "denied" && mode != "rate limited" && r.URL.Path == "/cloud-content/lic-user-a" && !failed.Swap(true) {
					if mode == "opt out during read" {
						close(reading)
						select {
						case <-r.Context().Done():
						case <-time.After(3 * time.Second):
							t.Error("opt-out did not cancel the shared check")
						}
					}
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				f.serveDrive(w, r)
			})
			first := startIdentity(t, f, dir, endpoint, "")
			key := signIn(t, first, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
			if mode == "cached" {
				approveIdentity(t, first, key)
				identityState(t, first, key, "ready")
			} else if mode != "license only" {
				if err := first.commitPersonal(t.Context(), first.byKey(key), strings.Repeat("a", 64), personalSession{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := first.ServiceShutdown(); err != nil {
				t.Fatal(err)
			}
			f.seedCloudLicense("user-a", f.signDoc("user-a", "recovered", f.now, f.now.Add(time.Hour), nil))
			if mode == "conflict" {
				f.files["user-a"]["id"] = drive.File{ID: "id", Kind: drive.KindFolder, Name: identityFile, ParentID: "folder"}
			}
			f.revoked = mode == "denied"
			d := startIdentityWithRetry(t, f, dir, endpoint, lic.URL, 10*time.Millisecond)
			s := d.byKey(key)
			switch mode {
			case "opt out during read":
				select {
				case <-reading:
				case <-time.After(3 * time.Second):
					t.Fatal("shared license read did not start")
				}
				if _, err := d.SetPersonalLogin(t.Context(), key, false); err != nil {
					t.Fatal(err)
				}
			case "conflict":
				identityState(t, d, key, "conflict")
			case "shared", "cached", "rate limited", "denied":
				identityState(t, d, key, "ready")
			}
			if mode != "denied" {
				waitFor(t, 3*time.Second, "license catch-up", func() bool {
					doc, err := d.readLocalLicense(key)
					f.mu.Lock()
					defer f.mu.Unlock()
					return err == nil && doc != nil && doc.RoamToken == "recovered" && len(f.apiCalls) > 0
				})
				if !failed.Load() {
					t.Fatal("expected a transient interruption")
				}
			}
			if mode != "opt out during read" {
				if _, err := d.SetPersonalLogin(t.Context(), key, false); err != nil {
					t.Fatal(err)
				}
			}
			s.pkpWG.Wait()
			if mode == "denied" {
				if doc, err := d.readLocalLicense(key); err != nil || doc != nil {
					t.Fatal("cached a rejected license")
				}
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.apiCalls) != 1 || (mode == "shared" && f.requests["GET /cloud-content/lic-user-a"] != 1) {
				t.Fatalf("repeated license check after completion: %v, %v", f.apiCalls, f.requests)
			}
		})
	}
}

func TestPKPIdentityIndependentLicenseChecks(t *testing.T) {
	for _, mode := range []string{"disabled", "both", "misconfigured"} {
		t.Run(mode, func(t *testing.T) {
			f, lic := newLicenseFixture(t)
			f.seedCloudLicense("user-a", f.signDoc("user-a", "token", f.now.Add(-time.Hour), f.now.Add(time.Hour), nil))
			var endpoint string
			if mode == "misconfigured" {
				endpoint = "invalid"
			}
			if mode == "both" {
				endpoint = identityServer(t, nil)
				secret := bytes.Repeat([]byte{2}, 32)
				f.files["user-a"]["id"] = drive.File{ID: "id", Name: identityFile, Kind: drive.KindFile, Phase: drive.PhaseComplete, ParentID: "folder"}
				f.data["id"], _ = json.Marshal(identityDocument{Version: 1, ID: identityFor(secret, "user-a").ID, Secret: secret})
			}
			// Seed the existing choice before startup to exercise the shared directory walk.
			dir := t.TempDir()
			first := startIdentity(t, f, dir, endpoint, "")
			key := signIn(t, first, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
			if mode != "disabled" {
				if err := first.commitPersonal(t.Context(), first.byKey(key), strings.Repeat("a", 64), personalSession{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := first.ServiceShutdown(); err != nil {
				t.Fatal(err)
			}
			d := startIdentity(t, f, dir, endpoint, lic.URL)
			if mode == "both" {
				identityState(t, d, key, "ready")
			} else {
				d.byKey(key).pkpWG.Wait()
			}
			doc, err := d.readLocalLicense(key)
			if err != nil || doc == nil || doc.RoamToken != "token" || len(f.writes) != 0 || f.requests["GET /drive/v1/files"] != 2 {
				t.Fatalf("automatic recovery failed or repeated a listing: %v, %v", f.requests, err)
			}
		})
	}
}

package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/drive"
)

func TestLicenseRecoverySelection(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, account, _ := startLicenseService(t, f, srv.URL, f.pub)
	path, _ := d.licensePath(account)
	local := f.signDoc("user-a", "local", f.now.Add(-time.Hour), f.now.Add(time.Hour), nil)
	older := f.signDoc("user-a", "older", f.now.Add(-2*time.Hour), f.now.Add(time.Hour), nil)
	equal := f.signDoc("user-a", "rotated", f.now.Add(-time.Hour), f.now.Add(time.Hour), nil)
	newer := f.signDoc("user-a", "newer", f.now, f.now.Add(time.Hour), nil)
	tampered := newer
	tampered.Tier = "tampered"
	wrongOwner := f.signDoc("user-b", "newer", f.now, f.now.Add(time.Hour), nil)
	other := newer
	other.LicenseID = "lic_aaaaaaaaaaaaaaaaaaaaaaaa"
	other = f.signLicense(other)

	for _, tc := range []struct {
		name    string
		cloud   LicenseDocument
		code    int
		source  string
		replace bool
	}{
		{"unchanged", local, 200, "cloud", false},
		{"older", older, 200, "local", false},
		{"older unavailable", older, 503, "local", false},
		{"equal issue", equal, 200, "local", false},
		{"equal rate limited", equal, 429, "local", false},
		{"other license", other, 200, "local", false},
		{"tampered newer", tampered, 200, "local", false},
		{"wrong owner newer", wrongOwner, 200, "local", false},
		{"newer rate limited", newer, 429, "cloud", false},
		{"newer unavailable", newer, 503, "cloud", false},
		{"newer confirmed", newer, 200, "cloud", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := d.writeLocalLicense(account, local); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			f.seedCloudLicense("user-a", tc.cloud)
			f.verifyCode = tc.code
			f.mu.Unlock()
			st, err := d.CheckLicense(context.Background(), account)
			if err != nil || !st.Active || st.Source != tc.source || st.CloudSaved != (tc.source == "cloud") ||
				(st.CloudError != "") != (tc.source == "local") || (st.VerifiedMode == "online") != (tc.code == 200) {
				t.Fatalf("recovered %+v, %v", st, err)
			}
			cached, err := d.readLocalLicense(account)
			want := local
			if tc.replace {
				want = tc.cloud
			}
			if err != nil || cached == nil || cached.Signature != want.Signature {
				t.Fatalf("unexpected cached license: %+v, %v", cached, err)
			}
			after, err := os.Stat(path)
			if err != nil || (!tc.replace && !os.SameFile(before, after)) {
				t.Fatalf("license cache rewritten unexpectedly: %v", err)
			}
		})
	}
}

func TestLicenseRecoveryCloudReadFailures(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	local := f.signDoc("user-a", "local", f.now, f.now.Add(time.Hour), nil)
	s := d.byKey(key)
	op := cloudOp{d: d, s: s, client: s.client, user: "user-a", generation: s.cloudGeneration}
	secret := make([]byte, 32)
	login := identityFor(secret, op.user)
	identity, err := json.Marshal(identityDocument{Version: 1, Secret: secret, ID: login.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range []string{"json", "oversized", "missing metadata", "incomplete", "wrong kind", "duplicate", "root conflict"} {
		t.Run(problem, func(t *testing.T) {
			if err := d.writeLocalLicense(key, local); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			f.revoked = false
			licenseID := f.seedCloudLicense(op.user, local)
			files := f.files[op.user]
			files["id"] = drive.File{ID: "id", Name: identityFile, Kind: drive.KindFile, Phase: drive.PhaseComplete, ParentID: "folder"}
			f.data["id"] = identity
			file := files[licenseID]
			switch problem {
			case "json":
				f.data[file.ID] = []byte(`{"licenseId":`)
			case "oversized":
				f.data[file.ID] = make([]byte, cloudDocLimit+1)
			case "missing metadata":
				file.ID = "missing"
			case "incomplete":
				file.Phase = drive.PhaseRunning
			case "wrong kind":
				file.Kind = drive.KindFolder
			case "duplicate":
				files["duplicate"] = file
			case "root conflict":
				files["folder"] = drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFile}
			}
			files[licenseID] = file
			f.apiCalls = nil
			f.mu.Unlock()

			st, err := d.CheckLicense(context.Background(), key)
			if err != nil || !st.Active || st.CloudSaved || st.Source != "local" || st.CloudError == "" || st.VerifiedMode != "online" {
				t.Fatalf("local recovery = %+v, %v", st, err)
			}
			// A shared lookup must process revocation even if the identity loop
			// is about to stop on a permanent directory conflict.
			f.mu.Lock()
			f.revoked = true
			f.mu.Unlock()
			pending := true
			cache, err := op.roam(context.Background(), "", &pending)
			if problem == "root conflict" {
				if !errors.Is(err, errCloudConflict) {
					t.Fatalf("lost identity conflict: %v", err)
				}
			} else if err != nil || cache.Login != login {
				t.Fatalf("license failure blocked identity: %v", err)
			}
			if cached, err := d.readLocalLicense(key); err != nil || cached != nil || pending {
				t.Fatalf("revoked license still cached or pending: %v", err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.apiCalls) != 2 || len(f.writes) != 0 {
				t.Fatalf("verify calls=%v, drive writes=%v", f.apiCalls, f.writes)
			}
		})
	}
}

func TestLicenseRecoveryBrokenCloudGuards(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	local := f.signDoc("user-a", "local", f.now, f.now.Add(time.Hour), nil)
	licenseID := f.seedCloudLicense("user-a", local)
	f.data[licenseID] = []byte("{")
	if st, err := d.CheckLicense(context.Background(), key); !errors.Is(err, errLicenseInvalid) || st.Active {
		t.Fatalf("missing cache hid cloud corruption: %+v, %v", st, err)
	}
	tampered := local
	tampered.Tier = "other"
	for _, tc := range []struct {
		name string
		doc  LicenseDocument
		want error
	}{
		{"tampered", tampered, errLicenseInvalid},
		{"expired", f.signDoc("user-a", "local", f.now.Add(-time.Hour), f.now, nil), errLicenseExpired},
		{"owner", f.signDoc("user-b", "local", f.now, f.now.Add(time.Hour), nil), errLicenseOwner},
	} {
		if err := d.writeLocalLicense(key, tc.doc); err != nil {
			t.Fatal(err)
		}
		if st, err := d.CheckLicense(context.Background(), key); !errors.Is(err, tc.want) || st.Active {
			t.Fatalf("%s: %+v, %v", tc.name, st, err)
		}
	}
	if err := d.writeLocalLicense(key, local); err != nil {
		t.Fatal(err)
	}
	s := d.byKey(key)
	op := cloudOp{d: d, s: s, client: s.client, user: "user-a", generation: s.cloudGeneration}
	for _, problem := range []error{drive.ErrNoCredentials, drive.ErrPasswordRequired, context.Canceled, &drive.APIError{Status: 429}} {
		if st, err := op.checkLicense(context.Background(), "", nil, problem); !errors.Is(err, problem) || st.Active {
			t.Fatalf("ignored %v: %+v, %v", problem, st, err)
		}
	}
	op.generation++
	if st, err := op.checkLicense(context.Background(), "", nil, errLicenseConflict); !errors.Is(err, errLicenseIdentity) || st.Active {
		t.Fatalf("stale session: %+v, %v", st, err)
	}
	f.mu.Lock()
	f.verifyCode = http.StatusTooManyRequests
	f.mu.Unlock()
	st, err := d.CheckLicense(context.Background(), key)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil || !st.Active || st.Source != "local" || st.VerifiedMode != "offline" || st.CloudError == "" || len(f.apiCalls) != 1 {
		t.Fatalf("rate limited: %+v, %v, calls=%v", st, err, f.apiCalls)
	}
}

func TestLicenseRecoveryRetriesUnreadableCloudWithBrokenLocalCopy(t *testing.T) {
	f, server := newLicenseFixture(t)
	d, key, _ := startLicenseService(t, f, server.URL, f.pub)
	op := rootReader(d, d.byKey(key))
	expired := f.signDoc("user-a", "old", f.now.Add(-time.Hour), f.now, nil)
	if err := d.writeLocalLicense(key, expired); err != nil {
		t.Fatal(err)
	}
	st, err := op.checkLicense(t.Context(), "", nil, errCloudRequest)
	if !st.retry || st.Active || err != errLicenseExpired {
		t.Fatalf("temporary outage with expired local copy: %+v %v", st, err)
	}
	id := f.seedCloudLicense("user-a", f.signDoc("user-a", "new", f.now, f.now.Add(time.Hour), nil))
	other := f.files["user-a"][id]
	other.ID = "unrelated"
	other.Name = licenseBackupName
	f.files["user-a"][other.ID] = other
	st, err = d.CheckLicense(t.Context(), key)
	if err != nil || !st.Active || st.CloudSaved || st.CloudError != errLicenseConflict.Error() || f.trashCalls != 0 || len(f.writes) != 0 {
		t.Fatalf("read-only recovery hid a pending replacement: %+v %v", st, err)
	}
}

func TestLicenseRecoveryDenialIsNotCloudDamage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  int
		body  string
		want  error
		calls int32
	}{
		{"negative response", 200, `{"valid":false}`, errLicenseInvalid, 1},
		{"expired response", 200, `{"valid":true,"expiresAt":"2020-01-01T00:00:00Z"}`, errLicenseExpired, 1},
		{"untyped denial", 403, "forbidden", errLicenseInvalid, 1},
		{"unknown denial", 403, `{"error":"forbidden"}`, errLicenseInvalid, 1},
		{"revoked", 403, `{"error":"license_revoked"}`, errLicenseRevoked, 1},
		{"device limit", 403, `{"error":"device_limit"}`, errLicenseDeviceLimit, 1},
		{"rotation offline", 403, `{"error":"invalid_token"}`, errLicenseInvalid, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) > 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
			local := f.signDoc("user-a", "local", f.now.Add(-time.Hour), f.now.Add(time.Hour), nil)
			if err := d.writeLocalLicense(key, local); err != nil {
				t.Fatal(err)
			}
			f.seedCloudLicense("user-a", f.signDoc("user-a", "new", f.now, f.now.Add(time.Hour), nil))
			st, err := d.CheckLicense(context.Background(), key)
			if st.Active || !errors.Is(err, tc.want) || calls.Load() != tc.calls {
				t.Fatalf("denial: %+v, %v, calls=%d", st, err, calls.Load())
			}
		})
	}
}

func TestLicenseMalformedResponseDoesNotRevoke(t *testing.T) {
	f, _ := newLicenseFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeLicenseJSON(w, map[string]string{"error": "unknown"})
	}))
	defer srv.Close()
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	if err := d.writeLocalLicense(key, f.signDoc("user-a", "local", f.now, f.now.Add(time.Hour), nil)); err != nil {
		t.Fatal(err)
	}
	if st, err := d.CheckLicense(t.Context(), key); st.Active || !errors.Is(err, errLicenseInvalid) {
		t.Fatalf("missing valid result: %+v, %v", st, err)
	}
	d.licenseAPI = ""
	if st, err := d.CheckLicense(t.Context(), key); err != nil || !st.Active || st.VerifiedMode != "offline" {
		t.Fatalf("malformed response invalidated signed cache: %+v, %v", st, err)
	}
}

func TestLicenseRecoveryRotatedLocalToken(t *testing.T) {
	f, _ := newLicenseFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ RoamToken string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.RoamToken == "old" {
			w.WriteHeader(http.StatusForbidden)
			writeLicenseJSON(w, licenseAPIError{Error: "invalid_token"})
			return
		}
		writeLicenseJSON(w, licenseVerifyResponse{Valid: new(true)})
	}))
	defer srv.Close()
	d, account, _ := startLicenseService(t, f, srv.URL, f.pub)
	local := f.signDoc("user-a", "old", f.now, f.now.Add(time.Hour), nil)
	cloud := f.signDoc("user-a", "new", f.now, f.now.Add(time.Hour), nil)
	if err := d.writeLocalLicense(account, local); err != nil {
		t.Fatal(err)
	}
	f.seedCloudLicense("user-a", cloud)
	st, err := d.CheckLicense(context.Background(), account)
	if err != nil || !st.Active || st.Source != "cloud" || st.VerifiedMode != "online" {
		t.Fatalf("rotated license = %+v, %v", st, err)
	}
	if cached, err := d.readLocalLicense(account); err != nil || cached == nil || cached.Signature != cloud.Signature {
		t.Fatalf("rotated license not cached: %+v, %v", cached, err)
	}
}

func TestLicenseSlowVerificationDoesNotBlockPreferenceBackup(t *testing.T) {
	f, _ := newLicenseFixture(t)
	prefs, _ := personalServer(t)
	entered, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
			writeLicenseJSON(w, licenseVerifyResponse{Valid: new(true)})
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	d, _, key := startLicenseService(t, f, server.URL, f.pub)
	d.opts.PersonalAPIURL = prefs.URL
	if _, err := d.SetPersonalLogin(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	if err := d.writeLocalLicense(key, f.signDoc("user-b", "token", f.now, f.now.Add(time.Hour), nil)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := d.CheckLicense(ctx, key); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("verification ended early: %v", err)
	case <-ctx.Done():
		t.Fatal("license verification never started")
	}
	st, err := d.BackupPreferences(ctx, key, PersonalPreferences{Theme: "dark", Layout: "grid"})
	close(release)
	if checkErr := <-done; checkErr != nil {
		t.Errorf("license check: %v", checkErr)
	}
	if err != nil || st.BackedUpAt == "" {
		t.Fatalf("backup blocked by verification: %+v %v", st, err)
	}
}

func TestLicenseRecoveryCanceledBeforeCache(t *testing.T) {
	f, _ := newLicenseFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		writeLicenseJSON(w, licenseVerifyResponse{Valid: new(true)})
	}))
	defer srv.Close()
	d, account, _ := startLicenseService(t, f, srv.URL, f.pub)
	f.seedCloudLicense("user-a", f.signDoc("user-a", "new", f.now, f.now.Add(time.Hour), nil))
	if _, err := d.CheckLicense(ctx, account); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled check = %v", err)
	}
	if cached, err := d.readLocalLicense(account); err != nil || cached != nil {
		t.Fatalf("canceled check cached a license: %+v, %v", cached, err)
	}
}

func TestLicenseRecoveryRevokedCopies(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, account, _ := startLicenseService(t, f, srv.URL, f.pub)
	doc := f.signDoc("user-a", "revoked", f.now, f.now.Add(time.Hour), nil)
	if err := d.writeLocalLicense(account, doc); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.seedCloudLicense("user-a", doc)
	f.revoked = true
	f.mu.Unlock()
	if _, err := d.CheckLicense(context.Background(), account); !errors.Is(err, errLicenseRevoked) {
		t.Fatalf("revoked check = %v", err)
	}
	if cached, err := d.readLocalLicense(account); err != nil || cached != nil {
		t.Fatalf("revoked token left available for offline use: %+v, %v", cached, err)
	}
}

func TestLicenseDenialSurvivesRestartAndClearsOnline(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, key, other := startLicenseService(t, f, srv.URL, f.pub)
	doc := f.signDoc("user-a", "private-roaming-token", f.now, f.now.Add(time.Hour), nil)
	f.mu.Lock()
	f.seedCloudLicense("user-a", doc)
	f.verifyErr = "license_revoked"
	f.mu.Unlock()
	check := func(want error, mode string) {
		t.Helper()
		f.mu.Lock()
		f.apiCalls = nil
		f.mu.Unlock()
		st, err := d.CheckLicense(t.Context(), key)
		f.mu.Lock()
		defer f.mu.Unlock()
		if !errors.Is(err, want) || st.Active != (want == nil) || st.VerifiedMode != mode || len(f.apiCalls) != 1 {
			t.Fatalf("license check = %+v, %v, requests = %v", st, err, f.apiCalls)
		}
	}
	check(errLicenseRevoked, "")
	f.mu.Lock()
	f.verifyErr, f.verifyCode = "", http.StatusTooManyRequests
	f.mu.Unlock()
	check(errLicenseRevoked, "")
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.verifyCode = http.StatusServiceUnavailable
	f.seedCloudLicense("user-a", f.signDoc("user-a", "another-token", f.now, f.now.Add(time.Hour), nil))
	f.mu.Unlock()
	d = NewDriveService(d.opts, nil)
	d.licenseNow = func() time.Time { return f.now }
	if err := d.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	for _, s := range d.sessions() {
		s.pkpWG.Wait()
	}
	check(errLicenseRevoked, "")
	if local, err := d.readLocalLicense(key); err != nil || local != nil {
		t.Fatalf("rejected cloud license cached after restart: %+v, %v", local, err)
	}
	f.mu.Lock()
	f.seedCloudLicense("user-b", f.signDoc("user-b", doc.RoamToken, f.now, f.now.Add(time.Hour), nil))
	f.mu.Unlock()
	if st, err := d.CheckLicense(t.Context(), other); err != nil || !st.Active || st.VerifiedMode != "offline" {
		t.Fatalf("another account was blocked: %+v, %v", st, err)
	}
	f.mu.Lock()
	f.verifyCode = 0
	f.mu.Unlock()
	check(nil, "online")
	f.mu.Lock()
	f.verifyCode = http.StatusTooManyRequests
	f.mu.Unlock()
	check(nil, "offline")
}

func TestLicenseDenialWriteFailureAndRetry(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	doc := f.signDoc("user-a", "private-token", f.now, f.now.Add(time.Hour), nil)
	f.mu.Lock()
	f.seedCloudLicense("user-a", doc)
	f.verifyErr = "invalid_token"
	f.mu.Unlock()
	path := d.accountFile(key, "license-denials-", ".json")
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if st, err := d.CheckLicense(t.Context(), key); st.Active || !errors.Is(err, errLicenseInvalid) || !errors.Is(err, errLicenseSave) {
		t.Fatalf("failed write hid the denial or warning: %+v, %v", st, err)
	}
	d.licenseAPI = "" // No verification endpoint: local signature only.
	if st, err := d.CheckLicense(t.Context(), key); st.Active || !errors.Is(err, errLicenseInvalid) || !errors.Is(err, errLicenseSave) {
		t.Fatalf("read-only disk let the rejected token through: %+v, %v", st, err)
	}
	if err := os.Remove(path + ".tmp"); err != nil {
		t.Fatal(err)
	}
	if st, err := d.CheckLicense(t.Context(), key); st.Active || !errors.Is(err, errLicenseInvalid) || errors.Is(err, errLicenseSave) {
		t.Fatalf("write retry changed the denial: %+v, %v", st, err)
	}
	if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte(doc.RoamToken)) {
		t.Fatalf("missing record or stored raw token: %v", err)
	}
	if _, err := d.RemoveAccount(key); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("account removal left a denial: %v", err)
	}
}

func TestLicenseDenialClearFailureAndRetry(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	doc := f.signDoc("user-a", "private-token", f.now, f.now.Add(time.Hour), nil)
	f.seedCloudLicense("user-a", doc)
	path := d.accountFile(key, "license-denials-", ".json")
	id, _ := licenseDenialKeys(&doc)
	// A second denial forces a rewrite rather than removal of the file.
	if err := writeLicenseJSONFile(path, map[string]licenseDenial{id: "device_limit", "other": "invalid_token"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := d.CheckLicense(t.Context(), key)
	if err != nil || !st.Active || !st.LocalSaveFailed || !st.CloudSaved || st.CloudError != "" {
		t.Fatalf("recovery hid the failed local save: %+v, %v", st, err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.verifyCode = http.StatusServiceUnavailable
	f.mu.Unlock()
	d = NewDriveService(d.opts, nil)
	d.licenseNow = func() time.Time { return f.now }
	if err := d.ServiceStartup(t.Context(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	for _, s := range d.sessions() {
		s.pkpWG.Wait()
	}
	if st, err = d.CheckLicense(t.Context(), key); st.Active || !errors.Is(err, errLicenseDeviceLimit) {
		t.Fatalf("offline restart ignored the persisted denial: %+v, %v", st, err)
	}
	st, err = d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", false)
	if err != nil || !st.Active || !st.LocalSaveFailed || st.CloudError != "" {
		t.Fatalf("activation hid the failed local save: %+v, %v", st, err)
	}
	st, err = d.SyncLicenseToCloud(t.Context(), key)
	if err != nil || !st.Active || !st.CloudSaved || !st.LocalSaveFailed || st.CloudError != "" {
		t.Fatalf("sync lost the local warning: %+v, %v", st, err)
	}
	if err := os.Remove(path + ".tmp"); err != nil {
		t.Fatal(err)
	}
	st, err = d.CheckLicense(t.Context(), key)
	if err != nil || !st.Active || st.VerifiedMode != "offline" || st.LocalSaveFailed {
		t.Fatalf("retry failed to repair local state: %+v, %v", st, err)
	}
	if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte(id)) || !bytes.Contains(data, []byte("other")) {
		t.Fatalf("retry did not clear just the confirmed license: %v", err)
	}
}

func TestLicenseDenialScopeAndActivation(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	doc := f.signDoc("user-a", "old", f.now, f.now.Add(time.Hour), nil)
	f.mu.Lock()
	f.seedCloudLicense("user-a", doc)
	f.verifyErr = "invalid_token"
	f.mu.Unlock()
	if _, err := d.CheckLicense(t.Context(), key); !errors.Is(err, errLicenseInvalid) {
		t.Fatalf("token denial = %v", err)
	}
	st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", false)
	if err != nil || !st.Active {
		t.Fatalf("replacement activation = %+v, %v", st, err)
	}
	f.mu.Lock()
	f.verifyErr, f.verifyCode = "", http.StatusServiceUnavailable
	f.apiCalls = nil
	f.mu.Unlock()
	st, err = d.CheckLicense(t.Context(), key)
	if err != nil || !st.Active || st.Source != "local" || st.VerifiedMode != "offline" {
		t.Fatalf("rejected newer token masked local replacement: %+v, %v", st, err)
	}
	f.mu.Lock()
	if len(f.apiCalls) != 1 {
		t.Errorf("retried a transient failure: %v", f.apiCalls)
	}
	f.verifyCode, f.verifyErr = 0, "device_limit"
	f.mu.Unlock()
	if st, err = d.SyncLicenseToCloud(t.Context(), key); st.Active || !errors.Is(err, errLicenseDeviceLimit) {
		t.Fatalf("sync did not enforce device limit: %+v, %v", st, err)
	}
	f.mu.Lock()
	f.verifyErr, f.verifyCode = "", http.StatusTooManyRequests
	f.mu.Unlock()
	if st, err = d.SyncLicenseToCloud(t.Context(), key); st.Active || !errors.Is(err, errLicenseDeviceLimit) {
		t.Fatalf("sync bypassed device limit on 429: %+v, %v", st, err)
	}
	other := doc
	other.LicenseID = "lic_aaaaaaaaaaaaaaaaaaaaaaaa"
	f.mu.Lock()
	f.seedCloudLicense("user-a", f.signLicense(other))
	f.mu.Unlock()
	if st, err = d.CheckLicense(t.Context(), key); err != nil || !st.Active || st.LicenseID != other.LicenseID || st.VerifiedMode != "offline" {
		t.Fatalf("unrelated license blocked: %+v, %v", st, err)
	}
	if local, err := d.readLocalLicense(key); err != nil || local == nil || local.LicenseID != doc.LicenseID {
		t.Fatalf("offline recovery overwrote a different license: %+v, %v", local, err)
	}
	if _, err = d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", false); err != nil {
		t.Fatal(err)
	}
	if st, err = d.CheckLicense(t.Context(), key); err != nil || !st.Active || st.LicenseID != doc.LicenseID || st.VerifiedMode != "offline" {
		t.Fatalf("activation did not clear the device limit: %+v, %v", st, err)
	}
	d.removeLocalLicense(key)
	f.mu.Lock()
	f.seedCloudLicense("user-a", doc)
	f.mu.Unlock()
	if st, err = d.CheckLicense(t.Context(), key); st.Active || !errors.Is(err, errLicenseInvalid) {
		t.Fatalf("activation resurrected an old token: %+v, %v", st, err)
	}
}

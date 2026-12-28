package services

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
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
	payload, err := canonicalLicensePayload(other)
	if err != nil {
		t.Fatal(err)
	}
	other.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, payload))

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
		writeLicenseJSON(w, licenseVerifyResponse{Valid: true})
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

func TestLicenseRecoveryCanceledBeforeCache(t *testing.T) {
	f, _ := newLicenseFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		writeLicenseJSON(w, licenseVerifyResponse{Valid: true})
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

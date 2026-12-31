package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func identityServer(t *testing.T, handler func(http.ResponseWriter, *http.Request, identityLogin)) string {
	t.Helper()
	var claims sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/identity/claim" {
			var claim map[string]string
			if json.NewDecoder(r.Body).Decode(&claim) != nil || len(claim) != 1 || len(claim["scope"]) != 64 {
				t.Error("bad claim")
				w.WriteHeader(400)
				return
			}
			if _, taken := claims.LoadOrStore(claim["scope"], true); taken {
				w.WriteHeader(409)
				writeLicenseJSON(w, map[string]string{"error": "creation_pending"})
				return
			}
			writeLicenseJSON(w, map[string]bool{"claimed": true})
			return
		}
		var login identityLogin
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if r.URL.Path != "/v1/identity/login" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "" || dec.Decode(&login) != nil {
			t.Error("unexpected identity request or extra credentials")
			w.WriteHeader(400)
			return
		}
		hash := sha256.Sum256([]byte(login.Credential))
		if len(login.Credential) != 64 || login.ID != "pkp_"+hex.EncodeToString(hash[:16]) {
			t.Error("identity does not match the Worker contract")
			w.WriteHeader(401)
			return
		}
		if handler != nil {
			handler(w, r, login)
			return
		}
		writeLicenseJSON(w, pkpSession{ID: login.ID, Token: strings.Repeat("c", 64), ExpiresAt: time.Now().Add(24 * time.Hour).Unix()})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func startIdentity(t *testing.T, f *licenseFixture, dir, endpoint, license string) *DriveService {
	t.Helper()
	return startIdentityWithRetry(t, f, dir, endpoint, license, 0)
}

func startIdentityWithRetry(t *testing.T, f *licenseFixture, dir, endpoint, license string, delay time.Duration) *DriveService {
	t.Helper()
	d := NewDriveService(DriveOptions{ConfigDir: dir, IdentityAPIURL: endpoint, LicenseAPIURL: license, LicensePublicKey: f.pub,
		APIBaseURL: f.api.URL, AuthBaseURL: f.api.URL, NoIndexSync: true, Passwords: &f.vault, Logger: quiet()}, nil)
	d.licenseNow = func() time.Time { return f.now }
	d.pkpRetryDelay = delay
	if err := d.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	return d
}

// These identity-only fixtures have no preference server. Seed a locally
// approved public key; the joint consent flow is exercised in personal_test.go.
func approveIdentity(t *testing.T, d *DriveService, key string) {
	t.Helper()
	s := d.byKey(key)
	if err := d.commitPersonal(t.Context(), s, strings.Repeat("a", 64), personalSession{}); err != nil {
		t.Fatal(err)
	}
	d.startPKP(s, false)
}

func identityState(t *testing.T, svc *DriveService, key, want string) Account {
	t.Helper()
	var found Account
	waitFor(t, 3*time.Second, "PKP state "+want, func() bool {
		found = svc.byKey(key).view(false)
		return found.PKPState == want
	})
	return found
}

func TestPKPIdentityRoamsAcrossStartupAndDevices(t *testing.T) {
	f, lic := newLicenseFixture(t)
	server := identityServer(t, nil)
	dir := t.TempDir()
	d := startIdentity(t, f, dir, server, "")
	req := SignInRequest{Login: "a@example.com", Password: "pw-a"}
	key := signIn(t, d, req).Account.ID
	approveIdentity(t, d, key)
	account := identityState(t, d, key, "ready")
	var doc identityDocument
	for _, file := range f.files["user-a"] {
		if file.Name == identityFile && file.ParentID == "folder" {
			raw := f.data[file.ID]
			if json.Unmarshal(raw, &doc) != nil || bytes.Contains(raw, []byte("user-a")) || bytes.Contains(raw, []byte("@example.com")) {
				t.Fatal("invalid roaming document or exposed PikPak identity")
			}
		}
	}
	if len(doc.Secret) != 32 || account.PKPID != doc.ID || len(f.files["user-a"]) != 2 {
		t.Fatal("expected just the .pkp folder and a usable identity, without paid activation")
	}
	public, _ := json.Marshal(d.Accounts())
	if bytes.Contains(public, []byte("secret")) || bytes.Contains(public, []byte(strings.Repeat("c", 64))) || bytes.Contains(public, []byte(identityFor(doc.Secret, "user-a").Credential)) {
		t.Fatal("private credential escaped to the webview")
	}
	other := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	approveIdentity(t, d, other)
	second := identityState(t, d, other, "ready")
	if second.PKPID == account.PKPID || d.Status().AccountID != other {
		t.Fatal("accounts shared a PKP identity or switched during login")
	}
	writes := len(f.writes)
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	restarted := startIdentity(t, f, dir, server, "")
	if identityState(t, restarted, key, "ready").PKPID != doc.ID || identityState(t, restarted, other, "ready").PKPID != second.PKPID {
		t.Fatal("startup did not recover both original identities")
	}
	if _, err := restarted.RemoveAccount(key); err != nil {
		t.Fatal(err)
	}
	f.seedCloudLicense("user-a", f.signDoc("user-a", "pkp_roam_"+strings.Repeat("a", 64), f.now.Add(-time.Hour), f.now.Add(time.Hour), []string{"sync"}))
	fresh := startIdentity(t, f, t.TempDir(), server, lic.URL)
	freshKey := signIn(t, fresh, req).Account.ID
	approveIdentity(t, fresh, freshKey)
	if identityState(t, fresh, freshKey, "ready").PKPID != doc.ID {
		t.Fatal("second device did not reuse cloud identity")
	}
	waitFor(t, 3*time.Second, "automatic license recovery", func() bool {
		local, err := fresh.readLocalLicense(freshKey)
		return err == nil && local != nil && local.Tier == "pro"
	})
	if len(f.writes) != writes || f.trashCalls != 0 {
		t.Fatal("recovery or local removal modified roaming data")
	}
}

func TestPKPIdentityRejectsConflictsWithoutOverwrite(t *testing.T) {
	for _, kind := range []string{"malformed", "copied", "duplicate", "folder"} {
		t.Run(kind, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			files := f.files["user-a"]
			files["folder"] = drive.File{ID: "folder", Kind: drive.KindFolder, Name: ".pkp"}
			file := drive.File{ID: "id", Kind: drive.KindFile, ParentID: "folder", Name: identityFile, Phase: drive.PhaseComplete}
			files[file.ID] = file
			f.data[file.ID] = []byte("{")
			switch kind {
			case "copied":
				secret := bytes.Repeat([]byte{42}, 32)
				f.data[file.ID], _ = json.Marshal(identityDocument{Version: 1, ID: identityFor(secret, "user-b").ID, Secret: secret})
			case "duplicate":
				file.ID = "id2"
				files[file.ID] = file
			case "folder":
				file.Kind = drive.KindFolder
				files[file.ID] = file
			}
			server := identityServer(t, func(w http.ResponseWriter, _ *http.Request, _ identityLogin) {
				t.Error("submitted another account's credential")
				w.WriteHeader(401)
			})
			d := startIdentity(t, f, t.TempDir(), server, "")
			key := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
			approveIdentity(t, d, key)
			want := "conflict"
			if kind == "malformed" || kind == "copied" {
				want = "invalid"
			}
			if a := identityState(t, d, key, want); a.PKPID != "" || len(f.writes) != 0 || f.trashCalls != 0 || !d.Status().Configured {
				t.Fatal("bad identity replaced, accepted, or blocked PikPak")
			}
		})
	}
}

func TestPKPIdentityQRAndRemovalDuringLogin(t *testing.T) {
	f, _ := newLicenseFixture(t)
	qr := newQRAccountsAPI(t)
	qr.login = "a@example.com"
	qr.add(qr.login, "pw-a", "user-a")
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			qr.serveQR(w, r)
			return
		}
		if login, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer web-a:"); ok {
			r.Header.Set("Authorization", "Bearer a:"+login)
		}
		f.serveDrive(w, r)
	})
	entered := make(chan struct{})
	server := identityServer(t, func(w http.ResponseWriter, r *http.Request, login identityLogin) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("removing the account did not cancel PKP authentication")
		}
	})
	d := startIdentity(t, f, t.TempDir(), server, "")
	code := beginQR(t, d, QRSignInRequest{})
	key := finishQR(t, d, code.ID).Account.ID
	approveIdentity(t, d, key)
	s := d.byKey(key)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("QR did not start PKP login")
	}
	if !d.Status().Configured || s.view(false).PKPState != "pending" {
		t.Fatal("waiting for PKP blocked PikPak")
	}
	if _, err := d.RemoveAccount(key); err != nil {
		t.Fatal(err)
	}
	if len(d.Accounts()) != 0 || s.view(false).PKPState != "" || s.pkp.Token != "" {
		t.Fatal("a late login revived the removed account")
	}
}

func TestPKPIdentityOfflineRecoveryAndRefusal(t *testing.T) {
	for _, code := range []int{503, 401} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			server := identityServer(t, func(w http.ResponseWriter, _ *http.Request, _ identityLogin) { w.WriteHeader(code) })
			d := startIdentity(t, f, t.TempDir(), server, "")
			req := SignInRequest{Login: "a@example.com", Password: "pw-a"}
			key := signIn(t, d, req).Account.ID
			approveIdentity(t, d, key)
			state := map[int]string{503: "offline", 401: "refused"}[code]
			if a := identityState(t, d, key, state); a.PKPID != "" || !d.Status().Configured || a.NeedsPassword {
				t.Fatal("failed PKP login changed PikPak state or exposed an unauthenticated identity")
			}
			writes := len(f.writes)
			d2 := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
			key2 := signIn(t, d2, req).Account.ID
			approveIdentity(t, d2, key2)
			if identityState(t, d2, key2, "ready").PKPID == "" || len(f.writes) != writes {
				t.Fatal("reconnecting regenerated the saved identity")
			}
		})
	}
}

package services

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

// Run the real desktop protocol against an isolated PikPak + OSS fixture.
// Only values an independent PKP service should see are accepted here.
func personalServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	var mu sync.Mutex
	challenges := map[string]bool{}
	var owner, token, latest string
	var rejectOnce bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, _ := io.ReadAll(r.Body)
		for _, value := range []string{"user-a", "user-b", "example.com", "pw-a", "theme", "layout", "secret", "login.json", "preferences-"} {
			if bytes.Contains(body, []byte(value)) || strings.Contains(r.Header.Get("Authorization"), value) {
				t.Error("unexpected account data sent to PKP")
			}
		}
		if r.URL.RawQuery != "" || r.Header.Get("X-Device-Id") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected metadata")
		}
		mu.Lock()
		defer mu.Unlock()
		pointer := func() personalPointer {
			if latest == "" {
				return personalPointer{}
			}
			return personalPointer{latest, "2026-12-25T18:00:00Z"}
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/challenge":
			if len(body) != 0 || r.Header.Get("Authorization") != "" {
				t.Error("challenge leaked context")
			}
			challenge := randomLocalID() + randomLocalID()
			challenges[challenge] = true
			writeLicenseJSON(w, map[string]string{"challenge": challenge})
		case "POST /v1/login":
			var proof map[string]string
			if json.Unmarshal(body, &proof) != nil || len(proof) != 3 || !challenges[proof["challenge"]] || r.Header.Get("Authorization") != "" {
				t.Error("wrong proof envelope")
				w.WriteHeader(401)
				return
			}
			challenge := proof["challenge"]
			delete(challenges, challenge)
			key, _ := hex.DecodeString(proof["publicKey"])
			sig, _ := hex.DecodeString(proof["signature"])
			if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, []byte("pkp-personal-v1\n"+challenge), sig) || owner != "" && owner != proof["publicKey"] {
				t.Error("incorrect proof or changed identity")
				w.WriteHeader(401)
				return
			}
			owner = proof["publicKey"]
			token = randomLocalID() + randomLocalID()
			writeLicenseJSON(w, personalSession{Token: token, ExpiresAt: time.Now().Unix() + 1800, personalPointer: pointer()})
		default:
			if token == "" || r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(401)
				return
			}
			switch r.Method + " " + r.URL.Path {
			case "GET /v1/preferences":
				writeLicenseJSON(w, pointer())
			case "PUT /v1/preferences":
				var b map[string]string
				if json.Unmarshal(body, &b) != nil || len(b) != 2 || !personalHex(b["id"], 16) || b["previous"] != latest {
					t.Error("bad compare-and-set")
					w.WriteHeader(409)
					return
				}
				if !rejectOnce {
					rejectOnce = true
					w.WriteHeader(401)
					return
				}
				latest = b["id"]
				writeLicenseJSON(w, pointer())
			case "DELETE /v1/session":
				token = ""
				w.WriteHeader(204)
			default:
				t.Error("unknown route")
				w.WriteHeader(400)
			}
		}
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func personalDevice(t *testing.T, f *licenseFixture, server *httptest.Server, dir string) (*DriveService, string) {
	t.Helper()
	d := startAccounts(t, dir, f.api, &memoryVault{})
	d.opts.PersonalAPIURL = server.URL
	if !d.Status().Configured {
		signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"})
	}
	return d, d.Status().AccountID
}

func TestPersonalJointConsent(t *testing.T) {
	ctx := t.Context()
	f, lic := newLicenseFixture(t)
	f.paginateRoot()
	prefs, requests := personalServer(t)
	var logins atomic.Int32
	endpoint := identityServer(t, func(w http.ResponseWriter, _ *http.Request, login identityLogin) {
		logins.Add(1)
		writeLicenseJSON(w, pkpSession{ID: login.ID, Token: strings.Repeat("c", 64), ExpiresAt: time.Now().Add(24 * time.Hour).Unix()})
	})
	open := func(dir, license string) *DriveService {
		d := startIdentity(t, f, dir, endpoint, license)
		d.opts.PersonalAPIURL = prefs.URL
		return d
	}
	dir := t.TempDir()
	d := open(dir, "")
	a := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	checkOff := func(choice string) {
		t.Helper()
		st, err := d.PersonalState(ctx, a)
		if err != nil || st.Choice != choice || st.SignedIn || d.byKey(a).view(false).PKPState != "" {
			t.Fatalf("unexpected consent or identity: %+v, %v", st, err)
		}
		if _, err := d.ResumePersonalLogin(ctx, a); !errors.Is(err, errPersonalOff) {
			t.Fatalf("resumed without permission: %v", err)
		}
	}
	checkOff("ask")
	if _, err := d.SetPersonalLogin(ctx, a, false); err != nil {
		t.Fatal(err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	d = open(dir, "")
	checkOff("off")
	if f.cloudRequests() != 0 || requests.Load() != 0 || logins.Load() != 0 {
		t.Fatal("new or declined account reached a service or the drive")
	}
	st, err := d.SetPersonalLogin(ctx, a, true)
	if err != nil || !st.SignedIn || st.Choice != "on" {
		t.Fatalf("approve: %+v %v", st, err)
	}
	id := identityState(t, d, a, "ready").PKPID
	want := PersonalPreferences{Theme: "dark", Layout: "list"}
	if _, err := d.BackupPreferences(ctx, a, want); err != nil {
		t.Fatal(err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string)
	for k, file := range f.files["user-a"] {
		files[file.Name] = k
	}
	if id == "" || files[identityFile] == "" || files[personalLoginFile] == "" || len(files) != 4 || f.trashCalls != 0 {
		t.Fatal("missing credentials or an unexpected temporary file")
	}
	writes := len(f.writes)
	d = open(dir, "")
	if st, err := d.ResumePersonalLogin(ctx, a); err != nil || !st.SignedIn || identityState(t, d, a, "ready").PKPID != id || logins.Load() != 1 {
		t.Fatalf("restart did not reuse consent and identity: %+v %v", st, err)
	}
	if _, err := d.SetPersonalLogin(ctx, a, false); err != nil {
		t.Fatal(err)
	}
	checkOff("off")
	if _, err := f.vault.Password(d.identityKey(a, "user-a")); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("cached identity survived sign-out")
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	before := requests.Load()
	f.seedCloudLicense("user-a", f.signDoc("user-a", "token", f.now.Add(-time.Hour), f.now.Add(time.Hour), nil))
	d = open(dir, lic.URL)
	checkOff("off")
	d.byKey(a).pkpWG.Wait()
	if doc, err := d.readLocalLicense(a); err != nil || doc == nil || doc.RoamToken != "token" || requests.Load() != before || logins.Load() != 1 {
		t.Fatal("disabling sign-in prevented license recovery or restarted a login")
	}
	d = open(t.TempDir(), "")
	a = signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	checkOff("ask")
	if _, err := d.SetPersonalLogin(ctx, a, true); err != nil {
		t.Fatal(err)
	}
	if got, err := d.RestorePreferences(ctx, a); err != nil || got != want || identityState(t, d, a, "ready").PKPID != id || logins.Load() != 2 || len(f.writes) != writes || f.trashCalls != 0 {
		t.Fatalf("second device changed or failed to recover the originals: %+v %v", got, err)
	}
}

func TestPersonalConcurrentFirstDevices(t *testing.T) {
	f, _ := newLicenseFixture(t)
	prefs, _ := personalServer(t)
	endpoint := identityServer(t, nil)
	// Both devices have observed a missing login.json before either publishes.
	var uploads atomic.Int32
	ready := make(chan struct{})
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/bucket/") {
			if uploads.Add(1) == 2 {
				close(ready)
			}
			select {
			case <-ready:
			case <-r.Context().Done():
				return
			case <-time.After(3 * time.Second):
				t.Error("second device never started")
				return
			}
		}
		f.serveDrive(w, r)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	devices := []*DriveService{startIdentity(t, f, t.TempDir(), endpoint, ""), startIdentity(t, f, t.TempDir(), endpoint, "")}
	done := make(chan error, 2)
	for _, d := range devices {
		d.opts.PersonalAPIURL = prefs.URL
		id := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
		go func() { _, err := d.SetPersonalLogin(ctx, id, true); done <- err }()
	}
	for range devices {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	a, b := devices[0], devices[1]
	key := a.Status().AccountID
	first, second := identityState(t, a, key, "ready"), identityState(t, b, key, "ready")
	pin := a.byKey(key).record().PersonalLogin
	if first.PKPID == "" || first.PKPID != second.PKPID || pin == "" || pin != b.byKey(key).record().PersonalLogin {
		t.Fatal("devices did not converge on both credentials")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.files["user-a"]) != 3 || f.trashCalls != 1 {
		t.Fatal("expected only the competing temporary upload to be removed")
	}
}

func TestPersonalFailedOptOutAndExpiry(t *testing.T) {
	f, _ := newLicenseFixture(t)
	prefs, calls := personalServer(t)
	d := startIdentity(t, f, t.TempDir(), identityServer(t, nil), "")
	d.opts.PersonalAPIURL = prefs.URL
	key := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	ctx := t.Context()
	if _, err := d.SetPersonalLogin(ctx, key, true); err != nil {
		t.Fatal(err)
	}
	identityState(t, d, key, "ready")
	s := d.byKey(key)
	s.mu.Lock()
	s.personal.ExpiresAt = time.Now().Unix() - 1
	s.mu.Unlock()
	if st, err := d.PersonalState(ctx, key); err != nil || st.SignedIn || st.Choice != "on" || st.ExpiresAt != 0 {
		t.Fatalf("expired session: %+v %v", st, err)
	}
	blocked := d.accountsPath() + ".tmp"
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetPersonalLogin(ctx, key, false); !errors.Is(err, errPersonalDisable) {
		t.Fatalf("missing persistence warning: %v", err)
	}
	s.pkpWG.Wait()
	before := calls.Load()
	d.startPKP(s, false)
	if st, err := d.PersonalState(ctx, key); err != nil || st.Choice != "off" || st.DisableWarning == "" || st.SignedIn || s.view(false).PKPState != "" {
		t.Fatalf("local refusal lost: %+v %v", st, err)
	}
	if _, err := d.ResumePersonalLogin(ctx, key); !errors.Is(err, errPersonalOff) || calls.Load() != before {
		t.Fatal("failed save resumed login")
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if st, err := d.SetPersonalLogin(ctx, key, false); err != nil || st.DisableWarning != "" {
		t.Fatalf("retry: %+v, %v", st, err)
	}
	if storedLoginChoice(t, d, key) != "off" {
		t.Fatal("retry did not persist the refusal")
	}
}

func storedLoginChoice(t *testing.T, d *DriveService, key string) string {
	t.Helper()
	snapshot, _, err := readAccounts(d.accountsPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range snapshot.Accounts {
		if account.Key == key {
			return account.PersonalLogin
		}
	}
	t.Fatal("account missing from persisted snapshot")
	return ""
}

func TestPersonalWarningFollowsAccountUntilSnapshotSaved(t *testing.T) {
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	d, a := personalDevice(t, f, server, t.TempDir())
	ctx := t.Context()
	if _, err := d.SetPersonalLogin(ctx, a, true); err != nil {
		t.Fatal(err)
	}
	b := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	switchTo := func(id string) PersonalStatus {
		t.Helper()
		if _, err := d.SwitchAccount(id); err != nil {
			t.Fatal(err)
		}
		st, err := d.PersonalState(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	switchTo(a)
	blocked := d.accountsPath() + ".tmp"
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetPersonalLogin(ctx, a, false); !errors.Is(err, errPersonalDisable) {
		t.Fatal(err)
	}
	if switchTo(b).DisableWarning != "" || switchTo(a).DisableWarning == "" {
		t.Fatal("unsaved choice did not follow its owner")
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RenameAccount(a, "Alpha"); err != nil {
		t.Fatal(err)
	}
	if st, err := d.PersonalState(ctx, a); err != nil || st.DisableWarning != "" || storedLoginChoice(t, d, a) != "off" {
		t.Fatalf("completed snapshot did not persist refusal: %+v %v", st, err)
	}
}

func TestPersonalLiveReauthenticationResetsSession(t *testing.T) {
	f, _ := newLicenseFixture(t)
	server, requests := personalServer(t)
	d, id := personalDevice(t, f, server, t.TempDir())
	ctx := t.Context()
	if _, err := d.SetPersonalLogin(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	before := d.Status()
	res := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"})
	if res.Status.AccountID != id || res.Status.SessionGeneration == before.SessionGeneration {
		t.Fatal("online reauthentication did not invalidate the first session")
	}
	if st, err := d.PersonalState(ctx, id); err != nil || st.SignedIn || st.Choice != "on" {
		t.Fatalf("stale session or lost choice: %+v %v", st, err)
	}
	calls := requests.Load()
	if st, err := d.ResumePersonalLogin(ctx, id); err != nil || !st.SignedIn || requests.Load() != calls+2 {
		t.Fatalf("preference renewal: %+v %v", st, err)
	}
}

func TestPersonalCancelledCommitDoesNotGrantOnRestart(t *testing.T) {
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	d, key := personalDevice(t, f, server, t.TempDir())
	s := d.byKey(key)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.commitPersonal(ctx, s, strings.Repeat("a", 64), personalSession{}); !errors.Is(err, errLicenseIdentity) {
		t.Fatal(err)
	}
	if storedLoginChoice(t, d, key) != "" || s.record().PersonalLogin != "" {
		t.Fatal("cancelled grant was committed")
	}
	if _, err := os.Stat(d.accountsPath() + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled grant left a candidate snapshot")
	}
}

func TestPersonalLegacyApprovalDoesNotAuthorizeIdentity(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	prefs, calls := personalServer(t)
	dir := t.TempDir()
	d, a := personalDevice(t, f, prefs, dir)
	if _, err := d.SetPersonalLogin(ctx, a, true); err != nil {
		t.Fatal(err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	before, reads := calls.Load(), f.cloudRequests()
	d = startIdentity(t, f, dir, identityServer(t, nil), "")
	d.opts.PersonalAPIURL = prefs.URL
	if st, err := d.PersonalState(ctx, a); err != nil || st.Choice != "ask" || d.byKey(a).view(false).PKPState != "" {
		t.Fatalf("old approval was expanded: %+v %v", st, err)
	}
	if _, err := d.ResumePersonalLogin(ctx, a); !errors.Is(err, errPersonalOff) || calls.Load() != before || f.cloudRequests() != reads {
		t.Fatal("upgrade used the old approval")
	}
	if st, err := d.SetPersonalLogin(ctx, a, true); err != nil || !st.SignedIn || identityState(t, d, a, "ready").PKPID == "" || len(f.files["user-a"]) != 3 {
		t.Fatalf("upgrade did not preserve the pinned preference credential: %+v %v", st, err)
	}
}

func TestPersonalChangedIssuerRequiresFreshApproval(t *testing.T) {
	f, _ := newLicenseFixture(t)
	prefs, requests := personalServer(t)
	dir := t.TempDir()
	first := startIdentity(t, f, dir, identityServer(t, nil), "")
	first.opts.PersonalAPIURL = prefs.URL
	id := signIn(t, first, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	if _, err := first.SetPersonalLogin(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	original := identityState(t, first, id, "ready").PKPID
	if err := first.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	before, reads := requests.Load(), f.cloudRequests()
	var logins atomic.Int32
	endpoint := identityServer(t, func(w http.ResponseWriter, r *http.Request, login identityLogin) {
		logins.Add(1)
		writeLicenseJSON(w, pkpSession{ID: login.ID, Token: strings.Repeat("b", 64), ExpiresAt: time.Now().Add(time.Hour).Unix()})
	})
	d := startIdentity(t, f, dir, endpoint, "")
	d.opts.PersonalAPIURL = prefs.URL
	if _, err := d.ResumePersonalLogin(t.Context(), id); !errors.Is(err, errPersonalOff) || logins.Load() != 0 || requests.Load() != before || f.cloudRequests() != reads {
		t.Fatal("changed receiver reused previous consent")
	}
	if _, err := d.SetPersonalLogin(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	if identityState(t, d, id, "ready").PKPID != original || logins.Load() != 1 || d.byKey(id).record().IdentityIssuer != endpoint+"/v1/identity" {
		t.Fatal("new approval did not bind the actual receiver or preserve existing credentials")
	}
}

func TestPersonalDisableDuringIdentityExchange(t *testing.T) {
	f, _ := newLicenseFixture(t)
	prefs, _ := personalServer(t)
	started := make(chan struct{})
	endpoint := identityServer(t, func(w http.ResponseWriter, r *http.Request, login identityLogin) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("identity exchange was not cancelled")
		}
	})
	d := startIdentity(t, f, t.TempDir(), endpoint, "")
	d.opts.PersonalAPIURL = prefs.URL
	a := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	if _, err := d.SetPersonalLogin(t.Context(), a, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("identity login never started")
	}
	if st, err := d.SetPersonalLogin(t.Context(), a, false); err != nil || st.Choice != "off" || st.SignedIn {
		t.Fatalf("disable: %+v %v", st, err)
	}
	s := d.byKey(a)
	s.pkpWG.Wait()
	if _, err := f.vault.Password(d.identityKey(a, "user-a")); !errors.Is(err, ErrNoSavedPassword) || s.view(false).PKPState != "" || len(f.files["user-a"]) != 3 {
		t.Fatal("late identity response or deleted cloud files")
	}
}

func TestPersonalConsentAndRoaming(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, calls := personalServer(t)
	dir := t.TempDir()
	d, id := personalDevice(t, f, server, dir)
	st, err := d.PersonalState(ctx, id)
	if err != nil || st.Choice != "ask" || st.SignedIn {
		t.Fatalf("initial: %+v %v", st, err)
	}
	want := PersonalPreferences{Theme: "dark", Layout: "list"}
	if _, err = d.ResumePersonalLogin(ctx, id); !errors.Is(err, errPersonalOff) {
		t.Fatal(err)
	}
	if _, err = d.BackupPreferences(ctx, id, want); !errors.Is(err, errPersonalOff) {
		t.Fatal(err)
	}
	if _, err = d.RestorePreferences(ctx, id); !errors.Is(err, errPersonalOff) {
		t.Fatal(err)
	}
	if _, err = d.SetPersonalLogin(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	d, id = personalDevice(t, f, server, dir)
	if st, err = d.PersonalState(ctx, id); err != nil || st.Choice != "off" || calls.Load() != 0 || len(f.writes) > 0 {
		t.Fatalf("decline was not local: %+v %v", st, err)
	}
	if _, err = d.ResumePersonalLogin(ctx, id); !errors.Is(err, errPersonalOff) {
		t.Fatal(err)
	}
	st, err = d.SetPersonalLogin(ctx, id, true)
	if err != nil || !st.SignedIn || st.Choice != "on" || st.BackedUpAt != "" || calls.Load() != 2 {
		t.Fatalf("explicit sign-in: %+v %v", st, err)
	}
	var cred personalCredential
	for key, file := range f.files["user-a"] {
		if file.Name == personalLoginFile {
			if file.ParentID != "folder" || json.Unmarshal(f.data[key], &cred) != nil || bytes.Contains(f.data[key], []byte("user-a")) {
				t.Fatal("credential not scoped to /.pkp")
			}
		}
	}
	if len(cred.Secret) != 32 || len(f.files["user-a"]) != 2 {
		t.Fatal("unexpected initial files")
	}
	saved, err := os.ReadFile(d.accountsPath())
	encoded, _ := json.Marshal(cred.Secret)
	bridge, _ := json.Marshal(st)
	if err != nil || bytes.Contains(saved, encoded) || bytes.Contains(bridge, []byte(cred.PublicKey)) || bytes.Contains(bridge, encoded) || bytes.Contains(saved, []byte(d.byKey(id).personal.Token)) {
		t.Fatal("credential or session exposed")
	}
	if _, err = d.RestorePreferences(ctx, id); !errors.Is(err, errPersonalBackup) {
		t.Fatal(err)
	}
	if _, err = d.BackupPreferences(ctx, id, PersonalPreferences{Theme: "dark", Layout: "bad"}); !errors.Is(err, errPersonalBackup) {
		t.Fatal(err)
	}
	st, err = d.BackupPreferences(ctx, id, want)
	if err != nil || st.BackedUpAt == "" {
		t.Fatalf("backup after server expiry: %+v %v", st, err)
	}
	written := len(f.writes)
	d, id = personalDevice(t, f, server, dir)
	if st, err = d.PersonalState(ctx, id); err != nil || st.Choice != "on" || st.SignedIn {
		t.Fatalf("cold start: %+v %v", st, err)
	}
	if st, err = d.ResumePersonalLogin(ctx, id); err != nil || !st.SignedIn || st.BackedUpAt == "" {
		t.Fatalf("auto-login: %+v %v", st, err)
	}
	other, key := personalDevice(t, f, server, t.TempDir())
	if st, err = other.PersonalState(ctx, key); err != nil || st.Choice != "ask" {
		t.Fatal("consent propagated to another device")
	}
	if st, err = other.SetPersonalLogin(ctx, key, true); err != nil || !st.SignedIn || st.BackedUpAt == "" {
		t.Fatalf("roaming: %+v %v", st, err)
	}
	if got, err := other.RestorePreferences(ctx, key); err != nil || got != want || len(f.writes) != written {
		t.Fatalf("read-only recovery: %+v %v", got, err)
	}
	want = PersonalPreferences{Theme: "system", Layout: "grid"}
	if _, err = other.BackupPreferences(ctx, key, want); err != nil {
		t.Fatal(err)
	}
	if got, err := d.RestorePreferences(ctx, id); err != nil || got != want || len(f.files["user-a"]) != 4 || f.trashCalls != 0 {
		t.Fatalf("latest signed revision: %+v %v", got, err)
	}
	for k, file := range f.files["user-a"] {
		if file.Name == preferenceFilename(d.byKey(id).personal.BackupID) {
			f.data[k] = bytes.Replace(f.data[k], []byte("system"), []byte("light"), 1)
		}
	}
	if got, err := d.RestorePreferences(ctx, id); !errors.Is(err, errPersonalBackup) || got != (PersonalPreferences{}) {
		t.Fatal("tampered backup applied")
	}
	before := calls.Load()
	if st, err = d.SetPersonalLogin(ctx, id, false); err != nil || st.Choice != "off" || st.SignedIn || calls.Load() != before+1 || !d.Status().Configured || len(f.files["user-a"]) != 4 {
		t.Fatalf("sign out: %+v %v", st, err)
	}
}

func TestPersonalWrongOwnerAndMissingCredential(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, calls := personalServer(t)
	d, a := personalDevice(t, f, server, t.TempDir())
	licenseID := f.seedCloudLicense("user-a", f.signDoc("user-a", "roam", f.now, f.now.Add(time.Hour), nil))
	f.files["user-a"]["legacy"] = drive.File{ID: "legacy", Name: "account.json", Kind: drive.KindFile, ParentID: "folder", UserID: "user-a"}
	if _, err := d.SetPersonalLogin(ctx, a, true); err != nil {
		t.Fatal(err)
	}
	if f.files["user-a"]["legacy"].Name != "account.json" || f.files["user-a"][licenseID].Name != "license.json" || f.trashCalls != 0 {
		t.Fatal("login disturbed other files")
	}
	b := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	writes := len(f.writes)
	requests := calls.Load()
	for k, file := range f.files["user-a"] {
		if file.Name == personalLoginFile || file.Name == ".pkp" {
			file.UserID = "user-b"
			f.files["user-b"][k] = file
			if file.Name == personalLoginFile {
				delete(f.files["user-a"], k)
			}
		}
	}
	if _, err := d.SetPersonalLogin(ctx, b, true); !errors.Is(err, errPersonalKey) {
		t.Fatal("copied credential accepted")
	}
	if _, err := d.SetPersonalLogin(ctx, a, true); !errors.Is(err, errLicenseIdentity) {
		t.Fatal("background account accepted")
	}
	if _, err := d.SwitchAccount(a); err != nil {
		t.Fatal(err)
	}
	if _, err := d.BackupPreferences(ctx, a, PersonalPreferences{Theme: "light", Layout: "list"}); !errors.Is(err, errPersonalKey) {
		t.Fatal("missing credential accepted")
	}
	if _, err := d.ResumePersonalLogin(ctx, a); !errors.Is(err, errPersonalKey) {
		t.Fatal("new identity created implicitly")
	}
	if st, _ := d.PersonalState(ctx, a); st.SignedIn || st.Choice != "on" || len(f.writes) != writes || calls.Load() != requests {
		t.Fatal("wrong, lost or copied credential issued requests")
	}
}

func TestPersonalRejectsCloudConflicts(t *testing.T) {
	for _, problem := range []string{"file-at-root", "invalid", "oversized", "duplicate", "incomplete", "foreign", "foreign-login", "folder-at-login", "deleted"} {
		t.Run(problem, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			server, calls := personalServer(t)
			d, a := personalDevice(t, f, server, t.TempDir())
			files := f.files["user-a"]
			root := drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder, UserID: "user-a"}
			login := drive.File{ID: "login", Name: personalLoginFile, Kind: drive.KindFile, UserID: "user-a", ParentID: "folder", Phase: drive.PhaseComplete}
			want := errCloudConflict
			f.data[login.ID] = []byte("not a PKP credential")
			switch problem {
			case "invalid":
				want = errPersonalKey
			case "oversized":
				want = errPersonalKey
				f.data[login.ID] = make([]byte, cloudDocLimit+1)
			case "folder-at-login":
				login.Kind = drive.KindFolder
			case "deleted":
				root.DeleteTime = "yesterday"
			case "foreign-login":
				login.UserID = "user-b"
			case "file-at-root":
				root.Kind = drive.KindFile
			case "foreign":
				root.UserID = "user-b"
			case "incomplete":
				want = errPersonalKey
				login.Phase = drive.PhasePending
			case "duplicate":
				dup := login
				dup.ID = "other"
				files[dup.ID] = dup
			}
			files[root.ID] = root
			files[login.ID] = login
			if st, err := d.SetPersonalLogin(t.Context(), a, true); err != want || st.SignedIn || len(f.writes) != 0 || f.trashCalls != 0 || calls.Load() != 0 {
				t.Fatalf("unsafe cloud conflict handling: %+v %v, want %v", st, err, want)
			}
		})
	}
}

func TestPersonalRejectsAmbiguousRootAcrossPages(t *testing.T) {
	for _, problem := range []string{"duplicate", "loop", "rejected", "rate-limited"} {
		t.Run(problem, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			server, calls := personalServer(t)
			root := drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder, UserID: "user-a"}
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != http.MethodGet || r.URL.Path != "/drive/v1/files" || q.Get("parent_id") != "" {
					f.serveDrive(w, r)
					return
				}
				if q.Get("page_token") == "" {
					writeLicenseJSON(w, drive.FileList{Files: []drive.File{root}, NextPageToken: "more"})
					return
				}
				switch problem {
				case "duplicate":
					other := root
					other.ID = "another"
					writeLicenseJSON(w, drive.FileList{Files: []drive.File{other}})
				case "loop":
					writeLicenseJSON(w, drive.FileList{Files: []drive.File{}, NextPageToken: "more"})
				default:
					if problem == "rate-limited" {
						w.WriteHeader(http.StatusTooManyRequests)
					}
					writeLicenseJSON(w, map[string]string{"error": "file_invalid_file_filters", "error_description": "secret"})
				}
			})
			d, key := personalDevice(t, f, server, t.TempDir())
			want := errCloudRequest
			switch problem {
			case "duplicate":
				want = errCloudConflict
			case "rate-limited":
				want = errLicenseRateLimited
			}
			if st, err := d.SetPersonalLogin(t.Context(), key, true); err != want || st.SignedIn || calls.Load() != 0 || len(f.writes) != 0 || f.trashCalls != 0 {
				t.Fatalf("trusted a partial listing or exposed an API error: %+v, %v (want %v)", st, err, want)
			}
			if st, err := d.CheckLicense(t.Context(), key); err != want || st.Active {
				t.Fatalf("license accepted partial listing: %+v, %v (want %v)", st, err, want)
			}
		})
	}
}

func TestPersonalMalformedListingNeverCreatesCredentials(t *testing.T) {
	for _, test := range []struct{ at, body string }{
		{"root", `{}`}, {"root", `null`}, {"root", `{"files":null}`},
		{"root", `{"kind":"drive#taskList","files":[]}`}, {"root", `{"files":[null]}`},
		{"folder", `{"error":"bad_filters","error_code":"9","files":[]}`}, {"folder", `{}`},
		{"second", `{"kind":"drive#file"}`}, {"second", `null`},
	} {
		t.Run(test.at+test.body, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			server, calls := personalServer(t)
			if test.at == "folder" {
				f.files["user-a"]["folder"] = drive.File{ID: "folder", Kind: drive.KindFolder, Name: ".pkp"}
			}
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method == "GET" && r.URL.Path == "/drive/v1/files" && (test.at != "folder" || q.Get("parent_id") == "folder") {
					if test.at == "second" && q.Get("page_token") == "" {
						io.WriteString(w, `{"files":[],"next_page_token":"more"}`)
					} else {
						io.WriteString(w, test.body)
					}
					return
				}
				f.serveDrive(w, r)
			})
			d, key := personalDevice(t, f, server, t.TempDir())
			st, err := d.SetPersonalLogin(t.Context(), key, true)
			if err != errCloudRequest || st.SignedIn || calls.Load() != 0 || len(f.writes) != 0 || f.trashCalls != 0 {
				t.Fatalf("invalid listing accepted: %+v, %v, writes %v", st, err, f.writes)
			}
		})
	}
}

func TestPersonalConflictInvalidatesOnlyLogin(t *testing.T) {
	for _, problem := range []string{"duplicate", "folder", "foreign", "snapshot"} {
		t.Run(problem, func(t *testing.T) {
			f, d, key, _ := recoveryDevice(t)
			ctx := t.Context()
			if problem == "snapshot" {
				seedRoamingSiblings(t, f, d, key, 1, siblingPlay)
			}
			files := f.files["user-a"]
			var original drive.File
			for _, file := range files {
				if problem == "snapshot" && strings.HasSuffix(file.Name, ".bin") || problem != "snapshot" && file.Name == personalLoginFile {
					original = file
					break
				}
			}
			bad := original
			switch problem {
			case "folder":
				bad.Kind = drive.KindFolder
			case "foreign":
				bad.UserID = "user-b"
			default:
				bad.ID = "other"
			}
			files[bad.ID] = bad
			writes := len(f.writes)
			if _, err := d.SyncPersonal(ctx, key, roamingWeb()); err != errCloudConflict {
				t.Fatal(err)
			}
			st, err := d.PersonalState(ctx, key)
			if err != nil || st.Choice != "on" || st.SignedIn != (problem == "snapshot") || len(f.writes) != writes || f.trashCalls != 0 {
				t.Fatalf("conflict changed wrong session or cloud files: %+v %v", st, err)
			}
			if problem != "snapshot" {
				if _, err := d.ResumePersonalLogin(ctx, key); err != errCloudConflict {
					t.Fatalf("retried using stale credentials: %v", err)
				}
			}
			delete(files, bad.ID)
			files[original.ID] = original
			st, err = d.ResumePersonalLogin(ctx, key)
			if err != nil || !st.SignedIn || len(f.writes) != writes {
				t.Fatalf("could not reuse original login: %+v %v", st, err)
			}
		})
	}
}

func TestPersonalNoLateConsent(t *testing.T) {
	for _, event := range []string{"switch-back", "lock", "disable", "remove", "sign-in"} {
		t.Run(event, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			started, release := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/challenge" {
					t.Error("request after cancellation")
					w.WriteHeader(401)
					return
				}
				close(started)
				<-release
				writeLicenseJSON(w, map[string]string{"challenge": strings.Repeat("a", 64)})
			}))
			t.Cleanup(server.Close)
			defer close(release)
			d, a := personalDevice(t, f, server, t.TempDir())
			ctx := t.Context()
			b := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
			if _, err := d.SwitchAccount(a); err != nil {
				t.Fatal(err)
			}
			lock := NewAppLockService(d, nil, nil)
			done := make(chan error, 1)
			go func() { _, err := d.SetPersonalLogin(ctx, a, true); done <- err }()
			select {
			case <-started:
				s := d.byKey(a)
				if !s.cloudMu.TryLock() {
					t.Fatal("slow challenge blocked other drive operations")
				}
				s.cloudMu.Unlock()
			case err := <-done:
				t.Fatalf("early finish %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("missing challenge")
			}
			switch event {
			case "switch-back":
				_, _ = d.SwitchAccount(b)
				_, _ = d.SwitchAccount(a)
			case "lock":
				lock.lock()
				lock.releaseLock()
			case "disable":
				if _, err := d.SetPersonalLogin(ctx, a, false); err != nil {
					t.Fatal(err)
				}
			case "remove":
				if _, err := d.RemoveAccount(a); err != nil {
					t.Fatal(err)
				}
			case "sign-in":
				signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"})
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cancelled approval accepted")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("request not cancelled")
			}
			if st, _ := d.PersonalState(ctx, a); st.Choice == "on" || st.SignedIn || len(f.writes) != 0 {
				t.Fatal("late approval changed state")
			}
		})
	}
}

func TestPersonalServiceFailureIsPrivateAndRetryable(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
	defer target.Close()
	f, _ := newLicenseFixture(t)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret", http.StatusTemporaryRedirect)
	}))
	defer bad.Close()
	d, id := personalDevice(t, f, bad, t.TempDir())
	ctx := context.Background()
	if _, err := d.SetPersonalLogin(ctx, id, true); !errors.Is(err, errPersonalService) || leaked.Load() || len(f.writes) != 0 {
		t.Fatalf("redirect reached the cloud: %v", err)
	}
	if st, _ := d.PersonalState(ctx, id); st.Choice != "ask" || st.SignedIn {
		t.Fatal("failed login silently authorized")
	}
	server, calls := personalServer(t)
	d.opts.PersonalAPIURL = server.URL
	f.failUpload = true
	if _, err := d.SetPersonalLogin(ctx, id, true); !errors.Is(err, errCloudRequest) || calls.Load() != 1 {
		t.Fatal("registered unavailable credential")
	}
	f.failUpload = false
	if st, err := d.SetPersonalLogin(ctx, id, true); err != nil || !st.SignedIn {
		t.Fatalf("retry failed: %v", err)
	}
	main, aux := shortcutWindows(d, d.byKey(id), "folder")
	if _, err := d.SetPersonalLogin(previewTestContext(aux), id, false); err == nil {
		t.Fatal("viewer disabled login")
	}
	if st, err := d.PersonalState(previewTestContext(main), id); err != nil || !st.SignedIn {
		t.Fatal("main window lost login")
	}
}

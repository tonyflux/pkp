package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/drive"
)

// memoryVault stands in for the keychain, which tests must not touch.
type memoryVault struct {
	mu        sync.Mutex
	passwords map[string]string
}

func (v *memoryVault) Password(account string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if p, ok := v.passwords[account]; ok {
		return p, nil
	}
	return "", ErrNoSavedPassword
}

func (v *memoryVault) SetPassword(account, password string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.passwords == nil {
		v.passwords = map[string]string{}
	}
	v.passwords[account] = password
	return nil
}

func (v *memoryVault) DeletePassword(account string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.passwords, account)
	return nil
}

// signInServer answers the auth endpoints and records every password a
// sign-in sent; refuse turns sign-ins down the way a changed password is.
type signInServer struct {
	*httptest.Server
	mu        sync.Mutex
	passwords []string
	refuse    bool
}

func newSignInServer(t *testing.T) *signInServer {
	t.Helper()
	s := &signInServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/signin" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.mu.Lock()
			s.passwords = append(s.passwords, body["password"])
			refuse := s.refuse
			s.mu.Unlock()
			if refuse {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":"password_not_match","error_code":4002,"error_description":"wrong password"}`)
				return
			}
		}
		if authAndTokenRoutes(w, r) {
			return
		}
		io.WriteString(w, `{}`)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *signInServer) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.passwords...)
}

func startSignInService(t *testing.T, dir string, srv *signInServer, vault PasswordVault) *DriveService {
	t.Helper()
	svc := NewDriveService(DriveOptions{
		ConfigDir:   dir,
		APIBaseURL:  srv.URL,
		AuthBaseURL: srv.URL,
		NoIndexSync: true,
		Passwords:   vault,
		Logger:      quiet(),
	}, nil)
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	return svc
}

func nextSignIn(svc *DriveService) uint64 {
	svc.signInMu.Lock()
	defer svc.signInMu.Unlock()
	return svc.signInSeq + 1
}

// signIn signs login in through the form and fails the test on a refusal.
func signIn(t *testing.T, svc *DriveService, req SignInRequest) SignInResult {
	t.Helper()
	req.Seq = nextSignIn(svc)
	req.Epoch = svc.Status().SignInEpoch
	res, err := svc.SignIn(req)
	if err != nil {
		t.Fatalf("sign in %s: %v", req.Login, err)
	}
	if res.Failure != "" {
		t.Fatalf("sign in %s refused: %s %s", req.Login, res.Failure, res.Message)
	}
	return res
}

func TestSignInUnreadablePreferencesDoNotRemember(t *testing.T) {
	d := startSignInService(t, t.TempDir(), newSignInServer(t), &memoryVault{})
	if err := os.WriteFile(d.settingsPath(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if saved := d.SavedSignIn(""); saved.Remember || saved.AutoSignIn {
		t.Fatal("unreadable preferences opted into password storage")
	}
}

func TestSignInPasswordDeletionFailureSurvivesRestart(t *testing.T) {
	lockSystem(t)
	for _, alias := range []bool{false, true} {
		dir, api, vault := t.TempDir(), newAccountsAPI(t), &mcpImportFailVault{}
		const login = "owner@example.com"
		api.add(login, "pw", "owner")
		d := startAccounts(t, dir, api, vault)
		req := SignInRequest{Login: login, Password: "pw", SignInOptions: SignInOptions{Remember: true, AutoSignIn: true}}
		id := signIn(t, d, req).Account.ID
		req.Seq, req.Account, req.Remember = nextSignIn(d), id, false
		if alias {
			req.Login = "+8613800000000"
			api.add(req.Login, "pw", "owner")
		}
		vault.failDelete = true
		if res, err := d.SignIn(req); err != nil || res.Failure == "" || res.Message == "" || d.RecoverSignIn(req.Seq).Failure == "" {
			t.Fatal("reported success despite a blocked password deletion")
		}
		if err := os.Remove(d.credentialsPath(id)); err != nil {
			t.Fatal(err)
		}
		restored := startAccounts(t, dir, api, vault)
		if saved := restored.SavedSignIn(id); saved.Account != login || saved.HasPassword || saved.Remember || saved.AutoSignIn || restored.Status().Configured || restored.SavedSignIn("").Remember {
			t.Fatal("pending deletion lost the previous key or enabled sign-in")
		}
		l := lockService(restored, &memLockStore{})
		lockForReset(t, l)
		if err := l.ForgetAndSignOut(); err == nil || !l.Locked() || restored.byKey(id) == nil {
			t.Fatal("reset ignored pending credential cleanup")
		}
		vault.failDelete = false
		if err := l.ForgetAndSignOut(); err != nil || l.Locked() {
			t.Fatalf("retry: %v", err)
		}
		if _, err := vault.Password(login); !errors.Is(err, ErrNoSavedPassword) {
			t.Fatal("retry left the previous password behind")
		}
	}
}

func TestSignInFailedVaultWriteRetainsCleanupKey(t *testing.T) {
	dir, srv := t.TempDir(), newSignInServer(t)
	vault := &mcpImportFailVault{failSet: true, failDelete: true}
	d := startSignInService(t, dir, srv, vault)
	const login = "owner@example.com"
	res := signIn(t, d, SignInRequest{Login: login, Password: "pw", SignInOptions: SignInOptions{Remember: true, AutoSignIn: true}})
	if res.Message == "" || d.RecoverSignIn(1).Message != res.Message {
		t.Fatal("vault failure was hidden on the original or recovered receipt")
	}
	d = startSignInService(t, dir, srv, vault)
	if saved := d.SavedSignIn(res.Account.ID); saved.Remember || saved.AutoSignIn || saved.HasPassword {
		t.Fatal("ambiguous password write enabled sign-in")
	}
	if _, err := d.RemoveAccount(res.Account.ID); err == nil {
		t.Fatal("removal forgot an ambiguous vault write")
	}
	vault.failDelete = false
	if _, err := d.RemoveAccount(res.Account.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Password(login); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("orphaned password")
	}
}

type offlineLoginVault struct{ memoryVault }

func (*offlineLoginVault) SetPassword(string, string) error { return errVaultNotWritten }
func (*offlineLoginVault) DeletePassword(string) error      { return os.ErrPermission }

func TestSignInUnavailableVaultDoesNotStrandNewAccount(t *testing.T) {
	dir, srv, vault := t.TempDir(), newSignInServer(t), &offlineLoginVault{}
	d := startSignInService(t, dir, srv, vault)
	res := signIn(t, d, SignInRequest{Login: "owner@example.com", Password: "pw", SignInOptions: SignInOptions{Remember: true}})
	if res.Message == "" || d.SavedSignIn(res.Account.ID).Remember {
		t.Fatal("missing keyring was not reported")
	}
	d = startSignInService(t, dir, srv, vault)
	if _, err := d.RemoveAccount(res.Account.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSignInNoVaultRequiredWhenNeverRemembered(t *testing.T) {
	dir, srv := t.TempDir(), newSignInServer(t)
	vault := &mcpImportFailVault{failSet: true, failDelete: true}
	d := startSignInService(t, dir, srv, vault)
	id := signIn(t, d, SignInRequest{Login: "user@example.com", Password: "pw"}).Account.ID
	d = startSignInService(t, dir, srv, vault)
	if _, err := d.RemoveAccount(id); err != nil {
		t.Fatal(err)
	}
}

func TestSignInOldOptOutCanStillHaveAStoredPassword(t *testing.T) {
	dir, srv, vault := t.TempDir(), newSignInServer(t), &mcpImportFailVault{}
	const login = "owner@example.com"
	if err := vault.SetPassword(login, "old"); err != nil {
		t.Fatal(err)
	}
	// Old versions cleared Remember even when the vault refused deletion.
	if err := os.WriteFile(filepath.Join(dir, accountsFileName), []byte(`{"version":1,"accounts":[{"key":"old","login":"owner@example.com"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	d := startSignInService(t, dir, srv, vault)
	vault.failDelete = true
	if _, err := d.RemoveAccount("old"); err == nil || d.byKey("old") == nil || d.SavedSignIn("old").HasPassword {
		t.Fatal("lost cleanup key or offered an opted-out password")
	}
	vault.failDelete = false
	if _, err := d.RemoveAccount("old"); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Password(login); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("old password survived removal")
	}
}

func TestSignInCannotOrphanCredentialsOnListFailure(t *testing.T) {
	dir, srv, vault := t.TempDir(), newSignInServer(t), &memoryVault{}
	d := startSignInService(t, dir, srv, vault)
	if err := os.Mkdir(d.accountsPath()+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	const login = "new@example.com"
	res, err := d.SignIn(SignInRequest{Seq: 1, Login: login, Password: "pw", SignInOptions: SignInOptions{Remember: true}})
	if err != nil || res.Failure == "" || d.Status().Configured || d.RecoverSignIn(1).Failure == "" {
		t.Fatal("incomplete password sign-in committed")
	}
	if _, err := os.Stat(d.credentialsPath(drive.DeviceIDFor(login))); !os.IsNotExist(err) {
		t.Fatal("orphaned credentials")
	}
	if _, err := vault.Password(login); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("orphaned password")
	}
}

func TestUnreadableSettingsKeepAccountCredentials(t *testing.T) {
	vault := &memoryVault{}
	d := startSignInService(t, t.TempDir(), newSignInServer(t), vault)
	const login = "user@example.com"
	id := signIn(t, d, SignInRequest{Login: login, Password: "hunter2", SignInOptions: SignInOptions{Remember: true}}).Account.ID
	if err := os.WriteFile(d.settingsPath(), []byte(`{"appLock":`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SignIn(SignInRequest{Seq: nextSignIn(d), Login: login, Password: "hunter2", Account: id}); !errors.Is(err, errSettingsRead) {
		t.Fatal(err)
	}
	if _, err := d.RemoveAccount(id); !errors.Is(err, errSettingsRead) {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.settingsPath(), []byte(`{"nativePending":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RemoveAccount(id); !errors.Is(err, errRoamingJournal) {
		t.Fatal(err)
	}
	if password, err := vault.Password(login); err != nil || password != "hunter2" || !d.Status().Configured {
		t.Fatal("account credentials changed on failed preflight", err)
	}
}

// Both choices start ticked. Remember Account Password keeps the account's password in
// the vault, where an empty password on its Sign In Again form then signs in; a
// sign-in with it unticked forgets the password and the next form starts
// unticked. Removing the account forgets everything, and the next launch
// is the plain sign-in page.
func TestRememberedSignIn(t *testing.T) {
	srv := newSignInServer(t)
	vault := &memoryVault{}
	dir := t.TempDir()
	svc := startSignInService(t, dir, srv, vault)
	const account = "user@example.com"

	if got := svc.SavedSignIn(""); got != (SavedSignIn{Supported: true, Remember: true, AutoSignIn: true}) {
		t.Fatalf("before any sign-in: saved = %+v, want both choices ticked", got)
	}

	id := signIn(t, svc, SignInRequest{Login: account, Password: "hunter2", SignInOptions: SignInOptions{Remember: true, AutoSignIn: true}}).Account.ID
	want := SavedSignIn{Supported: true, Account: account, HasPassword: true, Remember: true, AutoSignIn: true}
	if got := svc.SavedSignIn(id); got != want {
		t.Fatalf("saved = %+v, want %+v", got, want)
	}

	again := signIn(t, svc, SignInRequest{Login: account, Account: id, SignInOptions: SignInOptions{Remember: true}})
	if sent := srv.sent(); len(sent) != 2 || sent[1] != "hunter2" {
		t.Errorf("passwords sent = %q, want the remembered one second", sent)
	}
	if !again.Existed || again.Account.ID != id || len(svc.Accounts()) != 1 {
		t.Errorf("signing the account in again made %+v and %d accounts, want the same one", again.Account, len(svc.Accounts()))
	}

	signIn(t, svc, SignInRequest{Login: account, Password: "hunter2", Account: id})
	if got := svc.SavedSignIn(id); got != (SavedSignIn{Supported: true, Account: account}) {
		t.Errorf("after signing in without remembering: saved = %+v, want no password, unticked", got)
	}
	if got := svc.SavedSignIn(""); got != (SavedSignIn{Supported: true}) {
		t.Errorf("next form after unticking: %+v, want it unticked", got)
	}
	if _, err := vault.Password(account); !errors.Is(err, ErrNoSavedPassword) {
		t.Errorf("the vault still holds the password: %v", err)
	}
	if res, _ := svc.SignIn(SignInRequest{Seq: nextSignIn(svc), Login: account, Account: id}); res.Failure != "input" {
		t.Errorf("an empty password with nothing remembered: %+v, want an input failure", res)
	}

	signIn(t, svc, SignInRequest{Login: account, Password: "hunter2", Account: id, SignInOptions: SignInOptions{Remember: true}})
	if _, err := svc.RemoveAccount(id); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Password(account); !errors.Is(err, ErrNoSavedPassword) {
		t.Errorf("removing the account left its password in the vault: %v", err)
	}
	relaunched := startSignInService(t, dir, srv, vault)
	if status := relaunched.Status(); status.AccountID != "" || status.Configured || status.NeedsPassword {
		t.Errorf("relaunch after removing the only account: status = %+v, want the sign-in page", status)
	}
	if saved := relaunched.SavedSignIn(""); saved.Account != "" || saved.HasPassword {
		t.Errorf("sign-in page after removal offers %+v, want nothing of the removed account", saved)
	}
}

// Auto Sign-In picks up a session the server ended while the app was closed: the
// launch reaches the file page and the first call signs in with the
// remembered password. A password turned down there ends the session at
// once instead of being sent again with every call.
func TestAutoSignInResumesAnEndedSession(t *testing.T) {
	const account = "user@example.com"
	for _, refused := range []bool{false, true} {
		srv := newSignInServer(t)
		vault := &memoryVault{}
		dir := t.TempDir()
		first := startSignInService(t, dir, srv, vault)
		id := signIn(t, first, SignInRequest{Login: account, Password: "hunter2", SignInOptions: SignInOptions{Remember: true, AutoSignIn: true}}).Account.ID
		// The server retired the session: only the account is left on disk.
		store := drive.FileStore{Path: filepath.Join(dir, "credentials-"+id+".json")}
		if err := store.Save(drive.Token{Username: account, DeviceID: drive.DeviceIDFor(account)}); err != nil {
			t.Fatal(err)
		}
		srv.mu.Lock()
		srv.refuse = refused
		srv.mu.Unlock()

		svc := startSignInService(t, dir, srv, vault)
		if !svc.Status().Configured {
			t.Fatalf("refused=%v: the launch stopped at the sign-in form", refused)
		}
		_, err := svc.Quota()
		if !refused {
			if err != nil {
				t.Fatalf("first call: %v", err)
			}
			if sent := srv.sent(); len(sent) != 2 || sent[1] != "hunter2" {
				t.Errorf("passwords sent = %q, want the remembered one again", sent)
			}
			continue
		}
		if !errors.Is(err, drive.ErrPasswordRequired) {
			t.Fatalf("refused password: err = %v, want ErrPasswordRequired", err)
		}
		if status := svc.Status(); status.Configured || !status.NeedsPassword {
			t.Errorf("refused password: status = %+v, want Log in again", status)
		}
		_, _ = svc.Quota()
		if sent := srv.sent(); len(sent) != 2 {
			t.Errorf("passwords sent = %q, want one automatic attempt", sent)
		}
	}
}

// Without Auto Sign-In an ended session asks for the password, its form filled in.
func TestEndedSessionWithoutAutoSignInAsks(t *testing.T) {
	const account = "user@example.com"
	srv := newSignInServer(t)
	vault := &memoryVault{}
	dir := t.TempDir()
	first := startSignInService(t, dir, srv, vault)
	id := signIn(t, first, SignInRequest{Login: account, Password: "hunter2", SignInOptions: SignInOptions{Remember: true}}).Account.ID
	store := drive.FileStore{Path: filepath.Join(dir, "credentials-"+id+".json")}
	if err := store.Save(drive.Token{Username: account, DeviceID: drive.DeviceIDFor(account)}); err != nil {
		t.Fatal(err)
	}

	svc := startSignInService(t, dir, srv, vault)
	if status := svc.Status(); status.Configured || !status.NeedsPassword || status.AccountID != id {
		t.Errorf("status = %+v, want Log in again for the account", status)
	}
	if saved := svc.SavedSignIn(id); saved.Account != account || !saved.HasPassword {
		t.Errorf("saved = %+v, want the form filled in", saved)
	}
	if sent := srv.sent(); len(sent) != 1 {
		t.Errorf("passwords sent = %q, want none at launch", sent)
	}
}

func TestSignInFailureClassification(t *testing.T) {
	const captchaPath = "/v1/shield/captcha/init"
	const signInPath = "/v1/auth/signin"
	for _, tc := range []struct {
		name, path, body, want string
		status                 int
	}{
		{"captcha gateway rejection", captchaPath, "<html>Forbidden</html>", "other", http.StatusForbidden},
		{"sign-in gateway rejection", signInPath, "<html>Forbidden</html>", "other", http.StatusForbidden},
		{"client rejection with reused code", signInPath, `{"error":"invalid_client","error_code":4002}`, "other", http.StatusBadRequest},
		{"password name before password exchange", captchaPath, `{"error":"password_not_match","error_code":4002}`, "other", http.StatusBadRequest},
		{"password rejection in success envelope", signInPath, `{"error":"password_not_match","error_code":4002}`, "credentials", http.StatusOK},
		{"captcha rejection with reused code", signInPath, `{"error":"captcha_invalid","error_code":4002}`, "verification", http.StatusBadRequest},
		{"rate limit takes precedence", signInPath, `{"error":"password_not_match"}`, "busy", http.StatusTooManyRequests},
		{"server failure takes precedence", signInPath, `{"error":"password_not_match"}`, "network", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var signIns atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == signInPath {
					signIns.Add(1)
				}
				if r.URL.Path == tc.path {
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				if r.URL.Path == captchaPath {
					_, _ = io.WriteString(w, `{"captcha_token":"captcha","expires_in":300}`)
					return
				}
				t.Errorf("unexpected request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(srv.Close)
			svc := startSignInService(t, t.TempDir(), &signInServer{Server: srv}, &memoryVault{})

			res, err := svc.SignIn(SignInRequest{Seq: nextSignIn(svc), Login: "user@example.com", Password: "correct-password"})
			if err != nil || res.Failure != tc.want {
				t.Fatalf("sign-in failure = %q, error = %v, want %q", res.Failure, err, tc.want)
			}
			if tc.path == captchaPath && signIns.Load() != 0 {
				t.Errorf("captcha rejection sent %d password exchanges", signIns.Load())
			}
			if len(svc.Accounts()) != 0 {
				t.Error("refused sign-in created an account")
			}
		})
	}
}

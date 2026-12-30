package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

type qrAccountsAPI struct {
	*accountsAPI
	mu                         sync.Mutex
	login, state               string
	polls, refreshes, sequence int
	devices                    map[string]string
	refreshTokens              map[string]string
	grant                      string
	creating                   chan struct{}
	entered                    chan struct{}
	release                    chan struct{}
}

func newQRAccountsAPI(t *testing.T) *qrAccountsAPI {
	t.Helper()
	api := newAccountsAPI(t)
	grant, err := os.ReadFile("../drive/testdata/device-authorization.json")
	if err != nil {
		t.Fatal(err)
	}
	q := &qrAccountsAPI{accountsAPI: api, grant: string(grant), login: "qr@example.com", state: "complete", devices: map[string]string{}, refreshTokens: map[string]string{}}
	api.add(q.login, "unused-password", "qr-user")
	api.Config.Handler = http.HandlerFunc(q.serveQR)
	return q
}

func (q *qrAccountsAPI) serveQR(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/auth/device/code" && r.URL.Path != "/v1/auth/token" {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer web-a:") {
			if r.Header.Get("X-Client-Id") != "YUMx5nI8ZU8Ap8pm" || r.Header.Get("X-Client-Version") != "2.0.0" || r.Header.Get("X-Client-Version-Code") != "" || strings.Contains(r.UserAgent(), "ANDROID-") {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprint(w, `{"error":"invalid_client"}`)
				return
			}
			r.Header.Set("Authorization", "Bearer a:"+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer web-a:"))
		}
		q.accountsAPI.serve(w, r)
		return
	}
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body["grant_type"] == "refresh_token" && strings.HasPrefix(body["refresh_token"], "r:") {
		profile := drive.AndroidProfile()
		if body["client_id"] != profile.ClientID || r.Header.Get("X-Client-Id") != profile.ClientID || body["client_secret"] != profile.ClientSecret {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":"invalid_client"}`)
			return
		}
		raw, _ := json.Marshal(body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		q.accountsAPI.serve(w, r)
		return
	}
	_, hasSecret := body["client_secret"]
	if body["client_id"] != "YUMx5nI8ZU8Ap8pm" || r.Header.Get("X-Client-Id") != body["client_id"] || hasSecret {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"error":"invalid_client"}`)
		return
	}
	q.mu.Lock()
	if r.URL.Path == "/v1/auth/device/code" {
		q.sequence++
		code := fmt.Sprintf("private-device-%d", q.sequence)
		q.devices[code] = r.Header.Get("X-Device-Id")
		creating := q.creating
		q.mu.Unlock()
		if creating != nil {
			close(creating)
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, strings.Replace(q.grant, "private-device", code, 1))
		return
	}
	if body["grant_type"] == "refresh_token" {
		login, found := q.refreshTokens[body["refresh_token"]]
		if !found {
			q.mu.Unlock()
			w.WriteHeader(400)
			_, _ = fmt.Fprint(w, `{"error":"invalid_grant","error_code":4126}`)
			return
		}
		delete(q.refreshTokens, body["refresh_token"])
		q.refreshes++
		token := fmt.Sprintf("qr-refresh-%d", q.refreshes)
		q.refreshTokens[token] = login
		q.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "web-a:" + login, "refresh_token": token, "expires_in": 7200, "token_type": "Bearer"})
		return
	}
	q.polls++
	login, state, entered, release := q.login, q.state, q.entered, q.release
	device := q.devices[body["device_code"]]
	q.mu.Unlock()
	if entered != nil {
		entered <- struct{}{}
		<-release
	}
	if device != r.Header.Get("X-Device-Id") || device == "" {
		w.WriteHeader(400)
		_, _ = fmt.Fprint(w, `{"error":"invalid_grant"}`)
		return
	}
	if state == "network" {
		w.WriteHeader(503)
		return
	}
	if state != "complete" {
		name := state
		if state == "waiting" || state == "scanned" {
			name = "authorization_pending"
		}
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": name, "error_code": 4050, "details": []map[string]string{{"state": map[bool]string{true: "WAITING_CONSENT", false: "WAITING_CONNECT"}[state == "scanned"]}}})
		return
	}
	q.accountsAPI.mu.Lock()
	sub := q.accountsAPI.subs[login]
	q.accountsAPI.mu.Unlock()
	q.mu.Lock()
	q.refreshTokens["qr-refresh-0"] = login
	q.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "web-a:" + login, "refresh_token": "qr-refresh-0", "sub": sub, "expires_in": 7200, "token_type": "Bearer"})
}

func beginQR(t *testing.T, svc *DriveService, req QRSignInRequest) QRSignInState {
	t.Helper()
	req.Seq = nextSignIn(svc)
	req.Epoch = svc.Status().SignInEpoch
	state, err := svc.BeginQRSignIn(req)
	if err != nil || state.State != "waiting" || !strings.Contains(state.URL, "user_code=public-code") {
		t.Fatalf("begin QR: %+v %v", state, err)
	}
	return state
}

// Advance only the local scheduling deadline; no real-time sleeps or network
// retries are needed to exercise consecutive server state transitions.
func readyQR(t *testing.T, svc *DriveService, id string) *qrSignInSession {
	t.Helper()
	svc.signInMu.Lock()
	a := svc.signIn
	svc.signInMu.Unlock()
	if a == nil || a.qr == nil || a.qr.state.ID != id {
		t.Fatal("QR attempt not current")
	}
	a.qr.mu.Lock()
	a.qr.nextPoll = time.Time{}
	a.qr.mu.Unlock()
	return a.qr
}

func pollQR(t *testing.T, svc *DriveService, id, want string) QRSignInState {
	t.Helper()
	readyQR(t, svc, id)
	state, err := svc.PollQRSignIn(id)
	if err != nil || state.State != want || state.URL != "" {
		t.Fatalf("poll QR: %+v %v, want %s without a link", state, err, want)
	}
	return state
}

func finishQR(t *testing.T, svc *DriveService, id string) SignInResult {
	t.Helper()
	pollQR(t, svc, id, "authorized")
	result := svc.FinishQRSignIn(id)
	if result.Failure != "" {
		t.Fatalf("finish QR: %+v", result)
	}
	return result
}

func TestQRSignInRestoresAndRotatesWithoutPassword(t *testing.T) {
	api := newQRAccountsAPI(t)
	dir, vault := t.TempDir(), &memoryVault{}
	svc := startAccounts(t, dir, api.accountsAPI, vault)
	qr := beginQR(t, svc, QRSignInRequest{Label: " QR collection "})
	if svc.Status().Configured || len(svc.Accounts()) != 0 {
		t.Fatal("begin committed an account")
	}
	state := pollQR(t, svc, qr.ID, "authorized")
	result := svc.FinishQRSignIn(qr.ID)
	if result.Account.ID == "" || result.Account.Label != "QR collection" || !result.Status.Configured {
		t.Fatalf("incomplete result: %+v", result)
	}
	encoded, _ := json.Marshal([]any{state, result})
	for _, secret := range []string{"private-device-", "qr-refresh-", "a:qr@", "public-code", `"url"`} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("QR state leaked %s", secret)
		}
	}
	if len(vault.passwords) != 0 {
		t.Fatal("QR sign-in wrote a password")
	}
	id := result.Account.ID
	for range 2 {
		s := svc.byKey(id)
		token, err := s.tokens.Current()
		if err != nil {
			t.Fatal(err)
		}
		token.ExpiresAt = time.Now().Add(-time.Hour)
		if err := s.tokens.Seed(token); err != nil {
			t.Fatal(err)
		}
		svc = startAccounts(t, dir, api.accountsAPI, vault)
		if _, err := svc.Quota(); err != nil {
			t.Fatalf("restored QR session refresh: %v", err)
		}
	}
	api.mu.Lock()
	refreshes := api.refreshes
	clear(api.refreshTokens)
	api.mu.Unlock()
	if refreshes != 2 {
		t.Fatalf("refresh rotation count = %d", refreshes)
	}
	s := svc.byKey(id)
	token, _ := s.tokens.Current()
	token.ExpiresAt = time.Now().Add(-time.Hour)
	if err := s.tokens.Seed(token); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Quota()
	if !errors.Is(err, drive.ErrNoCredentials) && !errors.Is(err, drive.ErrPasswordRequired) {
		t.Fatalf("revoked refresh did not require sign-in: %v", err)
	}
	if !svc.Status().NeedsPassword || svc.Status().Configured {
		t.Fatal("expired QR account was not parked for reauthentication")
	}
}

func TestQRSignInPreservesExistingAccountAndPassword(t *testing.T) {
	api := newQRAccountsAPI(t)
	api.accountsAPI.add("other@example.com", "other-pw", "other-user")
	dir, vault := t.TempDir(), &memoryVault{}
	svc := startAccounts(t, dir, api.accountsAPI, vault)
	original := signIn(t, svc, SignInRequest{Login: api.login, Password: "unused-password", SignInOptions: SignInOptions{Remember: true, AutoSignIn: true}})
	before, _ := os.ReadFile(filepath.Join(dir, "credentials-"+original.Account.ID+".json"))
	api.mu.Lock()
	api.login = "other@example.com"
	api.mu.Unlock()
	qr := beginQR(t, svc, QRSignInRequest{Account: original.Account.ID})
	pollQR(t, svc, qr.ID, "authorized")
	bad := svc.FinishQRSignIn(qr.ID)
	after, _ := os.ReadFile(filepath.Join(dir, "credentials-"+original.Account.ID+".json"))
	if !bytes.Equal(before, after) || len(svc.Accounts()) != 1 || svc.Status().AccountID != original.Account.ID || bad.Failure != "mismatch" {
		t.Fatal("wrong QR account changed the target")
	}
	api.mu.Lock()
	api.login = "qr@example.com"
	api.mu.Unlock()
	qr = beginQR(t, svc, QRSignInRequest{Account: original.Account.ID})
	res := finishQR(t, svc, qr.ID)
	if !res.Existed || res.Account.ID != original.Account.ID {
		t.Fatal("QR reauthentication did not reuse the account")
	}
	password, _ := vault.Password("qr@example.com")
	if password != "unused-password" || !svc.byKey(original.Account.ID).record().AutoSignIn {
		t.Fatal("QR sign-in changed remembered password or choices")
	}
	if _, err := svc.Quota(); err != nil {
		t.Fatalf("reauthenticated web session could not access its drive: %v", err)
	}
	originalQueue := svc.byKey(original.Account.ID).queue()
	qr = beginQR(t, svc, QRSignInRequest{})
	res = finishQR(t, svc, qr.ID)
	if res.Account.ID != original.Account.ID || len(svc.Accounts()) != 1 {
		t.Fatal("duplicate QR sign-in created another account")
	}
	if svc.byKey(original.Account.ID).queue() != originalQueue {
		t.Fatal("duplicate QR login interrupted the live transfer queue")
	}
}

func TestQRSignInStatesSchedulingAndExpiry(t *testing.T) {
	api := newQRAccountsAPI(t)
	svc := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	qr := beginQR(t, svc, QRSignInRequest{})
	if early, err := svc.PollQRSignIn(qr.ID); err != nil || early.URL != "" || early.State != "waiting" {
		t.Fatalf("early poll: %+v %v", early, err)
	}
	api.mu.Lock()
	polls := api.polls
	api.mu.Unlock()
	if polls != 0 {
		t.Fatal("polled before server interval")
	}
	for _, state := range []string{"waiting", "scanned", "network", "slow_down"} {
		api.mu.Lock()
		api.state = state
		api.mu.Unlock()
		want := state
		if state == "slow_down" {
			want = "scanned"
		}
		res := pollQR(t, svc, qr.ID, want)
		if state == "slow_down" && res.Interval != 7 {
			t.Fatalf("slow-down interval = %d", res.Interval)
		}
	}
	q := readyQR(t, svc, qr.ID)
	q.mu.Lock()
	q.deadline = time.Now().Add(-time.Second)
	q.mu.Unlock()
	state, err := svc.PollQRSignIn(qr.ID)
	if err != nil || state.State != "expired" || len(svc.Accounts()) != 0 {
		t.Fatalf("expiry committed state: %+v %v", state, err)
	}
	for _, terminal := range []string{"access_denied", "expired_token"} {
		api.mu.Lock()
		api.state = terminal
		api.mu.Unlock()
		qr = beginQR(t, svc, QRSignInRequest{})
		want := map[string]string{"access_denied": "denied", "expired_token": "expired"}[terminal]
		pollQR(t, svc, qr.ID, want)
	}
}

func TestQRSignInCancellationRejectsLateAndStaleResults(t *testing.T) {
	api := newQRAccountsAPI(t)
	svc := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	oldSeq := nextSignIn(svc)
	old := beginQR(t, svc, QRSignInRequest{})
	currentSeq := nextSignIn(svc)
	current := beginQR(t, svc, QRSignInRequest{})
	svc.CancelSignIn(oldSeq)
	state, err := svc.PollQRSignIn(old.ID)
	if err != nil || state.State != "cancelled" {
		t.Fatal("superseded QR attempt remained active")
	}
	api.mu.Lock()
	api.entered = make(chan struct{}, 1)
	api.release = make(chan struct{})
	entered, release := api.entered, api.release
	api.mu.Unlock()
	readyQR(t, svc, current.ID)
	done := make(chan QRSignInState, 1)
	go func() { res, _ := svc.PollQRSignIn(current.ID); done <- res }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("poll did not start")
	}
	svc.CancelSignIn(currentSeq)
	close(release)
	select {
	case res := <-done:
		if res.State != "cancelled" {
			t.Fatalf("late authorization state=%s", res.State)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not stop poll")
	}
	if len(svc.Accounts()) != 0 {
		t.Fatal("cancelled QR login created an account")
	}
	api.mu.Lock()
	api.entered = nil
	api.release = nil
	api.mu.Unlock()
	current = beginQR(t, svc, QRSignInRequest{})
	signIn(t, svc, SignInRequest{Login: api.login, Password: "unused-password"})
	state, err = svc.PollQRSignIn(current.ID)
	if err != nil || state.State != "cancelled" {
		t.Fatal("password sign-in did not cancel QR")
	}
	if len(svc.Accounts()) != 1 {
		t.Fatal("cancelled QR changed account count")
	}
}

func TestQRSignInRequestOrder(t *testing.T) {
	api := newQRAccountsAPI(t)
	d := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	current, err := d.BeginQRSignIn(QRSignInRequest{Seq: 2})
	if err != nil || current.State != "waiting" {
		t.Fatal("newer request refused")
	}
	d.CancelSignIn(1)
	if old, err := d.BeginQRSignIn(QRSignInRequest{Seq: 1}); err != nil || old.State != "cancelled" {
		t.Fatal("older request replaced the active grant")
	}
	finishQR(t, d, current.ID)
	d.CancelSignIn(3)
	if late, err := d.BeginQRSignIn(QRSignInRequest{Seq: 3}); err != nil || late.State != "cancelled" {
		t.Fatal("cancel before registration was lost")
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.sequence != 1 {
		t.Fatal("stale requests reached the device endpoint")
	}
}

func TestQRSignInInterruptsCreation(t *testing.T) {
	for _, action := range []string{"cancel", "close"} {
		t.Run(action, func(t *testing.T) {
			api := newQRAccountsAPI(t)
			d := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
			m := NewMenuBarService(d, nil, nil)
			m.main, d.menu = &menuWindowRecorder{}, m
			m.trayHost.Store(true)
			m.dispatch = func(fn func()) { fn() }
			creating := make(chan struct{})
			api.mu.Lock()
			api.creating = creating
			api.mu.Unlock()
			done := make(chan QRSignInState, 1)
			go func() {
				grant, _ := d.BeginQRSignIn(QRSignInRequest{Seq: 1})
				done <- grant
			}()
			select {
			case <-creating:
			case <-time.After(3 * time.Second):
				t.Fatal("creation did not start")
			}
			if action == "close" {
				m.closeMain()
			} else {
				d.CancelSignIn(1)
			}
			select {
			case grant := <-done:
				if grant.State != "cancelled" || grant.URL != "" {
					t.Fatal("interrupted request returned an active grant")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the original HTTP request is still pending")
			}
		})
	}
}

func TestQRSignInClaimTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &DriveService{}
		ctx, cancel := context.WithCancel(context.Background())
		q := &qrSignInSession{ctx: ctx, state: QRSignInState{ID: "unclaimed"}}
		d.signIn = &signInAttempt{qr: q, cancel: cancel}
		d.approveQRSignIn(d.signIn, drive.Token{UserID: "temporary"})
		time.Sleep(46 * time.Second) // virtual time
		synctest.Wait()
		if ctx.Err() == nil || d.FinishQRSignIn(q.state.ID).Failure != "cancelled" || d.Status().Configured {
			t.Fatal("expired approval could still be claimed")
		}
	})
}

func TestQRSignInBrowserDestination(t *testing.T) {
	api := newQRAccountsAPI(t)
	d := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	qr := beginQR(t, d, QRSignInRequest{})
	if d.OpenQRSignIn(qr.ID) != "failed" {
		t.Fatal("QR grant launched a browser")
	}
	for _, provider := range []string{"Google", "Apple", "Facebook"} {
		grant, err := d.BeginQRSignIn(QRSignInRequest{Seq: nextSignIn(d), Provider: provider})
		if err != nil || grant.State != "waiting" || grant.URL != "" {
			t.Fatal("browser link was exposed or unavailable")
		}
		page, err := url.Parse(readyQR(t, d, grant.ID).browserURL)
		if err != nil || page.Scheme != "https" || page.Host != "mypikpak.com" || page.Path != "/auth" || page.Query().Get("type") != strings.ToLower(provider) || page.Query().Get("init") != "1" {
			t.Fatal("wrong provider destination")
		}
		origin, err := url.PathUnescape(page.Query().Get("origin"))
		if err != nil || origin != qr.URL {
			t.Fatal("approval URL did not survive both decoding steps")
		}
	}
	if grant, _ := d.BeginQRSignIn(QRSignInRequest{Seq: nextSignIn(d), Provider: "other"}); grant.State != "error" {
		t.Fatal("accepted unknown provider")
	}
}

func TestQRSignInRecoveryBeforeCommitRevokesGrant(t *testing.T) {
	api := newQRAccountsAPI(t)
	d := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	grant := beginQR(t, d, QRSignInRequest{})
	pollQR(t, d, grant.ID, "authorized")
	if d.RecoverSignIn(1).Failure != "cancelled" || d.FinishQRSignIn(grant.ID).Failure != "cancelled" || len(d.Accounts()) != 0 {
		t.Fatal("a delayed commit won after recovery returned no receipt")
	}
}

func queuedLoginCalls(t *testing.T, l *AppLockService) <-chan int {
	t.Helper()
	gate := LockGate(l)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("held login was replayed after clearing accounts")
	}))
	ids := bindingIDs(t, "driveservice.ts")
	done := make(chan int, 2)
	for _, method := range []string{"FinishQRSignIn", "SignIn"} {
		call := gateCall(context.Background(), 0, ids[method])
		go func() {
			response := httptest.NewRecorder()
			gate.ServeHTTP(response, call)
			done <- response.Code
		}()
	}
	until := time.Now().Add(3 * time.Second)
	for {
		l.mu.Lock()
		held := l.held
		l.mu.Unlock()
		if held == 2 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("login calls were not held by app lock")
		}
		time.Sleep(time.Millisecond)
	}
	return done
}

func lockForReset(t *testing.T, l *AppLockService) {
	t.Helper()
	if err := l.drive.updateSettings(func(s *LocalSettings) { s.AppLock = true }); err != nil {
		t.Fatal(err)
	}
	if err := l.Lock(); err != nil {
		t.Fatal(err)
	}
}

func TestForgetAndSignOutPartialFailureFencesOldCalls(t *testing.T) {
	lockSystem(t)
	api := newAccountsAPI(t)
	api.add("a@example.com", "pw", "a")
	api.add("b@example.com", "pw", "b")
	d := startAccounts(t, t.TempDir(), api, &memoryVault{})
	l := lockService(d, &memLockStore{})
	signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw"})
	id := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw"}).Account.ID
	store := &heldCredentialClear{Store: d.credentialsStore(id), entered: make(chan struct{}), release: make(chan struct{}), err: errors.New("blocked")}
	close(store.release)
	if err := d.byKey(id).tokens.Persist(store, nil); err != nil {
		t.Fatal(err)
	}
	lockForReset(t, l)
	before := l.State().Reset
	done := queuedLoginCalls(t, l)
	if err := l.ForgetAndSignOut(); err == nil || !l.Locked() || len(d.Accounts()) != 1 || d.byKey(id) == nil {
		t.Fatal("expected one account to survive a failed reset behind the lock")
	}
	if l.State().Reset != before {
		t.Fatal("reset was visible before unlocking")
	}
	result := l.Unlock(context.Background())
	if !result.ok() || result.State.Locked || result.State.Reset == before {
		t.Fatal("unlock did not invalidate the old window state")
	}
	for range 2 {
		if <-done != http.StatusUnprocessableEntity {
			t.Fatal("old login resumed after partial reset")
		}
	}
}

func TestForgetAndSignOutInvalidatesQueuedLogin(t *testing.T) {
	lockSystem(t)
	api := newQRAccountsAPI(t)
	d := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	l := lockService(d, &memLockStore{})
	grant := beginQR(t, d, QRSignInRequest{})
	pollQR(t, d, grant.ID, "authorized")
	lockForReset(t, l)
	before := l.State().Reset
	done := queuedLoginCalls(t, l)
	if err := l.ForgetAndSignOut(); err != nil {
		t.Fatal(err)
	}
	if state := l.State(); state.Locked || state.Reset == before {
		t.Fatal("unlock omitted the account reset")
	}
	for range 2 {
		if <-done != http.StatusUnprocessableEntity {
			t.Fatal("stale request passed through the gate")
		}
	}
	if d.FinishQRSignIn(grant.ID).Failure != "cancelled" || len(d.Accounts()) != 0 || d.Status().Configured {
		t.Fatal("reset left a grant or session")
	}
	if res, err := d.SignIn(SignInRequest{Seq: 1<<32 + 1, Epoch: d.Status().SignInEpoch, Login: api.login, Password: "unused-password"}); err != nil || !res.Status.Configured {
		t.Fatal("the next document cannot sign in")
	}
}

func TestForgetAndSignOutWaitsForClaimedLogin(t *testing.T) {
	lockSystem(t)
	api := newQRAccountsAPI(t)
	dir := t.TempDir()
	d := startAccounts(t, dir, api.accountsAPI, &memoryVault{})
	l := lockService(d, &memLockStore{})
	grant := beginQR(t, d, QRSignInRequest{})
	pollQR(t, d, grant.ID, "authorized")
	entered, release := make(chan struct{}), make(chan struct{})
	d.SetOnSignIn(func() { close(entered); <-release })
	result := make(chan SignInResult, 1)
	go func() { result <- d.FinishQRSignIn(grant.ID) }()
	<-entered
	lockForReset(t, l)
	done := make(chan error, 1)
	go func() { done <- l.ForgetAndSignOut() }()
	select {
	case <-done:
		close(release)
		t.Fatal("reset did not wait for the claimed sign-in")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if (<-result).Failure != "" {
		t.Fatal("the commit did not finish")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if d.RecoverSignIn(1).Failure != "cancelled" || len(d.Accounts()) != 0 || d.Status().Configured {
		t.Fatal("reset left a receipt or session")
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "credentials-*.json")); len(files) != 0 {
		t.Fatal("reset left login credentials on disk")
	}
}

func TestQRSignInOnlyCurrentApprovalCanCommit(t *testing.T) {
	api := newQRAccountsAPI(t)
	dir := t.TempDir()
	d := startAccounts(t, dir, api.accountsAPI, &memoryVault{})
	main := &menuWindowRecorder{}
	m := NewMenuBarService(d, nil, nil)
	m.main, d.menu = main, m
	m.trayHost.Store(true)
	m.dispatch = func(fn func()) { fn() }
	m.MainPageLoading(1)
	m.MainWindowReady(1)

	old := beginQR(t, d, QRSignInRequest{})
	pollQR(t, d, old.ID, "authorized")
	current := beginQR(t, d, QRSignInRequest{})
	if d.FinishQRSignIn(old.ID).Failure != "cancelled" || d.FinishQRSignIn(current.ID).Failure != "cancelled" {
		t.Fatal("stale or unapproved grant accepted")
	}
	pollQR(t, d, current.ID, "authorized")
	m.closeMain()
	if main.closedEpoch != 1 || d.FinishQRSignIn(current.ID).Failure != "cancelled" {
		t.Fatal("closing the main window retained a pending approval")
	}
	if pending, err := d.BeginQRSignIn(QRSignInRequest{Seq: nextSignIn(d)}); err != nil || pending.State != "cancelled" || pending.URL != "" {
		t.Fatal("queued request started after the main window closed")
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "credentials-*.json")); len(files) != 0 || len(d.Accounts()) != 0 || d.Status().Configured {
		t.Fatal("cancelled grant installed credentials")
	}

	m.Open("app", "", "")
	if main.wakeEpoch != 1 {
		t.Fatal("reopen did not recover the missed close epoch")
	}
	if late, err := d.BeginQRSignIn(QRSignInRequest{Seq: nextSignIn(d), Provider: "Apple"}); err != nil || late.State != "cancelled" {
		t.Fatal("pre-close grant registered after reopening")
	}
	if late, _ := d.SignIn(SignInRequest{Seq: nextSignIn(d), Login: api.login, Password: "unused-password"}); late.Failure != "cancelled" {
		t.Fatal("pre-close password registered after reopening")
	}
	nextSeq := nextSignIn(d)
	next, err := d.BeginQRSignIn(QRSignInRequest{Seq: nextSeq, Epoch: main.wakeEpoch, Provider: "Apple"})
	if err != nil || next.State != "waiting" {
		t.Fatalf("fresh login after reopen: %s, %v", next.State, err)
	}
	pollQR(t, d, next.ID, "authorized")
	// Hold the receipt after the claim. A late close must not report a cancellation.
	entered, release := make(chan struct{}), make(chan struct{})
	d.SetOnSignIn(func() { close(entered); <-release })
	done := make(chan SignInResult, 1)
	go func() { done <- d.FinishQRSignIn(next.ID) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("commit did not publish the account")
	}
	m.closeMain()
	if d.CancelSignIn(nextSeq) != "committing" {
		close(release)
		t.Fatal("claimed commit was reported as cancelled")
	}
	close(release)
	result := <-done
	if main.closedEpoch != 2 || result.Failure != "" || !result.Status.Configured || result.Account.ID != d.Status().AccountID {
		t.Fatalf("late cancellation lost the commit: %+v", result)
	}
	if recovered := d.RecoverSignIn(nextSeq); recovered.Failure != "" || recovered.Account.ID != result.Account.ID || recovered.Status.AccountID != result.Status.AccountID || recovered.Existed != result.Existed {
		t.Fatal("lost receipt did not recover the original account")
	}
	if d.RecoverSignIn(nextSeq-1).Failure != "cancelled" {
		t.Fatal("an unrelated form recovered a receipt")
	}
	if d.FinishQRSignIn(next.ID).Failure != "cancelled" || len(d.Accounts()) != 1 {
		t.Fatal("grant was consumed twice")
	}
}

func TestQRSignInRejectsExpiredReceipt(t *testing.T) {
	api := newQRAccountsAPI(t)
	d := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	grant := beginQR(t, d, QRSignInRequest{})
	pollQR(t, d, grant.ID, "authorized")
	api.kill(api.login)
	api.mu.Lock()
	clear(api.refreshTokens)
	api.mu.Unlock()
	notified := false
	d.SetOnSignIn(func() { notified = true })
	result := d.FinishQRSignIn(grant.ID)
	if result.Failure != "credentials" || !d.Status().NeedsPassword || notified || d.RecoverSignIn(1).Failure == "" {
		t.Fatal("profile rejection published a successful sign-in")
	}
}

func TestQRSignInExpiredShortcutCannotRecover(t *testing.T) {
	api := newQRAccountsAPI(t)
	d := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	owner := finishQR(t, d, beginQR(t, d, QRSignInRequest{}).ID).Account.ID
	api.add("other@example.com", "pw", "other")
	current := signIn(t, d, SignInRequest{Login: "other@example.com", Password: "pw"}).Account.ID
	seq := nextSignIn(d)
	finishQR(t, d, beginQR(t, d, QRSignInRequest{Account: owner, KeepCurrent: true}).ID)
	s := d.byKey(owner)
	client, _ := s.api()
	d.expire(s, client)
	if result := d.RecoverSignIn(seq); result.Failure != "credentials" || d.Status().AccountID != current || !d.Status().Configured {
		t.Fatal("healthy browser account masked the expired shortcut owner")
	}
}

func TestQRSignInAccountListFailureDoesNotCommit(t *testing.T) {
	api := newQRAccountsAPI(t)
	dir := t.TempDir()
	svc := startAccounts(t, dir, api.accountsAPI, &memoryVault{})
	qr := beginQR(t, svc, QRSignInRequest{})
	if err := os.Mkdir(svc.accountsPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	pollQR(t, svc, qr.ID, "authorized")
	if result := svc.FinishQRSignIn(qr.ID); result.Failure != "other" || len(svc.Accounts()) != 0 || svc.Status().Configured {
		t.Fatal("failed account-list write committed a QR account")
	}
	paths, err := filepath.Glob(filepath.Join(dir, "credentials-*.json"))
	if err != nil || len(paths) != 0 {
		t.Fatalf("orphaned QR credentials: %v, %v", paths, err)
	}
}

func TestQRSignInRestoresIssuingDeviceFromCredentials(t *testing.T) {
	api := newQRAccountsAPI(t)
	dir := t.TempDir()
	svc := startAccounts(t, dir, api.accountsAPI, &memoryVault{})
	qr := beginQR(t, svc, QRSignInRequest{})
	result := finishQR(t, svc, qr.ID)
	s := svc.byKey(result.Account.ID)
	token, err := s.tokens.Current()
	if err != nil {
		t.Fatal(err)
	}
	// Simulate credentials being replaced before the separate account-list write.
	token.DeviceID = "new-issuing-device"
	if err := s.tokens.Seed(token); err != nil {
		t.Fatal(err)
	}
	restored := startAccounts(t, dir, api.accountsAPI, &memoryVault{})
	if got := restored.Status().DeviceID; got != token.DeviceID {
		t.Fatalf("restored device = %q, want issuing device %q", got, token.DeviceID)
	}
}

func TestQRSignInCanReturnToPasswordAndRestoreLegacyCredentials(t *testing.T) {
	api := newQRAccountsAPI(t)
	dir, vault := t.TempDir(), &memoryVault{}
	svc := startAccounts(t, dir, api.accountsAPI, vault)
	qr := beginQR(t, svc, QRSignInRequest{})
	original := finishQR(t, svc, qr.ID)
	result := signIn(t, svc, SignInRequest{Account: original.Account.ID, Login: api.login, Password: "unused-password"})
	if result.Account.ID != original.Account.ID || len(svc.Accounts()) != 1 {
		t.Fatal("password sign-in replaced the account instead of its web session")
	}
	store := svc.credentialsStore(result.Account.ID)
	token, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	// Older credentials have no client id; password sessions must still restore.
	token.ClientID = ""
	token.ExpiresAt = time.Now().Add(-time.Hour)
	if err := store.Save(token); err != nil {
		t.Fatal(err)
	}
	restored := startAccounts(t, dir, api.accountsAPI, vault)
	if _, err := restored.Quota(); err != nil {
		t.Fatalf("password session restored with the wrong client: %v", err)
	}
}

func TestShortcutReauthKeepsBrowserAccount(t *testing.T) {
	api := newQRAccountsAPI(t)
	api.accountsAPI.add("other@example.com", "other-pw", "other-user")
	d := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	ref := SignInRequest{Login: api.login, Password: "unused-password"}
	ref.Account = signIn(t, d, ref).Account.ID
	ref.KeepCurrent = true
	browser := signIn(t, d, SignInRequest{Login: "other@example.com", Password: "other-pw"}).Account.ID
	for _, qr := range []bool{false, true} {
		s := d.byKey(ref.Account)
		client, _ := s.api()
		d.expire(s, client)
		var result SignInResult
		if qr {
			code := beginQR(t, d, QRSignInRequest{Account: ref.Account, KeepCurrent: true})
			result = finishQR(t, d, code.ID)
		} else {
			result = signIn(t, d, ref)
		}
		stored, _, err := readAccounts(d.accountsPath())
		if err != nil || result.Account.ID != ref.Account || result.Account.Current || result.Account.NeedsPassword || result.Status.AccountID != browser || stored.Current != browser {
			t.Fatalf("reauthentication changed the browser or lost its owner, qr=%v", qr)
		}
	}
}

func TestQRSignInRetainsUnsavedOptOutUntilCommit(t *testing.T) {
	api := newQRAccountsAPI(t)
	svc := startAccounts(t, t.TempDir(), api.accountsAPI, &memoryVault{})
	login := signIn(t, svc, SignInRequest{Login: api.login, Password: "unused-password"})
	id := login.Account.ID
	tmp := svc.accountsPath() + ".tmp"
	if err := os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetPersonalLogin(t.Context(), id, false); !errors.Is(err, errPersonalDisable) {
		t.Fatal(err)
	}
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	credentials := svc.credentialsPath(id)
	if err := os.Rename(credentials, credentials+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(credentials, 0700); err != nil {
		t.Fatal(err)
	}
	qr := beginQR(t, svc, QRSignInRequest{Account: id})
	pollQR(t, svc, qr.ID, "authorized")
	if res := svc.FinishQRSignIn(qr.ID); res.Failure != "other" {
		t.Fatalf("failed credential write: %+v", res)
	}
	if st, err := svc.PersonalState(t.Context(), id); err != nil || st.DisableWarning == "" || st.Choice != "off" {
		t.Fatalf("rolled back QR write lost pending refusal: %+v %v", st, err)
	}
	if err := os.Remove(credentials); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(credentials+".old", credentials); err != nil {
		t.Fatal(err)
	}
	qr = beginQR(t, svc, QRSignInRequest{Account: id})
	res := finishQR(t, svc, qr.ID)
	if res.Status.SessionGeneration == login.Status.SessionGeneration {
		t.Fatal("QR reauthentication reused the previous UI session")
	}
	if st, err := svc.PersonalState(t.Context(), id); err != nil || st.DisableWarning != "" || storedLoginChoice(t, svc, id) != "off" {
		t.Fatalf("successful QR snapshot did not persist refusal: %+v %v", st, err)
	}
}

func TestQRExistingAccountPersistenceFailureKeepsSession(t *testing.T) {
	for _, mode := range []string{"android-to-web", "web-reauth", "duplicate-live", "parked"} {
		for _, failure := range []string{"accounts", "credentials"} {
			if mode == "duplicate-live" && failure == "credentials" {
				continue // Reusing a live grant does not rewrite credentials.
			}
			t.Run(mode+"/"+failure, func(t *testing.T) {
				api := newQRAccountsAPI(t)
				api.accountsAPI.add("other@example.com", "other-pw", "other-user")
				dir := t.TempDir()
				svc := startAccounts(t, dir, api.accountsAPI, &memoryVault{})
				original := signIn(t, svc, SignInRequest{Login: api.login, Password: "unused-password"})
				if mode != "android-to-web" {
					qr := beginQR(t, svc, QRSignInRequest{Account: original.Account.ID})
					finishQR(t, svc, qr.ID)
				}
				s := svc.byKey(original.Account.ID)
				if mode == "parked" {
					s.mu.Lock()
					s.client, s.needsPassword = nil, true
					s.mu.Unlock()
				}
				other := signIn(t, svc, SignInRequest{Login: "other@example.com", Password: "other-pw"})
				beforeRecord := s.record()
				beforeToken, err := s.tokens.Current()
				if err != nil {
					t.Fatal(err)
				}
				beforeTokens, beforeClient := s.tokens, s.client
				beforeUploads, beforeDownloads := s.uploads, s.downloads
				beforeParked := s.needsPassword
				credentials := svc.credentialsPath(s.key)
				beforeCredentials, err := os.ReadFile(credentials)
				if err != nil {
					t.Fatal(err)
				}
				beforeAccounts, err := os.ReadFile(svc.accountsPath())
				if err != nil {
					t.Fatal(err)
				}
				request := QRSignInRequest{Account: s.key, Label: "must not persist"}
				if mode == "duplicate-live" {
					request.Account = ""
				}
				qr := beginQR(t, svc, request)
				blocked := svc.accountsPath() + ".tmp"
				if failure == "credentials" {
					blocked = credentials
					if err := os.Rename(credentials, credentials+".before"); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Mkdir(blocked, 0700); err != nil {
					t.Fatal(err)
				}
				pollQR(t, svc, qr.ID, "authorized")
				result := svc.FinishQRSignIn(qr.ID)
				if result.Failure != "other" || svc.Status().AccountID != other.Account.ID || !reflect.DeepEqual(s.record(), beforeRecord) || s.tokens != beforeTokens || s.client != beforeClient || s.uploads != beforeUploads || s.downloads != beforeDownloads || s.needsPassword != beforeParked {
					t.Fatal("failed QR commit changed live account, current selection or queues")
				}
				if token, err := s.tokens.Current(); err != nil || token != beforeToken {
					t.Fatal("failed QR commit replaced live credentials")
				}
				afterAccounts, err := os.ReadFile(svc.accountsPath())
				if err != nil || !bytes.Equal(beforeAccounts, afterAccounts) {
					t.Fatal("failed QR commit changed account list on disk")
				}
				if err := os.Remove(blocked); err != nil {
					t.Fatal(err)
				}
				if failure == "credentials" {
					if err := os.Rename(credentials+".before", credentials); err != nil {
						t.Fatal(err)
					}
				}
				afterCredentials, err := os.ReadFile(credentials)
				if err != nil || !bytes.Equal(beforeCredentials, afterCredentials) {
					t.Fatal("failed QR commit changed stored credentials")
				}
				restored := startAccounts(t, dir, api.accountsAPI, &memoryVault{})
				if restored.Status().AccountID != other.Account.ID || restored.byKey(s.key).record().Label != beforeRecord.Label {
					t.Fatal("restart adopted failed QR metadata")
				}
				if _, err := restored.SwitchAccount(s.key); err != nil {
					t.Fatal(err)
				}
				if _, err := restored.Quota(); err != nil {
					t.Fatalf("previous credentials unusable after failure: %v", err)
				}
				qr = beginQR(t, svc, request)
				if result := finishQR(t, svc, qr.ID); result.Account.ID != s.key {
					t.Fatal("retry after storage recovery failed")
				}
			})
		}
	}
}

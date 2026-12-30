package services

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
)

// SignInOptions are the two choices under the sign-in form.
type SignInOptions struct {
	// Remember is remember account password: keep the account's password on this
	// computer, in the system keychain, so signing it back in is one click.
	Remember bool `json:"remember"`
	// AutoSignIn is automatic sign-in: sign in with the remembered password wherever
	// the app would otherwise stop and ask — at launch without a session to
	// resume, and when the server ends the session. It needs Remember.
	AutoSignIn bool `json:"autoSignIn"`
}

// SignInRequest is one sign-in form: the first account on the sign-in page,
// another one from add account, or an account whose session ended, from
// sign in again.
type SignInRequest struct {
	Seq   uint64 `json:"seq"`
	Epoch uint64 `json:"epoch"`
	Login string `json:"login"`
	// Password "" means the one remembered for the account.
	Password string `json:"password"`
	// Label sets the account's local note; optional.
	Label string `json:"label"`
	// Account is the account being signed back in (Account.ID), "" to add
	// one. A sign-in that comes back as any other account is refused and
	// changes nothing.
	Account string `json:"account"`
	// A shortcut can renew its owner without moving the main browser.
	KeepCurrent bool `json:"keepCurrent,omitempty"`
	SignInOptions
}

// SignInResult is how a sign-in went. A refusal is an answer, not a fault:
// Failure names it and Message says it in words the form can show, without
// the server's own response, which may carry more than the user should see.
type SignInResult struct {
	// Failure is "" on success, else one of "input" (a field is missing or
	// too long), "credentials" (the server turned the account or password
	// down), "verification" (risk control wants a human check), "busy" (too
	// many attempts), "network" (the server could not be reached),
	// "mismatch" (sign in again came back as another account), "cancelled", or
	// "other".
	Failure string `json:"failure"`
	// Message can also report a vault warning after a successful sign-in.
	Message string `json:"message"`
	// Status describes the browser; Account is the session just authenticated.
	Status  DriveStatus `json:"status"`
	Account Account     `json:"account"`
	// Existed says the account was already on this computer: its session
	// was renewed in place and no second entry made.
	Existed bool `json:"existed"`
}

// SavedSignIn is what a sign-in form starts from. The password itself stays
// in the keychain: the form only learns that there is one.
type SavedSignIn struct {
	// Supported is false where this build has no keychain to keep a
	// password in; the form then offers neither choice.
	Supported   bool   `json:"supported"`
	Account     string `json:"account"`
	HasPassword bool   `json:"hasPassword"`
	Remember    bool   `json:"remember"`
	AutoSignIn  bool   `json:"autoSignIn"`
}

// signInAttempt is a sign-in in flight. Once the server has said yes, only
// an attempt nobody called off is kept.
type signInAttempt struct {
	seq    uint64
	cancel context.CancelFunc
	qr     *qrSignInSession
}

func failed(kind, message string) SignInResult {
	return SignInResult{Failure: kind, Message: message}
}

// SignIn signs an account in and puts it on screen. Whose account it is
// decides what is kept, not what was typed: the server's user id finds an
// account already on this computer, whose session is renewed in place —
// its uploads keep going — rather than added twice. sign in again (req.Account)
// must come back as that same account; anything else is refused and the
// stored session, records and password stay as they were. Nothing is kept
// before the server has said yes, so a refused or cancelled sign-in leaves
// no trace, and the password is only stored when remember account password asks for it.
func (d *DriveService) SignIn(req SignInRequest) (SignInResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), signInTimeout)
	attempt := &signInAttempt{seq: req.Seq, cancel: cancel}
	if !d.registerSignIn(req.Epoch, attempt) {
		cancel()
		return failed("cancelled", ""), nil
	}
	defer d.cancelAttempt(attempt)
	if d.LocalSettings().settingsUnreadable {
		return SignInResult{}, errSettingsRead
	}
	login := strings.TrimSpace(req.Login)
	label := strings.TrimSpace(req.Label)
	var target *accountSession
	if req.Account != "" {
		if target = d.byKey(req.Account); target == nil {
			return SignInResult{}, errNoSuchAccount
		}
	}
	password := req.Password
	if password == "" {
		password = d.rememberedFor(target, login)
	}
	if login == "" || password == "" {
		return failed("input", i18n.T("请填写账号和密码")), nil
	}
	if utf8.RuneCountInString(label) > maxLabelRunes {
		return failed("input", errLabelTooLong.Error()), nil
	}

	// The account keeps its device identity: signing it back in with the
	// login it uses presents the same device the session was minted for.
	deviceID := drive.DeviceIDFor(login)
	if target != nil {
		if rec := target.record(); rec.Login == login && rec.DeviceID != "" {
			deviceID = rec.DeviceID
		}
	}

	// A manager without a store: the session is checked before it is kept.
	trial := drive.NewTokenManager(drive.TokenManagerConfig{
		AuthBaseURL: d.opts.AuthBaseURL,
		Profile:     d.profile(),
		DeviceID:    deviceID,
	})
	tok, err := trial.SignIn(ctx, login, password)
	if err != nil {
		if d.signInCancelled(attempt) {
			return failed("cancelled", ""), nil
		}
		kind, message := signInFailure(err)
		d.log.Info("drive: sign-in refused", "kind", kind, "error", err)
		return failed(kind, message), nil
	}

	return d.finishSignIn(trial, tok, login, password, label, target, attempt, &req.SignInOptions, req.KeepCurrent), nil
}

// finishSignIn shares identity checks and account commit across both login methods.
// A nil options value preserves any existing password and its keychain choices.
func (d *DriveService) finishSignIn(trial *drive.TokenManager, tok drive.Token, login, password, label string, target *accountSession, attempt *signInAttempt, options *SignInOptions, keepCurrent bool) SignInResult {
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	existing := d.byUserID(tok.UserID)
	seedQR := options == nil
	if target != nil && existing != target {
		// A record from before user ids were kept takes the first one it
		// signs in as with its own login, unless that id is another
		// account's here. Anything else is someone else.
		rec := target.record()
		if options == nil || existing != nil || rec.UserID != "" || tok.UserID == "" || rec.Login != login {
			return failed("mismatch", i18n.T("登录账号与待恢复账号不一致，原账号保持不变"))
		}
		existing = target
	}
	if options == nil {
		if existing != nil {
			existing.mu.RLock()
			login, password = existing.rec.Login, existing.password
			liveTokens, live := existing.tokens, existing.client != nil
			existing.mu.RUnlock()
			// Adding an already connected account only switches to it. Keep
			// its usable identity and transfers rather than replacing queues.
			if target == nil && live && liveTokens != nil {
				if current, err := liveTokens.Current(); err == nil && current.Usable() {
					trial, tok, seedQR = liveTokens, current, false
				}
			}
		}
		tok.Username = login
	}
	if !d.claimSignIn(attempt) {
		return failed("cancelled", "")
	}
	if options != nil && d.menu != nil && d.menu.main != nil {
		d.menu.main.EmitEvent(EventPasswordCommitting, attempt.seq)
	}
	if options == nil && d.LocalSettings().settingsUnreadable {
		return failed("other", errSettingsRead.Error())
	}
	if seedQR {
		if err := trial.Seed(tok); err != nil {
			return failed("other", i18n.T("无法保存登录信息，请重试"))
		}
	}

	keepCurrent = keepCurrent && target != nil
	if d.accountsErr != nil {
		return failed("other", d.accountsErr.Error())
	}
	var old accountRecord
	if options != nil {
		if existing != nil {
			old = existing.record()
		}
		options.Remember = options.Remember && d.vault != nil
		if err := d.preparePassword(existing, &old, login, *options); err != nil {
			return failed("other", err.Error())
		}
	}
	s, err := d.commitSignIn(existing, trial, tok, login, password, label, keepCurrent, options)
	if err != nil {
		d.log.Warn("drive: sign-in commit failed", "error", err)
		return failed("other", i18n.T("无法保存登录信息，请重试"))
	}
	var warning string
	if options != nil && options.Remember {
		warning = d.rememberLogin(s, login, password, options.AutoSignIn, old.hasPasswordKey() && old.Login == login)
	}
	s.mu.Lock()
	s.cloudGeneration++
	s.resetPersonalLocked()
	s.stopPKPLocked()
	s.mu.Unlock()
	d.refreshProfile(s)
	d.startPKP(s, true)
	d.emitAccounts()
	res := s.signInResult(d.Status(), existing != nil, warning)
	if res.Failure == "" {
		d.lastSignIn = signInReceipt{seq: attempt.seq, account: s.key, current: res.Status.AccountID, existed: res.Existed, warning: warning}
		d.notifySignIn()
	}
	return res
}

// A profile read can invalidate the new session. For shortcut sign-ins the
// authenticated account need not be the one on screen.
func (s *accountSession) signInResult(status DriveStatus, existed bool, warning string) SignInResult {
	account := s.view(s.key == status.AccountID)
	if account.NeedsPassword || (account.Current && !status.Configured) {
		return failed("credentials", drive.ErrPasswordRequired.Error())
	}
	return SignInResult{Status: status, Account: account, Existed: existed, Message: warning}
}

// Only the last successful write can be recovered, never a token or password.
type signInReceipt struct {
	seq              uint64
	account, current string
	existed          bool
	warning          string
}

// RecoverSignIn resolves an ambiguous transport failure under the same lock
// as persistence. A delayed call which has not committed cannot do so later.
func (d *DriveService) RecoverSignIn(seq uint64) SignInResult {
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	d.CancelSignIn(seq)
	r := d.lastSignIn
	if seq == 0 || seq != r.seq {
		return failed("cancelled", "")
	}
	s := d.byKey(r.account)
	status := d.Status()
	if s == nil || status.AccountID != r.current {
		return failed("cancelled", "")
	}
	return s.signInResult(status, r.existed, r.warning)
}

// CancelSignIn also fences a request which has not reached Go yet. A claimed
// password request owns the form until its original receipt arrives.
func (d *DriveService) CancelSignIn(seq uint64) string {
	d.signInMu.Lock()
	defer d.signInMu.Unlock()
	if seq != 0 && seq == d.claimedSeq {
		return "committing"
	}
	if seq < d.signInSeq || (seq == d.signInSeq && d.signIn == nil) {
		return "ended"
	}
	d.signInSeq = seq
	d.stopSignInLocked()
	return "cancelled"
}

func (d *DriveService) registerSignIn(epoch uint64, a *signInAttempt) bool {
	d.signInMu.Lock()
	defer d.signInMu.Unlock()
	if epoch != d.signInEpoch || a.seq <= d.signInSeq || d.shuttingDown() || (d.menu != nil && d.menu.hidden.Load()) || (d.appLock != nil && d.appLock.Locked()) {
		return false
	}
	d.stopSignInLocked()
	d.signInSeq, d.signIn = a.seq, a
	return true
}

func (d *DriveService) currentSignInEpoch() uint64 {
	d.signInMu.Lock()
	defer d.signInMu.Unlock()
	return d.signInEpoch
}

func (d *DriveService) invalidateSignIns() uint64 {
	d.signInMu.Lock()
	defer d.signInMu.Unlock()
	d.signInEpoch++
	d.stopSignInLocked()
	return d.signInEpoch
}

func (d *DriveService) cancelAttempt(a *signInAttempt) {
	d.signInMu.Lock()
	defer d.signInMu.Unlock()
	if d.signIn == a {
		d.stopSignInLocked()
	}
}

func (d *DriveService) stopSignInLocked() {
	if d.signIn != nil {
		d.signIn.cancel()
		d.signIn = nil
	}
}

// The lock blocks new registrations. Wait for a claimed commit before listing
// accounts, but never take an account's shortcutMu under signInCommitMu.
func (d *DriveService) forgetSignIns() {
	d.invalidateSignIns()
	d.signInCommitMu.Lock()
	d.lastSignIn = signInReceipt{}
	d.signInCommitMu.Unlock()
}

// claimSignIn decides that an accepted attempt is kept, unless it was
// called off; from here on CancelSignIn has nothing to stop.
func (d *DriveService) claimSignIn(a *signInAttempt) bool {
	d.signInMu.Lock()
	defer d.signInMu.Unlock()
	if d.signIn != a {
		return false
	}
	d.stopSignInLocked()
	if a.qr != nil && !time.Now().Before(a.qr.deadline) {
		return false
	}
	d.claimedSeq = a.seq
	return true
}

func (d *DriveService) signInCancelled(a *signInAttempt) bool {
	d.signInMu.Lock()
	defer d.signInMu.Unlock()
	return d.signIn != a
}

// signInFailure says why the server did not let an account in, in words for
// the form. The server's own description is left out: it is logged instead.
func signInFailure(err error) (kind, message string) {
	if drive.IsChallenge(err) || drive.IsCaptchaRequired(err) {
		return "verification", i18n.T("PikPak 要求人工验证，请稍后再试，或先在官方客户端登录一次")
	}
	var apiErr *drive.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Status == http.StatusTooManyRequests:
			return "busy", i18n.T("登录尝试过于频繁，请稍后再试")
		case apiErr.Status >= 500:
			return "network", i18n.T("PikPak 服务暂时不可用，请稍后再试")
		// Only a password rejection from sign-in says anything about the credentials.
		case apiErr.Path == "/v1/auth/signin" && apiErr.Name == "password_not_match":
			return "credentials", i18n.T("账号或密码不正确，请检查后重试")
		}
	}
	var urlErr *url.Error
	var netErr net.Error
	if errors.As(err, &urlErr) || errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) {
		return "network", i18n.T("无法连接 PikPak，请检查网络后重试")
	}
	return "other", i18n.T("登录没有成功，请稍后再试")
}

// SavedSignIn reports what a sign-in form starts from: for account id, its
// login and its own last choices; for "" — a new account — the choices of
// the last sign-in, both ticked until one unticked them.
func (d *DriveService) SavedSignIn(id string) SavedSignIn {
	if d.vault == nil {
		return SavedSignIn{}
	}
	if s := d.byKey(id); id != "" && s != nil {
		rec := s.record()
		return SavedSignIn{
			Supported:   true,
			Account:     rec.Login,
			HasPassword: d.rememberedPassword(s) != "",
			Remember:    rec.Remember,
			AutoSignIn:  rec.AutoSignIn,
		}
	}
	settings := d.LocalSettings()
	saved := SavedSignIn{Supported: true, Remember: !settings.NoRememberSignIn, AutoSignIn: settings.autoSignIn()}
	if password := d.legacyPassword(settings.SignInAccount, settings); password != "" {
		saved.Account, saved.HasPassword = settings.SignInAccount, true
	}
	return saved
}

func (r accountRecord) hasPasswordKey() bool {
	return r.Login != "" && (r.Remember || !r.PasswordCleared)
}

func (d *DriveService) deleteLoginPassword(login string) error {
	if login != "" && (d.vault == nil || d.vault.DeletePassword(login) != nil) {
		return i18n.New("未能删除已保存的密码，请检查系统凭据存储后重试。")
	}
	return nil
}

// Withdraw permission before deleting the key. On failure the old login
// stays addressable for retry, but is no longer offered or used at startup.
func (d *DriveService) preparePassword(existing *accountSession, old *accountRecord, login string, opts SignInOptions) error {
	settings := d.LocalSettings()
	if settings.settingsUnreadable {
		return errSettingsRead
	}
	noRemember, noAuto := !opts.Remember, !opts.Remember || !opts.AutoSignIn
	legacy := settings.SignInAccount
	drop := old.hasPasswordKey() && (noRemember || old.Login != login)
	if drop && old.Remember {
		existing.mu.Lock()
		existing.rec.Remember, existing.rec.AutoSignIn, existing.rec.PasswordCleared = false, false, false
		existing.mu.Unlock()
		if err := d.saveAccounts(); err != nil {
			return i18n.New("无法保存登录信息，请重试")
		}
	}
	setChoices := func(legacy string) error {
		if err := d.updateSettings(func(s *LocalSettings) {
			s.SignInAccount = legacy
			s.NoRememberSignIn, s.NoAutoSignIn = noRemember || legacy != "", noAuto || legacy != ""
		}); err != nil {
			return i18n.New("无法保存登录信息，请重试")
		}
		return nil
	}
	if legacy != "" || settings.NoRememberSignIn != noRemember || settings.NoAutoSignIn != noAuto {
		if err := setChoices(legacy); err != nil {
			return err
		}
	}
	if drop && old.Login != legacy {
		if err := d.deleteLoginPassword(old.Login); err != nil {
			return err
		}
	}
	if legacy == "" {
		return nil
	}
	if err := d.deleteLoginPassword(legacy); err != nil {
		return err
	}
	return setChoices("")
}

// The account and cleanup key are already durable. Only opt in after the
// vault accepts the write; an ambiguous failure never enables auto sign-in.
func (d *DriveService) rememberLogin(s *accountSession, login, password string, auto, hadKey bool) string {
	err := d.vault.SetPassword(login, password)
	if err == nil {
		s.mu.Lock()
		s.rec.Remember, s.rec.AutoSignIn = true, auto
		s.mu.Unlock()
		if d.saveAccounts() == nil {
			return ""
		}
		s.mu.Lock()
		s.rec.Remember, s.rec.AutoSignIn = false, false
		s.mu.Unlock()
	}
	if hadKey || !errors.Is(err, errVaultNotWritten) {
		if err := d.deleteLoginPassword(login); err != nil {
			return err.Error()
		}
	}
	s.mu.Lock()
	s.rec.PasswordCleared = true
	s.mu.Unlock()
	if d.saveAccounts() != nil {
		return i18n.T("无法保存登录信息，请重试")
	}
	return i18n.T("已登录，但未能记住密码。请检查系统凭据存储。")
}

// rememberedFor is the password an empty field stands for: the target
// account's remembered one when its own login was typed, or for a new
// account the one an earlier build remembered for that login.
func (d *DriveService) rememberedFor(target *accountSession, login string) string {
	if target != nil {
		if target.record().Login != login {
			return ""
		}
		return d.rememberedPassword(target)
	}
	return d.legacyPassword(login, d.LocalSettings())
}

// rememberedPassword is the keychain's password for an account that keeps
// one, and "" otherwise.
func (d *DriveService) rememberedPassword(s *accountSession) string {
	rec := s.record()
	if d.vault == nil || !rec.Remember || rec.Login == "" {
		return ""
	}
	return d.vaultPassword(rec.Login)
}

// legacyPassword is the password an earlier, single-account build kept for
// login, if it kept one: the sign-in page offers it until an account signs
// in.
func (d *DriveService) legacyPassword(login string, s LocalSettings) string {
	if d.vault == nil || login == "" || s.NoRememberSignIn || login != s.SignInAccount {
		return ""
	}
	return d.vaultPassword(login)
}

func (d *DriveService) vaultPassword(login string) string {
	password, err := d.vault.Password(login)
	if err != nil {
		if !errors.Is(err, ErrNoSavedPassword) {
			d.log.Warn("drive: remembered password unreadable", "error", err)
		}
		return ""
	}
	return password
}

// passwordFor feeds an account's token manager its last ladder rung: the
// password this process signed it in with, or, with automatic sign-in on, the one
// remembered for it. Returning "" there turns into ErrPasswordRequired,
// which ends the session until sign in again.
func (d *DriveService) passwordFor(s *accountSession) (string, error) {
	s.mu.RLock()
	password, auto := s.password, s.rec.Remember && s.rec.AutoSignIn
	s.mu.RUnlock()
	if password != "" {
		return password, nil
	}
	if auto {
		return d.rememberedPassword(s), nil
	}
	return "", nil
}

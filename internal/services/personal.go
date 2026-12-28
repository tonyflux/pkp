package services

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
)

var (
	errPersonalOff    = i18n.New("请先在账号管理中登录 PKP")
	errPersonalSave   = i18n.New("无法保存 PKP 登录选择，请检查本机存储权限")
	errPersonalDrive  = i18n.New("无法确认云盘中的 PKP 数据，请检查 /.pkp 后重试")
	errPersonalKey    = i18n.New("PKP 登录凭据缺失或不匹配，请检查 /.pkp/login.json。要重新设置，请先退出 PKP")
	errPersonalBackup = i18n.New("没有可用的界面偏好备份，请先备份或检查 /.pkp")
)

// PersonalStatus contains no PikPak credentials, login keys or bearer tokens.
type PersonalStatus struct {
	AccountID  string `json:"accountId"`
	Choice     string `json:"choice"`
	SignedIn   bool   `json:"signedIn"`
	BackedUpAt string `json:"backedUpAt"`
}

// PersonalPreferences is an allowlist, not a snapshot of local settings.
type PersonalPreferences struct {
	Theme  string `json:"theme"`
	Layout string `json:"layout"`
}

func (p PersonalPreferences) valid() bool {
	return (p.Theme == "system" || p.Theme == "light" || p.Theme == "dark") && (p.Layout == "list" || p.Layout == "grid")
}

func (d *DriveService) loginChoice(rec accountRecord) string {
	switch {
	case rec.PersonalLogin == "":
		return "ask"
	case !personalHex(rec.PersonalLogin, ed25519.PublicKeySize):
		return "off"
	case d.opts.IdentityAPIURL != "" && !rec.IdentityConsent:
		return "ask"
	default:
		return "on"
	}
}

func (d *DriveService) personalStatus(s *accountSession) PersonalStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := PersonalStatus{AccountID: s.key, Choice: d.loginChoice(s.rec)}
	if st.Choice == "on" {
		st.SignedIn = s.personal.Token != "" && s.client != nil && !s.needsPassword
		st.BackedUpAt = s.personal.BackedUpAt
	}
	return st
}

func (s *accountSession) resetPersonalLocked() {
	if s.personalCancel != nil {
		s.personalCancel()
	}
	s.personal = personalSession{}
}

func (d *DriveService) stopWorkspaceOperations(cause error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopWorkspaceOperationsLocked(cause)
}

// A switch, lock or shutdown also invalidates in-flight approvals, even if
// the same account is back on screen by the time an HTTP response arrives.
func (d *DriveService) stopWorkspaceOperationsLocked(cause error) {
	if d.shortcutCancel != nil {
		d.shortcutCancel(cause)
	}
	if s := d.current; s != nil {
		s.mu.RLock()
		if s.personalCancel != nil {
			s.personalCancel()
		}
		s.mu.RUnlock()
	}
}

func (d *DriveService) personalAccount(ctx context.Context, account string) (*accountSession, error) {
	if d.menu != nil && !d.menu.mainCaller(ctx) || d.shuttingDown() || ctx.Err() != nil {
		return nil, errLicenseIdentity
	}
	if d.appLock != nil && d.appLock.Locked() {
		return nil, errAppLocked
	}
	s, err := d.active()
	if err != nil || account == "" || s.key != account {
		return nil, errLicenseIdentity
	}
	return s, nil
}

// PersonalState is local, including when the user has never answered.
func (d *DriveService) PersonalState(ctx context.Context, account string) (PersonalStatus, error) {
	s, err := d.personalAccount(ctx, account)
	if err != nil {
		return PersonalStatus{}, err
	}
	return d.personalStatus(s), nil
}

// SetPersonalLogin is the only call allowed to initialize a cloud identity.
// Decline and sign-out have no dependency on the network or the cloud folder.
func (d *DriveService) SetPersonalLogin(ctx context.Context, account string, enabled bool) (PersonalStatus, error) {
	if enabled {
		st, err := d.withPersonal(ctx, account, true, nil)
		if err == nil {
			if s := d.byKey(account); s != nil {
				d.startPKP(s, false)
				d.emitAccounts()
			}
		}
		return st, err
	}
	s, err := d.personalAccount(ctx, account)
	if err != nil {
		return PersonalStatus{}, err
	}
	d.signInCommitMu.Lock()
	if !d.isCurrent(s) {
		d.signInCommitMu.Unlock()
		return PersonalStatus{}, errLicenseIdentity
	}
	s.mu.Lock()
	token, user := s.personal.Token, s.rec.UserID
	forget, recoverLicense := s.rec.IdentityConsent, s.licensePending
	s.resetPersonalLocked()
	s.stopIdentityLocked()
	s.licensePending = false
	s.mu.Unlock()
	err = d.storePersonalChoice(s, "off")
	if forget {
		// Serialize with a final vault write, never with an entire network request.
		s.pkpVault.Lock()
		d.forgetIdentity(s.key, user)
		s.pkpVault.Unlock()
	}
	if recoverLicense && err == nil {
		d.startPKP(s, true)
	}
	d.signInCommitMu.Unlock()
	d.emitAccounts()
	if token != "" {
		// The token is gone locally even when offline. The server also
		// enforces its own short expiry without relying on this request.
		logout, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_ = d.personalRequest(logout, http.MethodDelete, "session", token, nil, nil)
	}
	return d.personalStatus(s), err
}

// storePersonalChoice is called under signInCommitMu, with no network I/O.
func (d *DriveService) storePersonalChoice(s *accountSession, choice string) error {
	if d.configErr != nil {
		return errPersonalSave
	}
	d.accountsMu.Lock()
	defer d.accountsMu.Unlock()
	file := d.accountsSnapshot()
	for i, rec := range file.Accounts {
		if rec.Key != s.key {
			continue
		}
		identity := choice != "off" && d.opts.IdentityAPIURL != ""
		if rec.PersonalLogin == choice && rec.IdentityConsent == identity {
			return nil
		}
		file.Accounts[i].PersonalLogin = choice
		file.Accounts[i].IdentityConsent = identity
		if err := d.writeAccounts(file); err != nil {
			return errPersonalSave
		}
		s.mu.Lock()
		s.rec.PersonalLogin = choice
		s.rec.IdentityConsent = identity
		s.mu.Unlock()
		return nil
	}
	return errNoSuchAccount
}

// ResumePersonalLogin cannot create files or turn a refusal into consent.
func (d *DriveService) ResumePersonalLogin(ctx context.Context, account string) (PersonalStatus, error) {
	return d.withPersonal(ctx, account, false, nil)
}

func (d *DriveService) BackupPreferences(ctx context.Context, account string, prefs PersonalPreferences) (PersonalStatus, error) {
	if !prefs.valid() {
		return PersonalStatus{}, errPersonalBackup
	}
	return d.withPersonal(ctx, account, false, func(ctx context.Context, p *personalOp) error {
		return p.backup(ctx, prefs)
	})
}

func (d *DriveService) RestorePreferences(ctx context.Context, account string) (PersonalPreferences, error) {
	var prefs PersonalPreferences
	_, err := d.withPersonal(ctx, account, false, func(ctx context.Context, p *personalOp) error {
		var err error
		prefs, err = p.restore(ctx)
		return err
	})
	if err != nil {
		return PersonalPreferences{}, err
	}
	return prefs, nil
}

type personalOp struct {
	cloudOp
	folder     string
	credential []byte
	key        ed25519.PrivateKey
	session    personalSession
}

func (d *DriveService) withPersonal(ctx context.Context, account string, consent bool, action func(context.Context, *personalOp) error) (PersonalStatus, error) {
	s, err := d.personalAccount(ctx, account)
	if err != nil {
		return PersonalStatus{}, err
	}
	if d.configErr != nil {
		return PersonalStatus{}, errPersonalSave
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	d.signInCommitMu.Lock()
	d.mu.RLock()
	s.mu.Lock()
	// Pin the account before waiting for a background identity or license read.
	// Never let a second preference request replace this one's cancellation hook.
	if s.personalCancel != nil {
		s.mu.Unlock()
		d.mu.RUnlock()
		d.signInCommitMu.Unlock()
		return PersonalStatus{}, errLicenseRateLimited
	}
	pin, choice := s.rec.PersonalLogin, d.loginChoice(s.rec)
	p := personalOp{cloudOp: cloudOp{d: d, s: s, user: s.rec.UserID, client: s.client, generation: s.cloudGeneration, personal: true}, session: s.personal}
	s.personalCancel = cancel
	current := d.current == s
	s.mu.Unlock()
	d.mu.RUnlock()
	d.signInCommitMu.Unlock()
	defer func() { s.mu.Lock(); s.personalCancel = nil; s.mu.Unlock() }()
	if !current || p.user == "" || p.client == nil || ctx.Err() != nil || d.shuttingDown() || d.appLock != nil && d.appLock.Locked() {
		return PersonalStatus{}, errLicenseIdentity
	}
	initialize := !personalHex(pin, ed25519.PublicKeySize)
	if !consent && choice != "on" {
		return PersonalStatus{}, errPersonalOff
	}
	fresh := p.session.ExpiresAt > time.Now().Unix()+60
	if action == nil && fresh && choice == "on" {
		return d.personalStatus(s), nil
	}
	err = d.doIn(ctx, s, func(ctx context.Context, client *drive.Client) error {
		// Release cloudMu before reacquiring signInCommitMu: removal joins
		// background identity work which may itself be waiting on cloudMu.
		s.cloudMu.Lock()
		defer s.cloudMu.Unlock()
		if err := p.live(ctx); err != nil {
			return err
		}
		if err := p.loadIdentity(ctx, initialize); err != nil {
			return err
		}
		if !initialize && p.publicKey() != pin {
			return errPersonalKey
		}
		if !fresh || initialize {
			if err := p.authenticate(ctx); err != nil {
				return err
			}
		} else if err := p.pointer(ctx, ""); err != nil {
			return err
		}
		if action != nil {
			return action(ctx, &p)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errPersonalKey) || errors.Is(err, errPersonalAuth) || p.session.Token == "" {
			s.mu.Lock()
			s.personal = personalSession{}
			s.mu.Unlock()
		}
		return PersonalStatus{}, personalError(err)
	}
	if err := p.live(ctx); err != nil {
		return PersonalStatus{}, personalError(err)
	}
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	if ctx.Err() != nil || !d.isCurrent(s) || d.shuttingDown() {
		return PersonalStatus{}, errLicenseIdentity
	}
	if consent {
		if err := d.storePersonalChoice(s, p.publicKey()); err != nil {
			return PersonalStatus{}, err
		}
	}
	s.mu.Lock()
	if s.client != p.client || s.cloudGeneration != p.generation || ctx.Err() != nil {
		s.mu.Unlock()
		return PersonalStatus{}, errLicenseIdentity
	}
	s.personal = p.session
	s.mu.Unlock()
	return d.personalStatus(s), nil
}

// Do not let CDN URLs, API error bodies or temporary OSS grants reach JS.
func personalError(err error) error {
	for _, known := range []error{errPersonalKey, errPersonalService, errPersonalAuth, errPersonalBackup, errPersonalConflict, errLicenseRateLimited, errLicenseIdentity, drive.ErrPasswordRequired} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errPersonalDrive
}

package services

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
)

var (
	errPersonalOff     = i18n.New("请先在账号管理中登录 PKP")
	errPersonalSave    = i18n.New("无法保存 PKP 登录选择，请检查本机存储权限")
	errPersonalDisable = i18n.New("本次运行已停用 PKP 自动登录，但未能保存。重启后可能恢复，请检查本机存储权限后重试。")
	errPersonalDrive   = i18n.New("无法验证云端 PKP 数据，请稍后重试。请勿删除 /.pkp 中的文件。")
	errPersonalKey     = i18n.New("PKP 登录凭据缺失、无效或与当前账号不符。请核对 /.pkp/login.json，若误删请先从回收站恢复。")
	errPersonalBackup  = i18n.New("没有可用的界面偏好备份，请先备份或检查 /.pkp")
)

// PersonalStatus contains no PikPak credentials, login keys or bearer tokens.
type PersonalStatus struct {
	AccountID      string `json:"accountId"`
	Choice         string `json:"choice"`
	SignedIn       bool   `json:"signedIn"`
	ExpiresAt      int64  `json:"expiresAt,omitempty"`
	BackedUpAt     string `json:"backedUpAt"`
	DisableWarning string `json:"disableWarning,omitempty"`
	Roaming        bool   `json:"roaming,omitempty"`
	RoamingEpoch   string `json:"roamingEpoch,omitempty"`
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
	case d.identityAPI != "" && rec.IdentityIssuer != d.identityAPI:
		return "ask"
	default:
		return "on"
	}
}

func (d *DriveService) personalStatus(s *accountSession) PersonalStatus {
	d.accountsMu.Lock()
	defer d.accountsMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := PersonalStatus{AccountID: s.key, Choice: d.loginChoice(s.rec)}
	if st.Choice == "off" && d.unsavedOptOuts[s.key] {
		st.DisableWarning = errPersonalDisable.Error()
	}
	if st.Choice == "on" {
		st.Roaming = s.rec.Roaming
		st.RoamingEpoch = s.rec.RoamingEpoch
		if d.unsavedOptOuts[s.key] {
			st.DisableWarning = errRoamingDisable.Error()
		}
		st.SignedIn = s.personal.Token != "" && s.personal.ExpiresAt > time.Now().Unix() && s.client != nil && !s.needsPassword
		if st.SignedIn {
			st.ExpiresAt = s.personal.ExpiresAt
		}
		st.BackedUpAt = s.personal.BackedUpAt
	}
	return st
}

func (s *accountSession) resetPersonalLocked() {
	if s.personalCancel != nil {
		s.personalCancel()
	}
	s.personal = personalSession{}
	s.roamingRead = nil
	s.cloudRoot = nil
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
	for _, s := range d.accounts {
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
		st, err := d.withPersonal(ctx, account, personalConsent, nil)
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
	d.accountsMu.Lock()
	s.mu.Lock()
	token, user := s.personal.Token, s.rec.UserID
	forget := personalHex(s.rec.PersonalLogin, ed25519.PublicKeySize)
	// Refusal takes effect even on a read-only disk. Later snapshots must
	// never resurrect the old choice during this process.
	s.rec.PersonalLogin, s.rec.IdentityIssuer = "off", ""
	s.rec.Roaming, s.rec.RoamingEpoch, s.rec.RoamingEdits, s.rec.RoamingSeen = false, "", nil, nil
	s.resetPersonalLocked()
	s.stopIdentityLocked()
	s.mu.Unlock()
	if d.configErr != nil || d.saveAccountsLocked() != nil {
		if d.unsavedOptOuts == nil {
			d.unsavedOptOuts = make(map[string]bool)
		}
		d.unsavedOptOuts[s.key] = true
		err = errPersonalDisable
	}
	d.accountsMu.Unlock()
	if forget {
		// Serialize with a final vault write, never with an entire network request.
		s.pkpVault.Lock()
		d.forgetIdentity(s.key, user)
		s.pkpVault.Unlock()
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

// signInCommitMu pins the current account. Keep the slow write cancellable;
// only the atomic rename and session publication share the cancellation fence.
func (d *DriveService) commitPersonal(ctx context.Context, s *accountSession, key string, session personalSession) error {
	var tmp, epoch string
	if key != "" {
		d.accountsMu.Lock()
		defer d.accountsMu.Unlock()
		file := d.accountsSnapshot()
		for i := range file.Accounts {
			rec := &file.Accounts[i]
			if rec.Key == s.key {
				epoch = rec.RoamingEpoch
				if !rec.Roaming || rec.PersonalLogin != key || rec.IdentityIssuer != d.identityAPI {
					epoch = randomLocalID()
					rec.RoamingEdits, rec.RoamingSeen = nil, nil
				}
				rec.PersonalLogin, rec.IdentityIssuer = key, d.identityAPI
				rec.Roaming, rec.RoamingEpoch = true, epoch
				break
			}
		}
		data, err := json.MarshalIndent(file, "", "  ")
		if err != nil || d.stageAccounts(data) != nil {
			return errPersonalSave
		}
		tmp = d.accountsPath() + ".tmp"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || d.shuttingDown() || s.client == nil || d.appLock != nil && d.appLock.Locked() {
		if tmp != "" {
			_ = os.Remove(tmp)
		}
		return errLicenseIdentity
	}
	if tmp != "" {
		if err := os.Rename(tmp, d.accountsPath()); err != nil {
			_ = os.Remove(tmp)
			return errPersonalSave
		}
		d.unsavedOptOuts = nil
		if s.rec.RoamingEpoch != epoch {
			s.rec.RoamingEdits, s.rec.RoamingSeen = nil, nil
		}
		s.rec.PersonalLogin, s.rec.IdentityIssuer = key, d.identityAPI
		s.rec.Roaming, s.rec.RoamingEpoch = true, epoch
	}
	s.personal = session
	return nil
}

// ResumePersonalLogin cannot create files or turn a refusal into consent.
func (d *DriveService) ResumePersonalLogin(ctx context.Context, account string) (PersonalStatus, error) {
	return d.withPersonal(ctx, account, personalUse, nil)
}

func (d *DriveService) BackupPreferences(ctx context.Context, account string, prefs PersonalPreferences) (PersonalStatus, error) {
	if !prefs.valid() {
		return PersonalStatus{}, errPersonalBackup
	}
	return d.withPersonal(ctx, account, personalUse, func(ctx context.Context, p *personalOp) error {
		return p.backup(ctx, prefs)
	})
}

func (d *DriveService) RestorePreferences(ctx context.Context, account string) (PersonalPreferences, error) {
	var prefs PersonalPreferences
	_, err := d.withPersonal(ctx, account, personalUse, func(ctx context.Context, p *personalOp) error {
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
	folder         string
	credential     []byte
	key            ed25519.PrivateKey
	session        personalSession
	commit         func(context.Context) error // local changes only, under signInCommitMu after rechecking the session
	before         nativePreferences
	edits          map[string]roamingValue
	roamingFiles   []*drive.File
	recoverRoaming bool
	exiting        bool
}

type personalMode int

const (
	personalUse personalMode = iota
	personalConsent
	personalRoam
	personalRecovery // explicit, extended roaming pass for the current workspace
	personalPlays    // a shortcut or cross-account queue can play without opening the owner's workspace
	personalExit     // native quit only, no webview or preference changes
)

// A removal or sign-in may be waiting for transfers or the keychain.
// Neither starting nor committing the final exchange may wait behind it.
func (d *DriveService) lockPersonal(mode personalMode) bool {
	if mode == personalExit {
		return d.signInCommitMu.TryLock()
	}
	d.signInCommitMu.Lock()
	return true
}

func (d *DriveService) withPersonal(ctx context.Context, account string, mode personalMode, action func(context.Context, *personalOp) error) (PersonalStatus, error) {
	var s *accountSession
	var err error
	plays := mode == personalPlays || mode == personalExit
	if plays {
		if account == "" || mode == personalPlays && d.menu != nil && !d.menu.mainCaller(ctx) {
			return PersonalStatus{}, errLicenseIdentity
		}
		s, err = d.sessionFor(account)
	} else {
		s, err = d.personalAccount(ctx, account)
	}
	if err != nil {
		return PersonalStatus{}, err
	}
	if d.configErr != nil {
		return PersonalStatus{}, errPersonalSave
	}
	timeout := driveTimeout
	if mode == personalRecovery {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if !d.lockPersonal(mode) {
		return PersonalStatus{}, errLicenseRateLimited
	}
	d.mu.RLock()
	s.mu.Lock()
	// Pin the account before waiting for a background identity or license read.
	// Never let a second preference request replace this one's cancellation hook.
	if s.personalCancel != nil || mode != personalExit && d.menu != nil && d.menu.quitting.Load() {
		s.mu.Unlock()
		d.mu.RUnlock()
		d.signInCommitMu.Unlock()
		return PersonalStatus{}, errLicenseRateLimited
	}
	pin, choice, roaming := s.rec.PersonalLogin, d.loginChoice(s.rec), s.rec.Roaming
	p := personalOp{
		cloudOp: cloudOp{d: d, s: s, user: s.rec.UserID, client: s.client, generation: s.cloudGeneration},
		session: s.personal, recoverRoaming: mode == personalRecovery, exiting: mode == personalExit,
	}
	s.personalCancel = cancel
	current := d.current == s || plays && d.byKeyLocked(account) == s
	s.mu.Unlock()
	d.mu.RUnlock()
	d.signInCommitMu.Unlock()
	defer func() {
		s.mu.Lock()
		s.personalCancel = nil
		if s.personalDone != nil {
			close(s.personalDone)
			s.personalDone = nil
		}
		s.mu.Unlock()
	}()
	if !current || p.user == "" || p.client == nil || ctx.Err() != nil || d.shuttingDown() || d.appLock != nil && d.appLock.Locked() {
		return PersonalStatus{}, errLicenseIdentity
	}
	initialize := !personalHex(pin, ed25519.PublicKeySize)
	automatic := mode == personalRoam || mode == personalRecovery || plays
	if mode != personalConsent && choice != "on" || automatic && !roaming {
		return PersonalStatus{}, errPersonalOff
	}
	if plays {
		// Background playback does not import preferences, but it still
		// publishes a combined snapshot. Never compact around a damaged log.
		if mode == personalExit {
			if !d.settingsMu.TryLock() {
				return PersonalStatus{}, errRoamingSave
			}
		} else {
			d.settingsMu.Lock()
		}
		settings, readErr := d.readSettingsStrict()
		d.settingsMu.Unlock()
		if readErr != nil {
			return PersonalStatus{}, errRoamingSave
		}
		if err := settings.roamingJournalError(); err != nil {
			return PersonalStatus{}, err
		}
	}
	// Freeze the sent versions before the first network wait. A choice made
	// while loading the identity already belongs to the next exchange.
	if mode == personalRoam || mode == personalRecovery {
		p.before, p.edits, err = d.nativeSnapshot(s)
		if err != nil {
			if errors.Is(err, errRoamingJournal) {
				return PersonalStatus{}, err
			}
			return PersonalStatus{}, errRoamingSave
		}
	}
	fresh := p.session.Token != "" && p.session.ExpiresAt > time.Now().Unix()+60
	if action == nil && fresh && choice == "on" {
		return d.personalStatus(s), nil
	}
	// The entire exchange already has its deadline. doIn would clip a
	// manual recovery to a single driveTimeout.
	err = func() error {
		// Reads and Worker requests need no directory lock. Only staged
		// uploads share a journal with identity and license recovery.
		if err := p.live(ctx); err != nil {
			return err
		}
		if err := p.loadIdentity(ctx, initialize, automatic); err != nil {
			return err
		}
		if !initialize && p.publicKey() != pin {
			return errPersonalKey
		}
		if !fresh || initialize {
			if err := p.authenticate(ctx); err != nil {
				return err
			}
		} else if !automatic {
			if err := p.pointer(ctx, ""); err != nil {
				return err
			}
		}
		if action != nil {
			return action(ctx, &p)
		}
		return nil
	}()
	if err != nil {
		if !p.exiting {
			err = d.classify(s, p.client, err)
		}
		if errors.Is(err, errPersonalKey) || errors.Is(err, errPersonalAuth) || errors.Is(err, errLoginConflict) || p.session.Token == "" {
			s.mu.Lock()
			if s.client == p.client && s.cloudGeneration == p.generation {
				s.personal = personalSession{}
				s.roamingRead = nil
			}
			s.mu.Unlock()
		}
		return PersonalStatus{}, personalError(err)
	}
	if err := p.live(ctx); err != nil {
		return PersonalStatus{}, personalError(err)
	}
	if !d.lockPersonal(mode) {
		return PersonalStatus{}, errLicenseRateLimited
	}
	defer d.signInCommitMu.Unlock()
	if ctx.Err() != nil || !plays && !d.isCurrent(s) || d.shuttingDown() {
		return PersonalStatus{}, errLicenseIdentity
	}
	var key string
	if mode == personalConsent {
		key = p.publicKey()
	}
	if err := d.commitPersonal(ctx, s, key, p.session); err != nil {
		return PersonalStatus{}, err
	}
	if p.commit != nil {
		if err := p.commit(ctx); err != nil {
			return PersonalStatus{}, err
		}
	}
	if p.exiting {
		return PersonalStatus{}, nil
	}
	return d.personalStatus(s), nil
}

// Do not let CDN URLs, API error bodies or temporary OSS grants reach JS.
func personalError(err error) error {
	for _, known := range []error{
		errPersonalKey, errPersonalService, errPersonalAuth, errPersonalBackup, errPersonalConflict,
		errLicenseRateLimited, errLicenseIdentity, errRoamingSave, errRoamingRecovery, errRoamingJournal,
		drive.ErrPasswordRequired, drive.ErrNoCredentials, errNoSuchAccount, errPersonalOff,
	} {
		if errors.Is(err, known) {
			return known
		}
	}
	return cloudRequestError(err, errPersonalDrive)
}

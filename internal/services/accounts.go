package services

// Several PikPak accounts stay signed in on this computer at once — a main
// account and a spare, or accounts kept apart by content — and one of them is
// on screen (Multi-Account Management). Each account is a session of its
// own: its token manager, API client, upload and download queues, play
// record and local index live together, so switching what is on screen stops
// nothing another account is doing, and nothing of one account is ever read
// through another.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/upload"
)

// EventAccounts says the account list changed: an account signed in, was
// switched to, renamed or removed, its session ended, or its profile came
// in. The webview reads Accounts and Status again.
const EventAccounts = "drive:accounts"

const (
	// accountsFileName lists the accounts of this computer. It holds no
	// secret: tokens stay in each account's credentials file and remembered
	// passwords in the system keychain.
	accountsFileName = "accounts.json"
	accountsVersion  = 1
	// legacyCredentials is the one session file of the single-account
	// layout; the first start of a multi-account build adopts it.
	legacyCredentials = "credentials.json"
	// maxLabelRunes bounds a local note.
	maxLabelRunes = 24
)

var (
	errNoSuchAccount = i18n.New("本机未保存此账号")
	errLabelRequired = i18n.New("请填写账号备注")
	errLabelTooLong  = &lazyError{func() string { return i18n.F("账号备注最多 %d 个字符", maxLabelRunes) }}
)

// lazyError is a sentinel whose text takes arguments: it is formatted in
// the language in force when read, and errors.Is still compares identity.
type lazyError struct{ text func() string }

func (e *lazyError) Error() string { return e.text() }

// Account is one account on this computer as the switcher, the account
// manager, the transfer list and the player show it. Passwords and tokens
// never leave Go.
type Account struct {
	// ID is this computer's handle for the account, stable while it stays
	// here. It names the account in every call that acts for one.
	ID string `json:"id"`
	// Login is what the account signs in with: an email or a phone number.
	// The page shows it masked.
	Login string `json:"login"`
	// Label is the local note, "" when none was set; the page then shows the
	// nickname, or the masked login.
	Label    string `json:"label"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
	// Current marks the account on screen.
	Current bool `json:"current"`
	// NeedsPassword marks an account whose session ended: it stays listed,
	// its uploads wait, and it needs sign-in again before anything of it works.
	NeedsPassword bool `json:"needsPassword"`
	// Only the public identity and its state cross the webview boundary.
	PKPID        string `json:"pkpId,omitempty"`
	PKPState     string `json:"pkpState,omitempty"`
	Roaming      bool   `json:"roaming,omitempty"`
	RoamingEpoch string `json:"roamingEpoch,omitempty"`
	// UsedAt is when the account was last on screen, RFC 3339.
	UsedAt string `json:"usedAt"`
	// AIConsent is the account's Before Sending to AI choice for L1 metadata
	// (names, paths, sizes, times): true = Always Allow, false = ask once per
	// task. AIContentConsent is the same for L2 content (subtitle text).
	AIConsent        bool `json:"aiConsent"`
	AIContentConsent bool `json:"aiContentConsent"`
}

// accountRecord is what accounts.json keeps of one account.
type accountRecord struct {
	// Key names the account's files — credentials-<key>.json,
	// index-<key>.sqlite, uploads-<key>.json, plays-<key>.json — and is
	// Account.ID. It is the device id the account was first signed in with,
	// the name those files had before there were several accounts.
	Key string `json:"key"`
	// UserID is the server's id of the account: what tells two sign-ins of
	// one account apart from two accounts, whatever login was typed.
	UserID string `json:"userId"`
	Login  string `json:"login"`
	// DeviceID is what the session presents; md5 of the login it last
	// signed in with (drive.DeviceIDFor).
	DeviceID string `json:"deviceId"`
	Label    string `json:"label,omitempty"`
	// Nickname and Avatar are the server profile as last read.
	Nickname string `json:"nickname,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	// Remember is Remember Account Password for this account: its password is in the
	// system keychain. AutoSignIn is Auto Sign-In, which needs Remember.
	Remember   bool `json:"remember,omitempty"`
	AutoSignIn bool `json:"autoSignIn,omitempty"`
	// Old records with Remember=false may still have a password after a failed deletion.
	PasswordCleared bool   `json:"passwordCleared,omitempty"`
	AddedAt         string `json:"addedAt"`
	UsedAt          string `json:"usedAt"`
	// AIConsent is Before Sending to AI · Always Allow for this account's L1 metadata:
	// the assistant sends without asking each task. AIContentConsent is the
	// same for L2 content. Each account decides for its own files.
	AIConsent        bool `json:"aiConsent,omitempty"`
	AIContentConsent bool `json:"aiContentConsent,omitempty"`
	// Empty asks once, "off" declines, otherwise the public key pinned on consent.
	PersonalLogin string `json:"personalLogin,omitempty"`
	// A legacy boolean or a different receiver cannot authorize this issuer.
	IdentityIssuer string `json:"identityIssuer,omitempty"`
	// Older sign-ins approved only manual backups. Edits are immutable once published.
	Roaming bool `json:"roaming,omitempty"`
	// Local consent generation, stable across restarts but not opt-out. Empty for legacy grants.
	RoamingEpoch string                  `json:"roamingEpoch,omitempty"`
	RoamingEdits map[string]roamingValue `json:"roamingEdits,omitempty"`
	RoamingSeen  map[string]int64        `json:"roamingSeen,omitempty"`
}

type accountsFile struct {
	Version  int             `json:"version"`
	Current  string          `json:"current"`
	Accounts []accountRecord `json:"accounts"`
}

// accountSession is one account on this computer and everything that works
// for it. Its fields are guarded by mu; DriveService.mu, when both are held,
// is taken first.
type accountSession struct {
	// key is rec.Key, which never changes: readable without the lock.
	key string

	// Advanced on expiry and removal, not on a switch or a live token refresh.
	// Viewers can check it without nesting the session lock under viewerMu.
	sessionEpoch atomic.Uint64
	shortcutMu   sync.Mutex // only publication and removal of this account's references

	mu  sync.RWMutex
	rec accountRecord
	// tokens is set from the first sign-in or restore on; client is nil
	// while the session needs a password.
	tokens *drive.TokenManager
	client *drive.Client
	// password is the one this process signed this account in with, kept
	// in memory so a refresh token the server retires mid-session can be
	// replaced without asking.
	password      string
	needsPassword bool

	// Immutable after publication. A first reader can take over a background
	// restore, without waiting for other accounts or seeing half a journal.
	warmQueues func()
	warmIndex  func()
	idxMu      sync.Mutex // serializes index swaps without holding mu across I/O
	idx        *indexSession
	// uploads is the account's queue. While the session needs a password
	// it is a closed one that only lists what is waiting.
	uploads *upload.Queue
	// downloads is the account's Download to Computer queue; while the session needs
	// a password, a closed one that only lists the records.
	downloads      *download.Queue
	plays          func() *playLog
	pkp            pkpSession
	pkpState       string
	pkpCancel      context.CancelFunc
	licenseCancel  context.CancelFunc // license-only recovery, independent of login consent
	licensePending bool               // a shared startup check has not finished yet
	pkpSync        chan struct{}
	pkpWG          sync.WaitGroup
	pkpRun         sync.Mutex // serialize identity loops across re-authentication
	pkpVault       sync.Mutex // fence a final cache write against opt-out
	// Only uploads share the stage journal. A slow license verification must
	// not block other services. When both are needed, take licenseMu first.
	licenseMu           sync.Mutex
	licenseDenials      map[string]licenseDenial // guarded by licenseMu
	licenseDenialsDirty bool
	cloudMu             sync.Mutex
	// cloudGeneration also fences re-logins that reuse the client.
	cloudGeneration uint64
	cloudRoot       *cloudRootLookup // positive root proof or in-flight discovery, under mu
	personal        personalSession
	personalCancel  context.CancelFunc
	personalDone    chan struct{}
	roamingRead     *roamingReadCache
}

func (s *accountSession) record() accountRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rec
}

// api is the account's client, or why there is none.
func (s *accountSession) api() (*drive.Client, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.client != nil {
		return s.client, nil
	}
	if s.needsPassword {
		return nil, drive.ErrPasswordRequired
	}
	return nil, drive.ErrNoCredentials
}

func (s *accountSession) index() *indexSession {
	if s.warmIndex != nil {
		s.warmIndex()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.idx
}

func (s *accountSession) ensureQueues() {
	if s.warmQueues != nil {
		s.warmQueues()
	}
}

func (s *accountSession) queue() *upload.Queue {
	s.ensureQueues()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.uploads
}

// liveQueue is the queue for actions that reach the server, which an
// account whose session ended cannot take.
func (s *accountSession) liveQueue() (*upload.Queue, error) {
	s.ensureQueues()
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch {
	case s.needsPassword:
		return nil, drive.ErrPasswordRequired
	case s.uploads == nil || s.client == nil:
		return nil, drive.ErrNoCredentials
	}
	return s.uploads, nil
}

func (s *accountSession) downloadQueue() *download.Queue {
	s.ensureQueues()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.downloads
}

// liveDownloads is the download queue for actions that reach the drive,
// which an account whose session ended cannot take.
func (s *accountSession) liveDownloads() (*download.Queue, error) {
	s.ensureQueues()
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch {
	case s.needsPassword:
		return nil, drive.ErrPasswordRequired
	case s.downloads == nil || s.client == nil:
		return nil, drive.ErrNoCredentials
	}
	return s.downloads, nil
}

func (s *accountSession) playLog() *playLog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playLogLocked()
}

// Hold mu through the first read so removal cannot delete the file mid-open.
func (s *accountSession) playLogLocked() *playLog {
	if s.plays == nil {
		return nil
	}
	return s.plays()
}

func (d *DriveService) lazyPlays(key string) func() *playLog {
	path, log := d.playsPath(key), d.log
	return sync.OnceValue(func() *playLog { return openPlayLog(path, log) })
}

// touch records that the account is on screen now.
func (s *accountSession) touch() {
	s.mu.Lock()
	s.rec.UsedAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.mu.Unlock()
}

func (s *accountSession) view(current bool) Account {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Account{
		ID:               s.key,
		Login:            s.rec.Login,
		Label:            s.rec.Label,
		Nickname:         s.rec.Nickname,
		Avatar:           s.rec.Avatar,
		Current:          current,
		NeedsPassword:    s.needsPassword,
		PKPID:            s.pkp.ID,
		PKPState:         s.pkpState,
		UsedAt:           s.rec.UsedAt,
		AIConsent:        s.rec.AIConsent,
		AIContentConsent: s.rec.AIContentConsent,
	}
}

/* ---------------- what the webview calls ---------------- */

// Accounts lists the accounts on this computer in the order they were added.
func (d *DriveService) Accounts() []Account {
	d.mu.RLock()
	list, current := slices.Clone(d.accounts), d.current
	d.mu.RUnlock()
	out := make([]Account, 0, len(list))
	for _, s := range list {
		account := s.view(s == current)
		rec := s.record()
		account.Roaming = rec.Roaming && !account.NeedsPassword && d.loginChoice(rec) == "on"
		if account.Roaming {
			account.RoamingEpoch = rec.RoamingEpoch
		}
		out = append(out, account)
	}
	return out
}

// SwitchAccount puts another account on screen. Nothing of the account
// leaving stops: its uploads and its index carry on in the background, and
// the player is the webview's to settle first.
func (d *DriveService) SwitchAccount(id string) (DriveStatus, error) {
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	d.mu.Lock()
	s := d.byKeyLocked(id)
	if s != nil {
		d.selectAccountLocked(s)
	}
	d.mu.Unlock()
	if s == nil {
		return d.Status(), errNoSuchAccount
	}
	return d.switchedAccount(s), nil
}

func (d *DriveService) selectAccountLocked(s *accountSession) {
	if d.current != s {
		d.stopWorkspaceOperationsLocked(context.Canceled)
	}
	d.current = s
}

// The selected account is published; signInCommitMu still serializes switches.
func (d *DriveService) switchedAccount(s *accountSession) DriveStatus {
	s.touch()
	if err := d.saveAccounts(); err != nil {
		d.log.Warn("drive: could not remember the account on screen", "error", err)
	}
	d.emitAccounts()
	return d.Status()
}

// RenameAccount sets an account's local note: 1–24 characters once trimmed. It
// lives on this computer only; the server's nickname is not touched.
func (d *DriveService) RenameAccount(id, label string) (Account, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return Account{}, errLabelRequired
	}
	if utf8.RuneCountInString(label) > maxLabelRunes {
		return Account{}, errLabelTooLong
	}
	s := d.byKey(id)
	if s == nil {
		return Account{}, errNoSuchAccount
	}
	s.mu.Lock()
	before := s.rec.Label
	s.rec.Label = label
	s.mu.Unlock()
	if err := d.saveAccounts(); err != nil {
		s.mu.Lock()
		s.rec.Label = before
		s.mu.Unlock()
		return Account{}, err
	}
	d.emitAccounts()
	return s.view(d.isCurrent(s)), nil
}

// RemoveAccount signs an account out of this computer and forgets it: its
// stored session, remembered password, upload and download records, play
// record and index. Its transfers stop and unfinished downloads are deleted;
// nothing is asked of the server, so cloud tasks keep running there and the
// drive, its files and its shares are untouched. Finished downloads stay.
// When it was on screen, the most recently used account that is still
// signed in takes its place, or failing that any other; with none left
// there is no account on screen. Keep a retryable record until local cleanup
// and the account-list write have both succeeded.
func (d *DriveService) RemoveAccount(id string) (DriveStatus, error) {
	s := d.byKey(id)
	if s == nil {
		return d.Status(), errNoSuchAccount
	}
	// Never wait for a slow shortcut destination under the global login lock.
	s.shortcutMu.Lock()
	defer s.shortcutMu.Unlock()
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	if d.byKey(id) != s {
		return d.Status(), errNoSuchAccount
	}
	settings := d.LocalSettings()
	if settings.settingsUnreadable {
		return d.Status(), errSettingsRead
	}
	if err := settings.roamingJournalError(); err != nil {
		return d.Status(), err
	}
	s.ensureQueues()
	// Resolve accepted sync writes while this account's queues and credentials
	// are still available. Removing a relation never deletes completed files.
	manager, err := d.syncManager()
	if err != nil {
		return d.Status(), err
	}
	if err := manager.RemoveAccount(context.Background(), id); err != nil {
		return d.Status(), err
	}
	if err := d.clearAccount(s); err != nil {
		manager.AccountAvailable(id)
		d.emitAccounts()
		return d.Status(), i18n.Errorf("无法清除该账号的登录信息，账号已保留：%w", err)
	}
	d.emitAccounts()
	return d.Status(), nil
}

func (d *DriveService) clearAccount(s *accountSession) error {
	s.mu.RLock()
	tokens, rec := s.tokens, s.rec
	s.mu.RUnlock()
	settings := d.LocalSettings()
	if settings.settingsUnreadable {
		return errSettingsRead
	}
	legacy := rec.Login != "" && settings.SignInAccount == rec.Login
	if legacy || rec.hasPasswordKey() {
		if err := d.deleteLoginPassword(rec.Login); err != nil {
			return err
		}
	}
	if tokens != nil {
		if err := tokens.Forget(); err != nil {
			return err
		}
	}

	s.idxMu.Lock()
	s.mu.Lock()
	uploads, downloads := s.uploads, s.downloads
	s.client, s.uploads, s.plays, s.password = nil, nil, nil, ""
	s.needsPassword = true
	s.rec.Remember, s.rec.AutoSignIn, s.rec.PasswordCleared = false, false, true
	s.stopPKPLocked()
	s.resetPersonalLocked()
	s.sessionEpoch.Add(1)
	s.mu.Unlock()
	d.closeIndexLocked(s)
	s.idxMu.Unlock()
	if uploads != nil {
		uploads.Forget()
	}
	if downloads != nil {
		if err := downloads.Purge(); err != nil {
			return err // retain the journal and partial paths for retry
		}
		s.mu.Lock()
		s.downloads = nil
		s.mu.Unlock()
	}

	s.pkpWG.Wait()
	d.forgetIdentity(s.key, rec.UserID)
	if err := d.updateSettings(func(ls *LocalSettings) {
		delete(ls.nativePending, s.key)
		if ls.SignInAccount == rec.Login {
			ls.SignInAccount = ""
		}
	}); err != nil {
		return err
	}

	// No concurrent metadata save may persist the temporary removal on failure.
	d.accountsMu.Lock()
	defer d.accountsMu.Unlock()
	d.mu.Lock()
	pos, current := slices.Index(d.accounts, s), d.current
	d.accounts = slices.Delete(d.accounts, pos, pos+1)
	if current == s {
		d.selectAccountLocked(d.fallbackLocked())
		if d.current != nil {
			d.current.touch()
		}
	}
	d.mu.Unlock()
	err := d.removeAccountFiles(s.key)
	if err == nil {
		err = d.saveAccountsLocked()
	}
	if err != nil {
		d.mu.Lock()
		d.accounts = slices.Insert(d.accounts, pos, s)
		d.selectAccountLocked(current)
		d.mu.Unlock()
	}
	return err
}

// fallbackLocked picks the account to show after the one on screen went:
// the most recently used that is signed in, else the most recently used.
// Caller holds d.mu.
func (d *DriveService) fallbackLocked() *accountSession {
	var best, bestReady *accountSession
	var bestAt, readyAt time.Time
	for _, s := range d.accounts {
		s.mu.RLock()
		stamp, ready := s.rec.UsedAt, !s.needsPassword
		s.mu.RUnlock()
		// An unreadable stamp is the zero time: used longest ago.
		at, _ := time.Parse(time.RFC3339Nano, stamp)
		if best == nil || at.After(bestAt) {
			best, bestAt = s, at
		}
		if ready && (bestReady == nil || at.After(readyAt)) {
			bestReady, readyAt = s, at
		}
	}
	if bestReady != nil {
		return bestReady
	}
	return best
}

// removeAccountFiles deletes what this computer kept of an account. The
// credentials lock file stays: it is never removed, so that processes
// sharing it agree on one file (drive.FileStore.Lock).
func (d *DriveService) removeAccountFiles(key string) error {
	if d.configErr != nil {
		return nil
	}
	err := d.removeMediaLibraryFile(key)
	if drive.ValidShareID(key) {
		err = errors.Join(err, os.RemoveAll(d.accountFile(key, "shortcuts-", "")))
	}
	paths := []string{
		d.credentialsPath(key),
		d.accountFile(key, "index-", ".sqlite"),
		d.accountFile(key, "index-", ".sqlite-wal"),
		d.accountFile(key, "index-", ".sqlite-shm"),
		d.accountFile(key, "plays-", ".json"),
		d.accountFile(key, "license-", ".json"),
		d.accountFile(key, "license-denials-", ".json"),
		d.accountFile(key, "license-denials-", ".json.tmp"),
		d.accountFile(key, "license-stage-", ".json"),
		d.accountFile(key, "license-stage-", ".json.tmp"),
		d.accountFile(key, "pkp-stage-", ".json"),
		d.accountFile(key, "pkp-stage-", ".json.tmp"),
		d.accountFile(key, "uploads-", ".json"),
		d.accountFile(key, "downloads-", ".json"),
		d.organizePath(key),
		d.conversationsPath(key),
		d.inboxPath(key),
	}
	for _, path := range paths {
		if e := os.Remove(path); e != nil && !errors.Is(e, os.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return errors.Join(err, os.RemoveAll(d.accountFile(key, "uploads-", ".resume")))
}

/* ---------------- lookups ---------------- */

// active is the session on screen.
func (d *DriveService) active() (*accountSession, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.current == nil {
		return nil, drive.ErrNoCredentials
	}
	return d.current, nil
}

// sessionFor is the session of account id; "" means the one on screen.
func (d *DriveService) sessionFor(id string) (*accountSession, error) {
	if id == "" {
		return d.active()
	}
	if s := d.byKey(id); s != nil {
		return s, nil
	}
	return nil, errNoSuchAccount
}

func (d *DriveService) byKey(key string) *accountSession {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.byKeyLocked(key)
}

func (d *DriveService) byKeyLocked(key string) *accountSession {
	for _, s := range d.accounts {
		if s.key == key {
			return s
		}
	}
	return nil
}

// byUserID finds the account a sign-in came back as; "" finds nothing.
func (d *DriveService) byUserID(userID string) *accountSession {
	if userID == "" {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, s := range d.accounts {
		if s.record().UserID == userID {
			return s
		}
	}
	return nil
}

func (d *DriveService) isCurrent(s *accountSession) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.current == s
}

func (d *DriveService) sessions() []*accountSession {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return slices.Clone(d.accounts)
}

// newKey names a new account's files after the device id it signs in
// with, unless another account already has that name.
func (d *DriveService) newKey(deviceID string) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	key := deviceID
	for n := 2; d.byKeyLocked(key) != nil; n++ {
		key = deviceID + "-" + strconv.Itoa(n)
	}
	return key
}

/* ---------------- files ---------------- */

func (d *DriveService) accountsPath() string {
	return filepath.Join(d.configDir, accountsFileName)
}

// accountFile is one of an account's files in the config dir.
func (d *DriveService) accountFile(key, prefix, ext string) string {
	return filepath.Join(d.configDir, prefix+key+ext)
}

// credentialsPath is where an account's token manager keeps its session.
func (d *DriveService) credentialsPath(key string) string {
	return d.accountFile(key, "credentials-", ".json")
}

// credentialsStore is that file as a token store; nil without a config dir,
// when sessions live in memory only.
func (d *DriveService) credentialsStore(key string) drive.Store {
	if d.configErr != nil {
		return nil
	}
	return drive.FileStore{Path: d.credentialsPath(key)}
}

// saveAccounts writes the account list and which one is on screen.
func (d *DriveService) saveAccounts() error {
	d.accountsMu.Lock()
	defer d.accountsMu.Unlock()
	return d.saveAccountsLocked()
}

func (d *DriveService) saveAccountsLocked() error {
	if d.configErr != nil {
		return nil
	}
	if err := d.writeAccounts(d.accountsSnapshot()); err != nil {
		return err
	}
	d.unsavedOptOuts = nil
	return nil
}

// Called under accountsMu. Consent changes persist the proposed snapshot
// before publishing it, so a failed write can never authorize a later login.
func (d *DriveService) accountsSnapshot() accountsFile {
	d.mu.RLock()
	defer d.mu.RUnlock()
	file := accountsFile{Version: accountsVersion, Accounts: make([]accountRecord, 0, len(d.accounts))}
	if d.current != nil {
		file.Current = d.current.key
	}
	for _, s := range d.accounts {
		file.Accounts = append(file.Accounts, s.record())
	}
	return file
}

// writeAccounts replaces the list while accountsMu is held.
func (d *DriveService) writeAccounts(file accountsFile) error {
	if d.accountsErr != nil {
		return d.accountsErr
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	return d.replaceAccounts(data)
}

func (d *DriveService) replaceAccounts(data []byte) error {
	if err := d.stageAccounts(data); err != nil {
		return err
	}
	return os.Rename(d.accountsPath()+".tmp", d.accountsPath())
}

// Called under accountsMu. Consent can still be cancelled while writing.
func (d *DriveService) stageAccounts(data []byte) error {
	if err := os.MkdirAll(d.configDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(d.accountsPath()+".tmp", data, 0o600)
}

func readAccounts(path string) (accountsFile, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return accountsFile{}, false, nil
	}
	if err != nil {
		return accountsFile{}, true, err
	}
	var file accountsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return accountsFile{}, true, err
	}
	if file.Version != accountsVersion || file.Accounts == nil {
		return accountsFile{}, true, errAccountsUnreadable
	}
	seen := make(map[string]bool, len(file.Accounts))
	for _, r := range file.Accounts {
		if !drive.ValidShareID(r.Key) || seen[r.Key] || (r.Remember && r.Login == "") {
			return accountsFile{}, true, errAccountsUnreadable
		}
		seen[r.Key] = true
	}
	return file, true, nil
}

// An unreadable list is not an empty one. Keep the only record of vault keys
// intact; restoring the file and restarting rebuilds the in-memory list.
var errAccountsUnreadable = i18n.New("无法读取本机账号，请恢复账号文件或检查权限后重启 PKP。")

// Never release the lock over a session an incomplete list did not name.
func (d *DriveService) checkClearedAccounts() error {
	entries, err := os.ReadDir(d.configDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errAccountsUnreadable
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == legacyCredentials || (strings.HasPrefix(name, "credentials-") && strings.HasSuffix(name, ".json")) {
			return errAccountsUnreadable
		}
	}
	return nil
}

// adoptLegacySession turns the single-account session file into the first
// account's. Nothing to adopt is an empty list.
func (d *DriveService) adoptLegacySession() (accountsFile, error) {
	file := accountsFile{Version: accountsVersion}
	legacy := filepath.Join(d.configDir, legacyCredentials)
	tok, err := drive.FileStore{Path: legacy}.Load()
	if err != nil || tok.Username == "" {
		return file, err
	}
	key := tok.DeviceID
	if key == "" {
		key = drive.DeviceIDFor(tok.Username)
	}
	if !drive.ValidShareID(key) {
		return file, errAccountsUnreadable
	}
	settings := d.LocalSettings()
	if settings.settingsUnreadable {
		return file, errSettingsRead
	}
	remember := !settings.NoRememberSignIn && settings.SignInAccount == tok.Username
	now := time.Now().UTC().Format(time.RFC3339)
	file.Current = key
	file.Accounts = []accountRecord{{
		Key: key, UserID: tok.UserID, Login: tok.Username, DeviceID: key,
		Remember: remember, AutoSignIn: remember && !settings.NoAutoSignIn,
		AddedAt: now, UsedAt: now,
	}}
	if err := os.Rename(legacy, d.credentialsPath(key)); err != nil {
		return file, err
	}
	if err := d.writeAccounts(file); err != nil {
		return file, errors.Join(err, os.Rename(d.credentialsPath(key), legacy))
	}
	if remember {
		if err := d.updateSettings(func(s *LocalSettings) { s.SignInAccount = "" }); err != nil {
			d.log.Warn("drive: could not save the sign-in choices", "error", err)
		}
	}
	return file, nil
}

/* ---------------- sessions ---------------- */

// restore brings every account back from its stored session without
// contacting the server: a cold start that is merely offline must still
// reach the UI. An account whose refresh token is gone needs its password,
// unless Auto Sign-In has one to sign in with on the first call.
func (d *DriveService) restore() error {
	if d.configErr != nil {
		return d.configErr
	}
	file, found, err := readAccounts(d.accountsPath())
	if err == nil && !found {
		// Earlier versions moved unreadable lists aside, leaving credentials behind.
		if _, e := os.Stat(d.accountsPath() + ".bad"); !errors.Is(e, os.ErrNotExist) {
			err = errAccountsUnreadable
		} else {
			file, err = d.adoptLegacySession()
		}
	}
	if err != nil {
		d.accountsErr = errAccountsUnreadable
		return err
	}
	if len(file.Accounts) == 0 {
		return drive.ErrNoCredentials
	}
	settings := d.LocalSettings()
	list := make([]*accountSession, 0, len(file.Accounts))
	for _, rec := range file.Accounts {
		if rec.DeviceID == "" {
			rec.DeviceID = drive.DeviceIDFor(rec.Login)
		}
		s := &accountSession{key: rec.Key, rec: rec, plays: d.lazyPlays(rec.Key)}
		d.resume(s)
		if client, tokens := s.client, s.tokens; client != nil {
			s.warmQueues = sync.OnceFunc(func() { d.attachQueues(s, tokens, client, &settings) })
			s.warmIndex = sync.OnceFunc(func() { d.replaceIndex(s, client) })
		} else {
			s.warmQueues = sync.OnceFunc(func() { d.parkQueues(s) })
		}
		list = append(list, s)
	}
	d.mu.Lock()
	// Account removal mutates the live slice; the worker owns its snapshot.
	d.accounts = slices.Clone(list)
	current := d.byKeyLocked(file.Current)
	if current == nil {
		current = d.fallbackLocked()
	}
	d.current = current
	d.mu.Unlock()

	// The first offline listing must never fall back to the network. Keep
	// all secondary indexes and recovery workers live even without a reader.
	current.index()
	d.restoring.Go(current.ensureQueues)
	if len(list) > 1 {
		d.restoring.Go(func() {
			for _, s := range list {
				if s != current {
					s.index()
					s.ensureQueues()
				}
			}
		})
	}
	return nil
}

// resume resolves identity and password requirements before publishing the
// account list. Journals and SQLite are independent of that decision.
func (d *DriveService) resume(s *accountSession) {
	rec := s.record()
	tokens := d.newTokenManager(s, rec.DeviceID, d.profile(), d.credentialsStore(s.key))
	stored, err := tokens.Current()
	// Credentials are authoritative if a reauthentication persisted before the
	// separate account-list write. Keep both its issuing device and client.
	if err == nil {
		profile := tokens.Profile()
		if stored.ClientID != "" && stored.ClientID != profile.ClientID {
			if stored.ClientID == drive.WebClientID {
				profile = drive.WebProfile()
			} else {
				err = drive.ErrPasswordRequired
			}
		}
		deviceID := rec.DeviceID
		if stored.DeviceID != "" {
			deviceID = stored.DeviceID
		}
		if deviceID != rec.DeviceID || profile.ClientID != tokens.Profile().ClientID {
			s.mu.Lock()
			s.rec.DeviceID = deviceID
			s.mu.Unlock()
			tokens = d.newTokenManager(s, deviceID, profile, d.credentialsStore(s.key))
		}
	}
	switch {
	case err != nil:
		d.log.Warn("drive: stored session unreadable", "account", s.key, "error", err)
	case stored.RefreshToken != "" || (rec.AutoSignIn && d.rememberedPassword(s) != ""):
		// Auto Sign-In without a refresh token signs in with the remembered
		// password on the first call, the token manager's last rung.
		if client, err := d.newSessionClient(tokens); err == nil {
			s.tokens, s.client = tokens, client
			return
		} else {
			d.log.Warn("drive: could not restore a session", "account", s.key, "error", err)
		}
	}
	s.tokens = tokens
	s.needsPassword = true
}

// newTokenManager builds the token manager of an account's session. The
// password rung asks the session: the password this process signed in
// with, or the remembered one when Auto Sign-In is on.
func (d *DriveService) newTokenManager(s *accountSession, deviceID string, profile drive.ClientProfile, store drive.Store) *drive.TokenManager {
	return drive.NewTokenManager(drive.TokenManagerConfig{
		AuthBaseURL: d.opts.AuthBaseURL,
		Profile:     profile,
		DeviceID:    deviceID,
		Store:       store,
		Password:    func() (string, error) { return d.passwordFor(s) },
	})
}

// buildSession brings an account's client up on tokens, with its upload and
// download queues, play record and index.
func (d *DriveService) buildSession(s *accountSession, tokens *drive.TokenManager) error {
	client, err := d.newSessionClient(tokens)
	if err != nil {
		return err
	}
	d.installSession(s, tokens, client)
	return nil
}

// Validate the client before a sign-in changes persistent or live state.
func (d *DriveService) newSessionClient(tokens *drive.TokenManager) (*drive.Client, error) {
	return drive.New(drive.Config{
		APIBaseURL:  d.opts.APIBaseURL,
		AuthBaseURL: d.opts.AuthBaseURL,
		Profile:     tokens.Profile(),
		DeviceID:    tokens.DeviceID(),
		Captcha:     tokens.Captcha(),
		Logger:      d.log,
	}, tokens)
}

// installSession has no fallible setup; callers hold no account-list lock here
// because queue shutdown may call back into the service.
func (d *DriveService) installSession(s *accountSession, tokens *drive.TokenManager, client *drive.Client) {
	s.ensureQueues()
	// Finish any old startup open before the new client's loops can call
	// index() themselves during a subsequent close.
	if s.warmIndex != nil {
		s.warmIndex()
	}

	// The old queues write their journals before the new ones read them:
	// they are the same files. Close waits on jobs that call back into the
	// service, so no lock is held.
	s.mu.Lock()
	oldUploads, oldDownloads := s.uploads, s.downloads
	s.uploads, s.downloads = nil, nil
	s.mu.Unlock()
	if oldUploads != nil {
		oldUploads.Close()
	}
	if oldDownloads != nil {
		oldDownloads.Close()
	}
	settings := d.LocalSettings()
	d.attachQueues(s, tokens, client, &settings)
	d.replaceIndex(s, client)
	if manager, err := d.syncManager(); err == nil {
		manager.AccountAvailable(s.key)
	}
}

func (d *DriveService) attachQueues(s *accountSession, tokens *drive.TokenManager, client *drive.Client, settings *LocalSettings) {
	uploads := upload.New(client, settings.ParallelUploads, func(t upload.Task) { d.publishUpload(s, t) })
	downloads := download.New(client, download.Options{
		Parallel:  settings.ParallelDownloads,
		Threads:   settings.DownloadThreads,
		UserAgent: tokens.Profile().UserAgent,
		OnChange:  func(t download.Task) { d.publishDownload(s, t) },
	})
	uploads.OnRemove, downloads.OnRemove = d.transferRemoved, d.transferRemoved
	if d.configErr == nil {
		uploads.Open(d.accountFile(s.key, "uploads-", ".json"), d.log)
		downloads.Open(d.accountFile(s.key, "downloads-", ".json"), d.log)
	}
	uploads.SetResumable(settings.ResumableUploads)

	s.mu.Lock()
	s.tokens = tokens
	s.client = client
	s.uploads = uploads
	s.downloads = downloads
	s.needsPassword = false
	if !d.shuttingDown() {
		uploads.RecoverCleanup()
	}
	if s.plays == nil {
		s.plays = d.lazyPlays(s.key)
	}
	s.mu.Unlock()
}

// parkQueues lists an account's transfer records while it cannot run them:
// its journals in closed queues, which restore and show what was waiting but
// start nothing. Signing back in replaces them with working ones.
func (d *DriveService) parkQueues(s *accountSession) {
	uploads := upload.New(parkedBackend{}, 1, nil)
	downloads := download.New(parkedBackend{}, download.Options{Parallel: 1, Threads: 1})
	downloads.OnRemove = d.transferRemoved
	if d.configErr == nil {
		uploads.Open(d.accountFile(s.key, "uploads-", ".json"), d.log)
		downloads.Open(d.accountFile(s.key, "downloads-", ".json"), d.log)
	}
	uploads.Close()
	downloads.Close()
	s.mu.Lock()
	if s.uploads == nil {
		s.uploads = uploads
	}
	if s.downloads == nil {
		s.downloads = downloads
	}
	s.mu.Unlock()
}

func (d *DriveService) playsPath(key string) string {
	if d.configErr != nil {
		return ""
	}
	return d.accountFile(key, "plays-", ".json")
}

// parkedBackend stands in for the client of an account that needs its
// password. Parked queues are closed and never call it; if they did, the
// answer would be the truth.
type parkedBackend struct{}

func (parkedBackend) CreateUpload(context.Context, drive.UploadParams) (*drive.UploadSlot, error) {
	return nil, drive.ErrPasswordRequired
}

func (parkedBackend) EnsureFolder(context.Context, string, string) (*drive.File, error) {
	return nil, drive.ErrPasswordRequired
}

func (parkedBackend) Trash(context.Context, []string) error {
	return drive.ErrPasswordRequired
}

func (parkedBackend) GetFile(context.Context, string, drive.GetFileParams) (*drive.File, error) {
	return nil, drive.ErrPasswordRequired
}

// noteProfile keeps the server's nickname and avatar with the account, for
// the switcher to show without asking the server for every account.
func (d *DriveService) noteProfile(s *accountSession, p *drive.Profile) bool {
	if p == nil {
		return false
	}
	s.mu.Lock()
	changed := s.rec.Nickname != p.Name || s.rec.Avatar != p.Picture
	s.rec.Nickname, s.rec.Avatar = p.Name, p.Picture
	s.mu.Unlock()
	if !changed {
		return false
	}
	if err := d.saveAccounts(); err != nil {
		d.log.Warn("drive: could not save the account list", "error", err)
	}
	return true
}

// profileTimeout bounds the profile read that follows a sign-in: the
// nickname is nice to have on the switcher at once, not worth a slow
// sign-in.
const profileTimeout = 5 * time.Second

// refreshProfile reads an account's profile and keeps its nickname and
// avatar. A failure only means the switcher shows the masked login.
func (d *DriveService) refreshProfile(s *accountSession) {
	client, err := s.api()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), profileTimeout)
	defer cancel()
	p, err := client.Me(ctx)
	if err != nil {
		d.log.Debug("drive: profile unavailable", "account", s.key, "error", d.classify(s, client, err))
		return
	}
	d.noteProfile(s, p)
}

func (d *DriveService) emitAccounts() {
	d.closeUnavailableViewers()
	if app := application.Get(); app != nil && !d.shuttingDown() {
		app.Event.Emit(EventAccounts)
	}
}

package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/netproxy"
)

var (
	errIdentityInvalid = errors.New("invalid PKP identity")
	errIdentityRefused = errors.New("PKP authentication refused")
	errIdentityService = errors.New("invalid PKP service response")
)

const identityRefresh = 7 * 24 * time.Hour

type pkpSession struct {
	ID        string `json:"id"`
	Token     string `json:"sessionToken"`
	ExpiresAt int64  `json:"expiresAt"`
}

// Only the system vault may persist this. Never put the credential in the
// account list, the file index or the webview.
type identityCache struct {
	Login                                identityLogin
	Session                              pkpSession
	Issuer, Folder, File, Modified, Hash string
	Checked                              int64
}

func (d *DriveService) identityKey(key, user string) string {
	h := sha256.Sum256([]byte(d.configDir + "\x00" + key + "\x00" + user))
	return "pkp-identity/" + hex.EncodeToString(h[:])
}

func (d *DriveService) forgetIdentity(key, user string) {
	if user != "" && d.vault != nil && d.vault.DeletePassword(d.identityKey(key, user)) != nil {
		d.log.Warn("PKP: could not remove the cached identity")
	}
}

func (op *cloudOp) cachedIdentity(base string) identityCache {
	var cache identityCache
	if op.d.vault == nil {
		return cache
	}
	raw, err := op.d.vault.Password(op.d.identityKey(op.s.key, op.user))
	if err != nil || json.Unmarshal([]byte(raw), &cache) != nil || cache.Issuer != base || cache.Folder == "" || cache.File == "" ||
		!validSecret(cache.Login.Credential) || cache.Login.ID != identityID(cache.Login.Credential) || cache.Checked > time.Now().Unix() {
		return identityCache{}
	}
	if !cache.Session.reusable(cache.Login.ID) {
		cache.Session = pkpSession{}
	}
	return cache
}

func (op *cloudOp) rememberIdentity(ctx context.Context, cache identityCache) {
	op.s.pkpVault.Lock()
	defer op.s.pkpVault.Unlock()
	if ctx.Err() != nil || op.d.vault == nil {
		return
	}
	data, err := json.Marshal(cache)
	if err != nil || op.d.vault.SetPassword(op.d.identityKey(op.s.key, op.user), string(data)) != nil {
		op.d.log.Debug("PKP: using an in-memory session only")
	}
}

// Reuse the drive's existing sync. Its index is an invalidation hint only:
// never create a credential based on a missing or stale index entry.
func (c *identityCache) changed(s *accountSession) bool {
	idx := s.index()
	if idx == nil {
		return false
	}
	p := idx.syncer.Progress()
	if !p.Ready || p.Phase != "idle" || p.Error != "" {
		return false
	}
	if synced, err := time.Parse(time.RFC3339, p.SyncedAt); err == nil && synced.Unix() < c.Checked {
		return false
	}
	unique, err := idx.store.UniqueLiveFolder("", ".pkp", c.Folder)
	if err != nil {
		return false
	}
	if !unique {
		return true
	}
	file, found, err := idx.store.Get(c.File)
	return err == nil && (!found || file.Trashed || file.ParentID != c.Folder || file.Name != identityFile || file.Kind != drive.KindFile ||
		(c.Modified != "" && file.ModifiedTime != c.Modified) || (c.Hash != "" && file.Hash != c.Hash))
}

func (s *accountSession) stopPKPLocked() {
	if s.licenseCancel != nil {
		s.licenseCancel()
		s.licenseCancel = nil
	}
	s.stopIdentityLocked()
}

func (s *accountSession) stopIdentityLocked() {
	if s.pkpCancel != nil {
		s.pkpCancel()
	}
	s.pkpCancel, s.pkpSync = nil, nil
	s.pkp, s.pkpState = pkpSession{}, ""
}

func pkpEndpoint(raw, path string) string {
	if raw == "" {
		return ""
	}
	base, err := url.Parse(raw)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" ||
		(base.Scheme != "https" && !(base.Scheme == "http" && (base.Hostname() == "localhost" || base.Hostname() == "127.0.0.1" || base.Hostname() == "::1"))) {
		return ""
	}
	return base.JoinPath(path).String()
}

// On sign-in and startup, recover configured licenses even without PKP consent.
// Enabling PKP later starts just the identity loop, not a second license check.
func (d *DriveService) startPKP(s *accountSession, recoverLicense bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.shuttingDown() || s.client == nil || s.needsPassword || s.pkpCancel != nil {
		return
	}
	license := recoverLicense && d.licenseConfigured() && s.licenseCancel == nil
	var base string
	if d.opts.IdentityAPIURL != "" && d.loginChoice(s.rec) == "on" {
		base = d.identityAPI
		if base == "" {
			s.pkpState = "config"
		}
	}
	if base != "" {
		d.startIdentityLocked(s, license)
	} else if license {
		d.startLicenseLocked(s, 0)
	}
}

func identityStopped(state string) bool {
	return state == "conflict" || state == "invalid"
}

// RecheckPKPIdentity retries a stopped login without granting consent or
// switching accounts. The account event reports both pending and completion.
func (d *DriveService) RecheckPKPIdentity(ctx context.Context, account string) error {
	if account == "" || d.menu != nil && !d.menu.mainCaller(ctx) {
		return errLicenseIdentity
	}
	s := d.byKey(account)
	if s == nil {
		return errNoSuchAccount
	}
	s.mu.Lock()
	if d.appLock != nil && d.appLock.Locked() {
		s.mu.Unlock()
		return errAppLocked
	}
	if ctx.Err() != nil || d.shuttingDown() || s.client == nil || s.needsPassword || d.identityAPI == "" ||
		d.loginChoice(s.rec) != "on" || !identityStopped(s.pkpState) || s.pkpCancel != nil {
		s.mu.Unlock()
		return errLicenseIdentity
	}
	d.startIdentityLocked(s, false)
	s.mu.Unlock()
	d.emitAccounts()
	return nil
}

func (d *DriveService) startIdentityLocked(s *accountSession, license bool) {
	fresh := identityStopped(s.pkpState)
	if fresh {
		s.cloudRoot = nil // Recheck the entire root, even if a cached ID still exists.
	}
	ctx, cancel := context.WithCancel(context.Background())
	wake := make(chan struct{}, 1)
	s.pkpCancel, s.pkpSync, s.pkpState = cancel, wake, "pending"
	op := cloudOp{d: d, s: s, client: s.client, user: s.rec.UserID, generation: s.cloudGeneration}
	s.pkpWG.Go(func() {
		defer cancel()
		s.pkpRun.Lock()
		defer s.pkpRun.Unlock()
		var cache identityCache
		if !fresh && ctx.Err() == nil {
			cache = op.cachedIdentity(d.identityAPI)
		}
		op.identityLoop(ctx, cache, wake, license)
	})
}

func (d *DriveService) initialPKPDelay() time.Duration {
	if d.pkpRetryDelay > 0 {
		return d.pkpRetryDelay
	}
	return time.Minute
}

func retryLicenseError(err error) bool {
	return err != nil && !licenseSessionError(err) && (cloudRequestFailed(err) || drive.IsQuotaExceeded(err) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errLicenseRateLimited) ||
		errors.Is(err, errCloudUnconfirmed) || errors.Is(err, errLicenseUnconfirmed))
}

// License recovery outlives identity opt-out but not the PikPak session.
func (d *DriveService) startLicenseLocked(s *accountSession, delay time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	s.licenseCancel = cancel
	s.pkpWG.Go(func() {
		defer func() {
			s.mu.Lock()
			if ctx.Err() == nil { // A replaced worker was already cancelled under mu.
				s.licenseCancel = nil
			}
			s.mu.Unlock()
			cancel()
		}()
		for ctx.Err() == nil {
			if delay > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
			st, err := d.CheckLicense(ctx, s.key)
			if !st.retry && !retryLicenseError(err) {
				return
			}
			delay = min(max(d.initialPKPDelay(), 2*delay), 30*time.Minute)
		}
	})
}

func validSecret(text string) bool {
	if len(text) != 64 {
		return false
	}
	var raw [32]byte
	_, err := hex.Decode(raw[:], []byte(text))
	return err == nil
}

func identityServiceError(status int, err error) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return errIdentityRefused
	case status == 0 && err != nil, status == http.StatusTooManyRequests, status >= 500:
		return err
	default:
		return errIdentityService
	}
}

func (session pkpSession) reusable(id string) bool {
	remaining := time.Until(time.Unix(session.ExpiresAt, 0))
	return session.ID == id && validSecret(session.Token) && remaining > time.Minute && remaining <= 25*time.Hour
}

func (op *cloudOp) exchange(ctx context.Context, base string, login identityLogin) (pkpSession, error) {
	var session pkpSession
	status, _, err := postPKPJSON(ctx, netproxy.Client(), base+"/login", login, &session)
	if err != nil || !session.reusable(login.ID) {
		return pkpSession{}, identityServiceError(status, err)
	}
	return session, op.live(ctx)
}

func (op *cloudOp) publish(ctx context.Context, session pkpSession, state string) {
	s := op.s
	s.mu.Lock()
	if ctx.Err() != nil || s.client != op.client || s.cloudGeneration != op.generation || op.d.shuttingDown() {
		s.mu.Unlock()
		return
	}
	changed := s.pkpState != state || s.pkp.ID != session.ID
	s.pkp, s.pkpState = session, state
	if identityStopped(state) {
		// Publish the terminal state and release its handles atomically.
		s.pkpCancel, s.pkpSync = nil, nil
	}
	s.mu.Unlock()
	if changed {
		op.d.emitAccounts()
	}
}

func (op *cloudOp) identityLoop(ctx context.Context, cache identityCache, wake <-chan struct{}, license bool) {
	s, d := op.s, op.d
	base := d.identityAPI
	// While both files need a listing, retry together. Once identity is
	// cached, stopped or opted out, continue only the outstanding check.
	var licenseDelay time.Duration
	handoff := func() {
		if !license {
			return
		}
		s.mu.Lock()
		if !d.shuttingDown() && s.client == op.client && s.cloudGeneration == op.generation && s.licenseCancel == nil {
			d.startLicenseLocked(s, licenseDelay)
		}
		s.mu.Unlock()
		license = false
	}
	defer handoff()
	defer func() {
		s.mu.RLock()
		expired := s.needsPassword
		s.mu.RUnlock()
		if expired {
			d.forgetIdentity(s.key, op.user)
		}
	}()
	backoff := d.initialPKPDelay()
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, driveTimeout)
		err := op.live(attempt)
		if err == nil && cache.File != "" && (time.Since(time.Unix(cache.Checked, 0)) >= identityRefresh || cache.changed(s)) {
			d.forgetIdentity(s.key, op.user)
			cache = identityCache{}
			op.publish(ctx, pkpSession{}, "pending")
		}
		var dirty bool
		if err == nil && cache.File == "" {
			cache, err = op.roam(attempt, base, &license)
			if license && ctx.Err() == nil {
				licenseDelay = backoff
			}
			if err == nil {
				cache.Issuer, dirty = base, true
			}
		}
		if cache.File != "" {
			handoff()
		}
		if err == nil && !cache.Session.reusable(cache.Login.ID) {
			if err = op.live(attempt); err == nil {
				var session pkpSession
				session, err = op.exchange(attempt, base, cache.Login)
				if err == nil {
					cache.Session, dirty = session, true
				}
			}
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		if sessionEnded(err) {
			d.classify(s, op.client, err)
			return
		}
		state, delay := "offline", backoff
		backoff = min(2*backoff, 30*time.Minute)
		switch {
		case err == nil:
			state, backoff = "ready", d.initialPKPDelay()
			delay = min(time.Until(time.Unix(cache.Session.ExpiresAt, 0))-time.Minute, time.Until(time.Unix(cache.Checked, 0).Add(identityRefresh)))
		case errors.Is(err, errIdentityInvalid), errors.Is(err, errCloudInvalid), errors.Is(err, errCloudConflict):
			d.forgetIdentity(s.key, op.user)
			state = "invalid"
			if errors.Is(err, errCloudConflict) {
				state = "conflict"
			}
			op.publish(ctx, pkpSession{}, state)
			return
		case cloudRequestFailed(err), errors.Is(err, errLicenseRateLimited):
			state = "drive"
		case errors.Is(err, errIdentityRefused):
			state = "refused"
			d.forgetIdentity(s.key, op.user)
			cache = identityCache{}
		case errors.Is(err, errIdentityService):
			state = "service"
		case !errors.Is(err, errLicenseIdentity) && time.Now().Unix() < cache.Session.ExpiresAt:
			state = "ready"
			delay = min(delay, time.Until(time.Unix(cache.Session.ExpiresAt, 0)))
		}
		if dirty && cache.File != "" {
			op.rememberIdentity(ctx, cache)
		}
		session := cache.Session
		if state != "ready" {
			session = pkpSession{}
		}
		op.publish(ctx, session, state)
		timer := time.NewTimer(delay)
	wait:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				break wait
			case <-wake:
				if cache.File != "" && cache.changed(s) {
					timer.Stop()
					break wait
				}
			}
		}
	}
}

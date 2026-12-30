package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
)

const EventSignInClosed = "drive:signin-closed"
const EventPasswordCommitting = "drive:password-committing"

// QRSignInRequest adds an account, or restores exactly Account when it is set.
type QRSignInRequest struct {
	Seq         uint64 `json:"seq"`
	Epoch       uint64 `json:"epoch"`
	Provider    string `json:"provider,omitempty"`
	Account     string `json:"account"`
	Label       string `json:"label"`
	KeepCurrent bool   `json:"keepCurrent,omitempty"`
}

// QRSignInState exposes presentation data, never device codes or credentials.
type QRSignInState struct {
	ID        string `json:"id"`
	URL       string `json:"url,omitempty"`
	ExpiresAt string `json:"expiresAt"`
	Interval  int    `json:"interval"`
	State     string `json:"state"`
	Message   string `json:"message"`
}

type qrSignInSession struct {
	mu          sync.Mutex
	ctx         context.Context
	trial       *drive.TokenManager
	target      *accountSession
	keepCurrent bool
	label       string
	code        string
	browserURL  string
	authorized  drive.Token
	deadline    time.Time
	nextPoll    time.Time
	scanned     bool
	state       QRSignInState
}

func randomLocalID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

// BeginQRSignIn starts an anonymous grant for the web QR client. The same
// client and stable device identity are retained for token refresh.
func (d *DriveService) BeginQRSignIn(req QRSignInRequest) (QRSignInState, error) {
	if d.configErr != nil {
		return QRSignInState{}, d.configErr
	}
	switch req.Provider {
	case "", "Google", "Apple", "Facebook":
	default:
		return QRSignInState{State: "error"}, nil
	}
	label := strings.TrimSpace(req.Label)
	if utf8.RuneCountInString(label) > maxLabelRunes {
		return QRSignInState{State: "error", Message: errLabelTooLong.Error()}, nil
	}
	var target *accountSession
	if req.Account != "" {
		target = d.byKey(req.Account)
		if target == nil {
			return QRSignInState{}, errNoSuchAccount
		}
	}
	deviceID := randomLocalID()
	if target != nil && target.record().DeviceID != "" {
		deviceID = target.record().DeviceID
	}
	ctx, cancel := context.WithCancel(context.Background())
	q := &qrSignInSession{
		ctx: ctx, target: target, label: label, keepCurrent: req.KeepCurrent,
		trial: drive.NewTokenManager(drive.TokenManagerConfig{AuthBaseURL: d.opts.AuthBaseURL, Profile: drive.WebProfile(), DeviceID: deviceID}),
		state: QRSignInState{ID: randomLocalID(), State: "waiting"},
	}
	a := &signInAttempt{seq: req.Seq, cancel: cancel, qr: q}
	q.mu.Lock()
	defer q.mu.Unlock()
	if !d.registerSignIn(req.Epoch, a) {
		cancel()
		return QRSignInState{ID: q.state.ID, State: "cancelled"}, nil
	}
	// Publication to Poll happens only after the creation request is finished.
	creation, stop := context.WithTimeout(ctx, signInTimeout)
	code, err := q.trial.BeginDeviceAuthorization(creation)
	stop()
	if d.signInCancelled(a) {
		return QRSignInState{ID: q.state.ID, State: "cancelled"}, nil
	}
	if err != nil {
		kind, message := signInFailure(err)
		if kind == "network" {
			return d.endQRSignIn(a, "network", message), nil
		}
		return d.endQRSignIn(a, "error", message), nil
	}
	q.code, q.deadline = code.DeviceCode, code.ExpiresAt
	q.nextPoll = time.Now().Add(code.Interval)
	q.state.ExpiresAt = code.ExpiresAt.UTC().Format(time.RFC3339Nano)
	q.state.Interval = max(1, int((code.Interval+time.Second-1)/time.Second))
	initial := q.state
	if req.Provider == "" {
		initial.URL = code.URL
	} else {
		// PikPak reads origin via URLSearchParams, then decodeURIComponent.
		origin := strings.ReplaceAll(url.QueryEscape(code.URL), "+", "%20")
		q.browserURL = "https://mypikpak.com/auth?type=" + strings.ToLower(req.Provider) + "&init=1&origin=" + url.QueryEscape(origin)
	}
	return initial, nil
}

func (d *DriveService) qrAttempt(id string) *signInAttempt {
	d.signInMu.Lock()
	defer d.signInMu.Unlock()
	if a := d.signIn; a != nil && a.qr != nil && a.qr.state.ID == id {
		return a
	}
	return nil
}

// OpenQRSignIn only opens the validated page issued for this active grant.
// It returns "opened", "failed" or "unknown" when dispatch was not confirmed.
func (d *DriveService) OpenQRSignIn(id string) string {
	a := d.qrAttempt(id)
	if a == nil {
		return "failed"
	}
	q := a.qr
	q.mu.Lock()
	page, deadline := q.browserURL, q.deadline
	q.mu.Unlock()
	if page == "" || !time.Now().Before(deadline) || q.ctx.Err() != nil {
		return "failed"
	}
	ctx, cancel := context.WithDeadline(q.ctx, deadline)
	defer cancel()
	return signInLaunchResult(openSignInPage(ctx, page))
}

// PollQRSignIn can authorize a grant, but only the still-visible form can
// request its commit. A late poll therefore cannot switch accounts.
func (d *DriveService) PollQRSignIn(id string) (QRSignInState, error) {
	a := d.qrAttempt(id)
	if a == nil {
		return QRSignInState{ID: id, State: "cancelled"}, nil
	}
	q := a.qr
	q.mu.Lock()
	defer q.mu.Unlock()
	if d.signInCancelled(a) {
		return QRSignInState{ID: id, State: "cancelled"}, nil
	}
	if q.state.State == "authorized" {
		return q.state, nil
	}
	if !time.Now().Before(q.deadline) {
		return d.endQRSignIn(a, "expired", ""), nil
	}
	if time.Now().Before(q.nextPoll) {
		return q.state, nil
	}
	pollCtx, stop := context.WithDeadline(q.ctx, q.deadline)
	result, err := q.trial.PollDeviceAuthorization(pollCtx, q.code)
	stop()
	if d.signInCancelled(a) {
		return QRSignInState{ID: id, State: "cancelled"}, nil
	}
	if !time.Now().Before(q.deadline) {
		return d.endQRSignIn(a, "expired", ""), nil
	}
	q.nextPoll = time.Now().Add(time.Duration(q.state.Interval) * time.Second)
	if err != nil {
		kind, message := signInFailure(err)
		if kind == "network" || kind == "busy" {
			var apiErr *drive.APIError
			if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
				q.state.Interval = max(q.state.Interval, int((apiErr.RetryAfter+time.Second-1)/time.Second))
				q.nextPoll = time.Now().Add(time.Duration(q.state.Interval) * time.Second)
			}
			q.state.State, q.state.Message = "network", message
			return q.state, nil
		}
		return d.endQRSignIn(a, "error", message), nil
	}
	q.state.Message = ""
	switch result.State {
	case "waiting", "scanned", "slow_down":
		q.scanned = q.scanned || result.State == "scanned"
		q.state.State = "waiting"
		if q.scanned {
			q.state.State = "scanned"
		}
		if result.State == "slow_down" {
			q.state.Interval += 5
			q.nextPoll = time.Now().Add(time.Duration(q.state.Interval) * time.Second)
		}
	case "expired", "denied":
		return d.endQRSignIn(a, result.State, ""), nil
	case "complete":
		d.approveQRSignIn(a, result.Token)
	default:
		return d.endQRSignIn(a, "error", i18n.T("登录没有成功，请稍后再试")), nil
	}
	return q.state, nil
}

func (d *DriveService) approveQRSignIn(a *signInAttempt, token drive.Token) {
	q := a.qr
	q.code, q.browserURL, q.state.State, q.authorized = "", "", "authorized", token
	q.deadline = time.Now().Add(signInTimeout)
	cleanup := time.AfterFunc(signInTimeout, func() { d.cancelAttempt(a) })
	context.AfterFunc(q.ctx, func() { cleanup.Stop() })
}

// FinishQRSignIn consumes an approved grant once. claimSignIn arbitrates
// cancellation vs persistence; after the claim the caller awaits this receipt.
func (d *DriveService) FinishQRSignIn(id string) SignInResult {
	a := d.qrAttempt(id)
	if a == nil {
		return failed("cancelled", "")
	}
	q := a.qr
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.State != "authorized" || d.signInCancelled(a) {
		return failed("cancelled", "")
	}
	defer d.cancelAttempt(a) // a refused account was never claimed
	return d.finishSignIn(q.trial, q.authorized, "", "", q.label, q.target, a, nil, q.keepCurrent)
}

func (d *DriveService) endQRSignIn(a *signInAttempt, state, message string) QRSignInState {
	d.cancelAttempt(a)
	return QRSignInState{ID: a.qr.state.ID, State: state, Message: message}
}

// commitSignIn holds signInCommitMu through preparation and publication.
// Write the proposed account list before credentials; a failed credential write
// restores only that list, never a stale token snapshot over a concurrent refresh.
func (d *DriveService) commitSignIn(existing *accountSession, trial *drive.TokenManager, tok drive.Token, login, password, label string, keepCurrent bool, options *SignInOptions) (*accountSession, error) {
	s := existing
	if s == nil {
		key := d.newKey(trial.DeviceID())
		s = &accountSession{key: key, rec: accountRecord{Key: key, AddedAt: time.Now().UTC().Format(time.RFC3339Nano)}}
	}
	s.mu.RLock()
	liveTokens, live := s.tokens, s.client != nil
	s.mu.RUnlock()
	reuse := live && liveTokens != nil && liveTokens.DeviceID() == trial.DeviceID() && liveTokens.Profile().ClientID == trial.Profile().ClientID
	var client *drive.Client
	var err error
	if !reuse {
		client, err = d.newSessionClient(trial)
		if err != nil {
			return nil, err
		}
	}

	err = func() error {
		d.accountsMu.Lock()
		defer d.accountsMu.Unlock()
		before, readErr := os.ReadFile(d.accountsPath())
		missing := errors.Is(readErr, os.ErrNotExist)
		if readErr != nil && !missing {
			return readErr
		}
		proposed := s.record()
		if options != nil {
			proposed.Remember, proposed.AutoSignIn, proposed.PasswordCleared = false, false, !options.Remember
		}
		proposed.Login, proposed.UserID, proposed.DeviceID = login, tok.UserID, trial.DeviceID()
		proposed.UsedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if label != "" {
			proposed.Label = label
		}
		d.mu.RLock()
		file := accountsFile{Version: accountsVersion, Current: s.key, Accounts: make([]accountRecord, 0, len(d.accounts)+1)}
		if keepCurrent && d.current != nil {
			file.Current = d.current.key
		}
		for _, account := range d.accounts {
			if account == s {
				file.Accounts = append(file.Accounts, proposed)
			} else {
				file.Accounts = append(file.Accounts, account.record())
			}
		}
		d.mu.RUnlock()
		if existing == nil {
			file.Accounts = append(file.Accounts, proposed)
		}
		if err := d.writeAccounts(file); err != nil {
			return err
		}
		var credentialErr error
		if reuse {
			if liveTokens != trial {
				credentialErr = liveTokens.Seed(tok)
			}
		} else {
			credentialErr = trial.Persist(d.credentialsStore(s.key), func() (string, error) { return d.passwordFor(s) })
		}
		if credentialErr != nil {
			var restoreErr error
			if missing {
				restoreErr = os.Remove(d.accountsPath())
			} else {
				restoreErr = d.replaceAccounts(before)
			}
			if restoreErr != nil {
				return errors.Join(credentialErr, fmt.Errorf("restore account list after failed sign-in: %w", restoreErr))
			}
			return credentialErr
		}
		d.unsavedOptOuts = nil // the proposed snapshot can no longer be rolled back
		// Publish only sign-in-owned fields; profile/consent edits can occur
		// while persistence runs and will save again after accountsMu is released.
		d.mu.Lock()
		s.mu.Lock()
		s.rec.Login, s.rec.UserID, s.rec.DeviceID, s.rec.UsedAt = proposed.Login, proposed.UserID, proposed.DeviceID, proposed.UsedAt
		s.rec.Remember, s.rec.AutoSignIn, s.rec.PasswordCleared = proposed.Remember, proposed.AutoSignIn, proposed.PasswordCleared
		if label != "" {
			s.rec.Label = label
		}
		s.password = password
		s.mu.Unlock()
		if existing == nil {
			d.accounts = append(d.accounts, s)
		}
		if !keepCurrent {
			d.selectAccountLocked(s)
		}
		d.mu.Unlock()
		return nil
	}()
	if err != nil {
		return nil, err
	}
	if !reuse {
		d.installSession(s, trial, client)
	}
	return s, nil
}

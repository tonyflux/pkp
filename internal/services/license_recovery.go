package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"
)

// All license operations, including the shared identity walk, hold licenseMu.
// A missing file is normal; an unreadable one is not permission to go offline.
func (op *cloudOp) loadLicenseDenials() error {
	if op.s.licenseDenials != nil {
		if op.s.licenseDenialsDirty {
			op.flushLicenseDenials()
		}
		return nil
	}
	if op.d.configErr != nil {
		return errLicenseSave
	}
	data, err := os.ReadFile(op.d.accountFile(op.s.key, "license-denials-", ".json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errLicenseSave
	}
	denials := make(map[string]licenseDenial)
	if err == nil && (json.Unmarshal(data, &denials) != nil || denials == nil) {
		return errLicenseSave
	}
	op.s.licenseDenials = denials
	return nil
}

// Signed fields cannot contain newlines. Do not keep a rejected token on disk.
func licenseDenialKeys(doc *LicenseDocument) (string, string) {
	scope := doc.PikPakUserID + "\n" + doc.LicenseID
	id := sha256.Sum256([]byte(scope))
	token := sha256.Sum256([]byte(scope + "\n" + doc.RoamToken))
	return hex.EncodeToString(id[:]), hex.EncodeToString(token[:])
}

func (op *cloudOp) deniedLicense(doc *LicenseDocument) licenseDenial {
	denials := op.s.licenseDenials
	if len(denials) == 0 {
		return ""
	}
	id, token := licenseDenialKeys(doc)
	if denial := denials[id]; denial != "" {
		return denial
	}
	return denials[token]
}

// Only online confirmation (including activation) clears a rejection. Other
// rotated tokens stay blocked, even when a replacement has been confirmed.
func (op *cloudOp) recordLicenseDecision(doc *LicenseDocument, denial licenseDenial) {
	denials := op.s.licenseDenials
	if denial == "" && len(denials) == 0 {
		return
	}
	id, token := licenseDenialKeys(doc)
	if denial == "" {
		if denials[id] == "" && denials[token] == "" {
			return
		}
		delete(denials, id)
		delete(denials, token)
	} else {
		if denial == "invalid_token" {
			id = token
		}
		if denials[id] == denial {
			return
		}
		denials[id] = denial
	}
	op.s.licenseDenialsDirty = true
	op.flushLicenseDenials()
}

func (op *cloudOp) flushLicenseDenials() {
	s := op.s
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.client != op.client || s.cloudGeneration != op.generation {
		return
	}
	path := op.d.accountFile(s.key, "license-denials-", ".json")
	var err error
	if len(s.licenseDenials) == 0 {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	} else {
		err = writeLicenseJSONFile(path, s.licenseDenials)
	}
	s.licenseDenialsDirty = err != nil
	if err != nil {
		// Keep the in-memory decision even on a read-only disk.
		op.d.log.Warn("license: failed to persist verification decision")
	}
}

func (op *cloudOp) recoverLicense(ctx context.Context, cloud *LicenseDocument) (LicenseStatus, error) {
	d, key := op.d, op.s.key
	local, readErr := d.readLocalLicense(key)
	if cloud != nil || local != nil || op.s.licenseDenialsDirty {
		if err := op.loadLicenseDenials(); err != nil {
			return LicenseStatus{}, err
		}
	}
	if cloud == nil && local == nil {
		if readErr != nil {
			return LicenseStatus{}, readErr
		}
		return LicenseStatus{AccountID: key, UserID: op.user}, nil
	}

	// Activation can rotate the token without changing issuedAt. Prefer local
	// unless Drive has a strictly newer issue of the same license.
	first, second := cloud, local
	same := local != nil && cloud != nil && local.Signature == cloud.Signature &&
		local.LicenseID == cloud.LicenseID && local.RoamToken == cloud.RoamToken && local.Version == cloud.Version &&
		local.PikPakUserID == cloud.PikPakUserID && local.Tier == cloud.Tier && local.IssuedAt == cloud.IssuedAt &&
		local.ExpiresAt == cloud.ExpiresAt && slices.Equal(local.Features, cloud.Features)
	if cloud == nil || same {
		first, second = local, nil
	} else if local != nil {
		localTime, _ := time.Parse(time.RFC3339Nano, local.IssuedAt)
		cloudTime, _ := time.Parse(time.RFC3339Nano, cloud.IssuedAt)
		if local.LicenseID != cloud.LicenseID || !cloudTime.After(localTime) {
			first, second = local, cloud
		}
	}

	// Prefer an independent license or replacement token to a known rejection.
	// A transient failure must not trigger a second verification request.
	if second != nil && op.deniedLicense(first) != "" && op.deniedLicense(second) == "" {
		first, second = second, first
	}
	valid := func(doc *LicenseDocument) bool {
		return verifyLicenseDocument(*doc, op.user, d.licenseKey, d.licenseClock()) == nil
	}
	verify := func(doc *LicenseDocument) (LicenseStatus, error) {
		if doc == cloud {
			return d.verifyLicenseOnline(ctx, op, *doc, key, "cloud", true)
		}
		return d.verifyLicenseOnline(ctx, op, *doc, key, "local", same)
	}
	st, err := verify(first)
	if err != nil {
		if second == nil {
			return LicenseStatus{}, err
		}
		// A rotated token is copy-specific. Never bypass a license-wide
		// denial with an offline verification of a different signed copy.
		denial, denied := err.(licenseDenial)
		sameID := first.LicenseID == second.LicenseID
		rotated := denial == "invalid_token" && sameID && first.RoamToken != second.RoamToken && op.deniedLicense(second) == ""
		if !rotated && err != errLicenseInvalid && err != errLicenseOwner && err != errLicenseExpired {
			if denied && first == cloud && sameID && denial.invalidatesCache() && op.deniedLicense(local) != "" {
				if liveErr := op.live(ctx); liveErr != nil {
					return LicenseStatus{}, liveErr
				}
				if err := op.cacheLicense(nil); err != nil {
					return LicenseStatus{}, err
				}
			}
			return LicenseStatus{}, err
		}
		fallback, fallbackErr := verify(second)
		if fallbackErr != nil {
			return LicenseStatus{}, fallbackErr
		}
		if rotated && fallback.VerifiedMode != "online" {
			return LicenseStatus{}, err
		}
		st = fallback
	}
	if st.Source == "local" {
		switch {
		case same:
			st.Source = "cloud"
		case err != nil:
			st.CloudError = licenseError(err).Error()
		case cloud != nil:
			st.CloudError = errLicenseConflict.Error()
		}
		return st, nil
	}

	if readErr != nil && !errors.Is(readErr, errLicenseInvalid) {
		st.LocalSaveFailed = true
		return st, nil
	}
	if local != nil && (st.VerifiedMode != "online" || local.LicenseID != cloud.LicenseID) && valid(local) {
		return st, nil
	}
	if err := op.live(ctx); err != nil {
		return LicenseStatus{}, err
	}
	if err := op.cacheLicense(cloud); err != nil {
		if err == errLicenseIdentity {
			return LicenseStatus{}, err
		}
		st.LocalSaveFailed = true
		d.log.Warn("license: failed to update local cache")
	}
	return st, nil
}

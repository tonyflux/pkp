package services

import (
	"context"
	"errors"
	"slices"
	"time"
)

func (op *cloudOp) recoverLicense(ctx context.Context, cloud *LicenseDocument) (LicenseStatus, error) {
	d, key := op.d, op.s.key
	local, readErr := d.readLocalLicense(key)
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
		rotated := errors.Is(err, errLicenseInvalid) && first.RoamToken != second.RoamToken
		if first.LicenseID == second.LicenseID && !rotated && valid(first) {
			if first == cloud && (errors.Is(err, errLicenseRevoked) || errors.Is(err, errLicenseOwner) || errors.Is(err, errLicenseExpired)) {
				if liveErr := op.live(ctx); liveErr != nil {
					return LicenseStatus{}, liveErr
				}
				d.removeLocalLicense(key)
			}
			return LicenseStatus{}, err
		}
		fallback, fallbackErr := verify(second)
		if fallbackErr != nil {
			if first == cloud {
				return LicenseStatus{}, err
			}
			return LicenseStatus{}, fallbackErr
		}
		st = fallback
	}
	if st.Source == "local" {
		switch {
		case same:
			st.Source = "cloud"
		case err != nil:
			st.CloudError = err.Error()
		case cloud != nil:
			st.CloudError = errLicenseConflict.Error()
		}
		return st, nil
	}

	if readErr != nil && !errors.Is(readErr, errLicenseInvalid) {
		return st, nil
	}
	if local != nil && (st.VerifiedMode != "online" || local.LicenseID != cloud.LicenseID) && valid(local) {
		return st, nil
	}
	if err := op.live(ctx); err != nil {
		return LicenseStatus{}, err
	}
	if err := d.writeLocalLicense(key, *cloud); err != nil {
		d.log.Warn("license: failed to update local cache", "error", err)
	}
	return st, nil
}

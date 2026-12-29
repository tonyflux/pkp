package services

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/netproxy"
)

const identityFile = "identity.json"

type identityDocument struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
	Secret  []byte `json:"secret"`
}

type identityLogin struct {
	ID         string `json:"id"`
	Credential string `json:"credential"`
}

func identityID(credential string) string {
	h := sha256.Sum256([]byte(credential))
	return "pkp_" + hex.EncodeToString(h[:16])
}

func identityFor(secret []byte, user string) identityLogin {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("pkp-identity-v1\x00" + user))
	credential := hex.EncodeToString(mac.Sum(nil))
	return identityLogin{ID: identityID(credential), Credential: credential}
}

// The Worker lease outlives the entire 45s attempt. Neither the user's
// PikPak ID nor the folder ID leaves the device in the claim request.
func (op *cloudOp) createIdentity(ctx context.Context, base, folder string) (*drive.File, identityLogin, error) {
	scope := sha256.Sum256([]byte("pkp-claim-v1\x00" + op.user + "\x00" + folder))
	var claim struct {
		Claimed bool `json:"claimed"`
	}
	status, code, err := postPKPJSON(ctx, netproxy.Client(), base+"/claim", map[string]string{"scope": hex.EncodeToString(scope[:])}, &claim)
	if err == nil && status != http.StatusOK {
		return nil, identityLogin{}, errIdentityService
	}
	if status == http.StatusConflict && code == "creation_pending" {
		// Another device is publishing. Only read; never race its upload.
		for delay := 200 * time.Millisecond; delay <= 3200*time.Millisecond; delay *= 2 {
			select {
			case <-ctx.Done():
				return nil, identityLogin{}, ctx.Err()
			case <-time.After(delay):
			}
			file, err := op.find(ctx, folder, identityFile)
			if err != nil || file != nil {
				return file, identityLogin{}, err
			}
		}
		return nil, identityLogin{}, errLicenseUnconfirmed
	}
	if err != nil || !claim.Claimed {
		return nil, identityLogin{}, identityServiceError(status, err)
	}
	// Recheck inside the lease: our initial listing may predate the winner.
	file, err := op.find(ctx, folder, identityFile)
	if err != nil || file != nil {
		return file, identityLogin{}, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, identityLogin{}, err
	}
	login := identityFor(secret, op.user)
	data, err := json.Marshal(identityDocument{Version: 1, ID: login.ID, Secret: secret})
	if err != nil {
		return nil, identityLogin{}, err
	}
	defer op.finishStage(ctx)
	staged, err := op.uploadStaged(ctx, folder, ".identity-", data)
	if err != nil {
		return nil, identityLogin{}, err
	}
	if err := op.checkFolder(ctx, folder); err != nil {
		return nil, identityLogin{}, err
	}
	// PikPak rejects a duplicate rename. Read back even on error: the
	// winner might be another client, or our response may have been lost.
	_, renameErr := op.client.Rename(ctx, staged, identityFile)
	if sessionEnded(renameErr) {
		return nil, identityLogin{}, renameErr
	}
	requestSync(op.s)
	file, err = op.find(ctx, folder, identityFile)
	if err != nil {
		return nil, identityLogin{}, err
	}
	if file == nil || file.Phase != drive.PhaseComplete {
		return nil, identityLogin{}, errors.Join(errLicenseUnconfirmed, renameErr)
	}
	if file.ID != staged {
		return file, identityLogin{}, nil
	}
	// uploadStaged has already compared these exact bytes. Renaming the
	// same immutable drive object does not require another download.
	op.forgetStage()
	return file, login, nil
}

func (op *cloudOp) cloudIdentity(ctx context.Context, base, folder string, file *drive.File) (identityCache, error) {
	var login identityLogin
	if file == nil {
		var err error
		file, login, err = op.createIdentity(ctx, base, folder)
		if err != nil {
			return identityCache{}, err
		}
	}
	if file.Kind != drive.KindFile {
		return identityCache{}, errLicenseConflict
	}
	if login.ID == "" {
		raw, err := op.read(ctx, file.ID, folder, identityFile)
		if err != nil {
			return identityCache{}, err
		}
		var doc identityDocument
		if json.Unmarshal(raw, &doc) != nil || doc.Version != 1 || len(doc.Secret) != 32 {
			return identityCache{}, errIdentityInvalid
		}
		login = identityFor(doc.Secret, op.user)
		if login.ID != doc.ID {
			return identityCache{}, errIdentityInvalid
		}
	}
	return identityCache{Login: login, Folder: folder, File: file.ID, Modified: file.ModifiedTime, Hash: file.Hash, Checked: time.Now().Unix()}, nil
}

// One walk for both credentials. A bad license never invalidates an identity
// and vice versa. Explicit license operations use the same per-account lock.
func (op *cloudOp) roam(ctx context.Context, base string, license *bool) (identityCache, error) {
	op.s.cloudMu.Lock()
	defer op.s.cloudMu.Unlock()
	folder, err := op.rootFolder(ctx, true)
	if err != nil {
		return identityCache{}, err
	}
	var id, lic cloudEntry
	if err := op.lookup(ctx, folder, map[string]*cloudEntry{identityFile: &id, licenseFileName: &lic}); err != nil {
		return identityCache{}, err
	}
	if *license {
		*license = false
		if lic.err == nil {
			if _, err := op.checkLicense(ctx, folder, lic.file); sessionEnded(err) {
				return identityCache{}, err
			}
		}
	}
	if err := op.cleanStage(ctx); err != nil {
		return identityCache{}, err
	}
	if id.err != nil {
		return identityCache{}, id.err
	}
	return op.cloudIdentity(ctx, base, folder, id.file)
}

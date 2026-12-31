package services

import (
	"context"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tonyflux/pkp/internal/drive"
)

const personalLoginFile = "login.json"

var errPersonalExists = errors.New("PKP file already published")

// A login conflict invalidates authentication, unlike a conflicting snapshot.
var errLoginConflict = fmt.Errorf("login.json: %w", errCloudConflict)

func loginError(err error) error {
	if errors.Is(err, errCloudConflict) {
		return errLoginConflict
	}
	return err
}

type personalCredential struct {
	Version   int    `json:"version"`
	Secret    []byte `json:"secret"`
	PublicKey string `json:"publicKey"`
}

// The secret is random. Binding its use to the local PikPak subject prevents
// an accidental cross-drive copy from logging a different user into this PKP
// identity. The raw subject isn't stored in the file or sent to the Worker.
func (p *personalOp) loadIdentity(ctx context.Context, initialize, roaming bool) error {
	// Creation still waits for the sign-in service's challenge.
	folder, err := p.rootFolder(ctx, false)
	if err != nil {
		return loginError(err)
	}
	p.folder = folder
	var file *drive.File
	if folder != "" {
		if roaming {
			file, err = p.listRoaming(ctx)
		} else {
			file, err = p.find(ctx, p.folder, personalLoginFile)
			err = loginError(err)
		}
		if err != nil {
			return err
		}
	}
	var cred personalCredential
	if file == nil {
		if !initialize {
			return errPersonalKey
		}
		cred.Version = 1
		cred.Secret = make([]byte, 32)
		rand.Read(cred.Secret)
	} else {
		if file.Kind != drive.KindFile {
			return errLoginConflict
		}
		if file.Phase != drive.PhaseComplete {
			return errPersonalKey
		}
		raw, err := p.read(ctx, file.ID, p.folder, personalLoginFile)
		if errors.Is(err, errCloudInvalid) || drive.IsNotFound(err) || drive.IsInRecycleBin(err) {
			return errPersonalKey
		}
		if err != nil {
			return loginError(err)
		}
		if json.Unmarshal(raw, &cred) != nil || cred.Version != 1 || len(cred.Secret) != 32 {
			return errPersonalKey
		}
	}
	seed, err := hkdf.Key(sha256.New, cred.Secret, []byte(p.user), "pkp-personal-key-v1", ed25519.SeedSize)
	if err != nil {
		return errPersonalKey
	}
	p.key = ed25519.NewKeyFromSeed(seed)
	if file == nil {
		cred.PublicKey = p.publicKey()
		p.credential, err = json.Marshal(cred)
		return err
	}
	if cred.PublicKey != p.publicKey() {
		return errPersonalKey
	}
	return nil
}

func (p *personalOp) saveIdentity(ctx context.Context) error {
	if p.folder == "" {
		folder, err := p.ensureRootFolder(ctx)
		if err != nil {
			return err
		}
		p.folder = folder
	}
	_, err := p.publish(ctx, personalLoginFile, p.credential)
	if errors.Is(err, errPersonalExists) {
		// A concurrent first device won. Only sign with its validated key.
		return p.loadIdentity(ctx, false, false)
	}
	return err
}

// Never replace a user file. The uploaded bytes are checked before the
// rename, and only the same staged file can win publication under this name.
func (p *personalOp) publish(ctx context.Context, name string, data []byte) (*drive.File, error) {
	if name == personalLoginFile {
		if err := p.confirmRoot(ctx, p.folder); err != nil {
			return nil, loginError(err)
		}
	}
	if p.exiting {
		if !p.s.cloudMu.TryLock() {
			return nil, errLicenseRateLimited
		}
	} else {
		p.s.cloudMu.Lock()
	}
	defer p.s.cloudMu.Unlock()
	if err := p.cleanStage(ctx); err != nil {
		return nil, err
	}
	if !p.exiting {
		defer p.finishStage(ctx)
	}
	id, err := p.uploadStaged(ctx, p.folder, ".pkp-", data)
	if err != nil {
		return nil, err
	}
	existing, err := p.find(ctx, p.folder, name)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, errPersonalExists
	}
	if err := p.checkFolder(ctx, p.folder); err != nil {
		return nil, loginError(err)
	}
	_, renameErr := p.client.Rename(ctx, id, name)
	if sessionEnded(renameErr) {
		return nil, renameErr
	}
	requestSync(p.s)
	published, err := p.find(ctx, p.folder, name)
	if err != nil {
		return nil, err
	}
	if published == nil || published.Kind != drive.KindFile || published.Phase != drive.PhaseComplete {
		if renameErr != nil {
			return nil, cloudRequest(renameErr)
		}
		return nil, errPersonalDrive
	}
	if published.ID != id {
		return nil, errPersonalExists
	}
	p.forgetStage()
	if p.stageHash != "" && published.Hash != "" && p.stageHash != published.Hash {
		return nil, errPersonalDrive
	}
	// A hash appearing for the first time after rename is not proof of
	// the uploaded content. Roaming verifies the exact bytes in that case.
	published.Hash = p.stageHash
	return published, p.live(ctx)
}

type personalBackup struct {
	Version     int                 `json:"version"`
	Preferences PersonalPreferences `json:"preferences"`
	Signature   []byte              `json:"signature"`
}

func preferenceFilename(id string) string { return "preferences-" + id + ".json" }

func preferencePayload(id string, prefs PersonalPreferences) []byte {
	return []byte("pkp-preferences-v1\n" + id + "\n" + prefs.Theme + "\n" + prefs.Layout)
}

func (p *personalOp) backup(ctx context.Context, prefs PersonalPreferences) error {
	id := randomLocalID()
	doc := personalBackup{Version: 1, Preferences: prefs, Signature: ed25519.Sign(p.key, preferencePayload(id, prefs))}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if _, err := p.publish(ctx, preferenceFilename(id), raw); err != nil {
		return err
	}
	return p.pointer(ctx, id)
}

func (p *personalOp) restore(ctx context.Context) (PersonalPreferences, error) {
	var zero PersonalPreferences
	id := p.session.BackupID
	if id == "" {
		return zero, errPersonalBackup
	}
	name := preferenceFilename(id)
	file, err := p.find(ctx, p.folder, name)
	if err != nil {
		return zero, err
	}
	if file == nil || file.Kind != drive.KindFile || file.Phase != drive.PhaseComplete {
		return zero, errPersonalBackup
	}
	raw, err := p.read(ctx, file.ID, p.folder, name)
	if errors.Is(err, errCloudInvalid) {
		return zero, errPersonalBackup
	}
	if err != nil {
		return zero, err
	}
	var doc personalBackup
	if json.Unmarshal(raw, &doc) != nil || doc.Version != 1 || !doc.Preferences.valid() ||
		!ed25519.Verify(p.key.Public().(ed25519.PublicKey), preferencePayload(id, doc.Preferences), doc.Signature) {
		return zero, errPersonalBackup
	}
	return doc.Preferences, nil
}

package services

import (
	"context"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"

	"github.com/tonyflux/pkp/internal/drive"
)

const personalLoginFile = "login.json"

type personalCredential struct {
	Version   int    `json:"version"`
	Secret    []byte `json:"secret"`
	PublicKey string `json:"publicKey"`
}

// The secret is random. Binding its use to the local PikPak subject prevents
// an accidental cross-drive copy from logging a different user into this PKP
// identity. The raw subject isn't stored in the file or sent to the Worker.
func (p *personalOp) loadIdentity(ctx context.Context, initialize bool) error {
	dir, err := p.find(ctx, "", ".pkp")
	if err != nil {
		return err
	}
	var file *drive.File
	if dir != nil {
		if dir.Kind != drive.KindFolder {
			return errPersonalDrive
		}
		p.folder = dir.ID
		file, err = p.find(ctx, p.folder, personalLoginFile)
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
		if file.Kind != drive.KindFile || file.Phase != drive.PhaseComplete {
			return errPersonalKey
		}
		raw, err := p.read(ctx, file.ID, p.folder, personalLoginFile)
		if err != nil {
			return err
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
		folder, err := p.rootFolder(ctx, true)
		if err != nil {
			return err
		}
		p.folder = folder
	}
	return p.publish(ctx, personalLoginFile, p.credential)
}

// Never replace a user file. The uploaded bytes are checked before the
// rename, and only the same staged file can win publication under this name.
func (p *personalOp) publish(ctx context.Context, name string, data []byte) error {
	if err := p.checkFolder(ctx); err != nil {
		return err
	}
	if err := p.cleanStage(ctx); err != nil {
		return err
	}
	defer p.finishStage(ctx)
	id, err := p.uploadStaged(ctx, p.folder, ".pkp-", data)
	if err != nil {
		return err
	}
	existing, err := p.find(ctx, p.folder, name)
	if err != nil {
		return err
	}
	if existing != nil {
		return errPersonalDrive
	}
	if err := p.checkFolder(ctx); err != nil {
		return err
	}
	if err := p.live(ctx); err != nil {
		return err
	}
	_, renameErr := p.client.Rename(ctx, id, name)
	if sessionEnded(renameErr) {
		return renameErr
	}
	requestSync(p.s)
	published, err := p.find(ctx, p.folder, name)
	if err != nil {
		return err
	}
	if published == nil || published.ID != id || published.Kind != drive.KindFile || published.Phase != drive.PhaseComplete {
		return errPersonalDrive
	}
	p.forgetStage()
	return p.live(ctx)
}

// Check by id around a slow upload, without listing the whole drive root again.
func (p *personalOp) checkFolder(ctx context.Context) error {
	if err := p.live(ctx); err != nil {
		return err
	}
	root, err := p.client.GetFile(ctx, p.folder, drive.GetFileParams{})
	if err != nil {
		return err
	}
	if p.validate(root, "", ".pkp") != nil || root.ID != p.folder || root.Kind != drive.KindFolder {
		return errPersonalDrive
	}
	return nil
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
	if err := p.publish(ctx, preferenceFilename(id), raw); err != nil {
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

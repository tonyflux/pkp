package services

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/tonyflux/pkp/internal/drive"
)

const (
	licenseStagePrefix = ".license-"
	licenseBackupName  = ".license.previous.json"
)

// Only the writer with this receipt may retire the previous license. Other
// devices can still read it while the canonical name is vacant.
type licenseSwap struct {
	Previous string
	Digest   [sha256.Size]byte
}

func (op *cloudOp) licenseStagePath() string {
	return op.d.accountFile(op.s.key, "license-stage-", ".json")
}

func (op *cloudOp) readSignedLicense(ctx context.Context, folder string, file *drive.File) (*LicenseDocument, error) {
	doc, err := op.readCloudLicense(ctx, folder, file)
	if err != nil {
		return nil, err
	}
	if err := verifyLicenseDocument(*doc, op.user, op.d.licenseKey, op.d.licenseClock()); err != nil {
		return nil, err
	}
	return doc, nil
}

// Expiry ends entitlement, not ownership of a signed renewal target.
func (op *cloudOp) previousLicense(ctx context.Context, folder string, file *drive.File) (string, error) {
	doc, err := op.readSignedLicense(ctx, folder, file)
	if errors.Is(err, errLicenseExpired) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return doc.Signature, nil
}

// Check both reserved names in one walk. Publication also needs the exact
// temporary slot: never rename an upload that has since moved or been reused.
func (op *cloudOp) licenseFiles(ctx context.Context, folder string, stage *pendingStage) (*drive.File, *drive.File, error) {
	var current, backup, temp cloudEntry
	names := map[string]*cloudEntry{licenseFileName: &current, licenseBackupName: &backup}
	if stage != nil {
		names[stage.Name] = &temp
	}
	if err := op.lookup(ctx, folder, names); err != nil {
		return nil, nil, err
	}
	for _, entry := range [...]cloudEntry{current, backup, temp} {
		if entry.err != nil {
			return nil, nil, entry.err
		}
		if f := entry.file; f != nil {
			if f.Kind != drive.KindFile {
				return nil, nil, errLicenseConflict
			}
			if f.Phase != drive.PhaseComplete {
				return nil, nil, errLicenseUnconfirmed
			}
		}
	}
	if stage != nil {
		if temp.file == nil || temp.file.ID != stage.ID {
			return nil, nil, errLicenseConflict
		}
		if current.file != nil && current.file.ID == stage.ID || backup.file != nil && backup.file.ID == stage.ID {
			return nil, nil, errLicenseConflict
		}
		if op.stageHash != "" && temp.file.Hash != "" && temp.file.Hash != op.stageHash {
			return nil, nil, errLicenseConflict
		}
	}
	return current.file, backup.file, nil
}

func (op *cloudOp) saveLicenseCloud(ctx context.Context, doc LicenseDocument) (err error) {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(data) > cloudDocLimit {
		return errLicenseInvalid
	}
	op.s.cloudMu.Lock()
	defer op.s.cloudMu.Unlock()
	if err := op.cleanStageFile(ctx, op.licenseStagePath()); err != nil {
		return err
	}
	folder := op.provenRoot // recovery may already have walked the whole root
	if folder == "" {
		folder, err = op.rootFolder(ctx, true)
		if err != nil {
			return err
		}
	}
	if err := op.confirmRoot(ctx, folder); err != nil {
		return err
	}
	old, backup, err := op.licenseFiles(ctx, folder, nil)
	if err != nil {
		return err
	}
	if backup != nil {
		if old != nil {
			return errLicenseConflict
		}
		old = backup
	}
	var previous string
	if old != nil {
		previous, err = op.previousLicense(ctx, folder, old)
		if err != nil {
			return err
		}
		if backup != nil {
			if _, err := op.renameLicense(ctx, folder, old.ID, licenseFileName); err != nil {
				return err
			}
		}
		if previous == doc.Signature {
			return op.live(ctx)
		}
	}

	// Older builds recorded license temp files in the shared journal.
	if err := op.cleanStage(ctx); err != nil {
		return err
	}
	// Once the new ID is canonical, a failed confirmation or trash receipt
	// must leave the journal intact. Do not send a second trash on timeout.
	published := false
	defer func() {
		if !published && !licenseAccountError(err) {
			op.finishStage(ctx)
		}
	}()
	id, err := op.uploadStaged(ctx, folder, licenseStagePrefix, data)
	if err != nil {
		return err
	}
	current, backup, err := op.licenseFiles(ctx, folder, &op.stage)
	if err != nil {
		return err
	}
	if backup != nil || (current == nil) != (old == nil) {
		return errLicenseConflict
	}
	digest := sha256.Sum256(data)
	if old != nil {
		if current.ID != old.ID || old.Hash != "" && current.Hash != old.Hash {
			return errLicenseConflict
		}
		if old.Hash == "" {
			confirmed, err := op.previousLicense(ctx, folder, current)
			if err != nil {
				return err
			}
			if confirmed != previous {
				return errLicenseConflict
			}
		}
		op.stage.Swap = &licenseSwap{Previous: old.ID, Digest: digest}
		if err := op.saveStage(); err != nil {
			return err
		}
		if _, err := op.renameLicense(ctx, folder, old.ID, licenseBackupName); err != nil {
			return err
		}
	}
	backup, err = op.renameLicense(ctx, folder, id, licenseFileName)
	if err != nil {
		return err
	}
	published = true
	if err := op.confirmLicensePublication(ctx, op.stage, digest, backup); err != nil {
		return err
	}
	op.forgetStage()
	return nil
}

// A lost PATCH response is ambiguous. Read back both names even on error;
// only publication of the staged ID may leave a backup to retire.
func (op *cloudOp) renameLicense(ctx context.Context, folder, id, name string) (*drive.File, error) {
	if err := op.checkFolder(ctx, folder); err != nil {
		return nil, err
	}
	_, renameErr := op.client.Rename(ctx, id, name)
	if licenseAccountError(renameErr) {
		return nil, renameErr
	}
	requestSync(op.s)
	var stage *pendingStage
	if name == licenseBackupName {
		stage = &op.stage
	}
	target, other, err := op.licenseFiles(ctx, folder, stage)
	if err != nil {
		return nil, err
	}
	if name == licenseBackupName {
		target, other = other, target
	}
	if target == nil {
		if renameErr != nil {
			return nil, cloudRequest(renameErr)
		}
		return nil, errLicenseUnconfirmed
	}
	if target.ID != id || other != nil && id != op.stage.ID {
		return nil, errLicenseConflict
	}
	return other, nil
}

// Replay only a recorded swap. A competing publisher or user may have
// taken either name: its file is never ours to move or retire.
func (op *cloudOp) recoverLicenseSwap(ctx context.Context, p pendingStage) error {
	if err := op.confirmRoot(ctx, p.Folder); err != nil {
		return err
	}
	if err := op.checkFolder(ctx, p.Folder); err != nil {
		return err
	}
	current, backup, err := op.licenseFiles(ctx, p.Folder, nil)
	if err != nil || backup == nil || backup.ID != p.Swap.Previous {
		return err
	}
	if current == nil {
		if _, err := op.previousLicense(ctx, p.Folder, backup); err != nil {
			return err
		}
		_, err := op.renameLicense(ctx, p.Folder, backup.ID, licenseFileName)
		return err
	}
	if current.ID != p.ID {
		return nil
	}
	return op.confirmLicensePublication(ctx, p, p.Swap.Digest, backup)
}

func (op *cloudOp) confirmLicensePublication(ctx context.Context, p pendingStage, digest [sha256.Size]byte, backup *drive.File) error {
	raw, err := op.read(ctx, p.ID, p.Folder, licenseFileName)
	if err != nil {
		return err
	}
	if sha256.Sum256(raw) != digest {
		return errLicenseUnconfirmed
	}
	if p.Swap == nil {
		if backup != nil {
			return errLicenseConflict
		}
		return op.checkFolder(ctx, p.Folder)
	}
	if backup == nil || backup.ID != p.Swap.Previous {
		return errLicenseConflict
	}
	// A receipt read from disk isn't proof that the canonical file belongs
	// to us, even when its bytes match the recorded digest.
	var doc LicenseDocument
	if json.Unmarshal(raw, &doc) != nil {
		return errLicenseInvalid
	}
	if err := verifyLicenseDocument(doc, op.user, op.d.licenseKey, op.d.licenseClock()); err != nil && !errors.Is(err, errLicenseExpired) {
		return err
	}
	if _, err := op.previousLicense(ctx, p.Folder, backup); err != nil {
		return err
	}
	if err := op.checkFolder(ctx, p.Folder); err != nil {
		return err
	}
	current, previous, err := op.licenseFiles(ctx, p.Folder, nil)
	if err != nil {
		return err
	}
	if current == nil || current.ID != p.ID || previous == nil || previous.ID != p.Swap.Previous {
		return errLicenseConflict
	}
	return op.trashStagedFile(ctx, previous.ID)
}

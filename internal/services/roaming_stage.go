package services

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

// cloudMu serializes uploads. Never persist credential bytes in a journal.
type pendingStage struct {
	ID, Folder, Name string
	Owner            string
	Swap             *licenseSwap `json:",omitempty"`
}

var stageName = regexp.MustCompile(`^\.(identity|license|pkp)-[0-9a-f]{32}\.tmp$`)

func (op *cloudOp) stagePath() string {
	// A pending replacement can require a license key to recover. It must
	// neither block unrelated uploads nor be overwritten by their journals.
	if strings.HasPrefix(op.stage.Name, licenseStagePrefix) {
		return op.licenseStagePath()
	}
	return op.d.accountFile(op.s.key, "pkp-stage-", ".json")
}

func (op *cloudOp) saveStage() error {
	op.stage.Owner = op.user
	data, err := json.Marshal(op.stage)
	if err != nil {
		return err
	}
	op.s.mu.RLock()
	defer op.s.mu.RUnlock()
	if op.s.client != op.client || op.s.cloudGeneration != op.generation || op.s.rec.UserID != op.user {
		return errLicenseIdentity
	}
	path := op.stagePath()
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (op *cloudOp) forgetStage() {
	op.removeStage(op.stagePath())
}

func (op *cloudOp) removeStage(path string) {
	op.stage = pendingStage{}
	op.s.mu.RLock()
	defer op.s.mu.RUnlock()
	if op.s.client != op.client || op.s.cloudGeneration != op.generation || op.s.rec.UserID != op.user {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		op.d.log.Warn("PKP: could not clear pending upload record")
	}
}

func (op *cloudOp) finishStage(ctx context.Context) {
	// An interrupted quit-time upload is journaled. Never add a detached
	// cleanup deadline when the app has already decided to quit.
	if op.stage.Name == "" || op.d.shuttingDown() || op.d.menu != nil && op.d.menu.quitting.Load() {
		return
	}
	// An expired upload deadline must not prevent cleanup. Account changes
	// still fence the operation via live(). Leave failures for the next run.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	if err := op.cleanStage(cleanup); err != nil {
		op.d.log.Debug("PKP: upload cleanup deferred")
	}
}

func (op *cloudOp) cleanStage(ctx context.Context) error {
	return op.cleanStageFile(ctx, op.stagePath())
}

func (op *cloudOp) cleanStageFile(ctx context.Context, path string) error {
	if op.d.configErr != nil {
		return op.d.configErr
	}
	p := op.stage
	if p.Name == "" {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if json.Unmarshal(data, &p) != nil || !stageName.MatchString(p.Name) || !drive.ValidShareID(p.Folder) || p.ID != "" && !drive.ValidShareID(p.ID) {
			return errCloudUnconfirmed
		}
		// Legacy journals have no owner and contain only a temporary slot.
		if p.Owner != "" && p.Owner != op.user {
			return errCloudConflict
		}
	}
	if err := op.live(ctx); err != nil {
		return err
	}
	license := path == op.licenseStagePath()
	if license && !strings.HasPrefix(p.Name, licenseStagePrefix) {
		return errCloudUnconfirmed
	}
	var swapErr error
	if p.Swap != nil {
		if !license || p.Owner != op.user || p.ID == "" || !drive.ValidShareID(p.Swap.Previous) || p.ID == p.Swap.Previous {
			return errCloudUnconfirmed
		}
		swapErr = op.recoverLicenseSwap(ctx, p)
		if licenseAccountError(swapErr) {
			return swapErr
		}
		if err := op.live(ctx); err != nil {
			return err
		}
	}
	var file *drive.File
	var err error
	if p.ID == "" { // A lost create response cannot have uploaded any bytes.
		file, err = op.find(ctx, p.Folder, p.Name)
		if err != nil {
			return err
		}
		if file != nil && file.Phase != drive.PhasePending && file.Phase != drive.PhaseRunning && file.Phase != drive.PhaseError {
			file = nil // not an abandoned slot
		}
	} else {
		file, err = op.client.GetFile(ctx, p.ID, drive.GetFileParams{})
		if err != nil && !drive.IsNotFound(err) && !drive.IsInRecycleBin(err) {
			return cloudRequest(err)
		}
		if file != nil && file.ID != p.ID {
			return errCloudUnconfirmed
		}
		if file != nil && license && op.stageHash != "" && file.Hash != "" && file.Hash != op.stageHash {
			file = nil // the slot no longer matches the verified upload
		}
	}
	if file != nil && file.Kind == drive.KindFile && op.validate(file, p.Folder, p.Name) == nil {
		if err := op.trashStagedFile(ctx, file.ID); err != nil {
			return err
		}
	}
	// Even a moved folder must not retain our credential upload. Keep the
	// rollback receipt independently of the temporary slot's lifetime.
	if swapErr != nil {
		return swapErr
	}
	op.removeStage(path)
	return nil
}

func (op *cloudOp) trashStagedFile(ctx context.Context, id string) error {
	if err := op.live(ctx); err != nil {
		return err
	}
	task, err := op.client.BatchTrash(ctx, []string{id})
	if err != nil {
		return cloudRequest(err)
	}
	if task != "" {
		if err := op.waitTask(ctx, task); err != nil {
			return err
		}
	}
	requestSync(op.s)
	return nil
}

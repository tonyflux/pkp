package services

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

// The per-account cloudMu permits one outstanding upload. Persist only
// its location, never its content, so even a restart can finish cleanup.
type pendingStage struct{ ID, Folder, Name string }

var stageName = regexp.MustCompile(`^\.(identity|license|pkp)-[0-9a-f]{32}\.tmp$`)

func (op *cloudOp) stagePath() string {
	return op.d.accountFile(op.s.key, "pkp-stage-", ".json")
}

func (op *cloudOp) saveStage() error {
	data, err := json.Marshal(op.stage)
	if err != nil {
		return err
	}
	path := op.stagePath()
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (op *cloudOp) forgetStage() {
	op.stage = pendingStage{}
	if err := os.Remove(op.stagePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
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
	if op.d.configErr != nil {
		return op.d.configErr
	}
	p := op.stage
	if p.Name == "" {
		data, err := os.ReadFile(op.stagePath())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if json.Unmarshal(data, &p) != nil || !stageName.MatchString(p.Name) || p.Folder == "" {
			return errLicenseUnconfirmed
		}
	}
	if err := op.live(ctx); err != nil {
		return err
	}
	var file *drive.File
	var err error
	if p.ID == "" { // The create response was lost. Look up the exact random name only.
		file, err = op.find(ctx, p.Folder, p.Name)
	} else {
		file, err = op.client.GetFile(ctx, p.ID, drive.GetFileParams{})
	}
	if err != nil && !drive.IsNotFound(err) && !drive.IsInRecycleBin(err) {
		return err
	}
	if file != nil && p.ID != "" && file.ID != p.ID {
		return errLicenseUnconfirmed
	}
	if file != nil && file.Kind == drive.KindFile && op.validate(file, p.Folder, p.Name) == nil {
		if err := op.live(ctx); err != nil {
			return err
		}
		task, err := op.client.BatchTrash(ctx, []string{file.ID})
		if err != nil {
			return err
		}
		if task != "" {
			if err := op.waitTask(ctx, task); err != nil {
				return err
			}
		}
		requestSync(op.s)
	}
	op.forgetStage()
	return nil
}

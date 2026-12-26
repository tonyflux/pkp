package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/lanshare"
	"github.com/tonyflux/pkp/internal/syncfs"
)

// A stop may cross the bridge before its export. Reject older requests even
// after this one has finished; keep only the latest page/sequence number.
func (d *DriveService) CancelShortcutExport(id uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if id < d.shortcutID {
		return
	}
	d.shortcutID = id
	if d.shortcutCancel != nil {
		d.shortcutCancel(context.Canceled)
		d.shortcutCancel = nil
	}
}

func (d *DriveService) stopShortcuts(cause error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.shortcutCancel != nil {
		d.shortcutCancel(cause)
	}
}

type shortcutBatch struct {
	shortcutPlatform
	config, directory, stageName string
	out, stage, private, records *os.Root
	src, dst                     *os.File
	owner                        *accountSession
	parents                      shortcutParents
	next                         map[string]int
}

func (b *shortcutBatch) close() {
	if b.records != nil {
		b.records.Close()
	}
	if b.src != nil {
		b.src.Close()
	}
	if b.stage != nil {
		owned := shortcutDirMatches(b.out, b.stageName, b.stage)
		b.stage.Close()
		if owned {
			removeStageDir(b.dst, b.stageName)
		}
	}
	if b.dst != nil {
		b.dst.Close()
	}
	if b.private != nil {
		b.private.Close()
	}
	b.out.Close()
}

// Reject links, even ones pointing inside the pinned root.
func shortcutSubdir(root *os.Root, name string) (*os.Root, error) {
	sub, err := root.OpenRoot(name + "/.")
	if err != nil {
		return nil, errShortcutSave
	}
	if !shortcutDirMatches(root, name, sub) {
		sub.Close()
		return nil, errShortcutSave
	}
	return sub, nil
}

func shortcutDirMatches(root *os.Root, name string, sub *os.Root) bool {
	info, err := root.Lstat(name)
	opened, statErr := sub.Stat(".")
	return err == nil && info.IsDir() && statErr == nil && os.SameFile(opened, info)
}

// .partial is already skipped by syncfs.Scan. No artifacts during the first cloud request.
func (b *shortcutBatch) prepareStage() error {
	name := ".pkp-" + randomLocalID() + ".partial"
	if err := makeStageDir(b.dst, name); err != nil {
		return errShortcutSave
	}
	b.stageName = name
	var err error
	b.stage, err = shortcutSubdir(b.out, name)
	if err != nil {
		return err
	}
	b.src, err = b.stage.Open(".")
	if err != nil {
		return errShortcutSave
	}
	return nil
}

func (b *shortcutBatch) sameDestination() bool {
	current, err := lanshare.OpenNoFollow(b.directory, true)
	if err != nil {
		return false
	}
	defer current.Close()
	a, err := current.Stat()
	if err != nil {
		return false
	}
	pinned, err := b.dst.Stat()
	return err == nil && os.SameFile(a, pinned)
}

// ExportShortcuts processes the original selection in order, with one deadline
// for the batch as well as the shorter deadline for each metadata walk.
func (d *DriveService) ExportShortcuts(ctx context.Context, batchID uint64, items []ShortcutItem, directory string) (ShortcutReport, error) {
	result := ShortcutReport{FailedIndex: -1}
	if len(items) == 0 || batchID == 0 {
		return result, errShortcutInvalid
	}
	ctx, timeout := context.WithTimeout(ctx, 10*time.Minute)
	defer timeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	d.mu.Lock()
	if d.shortcutLocked() {
		d.mu.Unlock()
		return result, errAppLocked
	}
	if d.shuttingDown() || batchID <= d.shortcutID || ctx.Err() != nil {
		d.mu.Unlock()
		result.stop(ctx)
		return result, nil
	}
	if d.shortcutCancel != nil {
		d.shortcutCancel(context.Canceled)
	}
	d.shortcutID, d.shortcutCancel = batchID, cancel
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		if d.shortcutID == batchID {
			d.shortcutCancel = nil
		}
		d.mu.Unlock()
	}()

	if len(directory) > len(filepath.VolumeName(directory))+1 {
		directory = strings.TrimSuffix(directory, string(filepath.Separator))
	}
	directory = shortcutPath(directory)
	b := shortcutBatch{config: shortcutPath(d.configDir), directory: directory}
	if application.System.IsServer() || d.configErr != nil || b.config == "" || directory == "" {
		return result, errShortcutSave
	}
	owners := make(map[string]lanAccount)
	for _, item := range items {
		if _, ok := owners[item.Account]; !ok && drive.ValidShareID(item.Account) {
			if s := d.byKey(item.Account); s != nil {
				owners[item.Account] = shortcutAccount(s)
			}
		}
	}
	if len(items) > 1 {
		b.parents = make(shortcutParents)
	}
	var err error
	if ctx.Err() != nil {
		result.stop(ctx)
		return result, nil
	}
	if b.out, err = shortcutRoot(directory); err != nil {
		return result, errShortcutSave
	}
	defer func() {
		b.close()
		if result.Created > 0 {
			shortcutsCreated(directory)
		}
	}()
	if b.private, err = shortcutRoot(b.config); err != nil {
		return result, errShortcutSave
	}
	if b.dst, err = b.out.Open("."); err != nil {
		return result, errShortcutSave
	}

	window := callerWindow(ctx)
	var nextProgress time.Time
	var transient int
	for i, item := range items {
		name, err := d.exportShortcut(ctx, &b, owners[item.Account], item.ID)
		switch {
		case err == nil:
			result.Created++
			result.Filename = name
		case err == errAppLocked || err == errShortcutMoved:
			result.Stopped = err.Error()
		case ctx.Err() != nil:
			result.stop(ctx)
		case result.FailedIndex < 0:
			result.FailedIndex, result.Error = i, err.Error()
		}
		if result.Stopped != "" {
			break
		}
		result.Processed++
		if result.Processed == len(items) {
			break
		}
		if _, ok := err.(shortcutTransient); ok {
			transient++
		} else {
			transient = 0
		}
		if err == errShortcutBusy || transient >= 3 || err == errShortcutSave && b.src == nil {
			result.Stopped = err.Error()
			break
		}
		if window != nil {
			if now := time.Now(); !now.Before(nextProgress) {
				window.EmitEvent(EventShortcutProgress, ShortcutProgress{batchID, result.Processed})
				nextProgress = now.Add(125 * time.Millisecond)
			}
		}
	}
	if result.Created > 0 && !b.sameDestination() {
		result.Stopped = errShortcutMoved.Error()
		result.Cancelled = false
	}
	return result, nil
}

func (r *ShortcutReport) stop(ctx context.Context) {
	switch context.Cause(ctx) {
	case errAppLocked:
		r.Stopped = errAppLocked.Error()
	case context.DeadlineExceeded:
		r.Stopped = errShortcutTimeout.Error()
	default:
		r.Stopped, r.Cancelled = i18n.T("已取消"), true
	}
}

func (d *DriveService) exportShortcut(ctx context.Context, b *shortcutBatch, a lanAccount, id string) (string, error) {
	entry, err := d.liveShortcut(ctx, a, id, "", b.parents)
	if err != nil {
		return "", err
	}
	if b.src == nil {
		if !b.sameDestination() {
			return "", errShortcutMoved
		}
		if err := b.prepareStage(); err != nil {
			return "", err
		}
	}
	// The OS intake rejects control characters, including Unicode line breaks.
	base := download.SafeName(strings.Map(func(r rune) rune {
		if externalControl(r) {
			return '_'
		}
		return r
	}, entry.Name), "windows")
	if strings.HasPrefix(base, ".") || syncfs.NameError(base, "windows") != nil {
		base = download.SafeName("_"+base, "windows")
	}
	key := randomLocalID()
	category := shortcutCategory(&entry)
	suffix := shortcutExtension(category)
	data, err := b.shortcutData(category, key)
	if err != nil {
		return "", errShortcutSave
	}
	origin, err := writeShortcut(b.stage, key, data, b.directory)
	if err != nil {
		return "", errShortcutSave
	}
	published := false
	defer func() {
		if !published {
			_ = b.stage.Remove(key)
		}
	}()
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	plain := base + suffix
	for i := b.next[plain]; i <= 9999; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		name := plain
		if i != 0 {
			name = fmt.Sprintf("%s (%d)%s%s", stem, i, ext, suffix)
		}
		if _, err := b.out.Lstat(name); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", errShortcutSave
		}
		path := filepath.Join(b.directory, name)
		record := shortcutRecord{Key: key, Account: a.session.key, Owner: a.user, ID: id, Kind: entry.Kind, Location: shortcutLocation(path), Origin: origin}
		if err := d.saveShortcut(ctx, b, a, record, name); errors.Is(err, os.ErrExist) {
			continue
		} else if err != nil {
			return "", err
		}
		published = true
		if i > 0 {
			b.remember(plain, i+1)
		}
		ensureShortcutIcon(path, key, &entry)
		return name, nil
	}
	b.remember(plain, 10000)
	return "", errShortcutSave
}

// Allocate only on a collision. A full cache can still advance existing counters.
func (b *shortcutBatch) remember(name string, next int) {
	if b.next == nil {
		b.next = make(map[string]int)
	}
	if len(b.next) < 4096 || b.next[name] != 0 {
		b.next[name] = next
	}
}

func writeShortcutRecord(root *os.Root, name string, record shortcutRecord) error {
	body, err := json.Marshal(record)
	if err != nil || len(body) > 2048 {
		return errShortcutSave
	}
	if _, err := writeShortcut(root, name, body, ""); err != nil {
		return errShortcutSave
	}
	return nil
}

// Only removal of this owner waits for publication, not other account operations.
func (d *DriveService) saveShortcut(ctx context.Context, b *shortcutBatch, a lanAccount, record shortcutRecord, name string) error {
	s := a.session
	s.shortcutMu.Lock()
	defer s.shortcutMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.byKey(record.Account) != s {
		return errShortcutInvalid
	}
	private := "shortcuts-" + record.Account
	if b.owner != s {
		if err := b.private.Mkdir(private, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return errShortcutSave
		}
		records, err := shortcutSubdir(b.private, private)
		if err != nil {
			return errShortcutSave
		}
		if b.records != nil {
			b.records.Close()
		}
		b.owner, b.records = s, records
	} else if !shortcutDirMatches(b.private, private, b.records) {
		return errShortcutSave
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writeShortcutRecord(b.records, record.Key, record); err != nil {
		return err
	}
	var err error
	// Recheck after the last potentially slow disk read. The rename is the
	// commit point: once issued, count a success even if cancellation races it.
	same := b.sameDestination()
	s.mu.RLock()
	live := s.client == a.client && s.rec.UserID == a.user && !s.needsPassword
	s.mu.RUnlock()
	switch {
	case !same:
		err = errShortcutMoved
	case !live:
		err = errShortcutLogin
	case d.shortcutLocked():
		err = errAppLocked
	case ctx.Err() != nil:
		err = ctx.Err()
	default:
		err = publishNoReplace(b.src, record.Key, b.dst, name)
	}
	if err == nil {
		return nil
	}
	// Never roll back a public filename: another writer may already own it.
	if b.records.Remove(record.Key) != nil {
		return errShortcutSave
	}
	if errors.Is(err, os.ErrExist) {
		return os.ErrExist
	}
	if err == errShortcutMoved || err == errAppLocked || err == errShortcutLogin {
		return err
	}
	return errShortcutSave
}

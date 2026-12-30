package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/foldersync"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/syncfs"
	"github.com/tonyflux/pkp/internal/upload"
)

const EventSyncState = "sync:state"

// SyncStartResult returns a fresh preview instead of starting a stale plan.
type SyncStartResult struct {
	Pair    *foldersync.Pair    `json:"pair"`
	Preview *foldersync.Preview `json:"preview"`
}

func (d *DriveService) syncManager() (*foldersync.Manager, error) {
	d.folderSyncOnce.Do(func() {
		if d.configErr != nil {
			d.folderSyncErr = d.configErr
			return
		}
		d.folderSync, d.folderSyncErr = foldersync.New(foldersync.Options{
			Dir: filepath.Join(d.configDir, "folder-sync"),
			Backend: func(account string) (foldersync.Backend, error) {
				return d.syncBackend(account)
			},
			OnChange: func(state foldersync.Overview) {
				if app := application.Get(); app != nil {
					app.Event.Emit(EventSyncState, state)
				}
			},
		})
	})
	return d.folderSync, d.folderSyncErr
}

// SyncOverview includes signed-out accounts, without copying any history.
func (d *DriveService) SyncOverview() (foldersync.Overview, error) {
	manager, err := d.syncManager()
	if err != nil {
		return foldersync.Overview{}, err
	}
	return manager.Overview(), nil
}

func (d *DriveService) SyncDetails(account, id string) (*foldersync.PairDetails, error) {
	manager, err := d.syncManager()
	if err != nil {
		return nil, err
	}
	return manager.Details(account, id), nil
}

// SyncPreview reads both roots without authorizing writes. requestID also
// cancels an in-flight scan, before a completed preview ID exists.
func (d *DriveService) SyncPreview(requestID string, config foldersync.Config) (foldersync.Preview, error) {
	manager, err := d.syncManager()
	if err != nil {
		return foldersync.Preview{}, err
	}
	if requestID == "" || config.Account == "" {
		return foldersync.Preview{}, i18n.New("请选择同步所属账号并重新扫描")
	}
	// Registration can outlive the session, even when its key is reused.
	session := d.byKey(config.Account)
	if session == nil {
		return foldersync.Preview{}, errors.Join(foldersync.ErrAuth, errNoSuchAccount)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.syncPreviewMu.Lock()
	if d.syncPreviews == nil {
		d.syncPreviews = map[string]context.CancelFunc{}
	}
	if _, exists := d.syncPreviews[requestID]; exists {
		d.syncPreviewMu.Unlock()
		return foldersync.Preview{}, i18n.New("扫描正在进行中，请稍候")
	}
	d.syncPreviews[requestID] = cancel
	d.syncPreviewMu.Unlock()
	defer func() {
		d.syncPreviewMu.Lock()
		delete(d.syncPreviews, requestID)
		d.syncPreviewMu.Unlock()
	}()
	preview, err := manager.Preview(ctx, config)
	if ctx.Err() != nil || d.byKey(config.Account) != session {
		if preview.ID != "" {
			manager.CancelPreview(preview.ID)
		}
		return foldersync.Preview{}, context.Canceled
	}
	return preview, err
}

func (d *DriveService) SyncCancelPreview(id string) {
	d.syncPreviewMu.Lock()
	cancel := d.syncPreviews[id]
	if cancel != nil {
		cancel()
	}
	d.syncPreviewMu.Unlock()
	if manager, err := d.syncManager(); err == nil {
		manager.CancelPreview(id)
	}
}

func (d *DriveService) SyncStart(previewID string) (SyncStartResult, error) {
	manager, err := d.syncManager()
	if err != nil {
		return SyncStartResult{}, err
	}
	pair, preview, err := manager.Start(context.Background(), previewID)
	result := SyncStartResult{Preview: preview}
	if pair.ID != "" {
		result.Pair = &pair
	}
	return result, err
}

func (d *DriveService) SyncBeginEdit(id string) error {
	manager, err := d.syncManager()
	if err != nil {
		return err
	}
	return manager.BeginEdit(context.Background(), id)
}

func (d *DriveService) SyncPause(id string, paused bool) error {
	manager, err := d.syncManager()
	if err != nil {
		return err
	}
	return manager.Pause(context.Background(), id, paused)
}

func (d *DriveService) SyncScan(id string) error {
	manager, err := d.syncManager()
	if err != nil {
		return err
	}
	return manager.Scan(context.Background(), id)
}

func (d *DriveService) SyncRemove(id string) error {
	manager, err := d.syncManager()
	if err != nil {
		return err
	}
	return manager.Remove(context.Background(), id)
}

func (d *DriveService) SyncConfirmRemoval(id, reviewID string) error {
	manager, err := d.syncManager()
	if err != nil {
		return err
	}
	return manager.ConfirmRemoval(context.Background(), id, reviewID)
}

func (d *DriveService) SyncKeepBoth(pairID, issueID string) error {
	manager, err := d.syncManager()
	if err != nil {
		return err
	}
	return manager.KeepBoth(context.Background(), pairID, issueID)
}

func (d *DriveService) SyncApproveDeletes(pairID, previewID string) error {
	manager, err := d.syncManager()
	if err != nil {
		return err
	}
	return manager.ApproveDeletes(context.Background(), pairID, previewID)
}

// SyncLocalFolder validates a native folder selection, never creating a pair.
func (d *DriveService) SyncLocalFolder(path string) (string, error) {
	identity, err := syncfs.Identify(path)
	if err != nil {
		return "", err
	}
	return identity.Path, nil
}

// RevealSyncLocalFolder opens an existing directory without changing its sync pair.
func (d *DriveService) RevealSyncLocalFolder(path string) error {
	root, err := d.SyncLocalFolder(path)
	if err != nil {
		return err
	}
	return revealPath(root, false)
}

// SyncFolders always reads the chosen account's real, complete directory
// listing. A disposable browsing index cannot authorize a sync root.
func (d *DriveService) SyncFolders(account, parentID string) ([]Entry, error) {
	backend, err := d.syncBackend(account)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), signInTimeout)
	defer cancel()
	nodes, err := backend.List(ctx, parentID)
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, node := range nodes {
		if node.Directory && !(parentID == "" && syncfs.IsCredentialDir(node.Name)) {
			out = append(out, Entry{ID: node.ID, Name: node.Name, ParentID: node.ParentID, Folder: true, Kind: drive.KindFolder})
		}
	}
	slices.SortStableFunc(out, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (d *DriveService) SyncFolderTrail(account, id string) ([]Crumb, error) {
	backend, err := d.syncBackend(account)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), signInTimeout)
	defer cancel()
	var reversed []Crumb
	_, err = backend.folder(ctx, id, func(f *drive.File) {
		reversed = append(reversed, Crumb{ID: f.ID, Name: f.Name})
	})
	if err != nil {
		return nil, err
	}
	slices.Reverse(reversed)
	return reversed, nil
}

type syncDriveBackend struct {
	d      *DriveService
	s      *accountSession
	user   string
	pinned *drive.Client

	mu      sync.Mutex
	parents map[string]string // bounded batch hints only, never authorizations
}

func (d *DriveService) syncBackend(account string) (*syncDriveBackend, error) {
	if account == "" {
		return nil, i18n.New("请选择同步所属账号并重新扫描")
	}
	s := d.byKey(account)
	if s == nil {
		return nil, errors.Join(foldersync.ErrAuth, errNoSuchAccount)
	}
	s.mu.RLock()
	backend := &syncDriveBackend{d: d, s: s, user: s.rec.UserID, pinned: s.client}
	s.mu.RUnlock()
	if _, err := backend.client(); err != nil {
		return nil, err
	}
	return backend, nil
}

func (b *syncDriveBackend) AccountID() string { return b.user }

func (b *syncDriveBackend) client() (*drive.Client, error) {
	client, err := b.s.api()
	if err != nil {
		return nil, b.classify(err)
	}
	if client != b.pinned || b.d.byKey(b.s.key) != b.s || b.s.record().UserID != b.user || b.user == "" {
		return nil, errors.Join(foldersync.ErrAuth, i18n.New("同步对应的账号变了，请重新关联"))
	}
	return client, nil
}

func (b *syncDriveBackend) classify(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, download.ErrChanged) {
		return errors.Join(foldersync.ErrChanged, err)
	}
	if sessionEnded(err) || drive.IsUnauthorized(err) {
		return errors.Join(foldersync.ErrAuth, err)
	}
	if drive.IsNotFound(err) || drive.IsInRecycleBin(err) {
		return errors.Join(foldersync.ErrNotFound, err)
	}
	var api *drive.APIError
	if errors.As(err, &api) {
		if api.Status == http.StatusForbidden {
			return errors.Join(foldersync.ErrPermission, err)
		}
		if api.Status >= 500 || api.Status == http.StatusTooManyRequests {
			return errors.Join(foldersync.ErrOffline, err)
		}
	}
	var network net.Error
	if errors.As(err, &network) {
		return errors.Join(foldersync.ErrOffline, err)
	}
	return err
}

// A transport/decode failure after a mutation is not proof of rejection.
func (b *syncDriveBackend) mutationError(err error) error {
	if err == nil {
		return nil
	}
	var api *drive.APIError
	if errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != http.StatusRequestTimeout {
		return b.classify(err)
	}
	if sessionEnded(err) {
		return b.classify(err)
	}
	return errors.Join(foldersync.ErrUnknown, b.classify(err))
}

func syncNode(file drive.File) foldersync.Node {
	// Signed links are excluded: minting FETCH links is not a file change.
	version, _ := json.Marshal(struct {
		ID, Parent, Name, Kind, Modified, Hash, MD5, Phase string
		Size                                               int64
	}{file.ID, file.ParentID, file.Name, file.Kind, file.ModifiedTime, file.Hash, file.MD5Checksum, file.Phase, int64(file.Size)})
	sum := sha256.Sum256(version)
	return foldersync.Node{
		ID: file.ID, ParentID: file.ParentID, Name: file.Name,
		Directory: file.IsFolder(), Size: int64(file.Size), Modified: file.ModifiedTime,
		Version: hex.EncodeToString(sum[:]), Phase: file.Phase,
	}
}

// Only the requested IDs survive an operation. Each proof starts from a
// fresh batch and follows the returned parents, not the previous path.
func (b *syncDriveBackend) pathHint(id, parent string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if parent == "" {
		parent = b.parents[id]
	}
	if parent == "" {
		return nil
	}
	ids := []string{id}
	for parent != "" && len(ids) < drive.MaxListLimit && !slices.Contains(ids, parent) {
		ids = append(ids, parent)
		parent = b.parents[parent]
	}
	return ids
}

func (b *syncDriveBackend) prove(ctx context.Context, id, parent string, visit func(*drive.File)) (foldersync.Node, error) {
	client, err := b.client()
	if err != nil {
		return foldersync.Node{}, err
	}
	if err := ctx.Err(); err != nil {
		return foldersync.Node{}, err
	}
	if id == "" {
		return foldersync.Node{Directory: true, Version: "drive-root:" + b.user}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	var batch map[string]*drive.File
	canBatch := true
	file, err := walkCloudPath("", id, func(key string) (*drive.File, error) {
		// A new child can still lead to a known parent. Continue batching
		// only for full chunks, not after a stale or unsupported hint.
		if canBatch && batch[key] == nil {
			ids := b.pathHint(key, parent)
			parent = ""
			if len(ids) > 1 {
				var err error
				batch, err = batchCloudMetadata(ctx, client, b.user, ids, "")
				if err != nil && !retryCloudPath(err) {
					return nil, err
				}
				canBatch = len(batch) == drive.MaxListLimit
			}
		}
		f := batch[key]
		if f == nil {
			var err error
			f, err = cloudMetadata(ctx, client, b.user, key, "")
			if err != nil {
				if key != id && (drive.IsNotFound(err) || drive.IsInRecycleBin(err)) {
					return nil, foldersync.ErrChanged
				}
				return nil, err
			}
		}
		if privateCloudFolder(f) {
			return nil, foldersync.ErrPrivate
		}
		if f.IsFolder() {
			b.mu.Lock()
			if b.parents == nil {
				b.parents = make(map[string]string)
			} else if len(b.parents) >= 4096 {
				clear(b.parents)
			}
			b.parents[key] = f.ParentID
			b.mu.Unlock()
		}
		if visit != nil {
			visit(f)
		}
		return f, nil
	})
	switch {
	case errors.Is(err, errLANScope):
		return foldersync.Node{}, i18n.New("云端目录结构对不上，请重选同步文件夹")
	case errors.Is(err, errCloudMetadata):
		return foldersync.Node{}, errors.Join(foldersync.ErrChanged, i18n.New("云端同步位置已不可用"))
	case err != nil:
		return foldersync.Node{}, b.classify(err)
	}
	if _, err := b.client(); err != nil {
		return foldersync.Node{}, err
	}
	return syncNode(*file), nil
}

func (b *syncDriveBackend) Get(ctx context.Context, id string) (foldersync.Node, error) {
	return b.prove(ctx, id, "", nil)
}

func (b *syncDriveBackend) folder(ctx context.Context, id string, visit func(*drive.File)) (foldersync.Node, error) {
	node, err := b.prove(ctx, id, "", visit)
	if err == nil && !node.Directory {
		return foldersync.Node{}, i18n.New("同步位置必须是文件夹")
	}
	return node, err
}

func (b *syncDriveBackend) Root(ctx context.Context, id string) (foldersync.Node, error) {
	var names, ancestors []string
	root, err := b.folder(ctx, id, func(f *drive.File) {
		names = append(names, f.Name)
		ancestors = append(ancestors, f.ParentID)
	})
	if err != nil {
		return foldersync.Node{}, err
	}
	root.Ancestors = ancestors
	slices.Reverse(names)
	root.Path = "全部文件" // i18n-ignore: canonical drive path, translated only at display.
	if len(names) > 0 {
		root.Path += " / " + strings.Join(names, " / ")
	}
	return root, nil
}

func (b *syncDriveBackend) List(ctx context.Context, parentID string) ([]foldersync.Node, error) {
	if _, err := b.folder(ctx, parentID, nil); err != nil {
		return nil, err
	}
	client, err := b.client()
	if err != nil {
		return nil, err
	}
	params := drive.ListFilesParams{ParentID: parentID, Filters: drive.OnlyLive(), Limit: drive.MaxListLimit, Order: drive.OrderNameAsc}
	out := []foldersync.Node{}
	seenTokens, seenIDs := map[string]bool{}, map[string]bool{}
	for {
		pageCtx, cancel := context.WithTimeout(ctx, driveTimeout)
		page, err := client.ListFiles(pageCtx, params)
		cancel()
		if err != nil {
			return nil, b.classify(err)
		}
		for _, file := range page.Files {
			if file.ParentID != parentID || !liveCloudEntry(&file, b.user) || seenIDs[file.ID] || !knownCloudEntry(&file) {
				return nil, i18n.New("云端目录在扫描期间发生变化，请重新核对")
			}
			seenIDs[file.ID] = true
			// Preserve the root credential directory's name for collision checks.
			out = append(out, syncNode(file))
		}
		if page.NextPageToken == "" {
			if _, err := b.folder(ctx, parentID, nil); err != nil {
				return nil, err
			}
			return out, nil
		}
		if seenTokens[page.NextPageToken] {
			return nil, i18n.New("云端目录列表未完整获取，本次暂不同步")
		}
		seenTokens[page.NextPageToken] = true
		params.PageToken = page.NextPageToken
	}
}

func sameSyncVersion(want, got foldersync.Node) bool {
	return want.ID == got.ID && want.ParentID == got.ParentID && want.Name == got.Name &&
		want.Directory == got.Directory && want.Size == got.Size && (want.Version == "" || want.Version == got.Version)
}

func (b *syncDriveBackend) current(ctx context.Context, node foldersync.Node) (foldersync.Node, error) {
	if node.ID == "" {
		return foldersync.Node{}, foldersync.ErrChanged
	}
	got, err := b.prove(ctx, node.ID, node.ParentID, nil)
	if err != nil {
		return foldersync.Node{}, err
	}
	if !sameSyncVersion(node, got) {
		b.d.log.Debug("sync: entry version changed", "id", node.ID, "expected", node.Version, "actual", got.Version, "nameChanged", node.Name != got.Name, "parentChanged", node.ParentID != got.ParentID, "sizeChanged", node.Size != got.Size, "phaseBefore", node.Phase, "phaseAfter", got.Phase, "modifiedBefore", node.Modified, "modifiedAfter", got.Modified)
		return foldersync.Node{}, errors.Join(foldersync.ErrChanged, i18n.New("文件刚刚发生变动，原文件未修改，请重新扫描"))
	}
	return got, nil
}

func (b *syncDriveBackend) Hash(ctx context.Context, node foldersync.Node) (string, error) {
	if node.Directory {
		_, err := b.current(ctx, node)
		return "", err
	}
	base := filepath.Join(b.d.configDir, "folder-sync", "checks")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(base, "content-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "content")
	if err := b.Download(ctx, node, path, filepath.Join(dir, "checkpoint"), "hash-"+filepath.Base(dir), nil); err != nil {
		return "", err
	}
	hash, err := syncfs.Hash(ctx, path)
	if err != nil {
		return "", err
	}
	if _, err := b.current(ctx, node); err != nil {
		return "", err
	}
	return hash, nil
}

func (b *syncDriveBackend) Download(ctx context.Context, node foldersync.Node, path, checkpoint, operationID string, progress func(done, total int64)) error {
	queue, err := b.s.liveDownloads()
	if err != nil {
		return b.classify(err)
	}
	// Waiting for a transfer slot can outlive the original path. Check at
	// admission and again before the engine publishes the staged file.
	check := func() error {
		_, err := b.current(ctx, node)
		return err
	}
	err = queue.Receive(ctx, download.DirectRequest{
		ID: operationID, FileID: node.ID, Path: path, Checkpoint: checkpoint, Size: node.Size,
		ValidateDestination: check,
		VerifyComplete:      func(*os.File) error { return check() },
	}, func(task download.Task) {
		if progress != nil {
			progress(task.Done, task.Size)
		}
	})
	return b.classify(err)
}

func directUpload(request foldersync.UploadRequest) upload.DirectRequest {
	return upload.DirectRequest{
		ID: request.ID, Path: request.Path, ParentID: request.ParentID, Name: request.Name, Checkpoint: request.Checkpoint,
		SaveSlot: func(slot *drive.UploadSlot) error {
			grant, err := json.Marshal(slot.OSS)
			if err != nil {
				return err
			}
			return request.SaveSlot(slot.File.ID, grant)
		},
	}
}

func (b *syncDriveBackend) RecoverUpload(request foldersync.UploadRequest) error {
	req := directUpload(request)
	slot, err := upload.RecoverDirect(req)
	if err != nil {
		return errors.Join(foldersync.ErrUnknown, err)
	}
	if slot == nil {
		return nil
	}
	return req.SaveSlot(slot)
}

func (b *syncDriveBackend) Upload(ctx context.Context, request foldersync.UploadRequest, progress func(done, total int64)) (foldersync.Node, error) {
	queue, err := b.s.liveQueue()
	if err != nil {
		return foldersync.Node{}, b.classify(err)
	}
	var slot *drive.UploadSlot
	if request.FileID != "" {
		if len(request.Grant) == 0 {
			return foldersync.Node{}, errors.Join(foldersync.ErrUnknown, i18n.New("上传凭证不完整，已暂停自动重试"))
		}
		slot = &drive.UploadSlot{File: drive.File{ID: request.FileID}}
		if err := json.Unmarshal(request.Grant, &slot.OSS); err != nil {
			return foldersync.Node{}, errors.Join(foldersync.ErrUnknown, err)
		}
	}
	req := directUpload(request)
	req.Slot = slot
	req.BeforeCreate = func(ctx context.Context) error {
		if _, err := b.folder(ctx, request.ParentID, nil); err != nil {
			return err
		}
		if request.BeforeCreate != nil {
			return request.BeforeCreate(ctx)
		}
		return nil
	}
	if slot != nil {
		// Resuming a saved grant skips BeforeCreate. Recheck the slot after
		// queue admission, before sending bytes, even for an old journal.
		save := req.SaveSlot
		req.SaveSlot = func(slot *drive.UploadSlot) error {
			node, err := b.Get(ctx, slot.File.ID)
			if errors.Is(err, foldersync.ErrNotFound) {
				// Pending uploads may not be visible until completion.
				_, err = b.folder(ctx, request.ParentID, nil)
			} else if err == nil && (node.Directory || node.ParentID != request.ParentID || node.Name != request.Name) {
				return foldersync.ErrChanged
			}
			if err != nil {
				return err
			}
			return save(slot)
		}
	}
	fileID, err := queue.Send(ctx, req, func(task upload.Task) {
		if progress != nil {
			progress(task.Done, task.Size)
		}
	})
	if err != nil {
		if errors.Is(err, upload.ErrUnknown) {
			err = errors.Join(foldersync.ErrUnknown, err)
		}
		return foldersync.Node{ID: fileID}, b.classify(err)
	}
	// Sending every byte to OSS is not cloud completion. The final drive
	// object must be complete and its downloaded bytes must match the source.
	var node foldersync.Node
	deadline := time.NewTimer(taskWaitCap)
	defer deadline.Stop()
	for {
		node, err = b.Get(ctx, fileID)
		if err != nil {
			return node, errors.Join(foldersync.ErrUnknown, err)
		}
		if node.Phase == drive.PhaseComplete {
			break
		}
		if node.Phase == drive.PhaseError {
			return node, i18n.New("云端上传未完成，已保留旧版本")
		}
		select {
		case <-ctx.Done():
			return node, errors.Join(foldersync.ErrUnknown, ctx.Err())
		case <-deadline.C:
			return node, errors.Join(foldersync.ErrUnknown, i18n.New("云端尚未确认上传完成，已保留旧版本"))
		case <-time.After(taskPoll):
		}
	}
	if node.ParentID != request.ParentID || node.Name != request.Name {
		return node, errors.Join(foldersync.ErrUnknown, i18n.New("云端保存位置与预期不符，已保留双方版本"))
	}
	localHash, err := syncfs.Hash(ctx, request.Path)
	if err != nil {
		return node, err
	}
	node.Hash, err = b.Hash(ctx, node)
	if err != nil {
		return node, errors.Join(foldersync.ErrUnknown, err)
	}
	if node.Hash != localHash {
		return node, errors.Join(foldersync.ErrUnknown, i18n.New("同步文件内容核对不一致，旧版本已保留"))
	}
	requestSync(b.s)
	return node, nil
}

func (b *syncDriveBackend) availableName(ctx context.Context, parentID, exceptID string, names ...string) error {
	for i, name := range names {
		if invalidName(name) {
			return i18n.New("同步文件名无效，请先处理名称冲突")
		}
		names[i] = nameKey(name)
	}
	nodes, err := b.List(ctx, parentID)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if node.ID != exceptID && slices.Contains(names, nameKey(node.Name)) {
			return i18n.New("同步目标名称已被占用，未覆盖现有文件")
		}
	}
	return nil
}

func (b *syncDriveBackend) Mkdir(ctx context.Context, parentID, name, operationID string) (foldersync.Node, error) {
	if parentID == "" && syncfs.IsCredentialDir(name) {
		return foldersync.Node{}, foldersync.ErrPrivate
	}
	if err := b.availableName(ctx, parentID, "", name); err != nil {
		return foldersync.Node{}, err
	}
	client, err := b.client()
	if err != nil {
		return foldersync.Node{}, err
	}
	if err := ctx.Err(); err != nil {
		return foldersync.Node{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	file, err := client.CreateFolder(ctx, parentID, name)
	if err != nil {
		return foldersync.Node{}, b.mutationError(err)
	}
	node, err := b.Get(ctx, file.ID)
	if err == nil && (node.ParentID != parentID || node.Name != name || !node.Directory) {
		err = i18n.New("云端保存位置与预期不符，已保留双方版本")
	}
	if err != nil {
		return node, errors.Join(foldersync.ErrUnknown, err)
	}
	requestSync(b.s)
	return node, nil
}

func (b *syncDriveBackend) Rename(ctx context.Context, node foldersync.Node, name, operationID string) (foldersync.Node, error) {
	if node.Directory && node.ParentID == "" && syncfs.IsCredentialDir(name) {
		return foldersync.Node{}, foldersync.ErrPrivate
	}
	if _, err := b.current(ctx, node); err != nil {
		return foldersync.Node{}, err
	}
	if err := b.availableName(ctx, node.ParentID, node.ID, name); err != nil {
		return foldersync.Node{}, err
	}
	client, err := b.client()
	if err != nil {
		return foldersync.Node{}, err
	}
	if err := ctx.Err(); err != nil {
		return foldersync.Node{}, err
	}
	step, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	if _, err := client.Rename(step, node.ID, name); err != nil {
		return foldersync.Node{}, b.mutationError(err)
	}
	got, err := b.Get(ctx, node.ID)
	if err != nil || got.Name != name || got.ParentID != node.ParentID {
		return got, errors.Join(foldersync.ErrUnknown, err, i18n.New("云端尚未确认重命名成功，原文件未修改"))
	}
	requestSync(b.s)
	return got, nil
}

func (b *syncDriveBackend) Move(ctx context.Context, node foldersync.Node, parentID, name, operationID string) (foldersync.Node, error) {
	if node.Directory && parentID == "" && (syncfs.IsCredentialDir(name) || syncfs.IsCredentialDir(node.Name)) {
		return foldersync.Node{}, foldersync.ErrPrivate
	}
	if parentID == node.ParentID {
		return b.Rename(ctx, node, name, operationID)
	}
	if _, err := b.current(ctx, node); err != nil {
		return foldersync.Node{}, err
	}
	// Move applies the original name before rename, so both must be free.
	if err := b.availableName(ctx, parentID, node.ID, node.Name, name); err != nil {
		return foldersync.Node{}, err
	}
	client, err := b.client()
	if err != nil {
		return foldersync.Node{}, err
	}
	if err := ctx.Err(); err != nil {
		return foldersync.Node{}, err
	}
	step, cancel := context.WithTimeout(ctx, driveTimeout)
	task, err := client.BatchMove(step, []string{node.ID}, parentID)
	cancel()
	if err != nil {
		return foldersync.Node{}, b.mutationError(err)
	}
	if err := b.await(ctx, task); err != nil {
		return foldersync.Node{}, errors.Join(foldersync.ErrUnknown, err)
	}
	got, err := b.Get(ctx, node.ID)
	if err != nil || got.ParentID != parentID || got.Name != node.Name {
		return got, errors.Join(foldersync.ErrUnknown, err, i18n.New("云端尚未确认移动结果，已保留双方版本"))
	}
	if got.Name != name {
		return b.Rename(ctx, got, name, operationID)
	}
	requestSync(b.s)
	return got, nil
}

func (b *syncDriveBackend) await(ctx context.Context, taskID string) error {
	if taskID == "" {
		return nil
	}
	client, err := b.client()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, taskWaitCap)
	defer cancel()
	for {
		step, done := context.WithTimeout(ctx, driveTimeout)
		task, err := client.GetTask(step, taskID)
		done()
		if err != nil {
			return b.classify(err)
		}
		if task.Done() {
			if task.Phase != drive.PhaseComplete {
				return i18n.New("云端未确认同步是否完成，请重新核对")
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(taskPoll):
		}
	}
}

func (b *syncDriveBackend) Trash(ctx context.Context, node foldersync.Node, operationID string) error {
	if _, err := b.current(ctx, node); err != nil {
		return err
	}
	if node.Directory {
		children, err := b.List(ctx, node.ID)
		if err != nil {
			return err
		}
		if len(children) != 0 {
			return i18n.New("同步文件夹仍有内容，已保留且未删除")
		}
	}
	client, err := b.client()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	step, cancel := context.WithTimeout(ctx, driveTimeout)
	task, err := client.BatchTrash(step, []string{node.ID})
	cancel()
	if err != nil {
		return b.mutationError(err)
	}
	if err := b.await(ctx, task); err != nil {
		return errors.Join(foldersync.ErrUnknown, err)
	}
	trashed, err := b.Trashed(ctx, node.ID)
	if err != nil {
		return errors.Join(foldersync.ErrUnknown, err)
	}
	if trashed {
		requestSync(b.s)
		return nil
	}
	return errors.Join(foldersync.ErrUnknown, i18n.New("尚未在云端回收站中确认该项目，暂不标记为已删除"))
}

func (b *syncDriveBackend) Trashed(ctx context.Context, id string) (bool, error) {
	if !drive.ValidShareID(id) {
		return false, foldersync.ErrChanged
	}
	client, err := b.client()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	page, err := client.ListFiles(ctx, drive.ListFilesParams{ParentID: drive.WholeTree, Filters: drive.NewFilters().Eq("trashed", true).Eq("id", id), Limit: drive.MaxListLimit})
	if err != nil {
		return false, b.classify(err)
	}
	if len(page.Files) != 1 || page.NextPageToken != "" {
		return false, nil
	}
	file := &page.Files[0]
	if file.ID != id || !file.Trashed || !knownCloudEntry(file) || file.UserID != "" && file.UserID != b.user {
		return false, nil
	}
	if privateCloudFolder(file) {
		return false, foldersync.ErrPrivate
	}
	_, err = b.folder(ctx, file.ParentID, nil)
	return err == nil, err
}

package services

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/netproxy"
	"github.com/tonyflux/pkp/internal/upload"
)

const cloudConfigLimit = 16 * 1024

var (
	errCloudConfigAccount     = i18n.New("请选择云端配置所属账号")
	errCloudConfigIdentity    = i18n.New("账号身份发生变化，请重新登录后再试")
	errCloudConfigConflict    = i18n.New("云端 PKP 配置存在冲突，请先在 PikPak 中核对")
	errCloudConfigInvalid     = i18n.New("云端 PKP 配置无效或版本不受支持，原文件未修改")
	errCloudConfigOwner       = i18n.New("云端 PKP 配置不属于此 PikPak 账号，原文件未修改")
	errCloudConfigUnconfirmed = i18n.New("云端 PKP 配置尚未确认完成，请稍后重新查看；可能保留临时文件")
)

type CloudConfigStatus struct {
	AccountID   string `json:"accountId"`
	UserID      string `json:"userId"`
	Initialized bool   `json:"initialized"`
}

type cloudConfigDocument struct {
	Version      int    `json:"version"`
	PikPakUserID string `json:"pikpakUserId"`
}

type cloudConfigOperation struct {
	d          *DriveService
	s          *accountSession
	client     *drive.Client
	user       string
	generation uint64
}

// CloudConfig checks one saved account without writing anything to its drive.
func (d *DriveService) CloudConfig(ctx context.Context, account string) (CloudConfigStatus, error) {
	return d.cloudConfig(ctx, account, false)
}

// InitializeCloudConfig is an explicit opt-in; existing metadata is never rewritten.
func (d *DriveService) InitializeCloudConfig(ctx context.Context, account string) (CloudConfigStatus, error) {
	return d.cloudConfig(ctx, account, true)
}

func (d *DriveService) cloudConfig(ctx context.Context, account string, initialize bool) (CloudConfigStatus, error) {
	if account == "" {
		return CloudConfigStatus{}, errCloudConfigAccount
	}
	s, err := d.sessionFor(account)
	if err != nil {
		return CloudConfigStatus{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	s.cloudConfigMu.Lock()
	defer s.cloudConfigMu.Unlock()
	var status CloudConfigStatus
	err = d.doIn(ctx, s, func(ctx context.Context, client *drive.Client) error {
		s.mu.RLock()
		op := cloudConfigOperation{d: d, s: s, client: client, user: s.rec.UserID, generation: s.cloudConfigGeneration}
		s.mu.RUnlock()
		if err := op.live(ctx); err != nil {
			return err
		}
		folder, initialized, err := op.check(ctx)
		if err == nil && initialize && !initialized {
			initialized, err = op.initialize(ctx, folder)
		}
		if err != nil {
			return err
		}
		if err := op.live(ctx); err != nil {
			return err
		}
		status = CloudConfigStatus{AccountID: account, UserID: op.user, Initialized: initialized}
		return nil
	})
	return status, err
}

// A window switch is harmless. Removal, re-login and identity changes fence off
// subsequent requests and late results; requests already sent cannot be undone.
func (op *cloudConfigOperation) live(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	op.d.mu.RLock()
	present := op.d.byKeyLocked(op.s.key)
	op.s.mu.RLock()
	client, tokens, user, expired := op.s.client, op.s.tokens, op.s.rec.UserID, op.s.needsPassword
	generation := op.s.cloudConfigGeneration
	op.s.mu.RUnlock()
	op.d.mu.RUnlock()
	if present == nil {
		return errNoSuchAccount
	}
	if expired {
		return drive.ErrPasswordRequired
	}
	if present != op.s || client != op.client || tokens == nil || user == "" || user != op.user || generation != op.generation {
		return errCloudConfigIdentity
	}
	token, err := tokens.Current()
	if err != nil {
		return err
	}
	if token.UserID == "" || token.UserID != op.user {
		return errCloudConfigIdentity
	}
	return ctx.Err()
}

func (op *cloudConfigOperation) validate(file *drive.File, parent, name string) error {
	if file == nil || file.ID == "" || file.ParentID != parent || file.Name != name || file.Trashed {
		return errCloudConfigConflict
	}
	if file.UserID != "" && file.UserID != op.user {
		return errCloudConfigOwner
	}
	return nil
}

// Only matching entries are retained, including incomplete placeholders.
func (op *cloudConfigOperation) find(ctx context.Context, parent, name string) (*drive.File, error) {
	params := drive.ListFilesParams{ParentID: parent, Filters: drive.OnlyLive(), Limit: drive.MaxListLimit, Order: drive.OrderNameAsc}
	seen := map[string]bool{}
	var match *drive.File
	for {
		if err := op.live(ctx); err != nil {
			return nil, err
		}
		page, err := op.client.ListFiles(ctx, params)
		if err != nil {
			return nil, err
		}
		for _, file := range page.Files {
			if file.Name != name {
				continue
			}
			if match != nil {
				return nil, errCloudConfigConflict
			}
			if err := op.validate(&file, parent, name); err != nil {
				return nil, err
			}
			match = &file
		}
		if page.NextPageToken == "" {
			return match, nil
		}
		if seen[page.NextPageToken] {
			return nil, errCloudConfigConflict
		}
		seen[page.NextPageToken] = true
		params.PageToken = page.NextPageToken
	}
}

func (op *cloudConfigOperation) check(ctx context.Context) (folder string, initialized bool, err error) {
	dir, err := op.find(ctx, "", ".pkp")
	if err != nil || dir == nil {
		return "", false, err
	}
	if dir.Kind != drive.KindFolder {
		return "", false, errCloudConfigConflict
	}
	file, err := op.find(ctx, dir.ID, "account.json")
	if err != nil || file == nil {
		return dir.ID, false, err
	}
	if file.Kind != drive.KindFile {
		return dir.ID, false, errCloudConfigConflict
	}
	if file.Phase != drive.PhaseComplete {
		return dir.ID, false, errCloudConfigUnconfirmed
	}
	data, err := op.read(ctx, file.ID, dir.ID, "account.json")
	if err != nil {
		return dir.ID, false, err
	}
	var doc cloudConfigDocument
	if len(data) == 0 || json.Unmarshal(data, &doc) != nil || doc.Version != 1 || doc.PikPakUserID == "" {
		return dir.ID, false, errCloudConfigInvalid
	}
	if doc.PikPakUserID != op.user {
		return dir.ID, false, errCloudConfigOwner
	}
	return dir.ID, true, nil
}

func (op *cloudConfigOperation) read(ctx context.Context, id, parent, name string) ([]byte, error) {
	if err := op.live(ctx); err != nil {
		return nil, err
	}
	file, err := op.client.GetFile(ctx, id, drive.GetFileParams{Usage: drive.UsageFetch})
	if err != nil {
		return nil, err
	}
	if err := op.validate(file, parent, name); err != nil {
		return nil, err
	}
	if file.ID != id || file.Kind != drive.KindFile {
		return nil, errCloudConfigConflict
	}
	if file.Phase != drive.PhaseComplete || file.ContentLink() == "" {
		return nil, errCloudConfigUnconfirmed
	}
	if err := op.live(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, file.ContentLink(), nil)
	if err != nil {
		return nil, err
	}
	// Signed CDN URLs carry their own grant, never the account Authorization.
	resp, err := netproxy.Client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errCloudConfigUnconfirmed
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, cloudConfigLimit+1))
	if err != nil {
		return nil, errors.Join(errCloudConfigUnconfirmed, err)
	}
	if len(data) > cloudConfigLimit {
		return nil, errCloudConfigInvalid
	}
	return data, nil
}

func (op *cloudConfigOperation) initialize(ctx context.Context, folder string) (bool, error) {
	if folder == "" {
		if err := op.live(ctx); err != nil {
			return false, err
		}
		_, createErr := op.client.EnsureFolder(ctx, "", ".pkp")
		if createErr == nil {
			requestSync(op.s)
		} else if sessionEnded(createErr) {
			return false, createErr
		}
		// Even a lost response only permits discovery, never a second create.
		found, initialized, err := op.check(ctx)
		if err != nil {
			return false, errors.Join(err, createErr)
		}
		if initialized {
			return true, nil
		}
		if found == "" {
			return false, errors.Join(errCloudConfigUnconfirmed, createErr)
		}
		folder = found
	}
	data, err := json.Marshal(cloudConfigDocument{Version: 1, PikPakUserID: op.user})
	if err != nil {
		return false, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return false, err
	}
	name := ".account-" + hex.EncodeToString(random[:]) + ".tmp"
	if err := op.live(ctx); err != nil {
		return false, err
	}
	slot, err := op.client.CreateUpload(ctx, drive.UploadParams{ParentID: folder, Name: name, Size: int64(len(data))})
	if err != nil {
		if sessionEnded(err) {
			return false, err
		}
		_, initialized, checkErr := op.check(ctx)
		if checkErr != nil {
			return false, errors.Join(checkErr, err)
		}
		if initialized {
			return true, nil
		}
		return false, errors.Join(errCloudConfigUnconfirmed, err)
	}
	requestSync(op.s)
	if err := op.validate(&slot.File, folder, name); err != nil {
		return false, err
	}
	grant := slot.OSS
	if slot.File.Kind != drive.KindFile || grant == nil || grant.Endpoint == "" || grant.Bucket == "" || grant.Key == "" || grant.AccessKeyID == "" || grant.AccessKeySecret == "" || grant.SecurityToken == "" {
		return false, errCloudConfigUnconfirmed
	}
	if err := op.live(ctx); err != nil {
		return false, err
	}
	if err := upload.PutBytes(ctx, *grant, data); err != nil {
		return false, err
	}
	ticker := time.NewTicker(taskPoll)
	defer ticker.Stop()
	for {
		if err := op.live(ctx); err != nil {
			return false, err
		}
		file, err := op.client.GetFile(ctx, slot.File.ID, drive.GetFileParams{})
		if err != nil {
			return false, err
		}
		if err := op.validate(file, folder, name); err != nil {
			return false, err
		}
		if file.ID != slot.File.ID || file.Kind != drive.KindFile {
			return false, errCloudConfigConflict
		}
		if file.Phase == drive.PhaseComplete {
			break
		}
		if file.Phase == drive.PhaseError {
			return false, errCloudConfigUnconfirmed
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-ticker.C:
		}
	}
	stored, err := op.read(ctx, slot.File.ID, folder, name)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(stored, data) {
		return false, errCloudConfigInvalid
	}
	found, initialized, err := op.check(ctx)
	if err != nil || initialized {
		return initialized, err
	}
	if found != folder {
		return false, errCloudConfigConflict
	}
	if err := op.live(ctx); err != nil {
		return false, err
	}
	_, publishErr := op.client.Rename(ctx, slot.File.ID, "account.json")
	if publishErr == nil {
		requestSync(op.s)
	} else if sessionEnded(publishErr) {
		return false, publishErr
	}
	// A successful PATCH is not proof of a unique, readable canonical file.
	_, initialized, err = op.check(ctx)
	if err != nil {
		return false, errors.Join(err, publishErr)
	}
	if !initialized {
		return false, errors.Join(errCloudConfigUnconfirmed, publishErr)
	}
	requestSync(op.s)
	return true, nil
}

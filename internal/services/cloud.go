package services

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/netproxy"
	"github.com/tonyflux/pkp/internal/upload"
)

const cloudDocLimit = 16 * 1024

var (
	errCloudRequest  = i18n.New("PikPak 云盘请求失败，请稍后重试。无需删除 /.pkp 文件夹。")
	errCloudConflict = i18n.New("云盘 /.pkp 或其中的文件存在冲突，请核对名称、类型和所属账号，保留原文件。")

	errCloudInvalid     = errors.New("invalid cloud document")
	errCloudUnconfirmed = errors.New("unconfirmed cloud operation")
	errCloudIncomplete  = i18n.New("云端文件传输不完整，请稍后重试。请勿删除原文件。")
)

func cloudRequest(err error) error {
	if err == nil {
		return nil
	}
	return errors.Join(errCloudRequest, err)
}

type cloudOp struct {
	d          *DriveService
	s          *accountSession
	client     *drive.Client
	user       string
	generation uint64
	provenRoot string // full walk in this operation, not just an ID lookup
	stage      pendingStage
	stageHash  string // only from the GetFile whose bytes matched the upload
	docLimit   int    // larger only while reading or verifying a roaming snapshot
}

func (op *cloudOp) live(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	op.d.mu.RLock()
	present := op.d.byKeyLocked(op.s.key)
	op.s.mu.RLock()
	client, tokens, user, expired := op.s.client, op.s.tokens, op.s.rec.UserID, op.s.needsPassword
	generation := op.s.cloudGeneration
	op.s.mu.RUnlock()
	op.d.mu.RUnlock()
	if present == nil {
		return errNoSuchAccount
	}
	if expired {
		return drive.ErrPasswordRequired
	}
	if present != op.s || client != op.client || tokens == nil || user == "" || user != op.user || generation != op.generation {
		return errLicenseIdentity
	}
	token, err := tokens.CurrentContext(ctx)
	if err != nil {
		return err
	}
	if token.UserID == "" || token.UserID != op.user {
		return errLicenseIdentity
	}
	return ctx.Err()
}

func (op *cloudOp) validate(file *drive.File, parent, name string) error {
	if file == nil || !drive.ValidShareID(file.ID) || file.ParentID != parent || file.Name != name || !liveCloudEntry(file, op.user) {
		return errCloudConflict
	}
	return nil
}

// A single directory walk can supply both documents. A conflict in one
// must not prevent reading the other.
type cloudEntry struct {
	file *drive.File
	err  error
}

func (op *cloudOp) lookup(ctx context.Context, parent string, names map[string]*cloudEntry) error {
	return op.walkCloud(ctx, parent, func(file *drive.File) error {
		if entry := names[file.Name]; entry != nil {
			if entry.file != nil {
				entry.err = errCloudConflict
			} else {
				entry.file, entry.err = listedCloudFile(file), op.validate(file, parent, file.Name)
			}
		}
		return nil
	})
}

// Retain only the metadata we need, not the backing array of a whole page
// (including links, media and thumbnails for unrelated files).
func listedCloudFile(f *drive.File) *drive.File {
	return &drive.File{ID: f.ID, Name: f.Name, ParentID: f.ParentID, Kind: f.Kind, Phase: f.Phase,
		UserID: f.UserID, Hash: f.Hash, ModifiedTime: f.ModifiedTime}
}

func (op *cloudOp) walkCloud(ctx context.Context, parent string, visit func(*drive.File) error) error {
	// PikPak rejects name filters. Check exact names locally across all
	// pages: even a match on the first page can have a duplicate later.
	params := drive.ListFilesParams{ParentID: parent, Filters: drive.OnlyLive()}
	seen := map[string]bool{}
	for {
		if err := op.live(ctx); err != nil {
			return err
		}
		page, err := op.client.ListFiles(ctx, params)
		if err != nil {
			return cloudRequest(err)
		}
		// A protobuf gateway may omit the empty repeated field on a typed
		// fileList. An untyped empty object, null or a different kind isn't a list.
		if page.Kind != "drive#fileList" && (page.Kind != "" || page.Files == nil) {
			return errCloudRequest
		}
		for i := range page.Files {
			f := &page.Files[i]
			if f.Name == "" || f.ID == "" || f.Kind == "" {
				return errCloudRequest
			}
			if f.ParentID != parent {
				return errCloudConflict
			}
			if err := visit(&page.Files[i]); err != nil {
				return err
			}
		}
		if page.NextPageToken == "" {
			return nil
		}
		if seen[page.NextPageToken] {
			return errCloudRequest
		}
		seen[page.NextPageToken] = true
		params.PageToken = page.NextPageToken
	}
}

func (op *cloudOp) find(ctx context.Context, parent, name string) (*drive.File, error) {
	var e cloudEntry
	if err := op.lookup(ctx, parent, map[string]*cloudEntry{name: &e}); err != nil {
		return nil, err
	}
	return e.file, e.err
}

func (op *cloudOp) read(ctx context.Context, id, parent, name string) ([]byte, error) {
	if err := op.live(ctx); err != nil {
		return nil, err
	}
	file, err := op.client.GetFile(ctx, id, drive.GetFileParams{Usage: drive.UsageFetch})
	if err != nil {
		return nil, cloudRequest(err)
	}
	if err := op.validate(file, parent, name); err != nil {
		return nil, err
	}
	if file.ID != id || file.Kind != drive.KindFile {
		return nil, errCloudConflict
	}
	return op.download(ctx, file)
}

func (op *cloudOp) download(ctx context.Context, file *drive.File) ([]byte, error) {
	if file.Phase != drive.PhaseComplete {
		return nil, errCloudUnconfirmed
	}
	link := file.ContentLink()
	if link == "" {
		return nil, errCloudRequest
	}
	if err := op.live(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, cloudRequest(err)
	}
	if req.URL.Hostname() == "" {
		return nil, errCloudRequest
	}
	if !pkpTransportAllowed(req.URL, op.d.opts.APIBaseURL) {
		return nil, errCloudUnconfirmed
	}
	client := *netproxy.Client()
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !pkpTransportAllowed(next.URL, op.d.opts.APIBaseURL) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, cloudRequest(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 3 { // Redirect rejected by the transport policy.
		return nil, errCloudUnconfirmed
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, errLicenseRateLimited
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, errCloudRequest
	}
	limit := max(cloudDocLimit, op.docLimit)
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, errCloudIncomplete
	}
	if err != nil {
		return nil, cloudRequest(err)
	}
	if len(data) > limit {
		return nil, errCloudInvalid
	}
	n := len(data)
	if file.Size > 0 && int64(file.Size) != int64(n) {
		return nil, errCloudIncomplete
	}
	// A 206 is usable only if every byte belongs to this one response.
	ranges := resp.Header.Values("Content-Range")
	if resp.StatusCode == http.StatusPartialContent || len(ranges) > 0 {
		if n == 0 || len(ranges) != 1 || !strings.EqualFold(ranges[0], fmt.Sprintf("bytes 0-%d/%d", n-1, n)) {
			return nil, errCloudIncomplete
		}
	}
	return data, nil
}

// Only after an authoritative lookup returned no folder. EnsureFolder also
// returns the existing folder if another device has created it since then.
func (op *cloudOp) ensureRootFolder(ctx context.Context) (string, error) {
	if err := op.live(ctx); err != nil {
		return "", err
	}
	dir, err := op.client.EnsureFolder(ctx, "", ".pkp")
	if err != nil {
		return "", cloudRequest(err)
	}
	requestSync(op.s)
	if err := op.validate(dir, "", ".pkp"); err != nil {
		return "", err
	}
	if !dir.IsFolder() {
		return "", errCloudConflict
	}
	if err := op.confirmRoot(ctx, dir.ID); err != nil {
		return "", err
	}
	return dir.ID, nil
}

// The original directory may have moved or been renamed during an upload.
func (op *cloudOp) checkFolder(ctx context.Context, folder string) error {
	if err := op.live(ctx); err != nil {
		return err
	}
	dir, err := exactCloudEntry(ctx, op.client, op.user, folder, "")
	if err == errCloudMetadata {
		return errCloudConflict
	}
	if err != nil {
		return cloudRequest(err)
	}
	if dir.Name != ".pkp" || !privateCloudFolder(dir) {
		return errCloudConflict
	}
	return op.live(ctx)
}

func (op *cloudOp) uploadStaged(ctx context.Context, folder, prefix string, data []byte) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	name := prefix + hex.EncodeToString(random[:]) + ".tmp"
	if err := op.checkFolder(ctx, folder); err != nil {
		return "", err
	}
	op.stage = pendingStage{Folder: folder, Name: name}
	if err := op.saveStage(); err != nil {
		op.stage = pendingStage{}
		return "", err
	}
	slot, err := op.client.CreateUpload(ctx, drive.UploadParams{ParentID: folder, Name: name, Size: int64(len(data))})
	if err != nil {
		if sessionEnded(err) {
			return "", err
		}
		return "", cloudRequest(err)
	}
	requestSync(op.s)
	if err := op.validate(&slot.File, folder, name); err != nil {
		return "", err
	}
	// Keep the exact slot until publication is confirmed. Never remove a
	// renamed file, even when the rename response was lost.
	op.stage.ID = slot.File.ID
	if err := op.saveStage(); err != nil {
		return "", err
	}
	grant := slot.OSS
	if slot.File.Kind != drive.KindFile || grant == nil || grant.Endpoint == "" || grant.Bucket == "" || grant.Key == "" || grant.AccessKeyID == "" || grant.AccessKeySecret == "" || grant.SecurityToken == "" {
		return "", errCloudUnconfirmed
	}
	if err := op.live(ctx); err != nil {
		return "", err
	}
	// OSS also accepts a bare host. Keep its secure default explicit.
	if !strings.Contains(grant.Endpoint, "://") {
		grant.Endpoint = "https://" + grant.Endpoint
	}
	endpoint, err := url.Parse(grant.Endpoint)
	if err != nil || !pkpTransportAllowed(endpoint, op.d.opts.APIBaseURL) {
		return "", errCloudUnconfirmed
	}
	if err := upload.PutBytes(ctx, *grant, data); err != nil {
		return "", cloudRequest(err)
	}
	ticker := time.NewTicker(taskPoll)
	defer ticker.Stop()
	for {
		if err := op.live(ctx); err != nil {
			return "", err
		}
		file, err := op.client.GetFile(ctx, slot.File.ID, drive.GetFileParams{Usage: drive.UsageFetch})
		if err != nil {
			return "", cloudRequest(err)
		}
		if err := op.validate(file, folder, name); err != nil {
			return "", err
		}
		if file.ID != slot.File.ID || file.Kind != drive.KindFile {
			return "", errCloudConflict
		}
		if file.Phase == drive.PhaseComplete {
			stored, err := op.download(ctx, file)
			if err != nil {
				return "", err
			}
			if !bytes.Equal(stored, data) {
				return "", errCloudUnconfirmed
			}
			op.stageHash = file.Hash
			return file.ID, nil
		}
		if file.Phase == drive.PhaseError {
			return "", errCloudUnconfirmed
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func (op *cloudOp) waitTask(ctx context.Context, taskID string) error {
	ticker := time.NewTicker(taskPoll)
	defer ticker.Stop()
	for {
		if err := op.live(ctx); err != nil {
			return err
		}
		task, err := op.client.GetTask(ctx, taskID)
		if err != nil {
			return cloudRequest(err)
		}
		if task.Done() {
			if task.Phase != drive.PhaseComplete {
				return errCloudUnconfirmed
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func cloudRequestFailed(err error) bool {
	var api *drive.APIError
	return errors.Is(err, errCloudRequest) || errors.Is(err, errCloudIncomplete) || errors.As(err, &api)
}

// Preserve session and throttling errors even when a directory read wraps them.
func cloudRequestError(err, fallback error) error {
	switch {
	case drive.IsUnauthorized(err):
		return errLicenseIdentity
	case drive.IsQuotaExceeded(err):
		return errLicenseRateLimited
	case errors.Is(err, context.Canceled):
		return cloudContextError{context.Canceled}
	case errors.Is(err, context.DeadlineExceeded):
		return cloudContextError{context.DeadlineExceeded}
	case errors.Is(err, errCloudIncomplete):
		return errCloudIncomplete
	case errors.Is(err, errCloudConflict):
		return errCloudConflict
	case cloudRequestFailed(err):
		return errCloudRequest
	default:
		return fallback
	}
}

type cloudContextError struct{ error }

func (e cloudContextError) Unwrap() error { return e.error }
func (e cloudContextError) Error() string {
	if e.error == context.Canceled {
		return i18n.T("请求已取消")
	}
	return i18n.T("请求超时")
}

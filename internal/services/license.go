package services

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/netproxy"
	"github.com/tonyflux/pkp/internal/upload"
)

const (
	licenseFileName    = "license.json"
	cloudDocLimit      = 16 * 1024
	licenseAPIResponse = 64 * 1024
)

var (
	errLicenseAccount       = i18n.New("请选择许可证所属账号")
	errLicenseCodeRequired  = i18n.New("请输入有效的激活码")
	errLicenseIdentity      = i18n.New("账号身份发生变化，请重新登录后再试")
	errLicenseNotConfigured = i18n.New("当前构建未配置许可证校验服务或公钥")
	errLicenseInvalid       = i18n.New("云端或本地 PKP 许可证无效，签名校验未通过")
	errLicenseOwner         = i18n.New("PKP 许可证绑定的 PikPak 账号与当前账号不符")
	errLicenseExpired       = i18n.New("PKP 许可证已过期")
	errLicenseRevoked       = i18n.New("PKP 许可证已被吊销")
	errLicenseDeviceLimit   = i18n.New("已达到该许可证的最大激活设备数上限")
	errLicenseInvalidCode   = i18n.New("激活码无效")
	errLicenseCodeUsed      = i18n.New("激活码已被使用")
	errLicenseCodeExpired   = i18n.New("激活码已过期")
	errLicenseRateLimited   = i18n.New("请求过于频繁，请稍后再试")
	errLicenseConflict      = i18n.New("云端 PKP 许可证文件存在冲突，请先在 PikPak 中核对")
	errLicenseUnconfirmed   = i18n.New("云端 PKP 许可证尚未确认完成，请稍后重新检查")
	errLicenseSave          = i18n.New("无法保存许可证校验结果，请检查本机存储后重试")
)

func (d *DriveService) licenseConfigured() bool {
	return d.licenseAPI != "" && len(d.licenseKey) == ed25519.PublicKeySize
}

// LicenseDocument is the signed roaming credential stored at /.pkp/license.json
// and cached per account in license-<key>.json.
type LicenseDocument struct {
	Version      int      `json:"version"`
	LicenseID    string   `json:"licenseId"`
	PikPakUserID string   `json:"pikpakUserId"`
	Tier         string   `json:"tier"`
	Features     []string `json:"features"`
	IssuedAt     string   `json:"issuedAt"`
	ExpiresAt    string   `json:"expiresAt"`
	RoamToken    string   `json:"roamToken"`
	Signature    string   `json:"signature"`
}

// LicenseStatus describes one PikPak account's verified PKP license state.
type LicenseStatus struct {
	AccountID       string   `json:"accountId"`
	UserID          string   `json:"userId"`
	Active          bool     `json:"active"`
	Source          string   `json:"source"`
	LicenseID       string   `json:"licenseId"`
	Tier            string   `json:"tier"`
	Features        []string `json:"features"`
	IssuedAt        string   `json:"issuedAt"`
	ExpiresAt       string   `json:"expiresAt"`
	VerifiedMode    string   `json:"verifiedMode"`
	CloudSaved      bool     `json:"cloudSaved"`
	CloudError      string   `json:"cloudError,omitempty"`
	LocalSaveFailed bool     `json:"localSaveFailed,omitempty"`
	DeviceCount     int      `json:"deviceCount"`
	MaxDevices      int      `json:"maxDevices"`
}

type licenseAPIError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type licenseActivateResponse struct {
	License     LicenseDocument `json:"license"`
	DeviceCount int             `json:"deviceCount"`
	MaxDevices  int             `json:"maxDevices"`
}

type licenseVerifyResponse struct {
	Valid       *bool    `json:"valid"`
	Tier        string   `json:"tier"`
	Features    []string `json:"features"`
	ExpiresAt   string   `json:"expiresAt"`
	DeviceCount int      `json:"deviceCount"`
	MaxDevices  int      `json:"maxDevices"`
}

type cloudOp struct {
	d          *DriveService
	s          *accountSession
	client     *drive.Client
	user       string
	generation uint64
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
	if file == nil || file.ID == "" || file.ParentID != parent || file.Name != name || file.Trashed {
		return errLicenseConflict
	}
	if file.UserID != "" && file.UserID != op.user {
		return errLicenseOwner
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
				entry.err = errLicenseConflict
			} else {
				entry.file, entry.err = file, op.validate(file, parent, file.Name)
			}
		}
		return nil
	})
}

func (op *cloudOp) walkCloud(ctx context.Context, parent string, visit func(*drive.File) error) error {
	params := drive.ListFilesParams{ParentID: parent, Filters: drive.OnlyLive()}
	// Restrict large root listings. Some gateways ignore unknown filters;
	// still check each exact name and every page for conflicts. Never create
	// based solely on an empty result from a filtered query.
	if parent == "" {
		params.Filters.Eq("name", ".pkp")
	}
	seen := map[string]bool{}
	for {
		if err := op.live(ctx); err != nil {
			return err
		}
		page, err := op.client.ListFiles(ctx, params)
		if params.Filters["name"] != nil && params.PageToken == "" {
			var api *drive.APIError
			if (errors.As(err, &api) && api.Status == http.StatusBadRequest) || (err == nil && len(page.Files) == 0 && page.NextPageToken == "") {
				delete(params.Filters, "name")
				continue
			}
		}
		if err != nil {
			return err
		}
		for i := range page.Files {
			if err := visit(&page.Files[i]); err != nil {
				return err
			}
		}
		if page.NextPageToken == "" {
			return nil
		}
		if seen[page.NextPageToken] {
			return errLicenseUnconfirmed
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
		return nil, err
	}
	if err := op.validate(file, parent, name); err != nil {
		return nil, err
	}
	if file.ID != id || file.Kind != drive.KindFile {
		return nil, errLicenseConflict
	}
	return op.download(ctx, file)
}

func (op *cloudOp) download(ctx context.Context, file *drive.File) ([]byte, error) {
	if file.Phase != drive.PhaseComplete || file.ContentLink() == "" {
		return nil, errLicenseUnconfirmed
	}
	if err := op.live(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, file.ContentLink(), nil)
	if err != nil {
		return nil, err
	}
	if !pkpTransportAllowed(req.URL, op.d.opts.APIBaseURL) {
		return nil, errLicenseUnconfirmed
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
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errLicenseUnconfirmed
	}
	limit := max(cloudDocLimit, op.docLimit)
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, errors.Join(errLicenseUnconfirmed, err)
	}
	if len(data) > limit {
		return nil, errLicenseInvalid
	}
	return data, nil
}

func (op *cloudOp) rootFolder(ctx context.Context, create bool) (string, error) {
	dir, err := op.find(ctx, "", ".pkp")
	if err != nil {
		return "", err
	}
	if dir == nil {
		if !create {
			return "", nil
		}
		return op.ensureRootFolder(ctx)
	}
	if !dir.IsFolder() {
		return "", errLicenseConflict
	}
	return dir.ID, nil
}

// Only after an authoritative lookup returned no folder. EnsureFolder also
// returns the existing folder if another device has created it since then.
func (op *cloudOp) ensureRootFolder(ctx context.Context) (string, error) {
	if err := op.live(ctx); err != nil {
		return "", err
	}
	dir, err := op.client.EnsureFolder(ctx, "", ".pkp")
	if err != nil {
		return "", err
	}
	requestSync(op.s)
	if err := op.validate(dir, "", ".pkp"); err != nil {
		return "", err
	}
	if !dir.IsFolder() {
		return "", errLicenseConflict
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
		return errLicenseConflict
	}
	if err != nil {
		return err
	}
	if !privateCloudFolder(dir) {
		return errLicenseConflict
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
		return "", errors.Join(errLicenseUnconfirmed, err)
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
		return "", errLicenseUnconfirmed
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
		return "", errLicenseUnconfirmed
	}
	if err := upload.PutBytes(ctx, *grant, data); err != nil {
		return "", err
	}
	ticker := time.NewTicker(taskPoll)
	defer ticker.Stop()
	for {
		if err := op.live(ctx); err != nil {
			return "", err
		}
		file, err := op.client.GetFile(ctx, slot.File.ID, drive.GetFileParams{Usage: drive.UsageFetch})
		if err != nil {
			return "", err
		}
		if err := op.validate(file, folder, name); err != nil {
			return "", err
		}
		if file.ID != slot.File.ID || file.Kind != drive.KindFile {
			return "", errLicenseConflict
		}
		if file.Phase == drive.PhaseComplete {
			stored, err := op.download(ctx, file)
			if err != nil {
				return "", err
			}
			if !bytes.Equal(stored, data) {
				return "", errLicenseUnconfirmed
			}
			op.stageHash = file.Hash
			return file.ID, nil
		}
		if file.Phase == drive.PhaseError {
			return "", errLicenseUnconfirmed
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func normalizeLicenseFeatures(features []string) ([]string, error) {
	seen := make(map[string]struct{}, len(features))
	out := make([]string, 0, len(features))
	for _, raw := range features {
		f := strings.TrimSpace(raw)
		if f == "" || strings.ContainsAny(f, "\n\r,") {
			return nil, errLicenseInvalid
		}
		if _, ok := seen[f]; ok {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	slices.Sort(out)
	return out, nil
}

func canonicalLicensePayload(doc LicenseDocument) ([]byte, error) {
	if doc.Version != 1 {
		return nil, errLicenseInvalid
	}
	fields := []string{doc.LicenseID, doc.PikPakUserID, doc.Tier, doc.IssuedAt, doc.ExpiresAt, doc.RoamToken}
	for _, f := range fields {
		if f == "" || strings.ContainsAny(f, "\n\r") {
			return nil, errLicenseInvalid
		}
	}
	features, err := normalizeLicenseFeatures(doc.Features)
	if err != nil {
		return nil, err
	}
	payload := strings.Join([]string{
		"pkp-license-v1",
		strconv.Itoa(doc.Version),
		doc.LicenseID,
		doc.PikPakUserID,
		doc.Tier,
		strings.Join(features, ","),
		doc.IssuedAt,
		doc.ExpiresAt,
		doc.RoamToken,
	}, "\n")
	return []byte(payload), nil
}

func verifyLicenseDocument(doc LicenseDocument, expectedUserID string, pub ed25519.PublicKey, now time.Time) error {
	if len(pub) != ed25519.PublicKeySize {
		return errLicenseNotConfigured
	}
	if expectedUserID == "" || doc.PikPakUserID == "" {
		return errLicenseInvalid
	}
	if doc.PikPakUserID != expectedUserID {
		return errLicenseOwner
	}
	payload, err := canonicalLicensePayload(doc)
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(doc.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, payload, sig) {
		return errLicenseInvalid
	}
	issuedAt, err := time.Parse(time.RFC3339Nano, doc.IssuedAt)
	if err != nil {
		return errLicenseInvalid
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, doc.ExpiresAt)
	if err != nil || !expiresAt.After(issuedAt) {
		return errLicenseInvalid
	}
	if !now.Before(expiresAt) {
		return errLicenseExpired
	}
	return nil
}

func (d *DriveService) licenseHTTPClient() *http.Client {
	if d.licenseHTTP != nil {
		return d.licenseHTTP
	}
	return netproxy.Client()
}

func (d *DriveService) licenseClock() time.Time {
	if d.licenseNow != nil {
		return d.licenseNow()
	}
	return time.Now()
}

func (d *DriveService) licensePath(key string) (string, bool) {
	if d.configErr != nil || key == "" {
		return "", false
	}
	return d.accountFile(key, "license-", ".json"), true
}

func (d *DriveService) readLocalLicense(key string) (*LicenseDocument, error) {
	path, ok := d.licensePath(key)
	if !ok {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc LicenseDocument
	if len(bytes.TrimSpace(data)) == 0 || json.Unmarshal(data, &doc) != nil {
		return nil, errLicenseInvalid
	}
	return &doc, nil
}

func (d *DriveService) writeLocalLicense(key string, doc LicenseDocument) error {
	path, ok := d.licensePath(key)
	if !ok {
		return nil
	}
	return writeLicenseJSONFile(path, doc)
}

func writeLicenseJSONFile(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (d *DriveService) removeLocalLicense(key string) {
	if path, ok := d.licensePath(key); ok {
		_ = os.Remove(path)
		_ = os.Remove(path + ".tmp")
	}
}

// Fence the actual file mutation against removal or reauthentication, not
// just the preceding network operation. A nil document drops the cache.
func (op *cloudOp) cacheLicense(doc *LicenseDocument) error {
	s := op.s
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.client != op.client || s.cloudGeneration != op.generation {
		return errLicenseIdentity
	}
	if doc == nil {
		op.d.removeLocalLicense(s.key)
		return nil
	}
	if err := op.d.writeLocalLicense(s.key, *doc); err != nil {
		return errLicenseSave
	}
	return nil
}

func (d *DriveService) licenseDeviceID() (string, error) {
	if d.configErr != nil {
		return "", d.configErr
	}
	d.accountsMu.Lock()
	defer d.accountsMu.Unlock()
	path := filepath.Join(d.configDir, "license-device")
	if raw, err := os.ReadFile(path); err == nil {
		id := strings.TrimSpace(string(raw))
		if len(id) >= 16 && len(id) <= 64 {
			return id, nil
		}
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	id := "dev_" + hex.EncodeToString(b[:])
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(id), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return id, nil
}

func mapLicenseServerError(code string) error {
	switch code {
	case "invalid_code":
		return errLicenseInvalidCode
	case "code_used":
		return errLicenseCodeUsed
	case "code_expired":
		return errLicenseCodeExpired
	case "license_revoked":
		return errLicenseRevoked
	case "license_expired":
		return errLicenseExpired
	case "owner_mismatch":
		return errLicenseOwner
	case "device_limit":
		return errLicenseDeviceLimit
	case "rate_limited":
		return errLicenseRateLimited
	case "invalid_token":
		return errLicenseInvalid
	default:
		return errLicenseInvalid
	}
}

func postPKPJSON(ctx context.Context, client *http.Client, endpoint string, reqBody, out any) (int, string, error) {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	// Never forward a roaming credential or activation code via a 307/308.
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, licenseAPIResponse))
	if err != nil {
		return resp.StatusCode, "", err
	}
	if resp.StatusCode/100 != 2 {
		var apiErr licenseAPIError
		if json.Unmarshal(body, &apiErr) != nil {
			apiErr.Error = "" // Never act on a partially decoded denial.
		}
		return resp.StatusCode, apiErr.Error, fmt.Errorf("PKP server HTTP %d", resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return resp.StatusCode, "", err
		}
	}
	return resp.StatusCode, "", nil
}

// A server denial is authoritative, unlike a damaged copy on disk or Drive.
type licenseDenial string

func (e licenseDenial) Unwrap() error { return mapLicenseServerError(string(e)) }
func (e licenseDenial) Error() string { return e.Unwrap().Error() }

func (e licenseDenial) invalidatesCache() bool {
	return e == "invalid_token" || e == "license_revoked" || e == "license_expired" || e == "owner_mismatch" || e == "invalid_license"
}

func (d *DriveService) verifyLicenseOnline(ctx context.Context, op *cloudOp, doc LicenseDocument, account, source string, cloudSaved bool) (LicenseStatus, error) {
	if err := verifyLicenseDocument(doc, op.user, d.licenseKey, d.licenseClock()); err != nil {
		return LicenseStatus{}, err
	}
	if err := op.live(ctx); err != nil {
		return LicenseStatus{}, err
	}
	features, _ := normalizeLicenseFeatures(doc.Features)
	tier := doc.Tier
	expiresAt := doc.ExpiresAt
	verifiedMode := "offline"
	var deviceCount, maxDevices int

	if d.licenseAPI != "" {
		deviceID, devErr := d.licenseDeviceID()
		if devErr != nil {
			return LicenseStatus{}, devErr
		}
		var res licenseVerifyResponse
		code, errCode, postErr := postPKPJSON(ctx, d.licenseHTTPClient(), d.licenseAPI+"/v1/license/verify", map[string]string{
			"licenseId":    doc.LicenseID,
			"pikpakUserId": op.user,
			"roamToken":    doc.RoamToken,
			"deviceId":     deviceID,
		}, &res)
		if err := op.live(ctx); err != nil {
			return LicenseStatus{}, err
		}
		if postErr == nil && res.Valid == nil {
			return LicenseStatus{}, licenseDenial("")
		}
		if postErr == nil && !*res.Valid {
			errCode = "invalid_license"
		} else if postErr == nil && res.ExpiresAt != "" {
			expiry, err := time.Parse(time.RFC3339Nano, res.ExpiresAt)
			if err != nil {
				return LicenseStatus{}, licenseDenial("")
			}
			if !expiry.After(d.licenseClock()) {
				errCode = "license_expired"
			}
		}
		if postErr == nil && errCode == "" {
			verifiedMode = "online"
			deviceCount = res.DeviceCount
			maxDevices = res.MaxDevices
			if res.Tier != "" {
				tier = res.Tier
			}
			if res.ExpiresAt != "" {
				expiresAt = res.ExpiresAt
			}
			if len(res.Features) > 0 {
				if normalized, nErr := normalizeLicenseFeatures(res.Features); nErr == nil {
					features = normalized
				}
			}
		} else if code != http.StatusTooManyRequests && errCode != "rate_limited" && (code/100 == 2 || code/100 == 4) {
			denial := licenseDenial(errCode)
			if denial.invalidatesCache() || denial == "device_limit" {
				op.recordLicenseDecision(&doc, denial)
			}
			if source == "local" && denial.invalidatesCache() {
				if err := op.cacheLicense(nil); err != nil {
					return LicenseStatus{}, err
				}
			}
			return LicenseStatus{}, denial
		}
	}

	if verifiedMode == "online" {
		op.recordLicenseDecision(&doc, "")
	} else if denial := op.deniedLicense(&doc); denial != "" {
		return LicenseStatus{}, denial
	}
	return LicenseStatus{
		AccountID:       account,
		UserID:          op.user,
		Active:          true,
		Source:          source,
		LicenseID:       doc.LicenseID,
		Tier:            tier,
		Features:        features,
		IssuedAt:        doc.IssuedAt,
		ExpiresAt:       expiresAt,
		VerifiedMode:    verifiedMode,
		CloudSaved:      cloudSaved,
		LocalSaveFailed: op.s.licenseDenialsDirty,
		DeviceCount:     deviceCount,
		MaxDevices:      maxDevices,
	}, nil
}

// CheckLicense inspects the account's /.pkp/license.json (read-only on PikPak)
// and falls back to the local license cache, verifying the Ed25519 signature,
// PikPak user_id binding, expiry, and optionally online device/revocation state.
// Free users with no license experience zero cloud writes.
func (d *DriveService) CheckLicense(ctx context.Context, account string) (LicenseStatus, error) {
	if account == "" {
		return LicenseStatus{}, errLicenseAccount
	}
	s, err := d.sessionFor(account)
	if err != nil {
		return LicenseStatus{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	s.licenseMu.Lock()
	defer s.licenseMu.Unlock()

	var status LicenseStatus
	err = d.doIn(ctx, s, func(ctx context.Context, client *drive.Client) error {
		s.mu.RLock()
		op := cloudOp{d: d, s: s, client: client, user: s.rec.UserID, generation: s.cloudGeneration}
		s.mu.RUnlock()
		folder, err := op.rootFolder(ctx, false)
		var file *drive.File
		if err == nil && folder != "" {
			file, err = op.find(ctx, folder, licenseFileName)
		}
		status, err = op.checkLicense(ctx, folder, file, err)
		return err
	})
	return status, s.licenseResultError(err)
}

func (op *cloudOp) checkLicense(ctx context.Context, folder string, file *drive.File, cloudErr error) (LicenseStatus, error) {
	var doc *LicenseDocument
	if cloudErr == nil && file != nil {
		doc, cloudErr = op.readCloudLicense(ctx, folder, file)
	}
	if cloudErr != nil && (licenseSessionError(cloudErr) || drive.IsQuotaExceeded(cloudErr) || errors.Is(cloudErr, errLicenseRateLimited)) {
		return LicenseStatus{}, cloudErr
	}
	if err := op.live(ctx); err != nil {
		return LicenseStatus{}, err
	}
	st, err := op.recoverLicense(ctx, doc)
	if cloudErr == nil || err != nil {
		return st, err
	}
	cloudErr = licenseError(cloudErr)
	if !st.Active {
		return LicenseStatus{}, cloudErr
	}
	st.CloudError = cloudErr.Error()
	return st, nil
}

func (s *accountSession) licenseResultError(err error) error {
	if _, denied := err.(licenseDenial); denied && s.licenseDenialsDirty {
		return errors.Join(licenseError(err), errLicenseSave)
	}
	return licenseError(err)
}

// Only return localized sentinels to Wails. Transport errors can contain a
// signed URL, an OSS grant or an untrusted server response, even when wrapped.
func licenseError(err error) error {
	if err == nil {
		return nil
	}
	for _, known := range []error{
		drive.ErrPasswordRequired, drive.ErrNoCredentials, errNoSuchAccount, errLicenseIdentity,
		errLicenseNotConfigured, errLicenseRevoked, errLicenseExpired, errLicenseOwner,
		errLicenseDeviceLimit, errLicenseInvalidCode, errLicenseCodeUsed, errLicenseCodeExpired,
		errLicenseInvalid, errLicenseRateLimited, errLicenseConflict, errLicenseSave,
	} {
		if errors.Is(err, known) {
			return known
		}
	}
	switch {
	case drive.IsUnauthorized(err):
		return errLicenseIdentity
	case drive.IsQuotaExceeded(err):
		return errLicenseRateLimited
	case errors.Is(err, context.Canceled):
		return licenseContextError{context.Canceled}
	case errors.Is(err, context.DeadlineExceeded):
		return licenseContextError{context.DeadlineExceeded}
	default:
		return errLicenseUnconfirmed
	}
}

type licenseContextError struct{ error }

func (e licenseContextError) Unwrap() error { return e.error }
func (e licenseContextError) Error() string {
	if e.error == context.Canceled {
		return i18n.T("请求已取消")
	}
	return i18n.T("请求超时")
}

func licenseSessionError(err error) bool {
	return licenseAccountError(err) || errors.Is(err, context.Canceled)
}

func licenseAccountError(err error) bool {
	return sessionEnded(err) || drive.IsUnauthorized(err) || errors.Is(err, errNoSuchAccount) || errors.Is(err, errLicenseIdentity)
}

func (op *cloudOp) readCloudLicense(ctx context.Context, folder string, file *drive.File) (*LicenseDocument, error) {
	if file.Kind != drive.KindFile {
		return nil, errLicenseConflict
	}
	if file.Phase != drive.PhaseComplete {
		return nil, errLicenseUnconfirmed
	}
	raw, err := op.read(ctx, file.ID, folder, licenseFileName)
	if err != nil {
		return nil, err
	}
	var doc LicenseDocument
	if json.Unmarshal(raw, &doc) != nil {
		return nil, errLicenseInvalid
	}
	return &doc, nil
}

// ActivateLicense exchanges an activation or rebind code with the PKP license
// server, verifies the returned Ed25519 signature and user_id locally, stores
// it locally, and optionally saves /.pkp/license.json to the account's PikPak drive.
func (d *DriveService) ActivateLicense(ctx context.Context, account, code string, saveToCloud bool) (LicenseStatus, error) {
	if account == "" {
		return LicenseStatus{}, errLicenseAccount
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return LicenseStatus{}, errLicenseCodeRequired
	}
	if !d.licenseConfigured() {
		return LicenseStatus{}, errLicenseNotConfigured
	}
	s, err := d.sessionFor(account)
	if err != nil {
		return LicenseStatus{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	s.licenseMu.Lock()
	defer s.licenseMu.Unlock()

	var status LicenseStatus
	err = d.doIn(ctx, s, func(ctx context.Context, client *drive.Client) error {
		s.mu.RLock()
		op := cloudOp{d: d, s: s, client: client, user: s.rec.UserID, generation: s.cloudGeneration}
		s.mu.RUnlock()
		if err := op.live(ctx); err != nil {
			return err
		}

		if err := op.loadLicenseDenials(); err != nil {
			return err
		}
		deviceID, devErr := d.licenseDeviceID()
		if devErr != nil {
			return devErr
		}
		var res licenseActivateResponse
		httpCode, errCode, postErr := postPKPJSON(ctx, d.licenseHTTPClient(), d.licenseAPI+"/v1/license/activate", map[string]string{
			"code":         code,
			"pikpakUserId": op.user,
			"deviceId":     deviceID,
		}, &res)
		if postErr != nil {
			if httpCode == http.StatusTooManyRequests || errCode == "rate_limited" {
				return errLicenseRateLimited
			}
			if httpCode >= 400 && httpCode < 500 && errCode != "" {
				return mapLicenseServerError(errCode)
			}
			return postErr
		}
		if err := verifyLicenseDocument(res.License, op.user, d.licenseKey, d.licenseClock()); err != nil {
			return err
		}
		if err := op.live(ctx); err != nil {
			return err
		}
		op.recordLicenseDecision(&res.License, "")
		if err := op.cacheLicense(&res.License); err != nil {
			return err
		}

		features, _ := normalizeLicenseFeatures(res.License.Features)
		status = LicenseStatus{
			AccountID:       account,
			UserID:          op.user,
			Active:          true,
			Source:          "local",
			LicenseID:       res.License.LicenseID,
			Tier:            res.License.Tier,
			Features:        features,
			IssuedAt:        res.License.IssuedAt,
			ExpiresAt:       res.License.ExpiresAt,
			VerifiedMode:    "online",
			LocalSaveFailed: s.licenseDenialsDirty,
			DeviceCount:     res.DeviceCount,
			MaxDevices:      res.MaxDevices,
		}
		if saveToCloud {
			status, err = op.syncLicense(ctx, res.License, status)
			return err
		}
		return nil
	})
	return status, s.licenseResultError(err)
}

// SyncLicenseToCloud uploads the account's verified local license credential to
// /.pkp/license.json so other devices can recover it without re-entering a code.
// After verification, upload failures are reported in CloudError, not as denials.
func (d *DriveService) SyncLicenseToCloud(ctx context.Context, account string) (LicenseStatus, error) {
	if account == "" {
		return LicenseStatus{}, errLicenseAccount
	}
	s, err := d.sessionFor(account)
	if err != nil {
		return LicenseStatus{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	s.licenseMu.Lock()
	defer s.licenseMu.Unlock()

	var status LicenseStatus
	err = d.doIn(ctx, s, func(ctx context.Context, client *drive.Client) error {
		s.mu.RLock()
		op := cloudOp{d: d, s: s, client: client, user: s.rec.UserID, generation: s.cloudGeneration}
		s.mu.RUnlock()
		if err := op.live(ctx); err != nil {
			return err
		}
		localDoc, err := d.readLocalLicense(s.key)
		if err != nil {
			return err
		}
		if localDoc == nil {
			return errLicenseInvalid
		}
		if err := op.loadLicenseDenials(); err != nil {
			return err
		}
		st, err := d.verifyLicenseOnline(ctx, &op, *localDoc, account, "local", false)
		if err != nil {
			return err
		}
		status, err = op.syncLicense(ctx, *localDoc, st)
		return err
	})
	return status, s.licenseResultError(err)
}

// The license is valid locally even if publication fails. Preserve partial
// success so a one-time activation code never has to be redeemed twice.
func (op *cloudOp) syncLicense(ctx context.Context, doc LicenseDocument, st LicenseStatus) (LicenseStatus, error) {
	err := op.saveLicenseCloud(ctx, doc)
	if err != nil && licenseAccountError(err) {
		return LicenseStatus{}, err
	}
	// Cancellation can mask a concurrent sign-out. Recheck only the account,
	// without resuming the canceled upload.
	if liveErr := op.live(context.WithoutCancel(ctx)); liveErr != nil {
		return LicenseStatus{}, liveErr
	}
	if err != nil {
		st.CloudError = licenseError(err).Error()
	} else {
		st.Source = "cloud"
		st.CloudSaved = true
	}
	return st, nil
}

func (op *cloudOp) saveLicenseCloud(ctx context.Context, doc LicenseDocument) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(data) > cloudDocLimit {
		return errLicenseInvalid
	}
	folder, err := op.rootFolder(ctx, true)
	if err != nil {
		return err
	}
	op.s.cloudMu.Lock()
	defer op.s.cloudMu.Unlock()
	if err := op.cleanStage(ctx); err != nil {
		return err
	}
	defer op.finishStage(ctx)
	stagedID, err := op.uploadStaged(ctx, folder, ".license-", data)
	if err != nil {
		return err
	}
	existing, err := op.find(ctx, folder, licenseFileName)
	if err != nil {
		return err
	}
	if existing != nil {
		if existing.Kind != drive.KindFile {
			return errLicenseConflict
		}
		if err := op.checkFolder(ctx, folder); err != nil {
			return err
		}
		taskID, trashErr := op.client.BatchTrash(ctx, []string{existing.ID})
		if trashErr != nil {
			return trashErr
		}
		if taskID != "" {
			if err := op.waitTask(ctx, taskID); err != nil {
				return err
			}
		}
	}
	if err := op.checkFolder(ctx, folder); err != nil {
		return err
	}
	if _, err := op.client.Rename(ctx, stagedID, licenseFileName); err != nil {
		if sessionEnded(err) {
			return err
		}
		return errors.Join(errLicenseUnconfirmed, err)
	}
	requestSync(op.s)
	published, err := op.find(ctx, folder, licenseFileName)
	if err != nil {
		return err
	}
	if published == nil || published.Kind != drive.KindFile || published.Phase != drive.PhaseComplete {
		return errLicenseUnconfirmed
	}
	stored, err := op.read(ctx, published.ID, folder, licenseFileName)
	if err != nil {
		return err
	}
	if !bytes.Equal(stored, data) || published.ID != stagedID {
		return errLicenseUnconfirmed
	}
	op.forgetStage()
	requestSync(op.s)
	return nil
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
			return err
		}
		if task.Done() {
			if task.Phase != drive.PhaseComplete {
				return errLicenseUnconfirmed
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

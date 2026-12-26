package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/text/unicode/norm"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/lanshare"
)

// A .pkp contains only a version and a random local lookup key. Neither the
// filename nor the key grants access. No directory scan or resident index.
const (
	shortcutMagic = "PKP1:"
	shortcutArg   = "--pkp-shortcut="
	maxLinkSize   = 64 << 10
)

var (
	errShortcutInvalid = i18n.New("此快捷方式已失效或不属于本机，请在 PKP 中重新创建")
	errShortcutCloud   = i18n.New("无法验证云端资源，请检查网络及原账号中的文件或文件夹是否仍可用")
	errShortcutLogin   = i18n.New("请重新登录创建快捷方式的账号")
	errShortcutSave    = i18n.New("无法创建快捷方式，请选择可写的本地文件夹并检查磁盘空间")
	errShortcutMoved   = i18n.New("保存目录已移动或不可用，请重新选择")
	errShortcutBusy    = i18n.New("请求过于频繁，请稍后再试")
	errShortcutTimeout = i18n.New("请求超时")
)

type ShortcutTarget struct {
	Account  string `json:"account"`
	Entry    Entry  `json:"entry"`
	Confirm  bool   `json:"confirm"`
	Remember string `json:"remember,omitempty"`
}

// Private to the account. Location is the legacy full-path digest. Origin
// binds the original directory and file identity, not the editable basename.
type shortcutRecord struct {
	Key, Account, Owner, ID, Kind, Location string
	Origin                                  string `json:",omitempty"`
}

func shortcutLocation(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])
}

// Finder can decompose kana and accents in a path returned by the picker.
// Keep old digests valid without trusting a different file on a case-sensitive volume.
func originalShortcut(path, digest string) bool {
	if shortcutLocation(path) == digest {
		return true
	}
	if runtime.GOOS == "darwin" {
		for _, form := range [...]norm.Form{norm.NFC, norm.NFD} {
			other := form.String(path)
			if other == path || shortcutLocation(other) != digest {
				continue
			}
			a, err := os.Lstat(path)
			b, otherErr := os.Lstat(other)
			return err == nil && otherErr == nil && os.SameFile(a, b)
		}
	}
	return false
}

func (d *DriveService) shortcutLocked() bool {
	return d.appLock != nil && d.appLock.Locked()
}

func shortcutCategory(e *Entry) string {
	switch e.Category {
	case "folder", "video", "audio", "archive", "image", "document":
		return e.Category
	}
	switch e.Preview {
	case "image":
		return "image"
	case "pdf", "text", "document":
		return "document"
	}
	return "other"
}

func shortcutExtension(category string) string {
	switch runtime.GOOS {
	case "windows":
		return ".lnk"
	case "linux":
		return "." + category + ".pkp"
	}
	return ".pkp"
}

func shortcutAvailable(f drive.File) bool {
	return drive.ValidShareID(f.ID) && f.Name != "" && (f.Kind == drive.KindFile || f.IsFolder()) &&
		(f.Phase == drive.PhaseComplete || f.IsFolder() && f.Phase == "") &&
		!shortcutSuffix(f.FileExtension) && !shortcutSuffix(filepath.Ext(strings.TrimRight(f.Name, " .")))
}

func shortcutSuffix(ext string) bool {
	ext = strings.TrimPrefix(ext, ".")
	return strings.EqualFold(ext, "pkp") || strings.EqualFold(ext, "lnk")
}

// Pin the owner and client together; never substitute the foreground session.
func shortcutAccount(s *accountSession) lanAccount {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return lanAccount{s, s.client, s.rec.UserID}
}

// Only exports share proofs. Retain parent IDs, never signed links or file metadata.
type shortcutParents map[lanProofKey]shortcutProof

type shortcutProof struct {
	parent string
	until  time.Time
}

// Mark transient failures without returning raw transport errors to a window.
type shortcutTransient struct{ error }

func (d *DriveService) liveShortcut(ctx context.Context, a lanAccount, id, root string, parents shortcutParents) (Entry, error) {
	if d.shortcutLocked() {
		return Entry{}, errAppLocked
	}
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	s := a.session
	if s == nil || a.user == "" || !drive.ValidShareID(id) {
		return Entry{}, errShortcutInvalid
	}
	cloud := lanCloud{drive: d}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	// GetFile and batchGet can return HTTP 500 for a live folder. An exact
	// listing needs neither download links nor media metadata, even for files.
	// Prove the shortcut's subtree as well as the ancestors above it.
	withinRoot := root == ""
	var cached *drive.File
	key := lanProofKey{s, a.client, a.user, id}
	delete(parents, key) // targets are always live, even if previously seen as parents
	f, err := walkCloudPath("", id, func(nodeID string) (*drive.File, error) {
		key.id = nodeID
		if proof, ok := parents[key]; ok && time.Now().Before(proof.until) {
			if cached == nil {
				cached = &drive.File{Kind: drive.KindFolder}
			}
			cached.ParentID = proof.parent
			return cached, nil
		}
		if nodeID == root {
			withinRoot = true
		}
		if !drive.ValidShareID(nodeID) || cloud.current(a) != nil || d.shortcutLocked() {
			return nil, errShortcutCloud
		}
		page, err := a.client.ListFiles(ctx, drive.ListFilesParams{
			ParentID: drive.WholeTree, Filters: drive.OnlyLive().Eq("id", nodeID), Limit: 1,
		})
		if err != nil {
			return nil, d.classify(s, a.client, err)
		}
		if len(page.Files) != 1 || page.Files[0].ID != nodeID || !liveCloudEntry(&page.Files[0], a.user) {
			return nil, errShortcutCloud
		}
		node := &page.Files[0]
		if parents != nil && node.IsFolder() && len(parents) < 4096 {
			parents[key] = shortcutProof{node.ParentID, time.Now().Add(10 * time.Second)}
		}
		return node, nil
	})
	if d.shortcutLocked() {
		return Entry{}, errAppLocked
	}
	if err != nil || !withinRoot || !shortcutAvailable(*f) || cloud.current(a) != nil {
		clear(parents) // never reuse an incomplete chain
		if _, e := s.api(); errors.Is(e, drive.ErrPasswordRequired) && d.byKey(s.key) == s {
			return Entry{}, errShortcutLogin
		}
		var api *drive.APIError
		var transport net.Error
		switch {
		case drive.IsQuotaExceeded(err):
			return Entry{}, errShortcutBusy
		case errors.As(err, &api) && (api.Retryable() || api.Status == http.StatusRequestTimeout):
			return Entry{}, shortcutTransient{i18n.Errorf("服务器暂时出错（HTTP %d）", api.Status)}
		case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &transport) && transport.Timeout():
			return Entry{}, shortcutTransient{errShortcutTimeout}
		case transport != nil:
			return Entry{}, shortcutTransient{errShortcutCloud}
		}
		return Entry{}, errShortcutCloud
	}
	return toEntry(*f), ctx.Err()
}

// Accept only native absolute paths. Do not clean away an attempted traversal.
func shortcutPath(path string) string {
	volume := filepath.VolumeName(path)
	if !externalText(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		len(volume) > 2 || strings.Contains(path[len(volume):], ":") {
		return ""
	}
	// The macOS temporary directory and file picker may use system aliases.
	if runtime.GOOS == "darwin" && (path == "/tmp" || path == "/var" || strings.HasPrefix(path, "/tmp/") || strings.HasPrefix(path, "/var/")) {
		return "/private" + path
	}
	return path
}

// Root pins writes to the directory proven by the no-follow handle, even if
// another process replaces a parent between selection and creation.
func shortcutRoot(path string) (*os.Root, error) {
	dir, err := lanshare.OpenNoFollow(path, true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	root, err := catalogOpenRoot(path)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, errShortcutSave
	}
	return root, nil
}

const EventShortcutProgress = "shortcut:progress"

type ShortcutProgress struct {
	ID   uint64 `json:"id"`
	Done int    `json:"done"`
}

type ShortcutItem struct {
	Account string `json:"account"`
	ID      string `json:"id"`
}

type ShortcutReport struct {
	Created     int    `json:"created"`
	Processed   int    `json:"processed"`
	Stopped     string `json:"stopped"`
	Cancelled   bool   `json:"cancelled"`
	Filename    string `json:"filename"`
	FailedIndex int    `json:"failedIndex"`
	Error       string `json:"error"`
}

// Write privately; a failed write may only clean up its own staging name.
func writeShortcut(root *os.Root, name string, data []byte, directory string) (string, error) {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	var origin string
	if err == nil && directory != "" {
		// Publication renames this file, preserving its identity.
		origin = shortcutOrigin(directory, f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(name)
	}
	return origin, err
}

func readShortcut(path string, limit int64, origin *string) ([]byte, error) {
	f, err := lanshare.OpenNoFollow(path, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := readShortcutFile(f, limit)
	if err == nil && origin != nil {
		*origin = shortcutOrigin(filepath.Dir(path), f)
	}
	return data, err
}

func readShortcutFile(f *os.File, limit int64) ([]byte, error) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit || !shortcutSingleLink(f, info) {
		return nil, errShortcutInvalid
	}
	data := make([]byte, info.Size()+1)
	n, err := io.ReadFull(f, data)
	if err != io.ErrUnexpectedEOF || int64(n) != info.Size() {
		return nil, errShortcutInvalid
	}
	return data[:n], nil
}

func validShortcutKey(key string) bool {
	if len(key) != 32 {
		return false
	}
	for _, c := range key {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (d *DriveService) localShortcut(path string) (*accountSession, shortcutRecord, string, error) {
	var record shortcutRecord
	config := shortcutPath(d.configDir)
	if application.System.IsServer() || d.configErr != nil || config == "" {
		return nil, record, "", errShortcutInvalid
	}
	var key, origin string
	switch {
	case runtime.GOOS == "windows" && strings.HasPrefix(path, shortcutArg):
		// A launcher without STARTF_TITLEISLINKNAME must always ask for confirmation.
		key = path[len(shortcutArg):]
	case runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(path), ".lnk"):
		data, err := readShortcut(path, maxLinkSize, &origin)
		if err == nil {
			key = shellLinkKey(data)
		}
	case strings.EqualFold(filepath.Ext(path), ".pkp"):
		data, err := readShortcut(path, int64(len(shortcutMagic)+32), &origin)
		if err == nil && len(data) == len(shortcutMagic)+32 && string(data[:len(shortcutMagic)]) == shortcutMagic {
			key = string(data[len(shortcutMagic):])
		}
	}
	if !validShortcutKey(key) {
		return nil, record, "", errShortcutInvalid
	}
	for _, s := range d.sessions() {
		if !drive.ValidShareID(s.key) {
			continue
		}
		body, err := readShortcut(filepath.Join(config, "shortcuts-"+s.key, key), 2048, nil)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || json.Unmarshal(body, &record) != nil || record.Key != key || record.Account != s.key ||
			record.Owner == "" || !drive.ValidShareID(record.ID) || len(record.Location) != 64 ||
			(record.Kind != drive.KindFile && record.Kind != drive.KindFolder) {
			return nil, record, "", errShortcutInvalid
		}
		return s, record, origin, nil
	}
	return nil, record, "", errShortcutInvalid
}

// ResolveShortcut rechecks the live cloud object on every open. An empty entry
// with an account asks the UI to restore just that account, then resolve again.
func (d *DriveService) ResolveShortcut(ctx context.Context, path string) (ShortcutTarget, error) {
	return d.resolveShortcut(ctx, path, "")
}

// RememberShortcut revalidates a legacy shortcut the user explicitly chose as the original.
func (d *DriveService) RememberShortcut(ctx context.Context, path, approval string) (ShortcutTarget, error) {
	if approval == "" {
		return ShortcutTarget{}, errShortcutInvalid
	}
	return d.resolveShortcut(ctx, path, approval)
}

func (d *DriveService) resolveShortcut(ctx context.Context, path, approval string) (ShortcutTarget, error) {
	if d.shortcutLocked() {
		return ShortcutTarget{}, errAppLocked
	}
	unknownSource := runtime.GOOS == "windows" && strings.HasPrefix(path, shortcutArg)
	if !unknownSource {
		path = shortcutPath(path)
	}
	s, record, origin, err := d.localShortcut(path)
	if err != nil {
		return ShortcutTarget{}, err
	}
	a := shortcutAccount(s)
	if a.user != record.Owner {
		return ShortcutTarget{}, errShortcutInvalid
	}
	entry, err := d.liveShortcut(ctx, a, record.ID, "", nil)
	if err != nil && err != errShortcutLogin {
		return ShortcutTarget{}, err
	}
	if err == nil && entry.Kind != record.Kind {
		return ShortcutTarget{}, errShortcutInvalid
	}
	target := ShortcutTarget{Account: s.key, Entry: entry, Confirm: true}
	if record.Origin != "" {
		target.Confirm = origin != record.Origin
	} else if !unknownSource {
		target.Confirm = !originalShortcut(path, record.Location)
		if err == nil && origin != "" && target.Confirm {
			// Old records cannot distinguish a rename from a copy. Bind consent
			// to this file and the live item shown in the review, not just its path.
			target.Remember = shortcutLocation(strings.Join([]string{record.Key, origin, path, record.Account, record.Owner, entry.ID, entry.Name}, "\x00"))
		}
	}
	if approval != "" && approval != target.Remember {
		return ShortcutTarget{}, errShortcutInvalid
	}
	if err == nil && (!target.Confirm || approval != "") {
		if record.Origin == "" && origin != "" {
			// A read-only profile must not break an old, unchanged shortcut.
			if err := d.upgradeShortcut(s, record, path, origin); err != nil && approval != "" {
				return ShortcutTarget{}, err
			}
		}
		target.Confirm, target.Remember = false, ""
		ensureShortcutIcon(path, record.Key, &entry)
	}
	return target, nil
}

func (d *DriveService) upgradeShortcut(s *accountSession, record shortcutRecord, path, origin string) error {
	s.shortcutMu.Lock()
	defer s.shortcutMu.Unlock()
	if d.byKey(s.key) != s || d.shortcutLocked() {
		return errShortcutInvalid
	}
	dir := filepath.Join(shortcutPath(d.configDir), "shortcuts-"+s.key)
	root, err := shortcutRoot(dir)
	if err != nil {
		return errShortcutSave
	}
	defer root.Close()
	var current shortcutRecord
	body, err := readShortcut(filepath.Join(dir, record.Key), 2048, nil)
	if err != nil || json.Unmarshal(body, &current) != nil || current != record {
		return errShortcutInvalid
	}
	record.Location, record.Origin = shortcutLocation(path), origin
	tmp := ".pkp-" + randomLocalID()
	if err := writeShortcutRecord(root, tmp, record); err != nil {
		return err
	}
	if err := root.Rename(tmp, record.Key); err != nil {
		_ = root.Remove(tmp)
		return errShortcutSave
	}
	return nil
}

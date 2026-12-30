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
	"strconv"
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
	errShortcutVolume  = i18n.New("无法读取快捷方式所在磁盘的信息，请检查磁盘连接后重试")
	errShortcutBind    = i18n.New("无法保存原件记录，请检查本机存储空间和写入权限后重试")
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
		node, err := exactCloudEntry(ctx, a.client, a.user, nodeID, "")
		if err != nil {
			return nil, d.classify(s, a.client, err)
		}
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
func writeShortcut(root *os.Root, name string, data []byte, batch *shortcutBatch) (string, error) {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", errShortcutSave
	}
	_, err = f.Write(data)
	var identity shortcutIdentity
	if err == nil && batch != nil {
		// Publication renames this file, preserving its identity.
		identity, err = identifyShortcut(batch.directory, f, &batch.volume)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(name)
		if err != errShortcutVolume && err != errShortcutMoved {
			err = errShortcutSave
		}
	}
	return identity.origin, err
}

func readShortcut(path string, limit int64, identity *shortcutIdentity) ([]byte, error) {
	f, err := lanshare.OpenNoFollow(path, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := readShortcutFile(f, limit)
	if err == nil && identity != nil {
		var volume shortcutVolume
		*identity, err = identifyShortcut(filepath.Dir(path), f, &volume)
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

func validShortcutKey(key string) bool { return len(key) == 32 && lowerHex(key) }

func lowerHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (d *DriveService) localShortcut(path string) (*accountSession, shortcutRecord, shortcutIdentity, error) {
	var record shortcutRecord
	var identity shortcutIdentity
	config := shortcutPath(d.configDir)
	if application.System.IsServer() || d.configErr != nil || config == "" {
		return nil, record, identity, errShortcutInvalid
	}
	var key string
	switch {
	case runtime.GOOS == "windows" && strings.HasPrefix(path, shortcutArg):
		// A launcher without STARTF_TITLEISLINKNAME must always ask for confirmation.
		key = path[len(shortcutArg):]
	case runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(path), ".lnk"):
		data, err := readShortcut(path, maxLinkSize, &identity)
		if err == nil {
			key = shellLinkKey(data)
		}
	case strings.EqualFold(filepath.Ext(path), ".pkp"):
		data, err := readShortcut(path, int64(len(shortcutMagic)+32), &identity)
		if err == errShortcutVolume {
			return nil, record, identity, err
		}
		if err == nil && len(data) == len(shortcutMagic)+32 && string(data[:len(shortcutMagic)]) == shortcutMagic {
			key = string(data[len(shortcutMagic):])
		}
	}
	if !validShortcutKey(key) {
		return nil, record, identity, errShortcutInvalid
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
			return nil, record, identity, errShortcutInvalid
		}
		return s, record, identity, nil
	}
	return nil, record, identity, errShortcutInvalid
}

// ResolveShortcut rechecks the live cloud object on every open. An empty entry
// with an account asks the UI to restore just that account, then resolve again.
//
//wails:ignore
func (d *DriveService) ResolveShortcut(ctx context.Context, path string) (ShortcutTarget, error) {
	return d.resolveShortcut(ctx, path, "", nil)
}

// RememberShortcut revalidates a legacy shortcut the user explicitly chose as the original.
//
//wails:ignore
func (d *DriveService) RememberShortcut(ctx context.Context, path, approval string) (ShortcutTarget, error) {
	if approval == "" {
		return ShortcutTarget{}, errShortcutInvalid
	}
	return d.resolveShortcut(ctx, path, approval, nil)
}

func (d *DriveService) resolveShortcut(ctx context.Context, path, approval string, delivery *shortcutDelivery) (ShortcutTarget, error) {
	if d.shortcutLocked() {
		return ShortcutTarget{}, errAppLocked
	}
	unknownSource := runtime.GOOS == "windows" && strings.HasPrefix(path, shortcutArg)
	if !unknownSource {
		path = shortcutPath(path)
	}
	s, record, identity, err := d.localShortcut(path)
	if err != nil {
		return ShortcutTarget{}, err
	}
	s.mu.RLock()
	a := lanAccount{s, s.client, s.rec.UserID}
	generation := s.cloudGeneration
	s.mu.RUnlock()
	if a.user != record.Owner {
		return ShortcutTarget{}, errShortcutInvalid
	}
	entry, err := d.liveShortcut(ctx, a, record.ID, "", nil)
	if err == errShortcutLogin {
		return ShortcutTarget{Account: s.key}, nil
	}
	if err != nil {
		return ShortcutTarget{}, err
	}
	if !delivery.current() {
		return ShortcutTarget{}, context.Canceled
	}
	if entry.Kind != record.Kind {
		return ShortcutTarget{}, errShortcutInvalid
	}
	target := ShortcutTarget{Account: s.key, Entry: entry, Confirm: true}
	origin := identity.origin
	if record.Origin != "" {
		target.Confirm = !identity.matches(record.Origin)
	} else if !unknownSource {
		target.Confirm = !originalShortcut(path, record.Location)
	}
	if target.Confirm && origin != "" && (record.Origin == "" || identity.legacyDevice(record.Origin)) {
		// Consent is specific to this session, registration, file and live target.
		target.Remember = shortcutLocation(strings.Join([]string{record.Key, record.Location, record.Origin, origin, path,
			record.Account, record.Owner, record.Kind, entry.ID, entry.Name, strconv.FormatUint(generation, 10)}, "\x00"))
	}
	if approval != "" && approval != target.Remember {
		return ShortcutTarget{}, errShortcutInvalid
	}
	if target.Confirm && approval == "" {
		return target, nil
	}
	if origin != "" && origin != record.Origin {
		err := d.upgradeShortcut(ctx, a, record, path, origin, generation, delivery)
		if err == errShortcutLogin {
			return ShortcutTarget{Account: s.key}, nil
		}
		// Only automatic migration may proceed with a read-only profile.
		if err != nil && (approval != "" || err != errShortcutBind) {
			return ShortcutTarget{}, err
		}
	}
	target.Confirm, target.Remember = false, ""
	ensureShortcutIcon(path, record.Key, &entry)
	return target, nil
}

func (d *DriveService) upgradeShortcut(ctx context.Context, a lanAccount, record shortcutRecord, path, origin string, generation uint64, delivery *shortcutDelivery) (err error) {
	s := a.session
	s.shortcutMu.Lock()
	defer s.shortcutMu.Unlock()
	if d.byKey(s.key) != s || d.shortcutLocked() {
		return errShortcutInvalid
	}
	root, writeErr := shortcutRoot(filepath.Join(shortcutPath(d.configDir), "shortcuts-"+s.key))
	var tmp string
	if writeErr == nil {
		defer root.Close()
		next := record
		next.Location, next.Origin = shortcutLocation(path), origin
		tmp = ".pkp-" + randomLocalID()
		writeErr = writeShortcutRecord(root, tmp, next)
		defer func() {
			if writeErr == nil && err != nil {
				_ = root.Remove(tmp)
			}
		}()
	}
	// Even if staging failed, a read-only open still needs the final identity check.
	owner, current, file, err := d.localShortcut(path)
	if err != nil {
		return err
	}
	if owner != s || current != record || file.origin != origin {
		return errShortcutInvalid
	}
	if d.shortcutLocked() {
		return errAppLocked
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !delivery.current() {
		return context.Canceled
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.rec.UserID == a.user && s.client == nil {
		return errShortcutLogin
	}
	if s.client != a.client || s.rec.UserID != a.user || s.cloudGeneration != generation {
		return errShortcutInvalid
	}
	if writeErr != nil || root.Rename(tmp, record.Key) != nil {
		return errShortcutBind
	}
	return nil
}

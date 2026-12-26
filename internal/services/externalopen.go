package services

import (
	"context"
	"encoding/hex"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/torrent"
)

// EventExternalOpen only signals that Pending may have changed; paths and links
// stay behind the same App Lock gate as the other private service calls.
const EventExternalOpen = "external:open"

// Folder windows use the same acknowledged queue as OS opens. Only IDs cross
// the window boundary; the main page resolves them against the live sender.
type ExternalOpen struct {
	ID       uint   `json:"id"`
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	WindowID uint   `json:"windowId,omitempty"`
	ParentID string `json:"parentId,omitempty"`

	mainIntent uint
}

// ExternalOpenService retains requests until the page has safely staged them.
// It never reads files or creates downloads, including while signed out or locked.
type ExternalOpenService struct {
	mu        sync.Mutex
	nextID    uint
	pending   []ExternalOpen
	menu      *MenuBarService
	notify    func(shortcut bool)
	clipboard func() (string, bool)
}

func NewExternalOpenService() *ExternalOpenService {
	return &ExternalOpenService{}
}

// Attach listens before Run so cold-start Apple events cannot beat the page.
// Windows/Linux events in beta.28 are synthesized from the initial argv, which
// OpenArgs already handles (including multiple arguments and magnet:? links).
//
//wails:ignore
func (s *ExternalOpenService) Attach(app *application.App, menu *MenuBarService, workingDir string) {
	s.clipboard = app.Clipboard.Text
	if runtime.GOOS == "darwin" {
		app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(e *application.ApplicationEvent) {
			s.OpenURL(e.Context().URL())
		})
		app.Event.OnApplicationEvent(events.Common.ApplicationOpenedWithFile, func(e *application.ApplicationEvent) {
			s.OpenFile(e.Context().Filename(), workingDir)
		})
	}
	// Hooks run before the startup listener that starts the main webview.
	app.Event.RegisterApplicationEventHook(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		s.start(menu, func(shortcut bool) {
			menu.openExternal(shortcut)
			app.Event.Emit(EventExternalOpen)
		})
	})
}

func (s *ExternalOpenService) start(menu *MenuBarService, notify func(bool)) {
	s.mu.Lock()
	s.menu, s.notify = menu, notify
	pending := len(s.pending) != 0
	if menu != nil {
		menu.opening.Store(pending)
	}
	direct := !slices.ContainsFunc(s.pending, func(p ExternalOpen) bool { return p.Kind != "shortcut" })
	s.mu.Unlock()
	if pending {
		notify(direct)
	}
}

// Pending is a snapshot, not a drain: a page that is not ready loses nothing.
func (s *ExternalOpenService) Pending() []ExternalOpen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ExternalOpen{}, s.pending...)
}

// Ack removes only the request safely staged by the page, never a newer arrival.
func (s *ExternalOpenService) Ack(id uint, contentOpened bool) {
	s.mu.Lock()
	var intent uint
	for i, item := range s.pending {
		if item.ID == id {
			intent = item.mainIntent
			s.pending = slices.Delete(s.pending, i, i+1)
			break
		}
	}
	menu := s.menu
	if menu != nil {
		menu.opening.Store(len(s.pending) != 0)
	}
	hide := contentOpened && intent != 0 && !slices.ContainsFunc(s.pending, func(p ExternalOpen) bool { return p.Kind != "shortcut" })
	s.mu.Unlock()
	if menu != nil {
		if hide {
			menu.shortcutOpened(intent)
		}
		// A cold shortcut can be closed before Ack. It never hid a visible
		// workspace, so there is nothing to restore even without a tray.
		if intent != 0 {
			menu.recoverUnhosted()
		}
	}
}

// ClipboardShare returns only a validated share, never arbitrary clipboard text.
// Server clients must not read the host machine's clipboard.
func (s *ExternalOpenService) ClipboardShare() string {
	if application.System.IsServer() || s.clipboard == nil {
		return ""
	}
	text, ok := s.clipboard()
	if !ok {
		return ""
	}
	return externalShareURL(strings.TrimSpace(text))
}

// OpenURL accepts magnets, PikPak share URLs, explicit pkp://share wrappers,
// and pkp://activate?code=... license activation links.
//
//wails:ignore
func (s *ExternalOpenService) OpenURL(value string) bool {
	if externalMagnet(value) {
		value = "magnet:" + value[len("magnet:"):]
		s.enqueue(ExternalOpen{Kind: "magnet", Value: value})
		return true
	}
	if code := externalActivateCode(value); code != "" {
		s.enqueue(ExternalOpen{Kind: "activate", Value: code})
		return true
	}
	canonical := externalShareURL(value)
	if canonical == "" {
		return false
	}
	s.enqueue(ExternalOpen{Kind: "share", Value: canonical})
	return true
}

func externalActivateCode(value string) string {
	if !externalText(value) || len(value) > 512 {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(value), "pkp:") {
		return ""
	}
	u, err := url.Parse(value)
	if err != nil || !strings.EqualFold(u.Scheme, "pkp") || u.Host != "activate" || u.User != nil || u.Opaque != "" || u.Path != "" || u.Fragment != "" || strings.Contains(value, "#") {
		return ""
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 1 || len(query["code"]) != 1 {
		return ""
	}
	code := query.Get("code")
	if len(code) < 8 || len(code) > 128 {
		return ""
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if !(('0' <= c && c <= '9') || ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || c == '-' || c == '_') {
			return ""
		}
	}
	return code
}

func externalShareURL(value string) string {
	if !externalText(value) || len(value) > 8192 {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(value), "pkp:") {
		u, err := url.Parse(value)
		if err != nil || !strings.EqualFold(u.Scheme, "pkp") || u.Host != "share" || u.User != nil || u.Opaque != "" || u.Path != "" || u.Fragment != "" || strings.Contains(value, "#") {
			return ""
		}
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(query) != 1 || len(query["url"]) != 1 {
			return ""
		}
		value = query.Get("url")
	}
	_, canonical, _, err := drive.ParseShareURL(value)
	if err != nil {
		return ""
	}
	return canonical
}

// OpenFile accepts filesystem input from the OS, not a browser URL callback.
// Do not read either kind of file until the page passes App Lock.
//
//wails:ignore
func (s *ExternalOpenService) OpenFile(value, workingDir string) bool {
	path := externalFilePath(value, workingDir)
	if path == "" {
		return false
	}
	if shortcutSuffix(filepath.Ext(path)) {
		s.enqueue(ExternalOpen{Kind: "shortcut", Value: path})
	} else {
		s.enqueue(ExternalOpen{Kind: "torrent", Value: path})
	}
	return true
}

// OpenArgs accepts the complete argv, including the executable at index zero.
// Second-instance relative paths belong to the launching process's directory.
//
//wails:ignore
func (s *ExternalOpenService) OpenArgs(args []string, workingDir string) {
	if runtime.GOOS == "windows" && len(args) == 2 && strings.HasPrefix(args[1], shortcutArg) {
		if validShortcutKey(args[1][len(shortcutArg):]) {
			s.enqueue(ExternalOpen{Kind: "shortcut", Value: args[1]})
		}
		return
	}
	for i, value := range args {
		if i != 0 && !s.OpenURL(value) {
			s.OpenFile(value, workingDir)
		}
	}
}

// OpenFolderFile routes playback through the existing session, not a second player.
func (s *ExternalOpenService) OpenFolderFile(ctx context.Context, parent, id string) error {
	w := callerWindow(ctx)
	if w == nil || !strings.HasPrefix(w.Name(), "viewer-") || !drive.ValidShareID(parent) || !drive.ValidShareID(id) {
		return errShortcutInvalid
	}
	s.enqueue(ExternalOpen{Kind: "shortcut", Value: id, WindowID: w.ID(), ParentID: parent})
	return nil
}

func (s *ExternalOpenService) enqueue(item ExternalOpen) {
	s.mu.Lock()
	if !slices.ContainsFunc(s.pending, func(p ExternalOpen) bool {
		p.ID, p.mainIntent = 0, 0
		return p == item
	}) {
		// Only desktop opens may put away the main window, never a file
		// selected inside an existing folder window.
		if item.Kind == "shortcut" && item.WindowID == 0 && s.menu != nil {
			s.menu.mu.Lock()
			item.mainIntent = s.menu.mainIntent
			s.menu.mu.Unlock()
		}
		s.nextID++
		item.ID = s.nextID
		s.pending = append(s.pending, item)
		if s.menu != nil {
			s.menu.opening.Store(true)
		}
	}
	notify := s.notify
	s.mu.Unlock()
	if notify != nil {
		notify(item.Kind == "shortcut")
	}
}

func externalControl(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

func externalText(value string) bool {
	return value != "" && utf8.ValidString(value) && !strings.ContainsFunc(value, externalControl)
}

func externalMagnet(value string) bool {
	if len(value) < len("magnet:?") || !strings.EqualFold(value[:len("magnet:?")], "magnet:?") || !externalText(value) || strings.ContainsFunc(value, unicode.IsSpace) {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || !strings.EqualFold(u.Scheme, "magnet") || u.Opaque != "" || u.Host != "" || u.User != nil || u.Path != "" || u.Fragment != "" || strings.Contains(value, "#") {
		return false
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for key, rows := range values {
		if !externalText(key) {
			return false
		}
		for _, row := range rows {
			if row != "" && !externalText(row) {
				return false
			}
		}
	}
	if torrent.BTIH(value) != "" {
		return true
	}
	for key, rows := range values {
		if key != "xt" && !strings.HasPrefix(key, "xt.") {
			continue
		}
		for _, row := range rows {
			const prefix = "urn:btmh:1220"
			if len(row) == len(prefix)+64 && strings.EqualFold(row[:len(prefix)], prefix) {
				if _, err := hex.DecodeString(row[len(prefix):]); err == nil {
					return true
				}
			}
		}
	}
	return false
}

func externalFilePath(value, workingDir string) string {
	if !externalText(value) {
		return ""
	}
	// A Windows drive letter is a filesystem volume, not a URL scheme.
	if filepath.VolumeName(value) == "" {
		u, err := url.Parse(value)
		if err != nil && strings.Contains(value, ":") {
			return ""
		}
		if err == nil && u.Scheme != "" {
			if !strings.EqualFold(u.Scheme, "file") || u.Opaque != "" || u.User != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || strings.HasPrefix(u.Path, "//") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(value, "#") {
				return ""
			}
			value = u.Path
			if runtime.GOOS == "windows" && len(value) >= 3 && value[0] == '/' && value[2] == ':' {
				value = value[1:]
			}
			value = filepath.FromSlash(value)
			if !filepath.IsAbs(value) {
				return ""
			}
		}
	}
	ext := filepath.Ext(value)
	shortcut := strings.EqualFold(ext, ".pkp") || runtime.GOOS == "windows" && strings.EqualFold(ext, ".lnk")
	if !externalText(value) || (!strings.EqualFold(ext, ".torrent") && !shortcut) {
		return ""
	}
	// Reject traversal before Join can erase it. A relative launch also
	// inherits the volume and ancestors of the caller's working directory.
	if shortcut {
		path := filepath.ToSlash(value)
		if len(filepath.VolumeName(value)) > 2 || strings.HasPrefix(path, "//") || strings.Contains("/"+path, "/../") ||
			!filepath.IsAbs(value) && shortcutPath(workingDir) == "" {
			return ""
		}
	}
	if !filepath.IsAbs(value) {
		if filepath.VolumeName(value) != "" || !filepath.IsAbs(workingDir) {
			return ""
		}
		value = filepath.Join(workingDir, value)
	}
	return filepath.Clean(value)
}

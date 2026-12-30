package services

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const externalTestMagnet = "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"

func TestExternalMagnetValidation(t *testing.T) {
	for _, value := range []string{
		externalTestMagnet,
		strings.ToUpper(externalTestMagnet[:len("magnet:")]) + externalTestMagnet[len("magnet:"):],
		"magnet:?xt=urn:btih:" + strings.Repeat("A", 32),
		"magnet:?xt.1=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Hello%20World",
		"magnet:?xt=urn:btmh:1220" + strings.Repeat("ab", 32),
	} {
		if !externalMagnet(value) {
			t.Errorf("rejected supported magnet %q", value)
		}
	}
	for _, value := range []string{
		"", "magnet:", "magnet:?dn=missing-hash", "magnet:?xt=urn:btih:abc",
		"magnet:?xt=urn:btih:" + strings.Repeat("g", 40),
		"magnet:?xt=urn:btih:" + strings.Repeat("!", 32),
		"magnet:?xt=urn:btmh:1220" + strings.Repeat("ab", 31),
		"magnet:?xt=urn:btmh:1220" + strings.Repeat("zz", 32),
		"magnet://?xt=urn:btmh:1220" + strings.Repeat("ab", 32),
		externalTestMagnet + "\nhttps://example.com", externalTestMagnet + "\x00",
		externalTestMagnet + "\u2028", externalTestMagnet + "&dn=two words",
		externalTestMagnet + "&dn=%0a", externalTestMagnet + "&dn=%00",
		externalTestMagnet + "&dn=%E2%80%A9", externalTestMagnet + "&%0d=x",
		externalTestMagnet + "&dn=%ZZ", externalTestMagnet + "&dn=a;b",
		externalTestMagnet + "#", externalTestMagnet + "#fragment",
		"https://example.com/a.torrent", "file:///tmp/a.torrent", "pkp://open?file=/tmp/a.torrent",
	} {
		if externalMagnet(value) {
			t.Errorf("accepted malformed or unsupported input %q", value)
		}
	}
}

func externalFileURL(path string) string {
	path = filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func TestExternalTorrentPathResolvesLaunchDirectory(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "space 文件.TORRENT")
	for _, value := range []string{
		"space 文件.TORRENT", path, externalFileURL(path),
		strings.Replace(externalFileURL(path), "file://", "file://localhost", 1),
	} {
		if got := externalFilePath(value, cwd); got != path {
			t.Errorf("path %q = %q, want %q", value, got, path)
		}
	}
	if got := externalFilePath(filepath.Join("nested", "..", "a.torrent"), cwd); got != filepath.Join(cwd, "a.torrent") {
		t.Fatalf("relative argv was not resolved against launching cwd: %q", got)
	}
	if got := externalFilePath("100% ready.torrent", cwd); got != filepath.Join(cwd, "100% ready.torrent") {
		t.Fatalf("literal filesystem percent was parsed as URL escaping: %q", got)
	}
	for _, value := range []string{
		"", "a.mp4", "a.torrent.exe", "a.torrent\n", "a\x00.torrent",
		"https://example.com/a.torrent", "pkp://open/a.torrent", "javascript:a.torrent",
		"file:relative.torrent", "file://remote-host/tmp/a.torrent", "file:////remote-host/a.torrent",
		"file:///tmp/a.torrent?download=1", "file:///tmp/a.torrent?", "file:///tmp/a.torrent#",
		"file:///tmp/a%0a.torrent", "file:///tmp/a%00.torrent", "file:///tmp/a%ZZ.torrent",
	} {
		if got := externalFilePath(value, cwd); got != "" {
			t.Errorf("accepted unsupported file input %q as %q", value, got)
		}
	}
	if got := externalFilePath("relative.torrent", ""); got != "" {
		t.Fatalf("missing sender cwd fell back to receiver cwd: %q", got)
	}
	if runtime.GOOS == "windows" {
		if got := externalFilePath(`C:\Downloads\a.TORRENT`, cwd); got != `C:\Downloads\a.TORRENT` {
			t.Fatalf("native Windows path = %q", got)
		}
		if got := externalFilePath(`C:relative.torrent`, cwd); got != "" {
			t.Fatalf("ambiguous drive-relative path accepted: %q", got)
		}
	}
}

func TestExternalOpenColdStartRetainsUntilAcknowledged(t *testing.T) {
	s := NewExternalOpenService()
	cwd := t.TempDir()
	// No file is created: OS ingress must not open or parse torrent contents.
	s.OpenArgs([]string{"pkp", externalTestMagnet, "missing.torrent", "https://example.com/ignored.torrent"}, cwd)
	before := s.Pending(t.Context(), 0)
	if len(before) != 2 || before[0].Kind != "magnet" || before[1].Kind != "torrent" || before[1].Value != filepath.Join(cwd, "missing.torrent") {
		t.Fatalf("cold-start queue = %+v", before)
	}
	var raised int
	s.start(nil, func(bool) { raised++ })
	if raised != 1 || len(s.Pending(t.Context(), 0)) != 2 {
		t.Fatalf("startup did not notify retained requests: raised=%d, pending=%+v", raised, s.Pending(t.Context(), 0))
	}
	before[0].Value = "mutated page snapshot"
	if got := s.Pending(t.Context(), 0)[0].Value; got != externalTestMagnet {
		t.Fatalf("page snapshot mutated queue: %q", got)
	}
	// The page may be signed out or locked and read again without draining it.
	if got := s.Pending(t.Context(), 0); len(got) != 2 || got[0].ID != before[0].ID {
		t.Fatalf("Pending drained or renumbered requests: %+v", got)
	}
	s.Ack(t.Context(), 0, before[1].ID, false)
	if got := s.Pending(t.Context(), 0); len(got) != 1 || got[0].ID != before[0].ID {
		t.Fatalf("Ack removed another request: %+v", got)
	}
	s.Ack(t.Context(), 0, before[1].ID, false)
	s.Ack(t.Context(), 0, 999999, false)
	s.Ack(t.Context(), 0, before[0].ID, false)
	if got := s.Pending(t.Context(), 0); got == nil || len(got) != 0 {
		t.Fatalf("empty queue must serialize as [], got %+v", got)
	}
	if !s.OpenURL(strings.Replace(externalTestMagnet, "magnet:", "MAGNET:", 1)) || s.Pending(t.Context(), 0)[0].Value != externalTestMagnet || raised != 2 {
		t.Fatalf("running URL was not normalized and notified: %+v, raised=%d", s.Pending(t.Context(), 0), raised)
	}
}

func TestExternalShortcutIsLocalAndSurvivesColdStart(t *testing.T) {
	s := NewExternalOpenService()
	cwd := t.TempDir()
	path := filepath.Join(cwd, "剧集 02.mkv.PKP")
	s.OpenArgs([]string{"pkp", filepath.Base(path), "https://host/file.pkp", "pkp://open/file.pkp", "file://host/a.pkp", "nested/../x.pkp", "//host/share/name.pkp"}, cwd)
	if s.OpenFile("episode.pkp", cwd+string(filepath.Separator)+"..") {
		t.Fatal("resolved a relative shortcut through an untrusted launch directory")
	}
	if s.OpenURL(externalFileURL(path)) || !s.OpenFile(externalFileURL(path), "") {
		t.Fatal("file URL must be handled only as a local document")
	}
	var shortcut bool
	s.start(nil, func(direct bool) { shortcut = direct })
	got := s.Pending(t.Context(), 0)
	if len(got) != 1 || got[0].Kind != "shortcut" || got[0].Value != path || !shortcut {
		t.Fatalf("cold start: %+v", got)
	}
	s.OpenArgs([]string{"pkp", path}, cwd)
	if !shortcut || len(s.Pending(t.Context(), 0)) != 1 {
		t.Fatal("running shortcut raised the file browser or queued a duplicate")
	}
	s.Ack(t.Context(), 0, got[0].ID, true)
	s.OpenArgs([]string{"pkp", path, "new.torrent"}, cwd)
	if shortcut || len(s.Pending(t.Context(), 0)) != 2 || s.Pending(t.Context(), 0)[0].ID == got[0].ID {
		t.Fatal("explicit reopen or torrent wake was lost")
	}
}

type externalMain struct {
	menuWindowRecorder
	wakes chan string
}

func (w *externalMain) EmitEvent(name string, _ ...any) bool {
	w.wakes <- name
	return true
}

func TestExternalOpenPageHandoff(t *testing.T) {
	main := &externalMain{wakes: make(chan string, 4)}
	ctx := previewTestContext(main)
	other := previewTestContext(viewerCaller{id: 2, name: "viewer-folder"})
	s := NewExternalOpenService()
	lock := &AppLockService{}
	menu := &MenuBarService{main: main, lock: lock}
	s.start(menu, func(bool) {})
	s.OpenArgs([]string{"pkp", externalTestMagnet, "one.torrent", "https://mypikpak.com/s/Share_123", "pkp://activate?code=PKP-EXAMPLE"}, t.TempDir())
	if !application.System.IsServer() && (s.Pending(ctx, 0) != nil || s.Ack(ctx, 0, 1, false)) {
		t.Fatal("desktop page zero claimed the launch before the first document")
	}
	if application.System.IsServer() && len(s.Pending(ctx, 0)) != 4 {
		t.Fatal("server page zero lost its snapshot")
	}
	s.PageLoading(2)
	s.PageReady(1)
	if s.Pending(ctx, 2) != nil || s.Ack(ctx, 2, 1, false) {
		t.Fatal("late ready released a reserved replacement")
	}
	s.PageReady(2)
	select {
	case name := <-main.wakes:
		if name != EventExternalOpen {
			t.Fatal(name)
		}
	case <-time.After(time.Second):
		t.Fatal("ready coordinator was not woken")
	}
	before := s.Pending(ctx, 2)
	if len(before) != 4 || s.Pending(other, 2) != nil || s.Ack(other, 2, before[0].ID, false) {
		t.Fatal("wrong window could claim a private launch")
	}
	s.PageSuspended(2)
	if s.Pending(ctx, 2) != nil || s.Ack(ctx, 2, before[0].ID, false) {
		t.Fatal("workspace was still mounting")
	}
	s.PageReady(2)
	s.PageLoading(3)
	s.PageLoading(2)
	s.PageReady(2)
	for _, item := range before {
		if s.Ack(ctx, 2, item.ID, false) {
			t.Fatal("retired document consumed a draft")
		}
	}
	s.PageReady(3)
	s.PageSuspended(2)
	if s.Ack(ctx, 3, before[0].ID, false) {
		t.Fatal("draft was never offered to the new page")
	}
	lock.locked = true
	if s.Pending(ctx, 3) != nil || s.Ack(ctx, 3, before[0].ID, false) {
		t.Fatal("locked page consumed a draft")
	}
	lock.locked = false
	after := s.Pending(ctx, 3)
	if len(after) != len(before) {
		t.Fatalf("missing drafts: %+v", after)
	}
	for i, item := range after {
		if item != before[i] || s.Ack(ctx, 2, item.ID, false) || !s.Ack(ctx, 3, item.ID, false) {
			t.Fatalf("handoff failed for %+v", item)
		}
	}
}

func TestExternalViewerReceiptAcrossReload(t *testing.T) {
	for _, scenario := range []string{"late mount", "closed", "failed"} {
		t.Run(scenario, func(t *testing.T) {
			d, owner := shortcutFixture(t, func(id string) drive.File {
				return drive.File{ID: id, UserID: "u", Kind: drive.KindFolder, Name: "Folder"}
			})
			dir := t.TempDir()
			name, err := exportOne(t.Context(), d, owner.key, "folder", dir)
			if err != nil {
				t.Fatal(err)
			}
			main := &menuWindowRecorder{}
			ctx := previewTestContext(main)
			s := NewExternalOpenService()
			s.start(&MenuBarService{main: main, drive: d}, func(bool) {})
			s.OpenFile(name, dir)
			s.PageLoading(1)
			s.PageReady(1)
			id := s.Pending(ctx, 1)[0].ID
			target, err := s.ResolveOpen(ctx, 1, id, "")
			if err != nil || target == nil || !target.Entry.Folder {
				t.Fatalf("folder resolution: %+v %v", target, err)
			}
			s.PageSuspended(1)
			opening := s.beginOpen(ctx, 1, id, false)
			if opening == nil {
				t.Fatal("suspension cancelled an active open")
			}
			s.PageLoading(2)
			s.PageReady(2)
			if s.Pending(ctx, 2) != nil || s.Ack(ctx, 2, id, false) {
				t.Fatal("new coordinator overtook native mount")
			}
			if scenario == "closed" {
				opening.viewerClosed()
			}
			if scenario != "late mount" {
				err = errShortcutInvalid
			}
			if ok, _ := opening.finishViewer(err); ok {
				t.Fatal("retired document retained ownership")
			}
			item := s.Pending(ctx, 2)[0]
			if item.Delivered != (scenario != "failed") {
				t.Fatalf("unexpected receipt: %+v", item)
			}
			if target, err = s.ResolveOpen(ctx, 2, id, ""); err != nil || (target != nil) != (scenario == "failed") {
				t.Fatalf("duplicate or missing retry: %+v %v", target, err)
			}
			if s.Ack(ctx, 1, id, true) || !s.Ack(ctx, 2, id, false) {
				t.Fatal("wrong owner acknowledged the viewer")
			}
		})
	}
}

func TestExternalLatePlayCannotReplaceCurrentSession(t *testing.T) {
	for _, action := range []string{"reload", "lock", "close"} {
		t.Run(action, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			d, p := playingDrive(t, func() string {
				close(entered)
				<-release
				return videoJSON("http://127.0.0.1/origin", "http://127.0.0.1/t480")
			})
			owner, _ := d.active()
			main := &menuWindowRecorder{}
			ctx := previewTestContext(main)
			lock := &AppLockService{}
			s := NewExternalOpenService()
			s.start(&MenuBarService{main: main, drive: d, player: p, lock: lock}, func(bool) {})
			window := application.NewWindow(application.WebviewWindowOptions{Name: "player"})
			p.popoutMu.Lock()
			p.popout = window
			p.popoutMu.Unlock()
			p.shortcutClosed = s.playerClosed
			s.PageLoading(1)
			s.PageReady(1)
			s.OpenFile("clip.pkp", t.TempDir())
			id := s.Pending(ctx, 1)[0].ID
			s.shortcut = &shortcutDelivery{queue: s, id: id, page: 1, window: window.ID(), target: ShortcutTarget{Account: owner.key, Entry: Entry{ID: "f1", Category: "video", Playable: true}}}
			initial := p.State().PlayID
			result := make(chan int64, 1)
			go func() {
				got, _ := s.PlayOpen(ctx, 1, id, 0, 1, false)
				result <- got
			}()
			select {
			case <-entered:
			case <-result:
				t.Fatal("shortcut did not reach the live lookup")
			}
			page := uint(1)
			switch action {
			case "reload":
				page++
				s.PageLoading(page)
				s.PageReady(page)
			case "lock":
				lock.mu.Lock()
				lock.lockGen++ // fully locked and unlocked during the lookup
				lock.mu.Unlock()
			case "close":
				if err := p.closePopout(window); err != nil {
					t.Error(err)
				}
			}
			close(release)
			if got := <-result; got != 0 || p.State().PlayID != initial {
				t.Fatal("late lookup started playback")
			}
			if item := s.Pending(ctx, page)[0]; item.Delivered != (action == "close") {
				t.Fatalf("wrong retry after %s: %+v", action, item)
			}
			if action != "close" && s.Ack(ctx, 1, id, false) {
				t.Fatal("invalid attempt discarded the request")
			}
		})
	}
}

func TestExternalPlayerReceiptAndCloseAcrossReload(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	media, _ := serveClip(t, clip)
	var calls atomic.Int32
	d, p := playingDrive(t, func() string {
		calls.Add(1)
		return videoJSON(media.URL+"/origin", media.URL+"/t480")
	})
	owner, _ := d.active()
	main := &menuWindowRecorder{}
	ctx := previewTestContext(main)
	lock := &AppLockService{}
	s := NewExternalOpenService()
	s.start(&MenuBarService{main: main, drive: d, player: p, lock: lock}, func(bool) {})
	window := application.NewWindow(application.WebviewWindowOptions{Name: "player"})
	p.popoutMu.Lock()
	p.popout = window
	p.popoutMu.Unlock()
	p.shortcutClosed = s.playerClosed
	s.PageLoading(1)
	s.PageReady(1)
	s.OpenFile("clip.pkp", t.TempDir())
	id := s.Pending(ctx, 1)[0].ID
	s.shortcut = &shortcutDelivery{queue: s, id: id, page: 1, target: ShortcutTarget{Account: owner.key, Entry: Entry{ID: "f1", Category: "video", Playable: true}}}
	if w, err := s.OpenPlayer(ctx, 1, id, false); err != nil || w != window.ID() {
		t.Fatalf("open player: %v %v", w, err)
	}
	s.PageSuspended(1)
	playID, err := s.PlayOpen(ctx, 1, id, 0, 1, false)
	if err != nil || playID == 0 || s.Ack(ctx, 1, id, true) {
		t.Fatalf("suspended open: %v %v", playID, err)
	}
	s.PageLoading(2)
	s.PageReady(2)
	lock.locked = true
	lock.lockGen++
	if s.Pending(ctx, 2) != nil {
		t.Fatal("locked coordinator received a track")
	}
	lock.locked = false
	item := s.Pending(ctx, 2)[0]
	if !item.Delivered || item.Playback == nil || item.Playback.PlayID != playID || item.Playback.WindowID != window.ID() || item.Playback.Account != owner.key {
		t.Fatalf("replacement did not adopt playback: %+v", item)
	}
	for _, page := range []uint{1, 2} {
		if got, err := s.PlayOpen(ctx, page, id, 0, 1, false); err != nil || got != 0 {
			t.Fatalf("replayed shortcut: %v %v", got, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("PLAY requests = %d", calls.Load())
	}
	if err := p.closePopout(window); err != nil {
		t.Fatal(err)
	}
	s.PageLoading(3)
	s.PageReady(3)
	if item := s.Pending(ctx, 3)[0]; !item.Delivered || item.Playback != nil {
		t.Fatalf("closed player would reopen: %+v", item)
	}
	path := s.Pending(ctx, 3)[0].Value
	s.OpenFile(path, "")
	if pending := s.Pending(ctx, 3); len(pending) != 2 || pending[1].ID == id || pending[1].Delivered {
		t.Fatalf("explicit reopen was swallowed by the close receipt: %+v", pending)
	}
	if s.Ack(ctx, 1, id, true) || !s.Ack(ctx, 3, id, false) {
		t.Fatal("wrong player receipt owner")
	}
	waitFor(t, time.Second, "unhosted shortcut stop", func() bool { return p.State().PlayID != playID })
}

func TestExternalOpenRejectsWithoutRaising(t *testing.T) {
	s := NewExternalOpenService()
	raised := 0
	s.start(nil, func(bool) { raised++ })
	cwd := t.TempDir()
	if s.OpenURL(externalFileURL(filepath.Join(cwd, "a.torrent"))) {
		t.Fatal("browser URL ingress accepted a local file")
	}
	s.OpenArgs(nil, cwd)
	s.OpenArgs([]string{"pkp"}, cwd)
	s.OpenArgs([]string{"pkp", "--unrecognized", "https://example.com/a.torrent", "magnet:?xt=broken", "pkp://open/a.torrent"}, cwd)
	if raised != 0 || len(s.Pending(t.Context(), 0)) != 0 {
		t.Fatalf("unsupported launch raised app or enqueued input: raised=%d, pending=%+v", raised, s.Pending(t.Context(), 0))
	}
}

func TestExternalShareURLsStageOnlyTrustedShareLinks(t *testing.T) {
	const link = "https://mypikpak.com/s/Share_123-abc?pass_code=Ab12"
	s := NewExternalOpenService()
	if !s.OpenURL("pkp://share?url=" + url.QueryEscape(link)) {
		t.Fatal("explicit share deeplink was rejected")
	}
	s.OpenURL("https://www.mypikpak.com/s/Share_123-abc/nested?password=Ab12")
	pending := s.Pending(t.Context(), 0)
	if len(pending) != 1 || pending[0].Kind != "share" || pending[0].Value != link {
		t.Fatalf("share identity or access code was lost: %+v", pending)
	}
	for _, bad := range []string{
		"pkp://share?url=" + url.QueryEscape(link) + "&file=/tmp/a.torrent",
		"pkp://share?url=" + url.QueryEscape(link) + "&url=" + url.QueryEscape(link),
		"pkp://share?url=file%3A%2F%2F%2Ftmp%2Fa.torrent",
		"pkp://share?url=" + url.QueryEscape(link) + "#",
		"pkp://share/open?url=" + url.QueryEscape(link),
		"pkp://user@share?url=" + url.QueryEscape(link),
		"pkp://share?url=" + url.QueryEscape("https://mypikpak.com.evil.example/s/a"),
		"https://mypikpak.com/s/a%2fb",
		"https://mypikpak.com/s/a?pass_code=%E2%80%A8",
		"pkp://share?url=" + url.QueryEscape("https://mypikpak.com/s/a?password=%E2%80%A9"),
		"https://mypikpak.com/s/a?pass_code=%FF",
	} {
		if s.OpenURL(bad) {
			t.Errorf("unsafe URL accepted: %q", bad)
		}
	}
	if len(s.Pending(t.Context(), 0)) != 1 {
		t.Fatal("rejected URLs changed the retained share")
	}
	s.Ack(t.Context(), 0, pending[0].ID, false)
	s.OpenArgs([]string{"pkp", link, externalTestMagnet}, t.TempDir())
	again := s.Pending(t.Context(), 0)
	if len(again) != 2 || again[0].Kind != "share" || again[0].ID <= pending[0].ID || again[1].Kind != "magnet" {
		t.Fatalf("share reopen or existing magnet route was lost: %+v", again)
	}
}

func TestExternalOpenCoalescesPendingDuplicatesButAllowsReopening(t *testing.T) {
	s := NewExternalOpenService()
	cwd := t.TempDir()
	s.OpenURL(externalTestMagnet)
	s.OpenURL(strings.Replace(externalTestMagnet, "magnet:", "MAGNET:", 1))
	s.OpenFile("sample.torrent", cwd)
	s.OpenArgs([]string{"pkp", externalTestMagnet, "sample.torrent"}, cwd)
	pending := s.Pending(t.Context(), 0)
	if len(pending) != 2 || pending[0].Kind != "magnet" || pending[1].Kind != "torrent" {
		t.Fatalf("duplicate OS deliveries were queued again: %+v", pending)
	}
	s.Ack(t.Context(), 0, pending[0].ID, false)
	s.OpenURL(externalTestMagnet)
	reopened := s.Pending(t.Context(), 0)
	if len(reopened) != 2 || reopened[0] != pending[1] || reopened[1].Value != externalTestMagnet || reopened[1].ID <= pending[1].ID {
		t.Fatalf("deliberately reopening an acknowledged link was lost: %+v", reopened)
	}
}

func TestExternalOpenAckDoesNotLoseConcurrentArrivals(t *testing.T) {
	s := NewExternalOpenService()
	s.OpenURL(externalTestMagnet)
	staged := s.Pending(t.Context(), 0)[0]
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.OpenURL(fmt.Sprintf("%s&dn=%d", externalTestMagnet, i))
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.Ack(t.Context(), 0, staged.ID, false)
		s.Ack(t.Context(), 0, staged.ID, false)
	}()
	wg.Wait()
	pending := s.Pending(t.Context(), 0)
	if len(pending) != 64 {
		t.Fatalf("stale page acknowledgement lost newer arrivals: %d pending", len(pending))
	}
	last := staged.ID
	seen := make(map[string]bool)
	for _, item := range pending {
		if item.ID <= last || seen[item.Value] {
			t.Fatalf("queue lost arrival order or duplicated a request: %+v", pending)
		}
		last = item.ID
		seen[item.Value] = true
	}
}

func TestClipboardShareFiltersPrivateTextWithoutEnqueuing(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop clipboard filtering")
	}
	const link = "https://mypikpak.com/s/Clipboard_123?pass_code=Ab12"
	for _, tc := range []struct{ text, want string }{
		{" \n" + link + "\n ", link},
		{"pkp://share?url=" + url.QueryEscape(link), link},
		{"private password 123456", ""},
		{"https://foreign.example/s/Clipboard_123", ""},
		{link + "\nhttps://example.com", ""},
	} {
		s := NewExternalOpenService()
		s.clipboard = func() (string, bool) { return tc.text, true }
		if got := s.ClipboardShare(); got != tc.want {
			t.Errorf("clipboard %q = %q, want %q", tc.text, got, tc.want)
		}
		if len(s.Pending(t.Context(), 0)) != 0 {
			t.Fatal("sampling the clipboard enqueued an external launch")
		}
	}
	s := NewExternalOpenService()
	s.clipboard = func() (string, bool) { return link, false }
	if got := s.ClipboardShare(); got != "" {
		t.Fatalf("failed clipboard read returned %q", got)
	}
}

func TestClipboardShareNeverReadsServerClipboard(t *testing.T) {
	if !application.System.IsServer() {
		t.Skip("server clipboard boundary")
	}
	s := NewExternalOpenService()
	s.clipboard = func() (string, bool) {
		t.Fatal("server client accessed the host clipboard")
		return "", false
	}
	if got := s.ClipboardShare(); got != "" {
		t.Fatalf("server returned clipboard share %q", got)
	}
}

func TestExternalActivateURLValidation(t *testing.T) {
	s := NewExternalOpenService()
	if !s.OpenURL("pkp://activate?code=PKP-ABCD1234-EFGH5678") {
		t.Fatal("valid activate deeplink was rejected")
	}
	pending := s.Pending(t.Context(), 0)
	if len(pending) != 1 || pending[0].Kind != "activate" || pending[0].Value != "PKP-ABCD1234-EFGH5678" {
		t.Fatalf("unexpected pending activate = %+v", pending)
	}
	for _, bad := range []string{
		"pkp://activate?code=short",
		"pkp://activate/extra?code=PKP-ABCD1234",
		"pkp://user@activate?code=PKP-ABCD1234",
		"pkp://activate?code=PKP-ABCD1234#",
		"pkp://activate?code=PKP-ABCD1234&extra=1",
		"pkp://activate?code=bad%20code%201234",
	} {
		if s.OpenURL(bad) {
			t.Errorf("unsafe activate URL accepted: %q", bad)
		}
	}
	if len(s.Pending(t.Context(), 0)) != 1 {
		t.Fatalf("rejected URLs altered pending items: %+v", s.Pending(t.Context(), 0))
	}
}

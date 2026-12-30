package services

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	viewerReturnWait = time.Minute
	viewerAckWait    = 45 * time.Second // allow a main-page reload and its one startup retry
)

// ViewerWindowState is an independent snapshot, never a mirror of selection.
type ViewerWindowState struct {
	WindowID uint    `json:"windowId"`
	Entry    Entry   `json:"entry"`
	Siblings []Entry `json:"siblings"`
	Source   string  `json:"source"`
	Sort     string  `json:"sort"`
	Asc      bool    `json:"asc"`
	Comic    bool    `json:"comic"`
}

type ViewerReturnRequest struct {
	Account string            `json:"account"`
	State   ViewerWindowState `json:"state"`
}

type viewerWindow struct {
	window    *application.WebviewWindow
	account   *accountSession
	epoch     uint64
	state     ViewerWindowState
	creating  bool
	closing   bool
	returning bool
}

func (v *viewerWindow) expired() bool {
	return v.closing || v.account.sessionEpoch.Load() != v.epoch
}

func (d *DriveService) viewerAccount(ctx context.Context) (*accountSession, error) {
	if caller := callerWindow(ctx); caller != nil {
		d.viewerMu.Lock()
		view, ok := d.viewerWindows[caller.ID()]
		d.viewerMu.Unlock()
		if ok {
			if d.byKey(view.account.key) != view.account {
				return nil, errNoSuchAccount
			}
			if view.expired() {
				return nil, context.Canceled
			}
			return view.account, nil
		}
		if strings.HasPrefix(caller.Name(), "viewer-") {
			return nil, context.Canceled
		}
	}
	return d.active()
}

// ViewerIdentity scopes local reading positions to this window's account.
func (d *DriveService) ViewerIdentity(ctx context.Context) (string, error) {
	s, err := d.viewerAccount(ctx)
	if err != nil {
		return "", err
	}
	return s.key, nil
}

// ViewerList reads the opening account even while the main window browses another.
func (d *DriveService) ViewerList(ctx context.Context, req ListRequest) (ListPage, error) {
	s, err := d.viewerAccount(ctx)
	if err != nil {
		return ListPage{}, err
	}
	req.View = "all"
	req.Query = ""
	req.Category = "all"
	if idx := s.index(); idx != nil && idx.syncer.Ready() {
		return listIndexed(idx.store, req)
	}
	return d.listLive(s, req)
}

type previewOwnerKey struct {
	windowID uint
	clientID string
}

func (d *DriveService) previewOwner(ctx context.Context) previewOwnerKey {
	caller := callerWindow(ctx)
	if caller == nil {
		return previewOwnerKey{}
	}
	// Browser window IDs change on reconnect; the client ID survives registration too.
	if browser, ok := caller.(interface{ ClientID() string }); ok {
		return previewOwnerKey{clientID: browser.ClientID()}
	}
	return previewOwnerKey{windowID: caller.ID()}
}

// Register after the hide/return hooks: Wails stops at a cancelled close.
func (p *PlayerService) trackPreviewWindow(window application.Window) {
	id := window.ID()
	p.registerPreviewWindow(id)
	window.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
		p.closePreviewWindow(previewOwnerKey{windowID: id})
	})
}

// The metadata lookup precedes publication, so revoking the local URL alone
// cannot interrupt it. Keep both the caller's and the native window's lifetime.
func (d *DriveService) previewContext(ctx context.Context, owner previewOwnerKey) (context.Context, context.CancelFunc) {
	if owner.windowID == 0 || d.player == nil {
		return ctx, func() {}
	}
	p := d.player
	p.previewMu.Lock()
	view := p.previews[owner]
	p.previewMu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	if view == nil {
		cancel()
		return ctx, cancel
	}
	stop := context.AfterFunc(view.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// Only windows still booting have an entry. The native caller, never an ID
// supplied by JavaScript, identifies the page that can complete a launch.
var startingWindows sync.Map // *application.WebviewWindow -> chan bool

func beginWindow(w *application.WebviewWindow) <-chan bool {
	ready := make(chan bool, 1)
	startingWindows.Store(w, ready)
	return ready
}

func finishWindow(w application.Window, ok bool) {
	if ch, found := startingWindows.LoadAndDelete(w); found {
		ch.(chan bool) <- ok
	}
}

// ContentReady acknowledges the mounted viewer or the synchronized player.
func (d *DriveService) ContentReady(ctx context.Context, ok bool) {
	finishWindow(callerWindow(ctx), ok && !d.shortcutLocked())
}

func awaitWindow(w *application.WebviewWindow, ready <-chan bool, stop <-chan struct{}) bool {
	defer startingWindows.Delete(w)
	select {
	case ok := <-ready:
		return ok
	case <-stop:
	case <-time.After(12 * time.Second):
	}
	return false
}

// OpenViewerWindow keeps the source account even if the main page changes
// before the native window is created. A detached caller cannot change owners.
func (d *DriveService) OpenViewerWindow(ctx context.Context, account string, state ViewerWindowState) error {
	return d.openViewerWindow(ctx, account, state, nil)
}

func (d *DriveService) openViewerWindow(ctx context.Context, account string, state ViewerWindowState, delivery *shortcutDelivery) error {
	s := d.byKey(account)
	if s == nil || account == "" {
		return errNoSuchAccount
	}
	if d.menu != nil && !d.menu.mainCaller(ctx) || d.shortcutLocked() {
		return context.Canceled
	}
	// Take the epoch before the liveness check: expiry during creation must
	// invalidate the pending window even if the account signs back in.
	view := viewerWindow{account: s, epoch: s.sessionEpoch.Load(), state: state}
	if _, err := s.api(); err != nil {
		return err
	}
	app := application.Get()
	if app == nil || d.viewerDispatch == nil {
		return i18n.New("无法打开查看窗口")
	}
	if d.shuttingDown() {
		return context.Canceled
	}
	width, height := 1000, 760
	if state.Entry.Folder {
		width, height = 820, 540
	}
	window := application.NewWindow(application.WebviewWindowOptions{
		Name:  "viewer-" + rand.Text(),
		Title: state.Entry.Name,
		Width: width, Height: height, MinWidth: 480, MinHeight: 360,
		URL: "/?window=viewer", Hidden: true,
		BackgroundColour: application.NewRGB(14, 16, 24),
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBarHiddenInset,
		},
	})
	view.window = window
	var aborted atomic.Bool
	abort := func() { aborted.Store(true); window.Close() }
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !aborted.Load() {
			delivery.viewerClosed()
		}
		if d.viewerClosing(window.ID()) {
			event.Cancel()
		}
		finishWindow(window, false)
	})
	window.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		d.settingsMu.Lock()
		settings := d.readSettings()
		d.settingsMu.Unlock()
		d.applyWebviewProxy(d.proxyConfig(settings))
	})
	mounted := beginWindow(window)
	created := make(chan error, 1)
	d.viewerDispatch(func() {
		if !delivery.current() {
			created <- context.Canceled
			return
		}
		created <- d.createViewer(view, func() {
			app.Window.Add(window)
			window.Run()
		}, func() {
			window.Show()
			ApplyWindowTheme(window)
		}, abort)
	})
	select {
	case err := <-created:
		if err != nil {
			startingWindows.Delete(window)
			return err
		}
	case <-d.appDone:
		startingWindows.Delete(window)
		return context.Canceled
	}
	ok := awaitWindow(window, mounted, d.appDone)
	d.viewerMu.Lock()
	current, live := d.viewerWindows[window.ID()]
	d.viewerMu.Unlock()
	if !live || current.expired() || d.shuttingDown() {
		return context.Canceled
	}
	if !ok {
		d.queueViewerClose(abort)
		return i18n.New("无法打开查看窗口")
	}
	return nil
}

// WebView2 pumps messages inside Run. Even a callback on the UI thread can
// re-enter creation. Revoke access immediately, but let Run finish before Close.
func (d *DriveService) createViewer(view viewerWindow, create, show, closeWindow func()) error {
	view.creating = true
	if !d.registerViewer(view) {
		return context.Canceled
	}
	create()
	id := view.window.ID()
	d.viewerMu.Lock()
	current := d.viewerWindows[id]
	current.creating = false
	current.closing = current.expired() || d.shuttingDown() || d.shortcutLocked()
	if current.closing {
		delete(d.viewerWindows, id)
	} else {
		d.viewerWindows[id] = current
	}
	d.viewerMu.Unlock()
	if current.closing {
		d.releaseViewer(id)
		if !d.shuttingDown() {
			closeWindow()
		}
		return context.Canceled
	}
	show()
	return nil
}

// A cancelled close is replayed by createViewer, not by a second UI post.
func (d *DriveService) viewerClosing(id uint) bool {
	d.viewerMu.Lock()
	view, exists := d.viewerWindows[id]
	if view.creating {
		view.closing = true
		d.viewerWindows[id] = view
	} else {
		delete(d.viewerWindows, id)
	}
	d.viewerMu.Unlock()
	if exists && !view.creating {
		d.releaseViewer(id)
	}
	return view.creating
}

func (d *DriveService) releaseViewer(id uint) {
	if d.menu != nil {
		d.menu.cancelReturn(id, nil)
		d.menu.recoverUnhosted()
	}
	if d.player != nil {
		d.player.closePreviewWindow(previewOwnerKey{windowID: id})
	}
}

func (d *DriveService) registerViewer(view viewerWindow) bool {
	d.viewerMu.Lock()
	defer d.viewerMu.Unlock()
	if d.shuttingDown() || view.expired() || d.shortcutLocked() {
		return false
	}
	if d.viewerWindows == nil {
		d.viewerWindows = make(map[uint]viewerWindow)
	}
	id := view.window.ID()
	if d.player != nil {
		d.player.registerPreviewWindow(id)
	}
	d.viewerWindows[id] = view
	return true
}

func (d *DriveService) ViewerWindow(ctx context.Context) (ViewerWindowState, error) {
	caller := callerWindow(ctx)
	if caller == nil {
		return ViewerWindowState{}, fmt.Errorf("viewer: no calling window")
	}
	d.viewerMu.Lock()
	view, ok := d.viewerWindows[caller.ID()]
	d.viewerMu.Unlock()
	if !ok || view.expired() {
		return ViewerWindowState{}, fmt.Errorf("viewer: window closed")
	}
	state := view.state
	state.WindowID = caller.ID()
	return state, nil
}

// ReturnViewerToMain requests a handoff; only the main window may acknowledge it.
func (d *DriveService) ReturnViewerToMain(ctx context.Context, state ViewerWindowState) error {
	if d.shuttingDown() {
		return context.Canceled
	}
	caller := callerWindow(ctx)
	if caller == nil || d.menu == nil {
		return i18n.New("无法打开查看窗口")
	}
	s, err := d.viewerAccount(ctx)
	if err != nil {
		return err
	}
	if _, err := s.api(); err != nil {
		return err
	}
	d.viewerMu.Lock()
	view, ok := d.viewerWindows[caller.ID()]
	if !ok || view.expired() {
		d.viewerMu.Unlock()
		return context.Canceled
	}
	if view.creating || view.returning {
		d.viewerMu.Unlock()
		return context.Canceled
	}
	id := caller.ID()
	state.WindowID = id
	req := &menuRequest{
		MenuBarOpen: MenuBarOpen{Target: "viewer", Viewer: &ViewerReturnRequest{Account: s.key, State: state}},
		done:        make(chan bool, 1),
		deadline:    time.NewTimer(viewerReturnWait),
	}
	defer req.deadline.Stop()
	// Registration and withdrawal must not pass each other. No UI calls
	// under viewerMu, including asynchronous dispatch on a reentrant UI loop.
	if !d.menu.enqueue(req) {
		d.viewerMu.Unlock()
		return context.Canceled
	}
	view.returning = true
	d.viewerWindows[id] = view
	d.viewerMu.Unlock()
	d.menu.syncWindows()
	d.menu.mark()

	accepted, err := d.waitViewerReturn(ctx, id, req)
	if accepted {
		if active, activeErr := d.active(); activeErr != nil || active != s {
			err = context.Canceled
		} else {
			_, err = s.api()
		}
	}
	d.viewerMu.Lock()
	current, exists := d.viewerWindows[id]
	if !exists || current.expired() || d.shuttingDown() {
		d.viewerMu.Unlock()
		return context.Canceled
	}
	if accepted && err == nil {
		delete(d.viewerWindows, id)
		d.viewerMu.Unlock()
		d.releaseViewer(id)
		d.queueViewerClose(view.window.Close)
	} else {
		current.returning = false
		d.viewerWindows[id] = current
		d.viewerMu.Unlock()
	}
	return err
}

func (d *DriveService) waitViewerReturn(ctx context.Context, id uint, req *menuRequest) (bool, error) {
	select {
	case accepted := <-req.done:
		return accepted, nil
	case <-d.appDone:
		return false, context.Canceled
	case <-ctx.Done():
		if d.menu.cancelReturn(id, req) {
			return false, ctx.Err()
		}
	case <-req.deadline.C:
		if d.menu.cancelReturn(id, req) {
			return false, i18n.New("主窗口未确认接收，查看窗口已保留，请重试。")
		}
	}
	return <-req.done, nil // acknowledgement won the race
}

// Revoke access immediately, even if a re-login beats the UI queue. Only
// the native windows from the expired session travel to the UI thread.
func (d *DriveService) closeUnavailableViewers() {
	var closing []*application.WebviewWindow
	d.viewerMu.Lock()
	for id, view := range d.viewerWindows {
		if view.expired() && !view.creating {
			delete(d.viewerWindows, id)
			closing = append(closing, view.window)
		}
	}
	d.viewerMu.Unlock()
	for _, window := range closing {
		d.releaseViewer(window.ID())
		d.queueViewerClose(window.Close)
	}
}

// A LAN worker can be joined by shutdown on the UI thread. Never wait for
// that thread, and leave the final window sweep to Wails once it is exiting.
func (d *DriveService) queueViewerClose(closeWindow func()) {
	if d.viewerDispatch == nil || d.shuttingDown() {
		return
	}
	d.viewerDispatch(func() {
		if !d.shuttingDown() {
			closeWindow()
		}
	})
}

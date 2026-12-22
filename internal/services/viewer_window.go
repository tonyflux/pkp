package services

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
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
	id := caller.ID()
	owner := previewOwnerKey{windowID: id}
	d.viewerMu.Lock()
	if d.previewOwners == nil {
		d.previewOwners = make(map[uint]bool)
	}
	first := !d.previewOwners[id]
	d.previewOwners[id] = true
	d.viewerMu.Unlock()
	if first {
		caller.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
			if d.player != nil {
				d.player.closePreviewWindow(owner)
			}
		})
	}
	return owner
}

// OpenViewerWindow creates a detached viewer from the current file snapshot.
func (d *DriveService) OpenViewerWindow(ctx context.Context, state ViewerWindowState) error {
	s, err := d.viewerAccount(ctx)
	if err != nil {
		return err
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
	window := application.NewWindow(application.WebviewWindowOptions{
		Name:  "viewer-" + rand.Text(),
		Title: state.Entry.Name,
		Width: 1000, Height: 760, MinWidth: 480, MinHeight: 360,
		URL: "/?window=viewer", Hidden: true,
		BackgroundColour: application.NewRGB(14, 16, 24),
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBarHiddenInset,
		},
	})
	view.window = window
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if d.viewerClosing(window.ID()) {
			event.Cancel()
		}
	})
	window.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		d.settingsMu.Lock()
		settings := d.readSettings()
		d.settingsMu.Unlock()
		d.applyWebviewProxy(d.proxyConfig(settings))
	})
	ready := make(chan error, 1)
	d.viewerDispatch(func() {
		ready <- d.createViewer(view, func() {
			app.Window.Add(window)
			window.Run()
		}, func() {
			window.Show()
			ApplyWindowTheme(window)
		}, window.Close)
	})
	select {
	case err := <-ready:
		return err
	case <-d.appDone:
		return context.Canceled
	}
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
	current.closing = current.expired() || d.shuttingDown()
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
	}
	if d.player != nil {
		d.player.closePreviewWindow(previewOwnerKey{windowID: id})
	}
}

func (d *DriveService) registerViewer(view viewerWindow) bool {
	d.viewerMu.Lock()
	defer d.viewerMu.Unlock()
	if d.shuttingDown() || view.expired() {
		return false
	}
	if d.viewerWindows == nil {
		d.viewerWindows = make(map[uint]viewerWindow)
	}
	d.viewerWindows[view.window.ID()] = view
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

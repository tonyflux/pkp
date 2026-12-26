package services

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Only the identity is used by viewerAccount; no native window is constructed.
type viewerCaller struct {
	application.Window
	id   uint
	name string
}

func (w viewerCaller) ID() uint     { return w.id }
func (w viewerCaller) Name() string { return w.name }

func TestViewerKeepsOpeningAccountAndNeverFallsBackAfterClose(t *testing.T) {
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if !authAndTokenRoutes(w, r) {
			w.Write([]byte(`{}`))
		}
	})
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	opening, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	seedSession(t, svc, "another@example.com")
	caller := viewerCaller{id: 41, name: "viewer-test"}
	ctx := context.WithValue(context.Background(), application.WindowKey, application.Window(caller))
	svc.viewerWindows = map[uint]viewerWindow{41: {account: opening}}
	got, err := svc.viewerAccount(ctx)
	if err != nil || got != opening {
		t.Fatalf("viewer followed active account: got %v, error %v", got, err)
	}
	delete(svc.viewerWindows, 41)
	if _, err := svc.viewerAccount(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("closed viewer fell back to current account: %v", err)
	}
	svc.viewerWindows[41] = viewerWindow{account: &accountSession{key: "removed-account"}}
	if _, err := svc.viewerAccount(ctx); !errors.Is(err, errNoSuchAccount) {
		t.Fatalf("removed account fell back to current account: %v", err)
	}
}

func TestViewerWindowMount(t *testing.T) {
	for _, scenario := range []string{"ready", "failed", "closed", "expired", "locked", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &DriveService{}
				w := application.NewWindow(application.WebviewWindowOptions{Name: "viewer-test"})
				ready := beginWindow(w)
				d.ContentReady(previewTestContext(application.NewWindow(application.WebviewWindowOptions{})), true)
				switch scenario {
				case "timeout":
				case "expired":
					stop := make(chan struct{})
					close(stop)
					d.appDone = stop
				case "closed":
					finishWindow(w, false)
					d.ContentReady(previewTestContext(w), true)
				default:
					d.appLock = &AppLockService{locked: scenario == "locked"}
					d.menu = &MenuBarService{lock: d.appLock}
					d.ContentReady(previewTestContext(w), scenario != "failed")
				}
				if awaitWindow(w, ready, d.appDone) != (scenario == "ready") {
					t.Fatal("wrong window acknowledgement")
				}
			})
		})
	}
}

func TestViewerCloseInsideNativeCreation(t *testing.T) {
	for _, scenario := range []string{"live", "expire", "user close", "shutdown", "lock"} {
		t.Run(scenario, func(t *testing.T) {
			s := &accountSession{key: "a"}
			d := &DriveService{current: s, accounts: []*accountSession{s}, player: &PlayerService{}}
			w := application.NewWindow(application.WebviewWindowOptions{Name: "viewer-test"})
			ctx := previewTestContext(w)
			view := viewerWindow{window: w, account: s}
			var shown, closed int
			d.viewerDispatch = func(fn func()) { t.Error("close dispatched into the native pump"); fn() }
			err := d.createViewer(view, func() {
				if got, err := d.viewerAccount(ctx); err != nil || got != s {
					t.Fatalf("page could not reach its owner during Run: %v", err)
				}
				switch scenario {
				case "live":
					return
				case "expire":
					s.sessionEpoch.Add(1)
					d.closeUnavailableViewers()
					d.closeUnavailableViewers()
				case "user close":
					if !d.viewerClosing(w.ID()) || !d.viewerClosing(w.ID()) {
						t.Fatal("native close not cancelled while Run was active")
					}
				case "lock":
					d.appLock = &AppLockService{locked: true}
					d.menu = &MenuBarService{lock: d.appLock}
					return
				case "shutdown":
					d.stopping.Store(true)
					return
				}
				if _, err := d.viewerAccount(ctx); !errors.Is(err, context.Canceled) || shown != 0 || closed != 0 {
					t.Fatalf("nested callback: access=%v shown=%d closed=%d", err, shown, closed)
				}
			}, func() { shown++ }, func() { closed++ })
			if scenario == "live" {
				if err != nil || shown != 1 || closed != 0 || d.viewerClosing(w.ID()) {
					t.Fatalf("completed creation: %v, shown=%d closed=%d", err, shown, closed)
				}
				return
			}
			wantClosed := 1
			if scenario == "shutdown" {
				wantClosed = 0 // Wails owns the shutdown sweep.
			}
			if !errors.Is(err, context.Canceled) || shown != 0 || closed != wantClosed || len(d.viewerWindows) != 0 || !d.player.previewClosed[previewOwnerKey{windowID: w.ID()}] {
				t.Fatalf("cancelled creation: %v, shown=%d closed=%d, viewers=%d", err, shown, closed, len(d.viewerWindows))
			}
		})
	}
}

// NewWindow alone allocates an identity; no native window, app or UI loop runs.
func TestExpireRevokesOnlyTheOldViewerBeforeUIRuns(t *testing.T) {
	client := &drive.Client{}
	s := &accountSession{key: "a", client: client, rec: accountRecord{Label: "First"}}
	other := &accountSession{key: "b", client: &drive.Client{}}
	svc := &DriveService{
		opts: DriveOptions{NoIndexSync: true}, configDir: t.TempDir(), log: quiet(),
		accounts: []*accountSession{s, other}, current: other, player: &PlayerService{},
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })
	svc.replaceIndex(s, client)
	idx := s.index()
	if idx == nil {
		t.Fatal("failed to open the original index")
	}
	viewer := func(owner *accountSession) viewerWindow {
		return viewerWindow{
			window:  application.NewWindow(application.WebviewWindowOptions{Name: "viewer-test"}),
			account: owner, epoch: owner.sessionEpoch.Load(),
		}
	}
	old, pending, live := viewer(s), viewer(s), viewer(other)
	if !svc.registerViewer(old) || !svc.registerViewer(live) {
		t.Fatal("could not register live viewers")
	}
	var queued []func()
	svc.viewerDispatch = func(fn func()) {
		if svc.idxMu.TryLock() {
			svc.idxMu.Unlock()
		} else {
			t.Error("expiry still holds the index lock at UI dispatch")
		}
		if idx.ctx.Err() == nil || s.index() != nil {
			t.Error("UI dispatch preceded closing the invalidated index")
		}
		if svc.viewerMu.TryLock() {
			svc.viewerMu.Unlock()
		} else {
			t.Error("UI dispatch holds the viewer lock")
		}
		queued = append(queued, fn)
	}
	var notices []notice
	sink := func(n notice) {
		if svc.idxMu.TryLock() {
			svc.idxMu.Unlock()
		} else {
			t.Error("session notification holds the index lock")
		}
		notices = append(notices, n)
	}
	svc.notices.Store(&sink)
	svc.expire(s, client)
	if len(notices) != 1 || notices[0].Account != s.key || notices[0].Name != "First" || len(queued) != 1 {
		t.Fatalf("expiry notices = %+v, queued closes = %d", notices, len(queued))
	}
	if _, err := svc.viewerAccount(previewTestContext(old.window)); !errors.Is(err, context.Canceled) || !svc.player.previewClosed[previewOwnerKey{windowID: old.window.ID()}] {
		t.Fatalf("expired viewer retained access while close was queued: %v", err)
	}
	// The old window must close even after signing back in, but neither an
	// old open request nor an old client failure may affect the new viewer.
	s.client, s.needsPassword = &drive.Client{}, false
	svc.replaceIndex(s, s.client)
	freshIndex := s.index()
	fresh := viewer(s)
	if svc.registerViewer(pending) || !svc.registerViewer(fresh) {
		t.Fatal("a pending open crossed the expiry boundary or blocked a fresh open")
	}
	svc.expire(s, client)
	svc.replaceIndex(s, client)
	queued[0]()
	for _, view := range []viewerWindow{fresh, live} {
		if got, err := svc.viewerAccount(previewTestContext(view.window)); err != nil || got != view.account || svc.player.previewClosed[previewOwnerKey{windowID: view.window.ID()}] {
			t.Fatalf("live viewer %d lost its account or preview: %v", view.window.ID(), err)
		}
	}
	if len(queued) != 1 || len(notices) != 1 || s.needsPassword || freshIndex == nil || s.index() != freshIndex {
		t.Fatal("an obsolete client disturbed the replacement session")
	}
	// Removal must invalidate this second generation as well, even though
	// the account currently on screen is still available.
	if _, err := svc.RemoveAccount(s.key); err != nil {
		t.Fatal(err)
	}
	if len(queued) != 2 || !svc.player.previewClosed[previewOwnerKey{windowID: fresh.window.ID()}] || len(svc.viewerWindows) != 1 {
		t.Fatal("removal left the reauthenticated viewer open or closed the other account's viewer")
	}
}

func TestViewerExpiryDuringShutdown(t *testing.T) {
	for phase, appExit := range map[string]bool{"LAN stopping before drive": true, "drive stopping": false} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			svc := &DriveService{configDir: t.TempDir(), log: quiet(), opts: DriveOptions{NoIndexSync: true}}
			if err := svc.ServiceStartup(ctx, application.ServiceOptions{}); err != nil {
				t.Fatal(err)
			}
			client := &drive.Client{}
			s := &accountSession{key: "a", client: client}
			svc.mu.Lock()
			svc.accounts = []*accountSession{s}
			svc.mu.Unlock()
			view := viewerWindow{window: application.NewWindow(application.WebviewWindowOptions{Name: "viewer-test"}), account: s}
			if !svc.registerViewer(view) {
				t.Fatal("could not register live viewer")
			}
			var queued []func()
			svc.viewerDispatch = func(fn func()) { queued = append(queued, fn) }
			closed := 0
			closeWindow := func() { closed++ }
			svc.queueViewerClose(closeWindow)
			if len(queued) != 1 || closed != 0 {
				t.Fatal("viewer close was not handed off to the UI queue")
			}
			queued[0]()
			if closed != 1 {
				t.Fatal("an active app dropped the queued viewer close")
			}
			queued = queued[:0]
			svc.queueViewerClose(closeWindow)
			sink := func(notice) { t.Error("expiry announced during shutdown") }
			svc.notices.Store(&sink)
			expire := func() { svc.classify(s, client, drive.ErrPasswordRequired) }
			if appExit {
				cancel() // Wails cancels the context before stopping services in reverse order.
				expire()
			} else {
				// Shutdown joins the worker before closing the account indexes.
				stopping := make(chan struct{})
				svc.connectivityCancel = func() { close(stopping) }
				svc.connectivityWG.Go(func() {
					<-stopping
					expire()
				})
			}
			if err := svc.ServiceShutdown(); err != nil {
				t.Fatal(err)
			}
			if len(queued) != 1 || !s.needsPassword || len(svc.viewerWindows) != 0 {
				t.Fatalf("shutdown expiry: %d UI dispatches, needs password = %v, %d viewers", len(queued), s.needsPassword, len(svc.viewerWindows))
			}
			queued[0]()
			if closed != 1 {
				t.Error("a queued close ran during Wails' final window sweep")
			}
		})
	}
}

func TestViewerReturnCannotBeAcknowledgedByAnotherWindow(t *testing.T) {
	main := viewerCaller{id: 1, name: "main"}
	m := &MenuBarService{main: main, mainReady: true, page: 1}
	m.enqueue(&menuRequest{MenuBarOpen: MenuBarOpen{Target: "viewer", Viewer: &ViewerReturnRequest{Account: "one"}}, done: make(chan bool, 1)})
	open := m.NextOpen(previewTestContext(main), 1)
	ctx := previewTestContext(viewerCaller{id: 41, name: "viewer-test"})
	if m.NextOpen(ctx, 1) != nil || m.OpenPending(ctx, open.ID) || m.SwitchViewerAccount(ctx, open.ID) != nil || !errors.Is(m.FinishOpen(ctx, open.ID, true), context.Canceled) {
		t.Fatal("detached window could read or acknowledge a main-page delivery")
	}
	if !m.OpenPending(previewTestContext(main), open.ID) {
		t.Fatal("unauthorized acknowledgement changed the pending handoff")
	}
}

package services

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type menuWindowRecorder struct {
	application.Window
	calls                          []string
	wakes                          int
	withdrawn                      []uint
	closedEpoch, wakeEpoch         uint64
	minimised, fullscreen, focused bool
}

func (w *menuWindowRecorder) ID() uint { return 1 }

func (w *menuWindowRecorder) PositionWindow(application.Window, int) error {
	w.calls = append(w.calls, "position")
	return nil
}
func (w *menuWindowRecorder) GetScreen() (*application.Screen, error) { return nil, nil }
func (w *menuWindowRecorder) Size() (int, int)                        { return menuBarWidth, 420 }
func (w *menuWindowRecorder) SetContentProtection(on bool) application.Window {
	if on {
		w.calls = append(w.calls, "shield")
	}
	return w
}
func (w *menuWindowRecorder) NativeWindow() unsafe.Pointer { return nil }
func (w *menuWindowRecorder) IsFocused() bool              { return w.focused }
func (w *menuWindowRecorder) IsMinimised() bool            { return w.minimised }
func (w *menuWindowRecorder) IsFullscreen() bool           { return w.fullscreen }
func (w *menuWindowRecorder) UnFullscreen()                { w.calls = append(w.calls, "leave fullscreen") }
func (w *menuWindowRecorder) UnMinimise() {
	w.minimised = false
	w.calls = append(w.calls, "restore")
}
func (w *menuWindowRecorder) Show() application.Window { w.calls = append(w.calls, "show"); return w }
func (w *menuWindowRecorder) Hide() application.Window { w.calls = append(w.calls, "hide"); return w }
func (w *menuWindowRecorder) Focus()                   { w.calls = append(w.calls, "focus") }
func (w *menuWindowRecorder) EmitEvent(name string, args ...any) bool {
	if name == EventMenuBarOpen {
		w.wakes++
		w.wakeEpoch = args[0].(uint64)
	}
	if name == EventMenuBarWithdraw {
		w.withdrawn = append(w.withdrawn, args[0].(uint))
	}
	if name == EventSignInClosed {
		w.closedEpoch = args[0].(uint64)
	}
	return false
}
func (w *menuWindowRecorder) expect(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(w.calls, want) {
		t.Fatalf("window operations = %v, want %v", w.calls, want)
	}
	w.calls = nil
}

func TestMenuBarShortcutLaunch(t *testing.T) {
	for _, scenario := range []string{"argv", "finder", "background", "visible", "explicit", "mixed", "locked", "signed-out"} {
		t.Run(scenario, func(t *testing.T) {
			d := &DriveService{current: &accountSession{key: "owner"}}
			m := NewMenuBarService(d, nil, nil)
			d.menu = m
			main := &menuWindowRecorder{}
			m.main, m.dispatch = main, func(fn func()) { fn() }
			m.trayHost.Store(true)
			m.MainPageLoading(1)
			s := NewExternalOpenService()
			dir := t.TempDir()
			switch scenario {
			case "locked":
				m.lock = &AppLockService{locked: true}
				d.appLock = m.lock
			case "signed-out":
				d.current = nil
			case "explicit":
				m.Open("files", "", "")
			case "mixed":
				s.OpenURL(externalTestMagnet)
			case "visible", "background":
				m.MainWindowReady(1)
				main.expect(t, "show")
				if scenario == "background" {
					m.closeMain()
					main.expect(t, "hide")
				}
			}
			if scenario == "argv" || scenario == "mixed" {
				s.OpenArgs([]string{"pkp", "doc.pkp"}, dir)
			}
			s.start(m, m.openExternal)
			s.PageLoading(1)
			ctx := previewTestContext(main)
			if scenario != "argv" && scenario != "mixed" {
				s.OpenFile("doc.pkp", dir)
			}
			if scenario == "visible" || scenario == "background" {
				if main.wakes != 1 {
					t.Fatal("initial workspace was not requested on a normal launch")
				}
			}
			main.expect(t)
			if s.Pending(ctx, 1) != nil {
				t.Fatal("shortcut escaped before coordinator readiness")
			}
			m.MainWindowReady(1)
			s.PageReady(1)
			if scenario != "locked" {
				s.Ack(ctx, 1, s.Pending(ctx, 1)[0].ID, true)
			}
			switch scenario {
			case "locked", "signed-out", "mixed", "explicit":
				main.expect(t, "show", "focus")
				return
			case "visible":
				main.expect(t, "hide")
				m.MainPageLoading(2)
				s.OpenFile("another.pkp", dir)
				m.MainWindowReady(2)
				main.expect(t)
				return
			}
			m.MainPageLoading(2)
			m.MainWindowReady(2)
			main.expect(t)
			if scenario != "background" && main.wakes != 0 {
				t.Fatal("hidden shortcut loaded the workspace")
			}
			m.Open("app", "", "")
			main.expect(t, "show", "focus")
		})
	}
}

func TestMenuBarShortcutClosedBeforeAck(t *testing.T) {
	d := &DriveService{current: &accountSession{key: "a"}}
	m := NewMenuBarService(d, nil, nil)
	main := &menuWindowRecorder{}
	m.main, m.dispatch = main, func(fn func()) { fn() }
	m.MainPageLoading(1)
	s := NewExternalOpenService()
	s.OpenArgs([]string{"pkp", "movie.pkp"}, t.TempDir())
	s.start(m, m.openExternal)
	m.MainWindowReady(1)
	s.PageLoading(1)
	s.PageReady(1)
	ctx := previewTestContext(main)
	s.Ack(ctx, 1, s.Pending(ctx, 1)[0].ID, false)
	main.expect(t)
	if m.quitting.Load() || !m.hidden.Load() {
		t.Fatal("closing a shortcut should leave PKP running in the background")
	}
	m.Open("app", "", "")
	main.expect(t, "show", "focus")
}

func TestMenuBarShortcutWithoutTray(t *testing.T) {
	d := &DriveService{current: &accountSession{key: "a"}}
	p := &PlayerService{}
	m := NewMenuBarService(d, p, nil)
	main := &menuWindowRecorder{}
	m.main, m.dispatch = main, func(fn func()) { fn() }
	m.MainPageLoading(1)
	s := NewExternalOpenService()
	s.OpenArgs([]string{"pkp", "folder.pkp"}, t.TempDir())
	s.start(m, m.openExternal)
	m.MainWindowReady(1)
	m.restoreWithoutTray()
	main.expect(t)
	w := application.NewWindow(application.WebviewWindowOptions{Name: "viewer-test"})
	d.registerViewer(viewerWindow{window: w, account: d.current})
	s.PageLoading(1)
	s.PageReady(1)
	ctx := previewTestContext(main)
	s.Ack(ctx, 1, s.Pending(ctx, 1)[0].ID, true)
	m.restoreWithoutTray()
	main.expect(t)
	p.popout = application.NewWindow(application.WebviewWindowOptions{Name: "player"})
	d.viewerClosing(w.ID())
	m.restoreWithoutTray()
	main.expect(t)
	p.popout = nil
	m.restoreWithoutTray()
	m.restoreWithoutTray()
	main.expect(t, "show", "focus")
}

func TestMenuBarShortcutKeepsLaterWindowIntent(t *testing.T) {
	d := &DriveService{current: &accountSession{key: "owner"}}
	m := NewMenuBarService(d, nil, nil)
	main := &menuWindowRecorder{}
	m.main, m.dispatch = main, func(fn func()) { fn() }
	m.trayHost.Store(true)
	m.MainPageLoading(1)
	m.MainWindowReady(1)
	main.expect(t, "show")
	s := NewExternalOpenService()
	s.start(m, m.openExternal)
	s.PageLoading(1)
	s.PageReady(1)
	ctx := previewTestContext(main)
	dir := t.TempDir()
	for _, action := range []string{"failed", "child", "minimised", "fullscreen", "refocused", "reopened", "success"} {
		main.minimised, main.fullscreen, main.focused = action == "minimised", action == "fullscreen", action == "refocused"
		if action == "child" {
			s.enqueue(ExternalOpen{Kind: "shortcut", WindowID: 3, Value: "file"})
		} else {
			s.OpenFile("doc.pkp", dir)
		}
		if action == "reopened" {
			m.Open("app", "", "")
			main.expect(t, "show", "focus")
			if err := m.FinishOpen(ctx, m.NextOpen(ctx, 1).ID, true); err != nil {
				t.Fatal(err)
			}
		}
		id := s.Pending(ctx, 1)[0].ID
		s.Ack(ctx, 1, id, action != "failed")
		s.Ack(ctx, 1, id, true)
		if action == "success" {
			main.expect(t, "hide")
		} else {
			main.expect(t)
		}
	}
	m.Open("app", "", "")
	main.expect(t, "show", "focus")
}

func TestStatusLoopPollsOnlyWhileVisible(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		dirty := make(chan struct{}, 1)
		var visible bool
		var updates, reads int
		go runStatusLoop(ctx, dirty, menuBarSettle, menuBarCloudEvery, func() bool {
			updates++
			return visible
		}, func() { reads++ })
		advance := func(d time.Duration) {
			time.Sleep(d)
			synctest.Wait()
		}
		markStatus(dirty) // A hidden panel still updates the badge.
		advance(2 * menuBarCloudEvery)
		if updates != 1 || reads != 0 {
			t.Fatalf("hidden: %d updates, %d reads", updates, reads)
		}
		visible = true
		markStatus(dirty)
		synctest.Wait()
		for range 10 {
			markStatus(dirty)
		}
		advance(menuBarSettle)
		if updates != 3 {
			t.Fatalf("burst not coalesced: %d updates", updates)
		}
		advance(menuBarCloudEvery - menuBarSettle)
		if reads != 1 {
			t.Fatal("transfer events postponed the cloud refresh")
		}
		visible = false
		markStatus(dirty)
		advance(2 * menuBarCloudEvery)
		if reads != 1 {
			t.Fatal("refresh continued after hide")
		}
		visible = true
		markStatus(dirty)
		advance(menuBarCloudEvery)
		if reads != 2 {
			t.Fatal("refresh did not resume on reopen")
		}
		markStatus(dirty)
		synctest.Wait()
		cancel()
		advance(2 * menuBarCloudEvery)
		if reads != 2 {
			t.Fatal("refresh continued after shutdown during coalescing")
		}
	})
}

func TestMenuBarReopenDuringCloudRead(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	d := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		if reads.Add(1) == 1 {
			close(started)
			<-release
			io.WriteString(w, `{"tasks":[{"id":"old","phase":"PHASE_TYPE_RUNNING"}]}`)
			return
		}
		io.WriteString(w, `{"tasks":[{"id":"new","phase":"PHASE_TYPE_RUNNING"}]}`)
	})
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	m := NewMenuBarService(d, nil, nil)
	panel := &menuWindowRecorder{}
	m.panel, m.tray = panel, panel
	m.setPanelVisible(true)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("opening did not request cloud tasks")
	}
	m.setPanelVisible(false)
	m.setPanelVisible(true)
	<-m.dirty // Discard the visibility changes before releasing the old response.
	close(release)
	select {
	case <-m.dirty:
		if state := m.State(); state.Item.Task == nil || state.Item.Task.ID != "new" {
			t.Fatalf("reopened with stale cloud state: %+v", state)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reopening had to wait for the next poll")
	}
	m.setPanelVisible(false)
	m.readCloud() // A tick already dispatched when the panel closed.
	if state := m.State(); state.Cloud != "" || reads.Load() != 2 {
		t.Fatalf("hidden cloud state %q, %d requests", state.Cloud, reads.Load())
	}
}

func TestMenuBarPanelCreatedAtFirstClick(t *testing.T) {
	m := NewMenuBarService(&DriveService{}, nil, nil)
	panel := &menuWindowRecorder{}
	m.tray, m.lock = panel, &AppLockService{locked: true}
	m.dispatch = func(fn func()) { fn() }
	starts := 0
	m.createPanel = func() application.Window {
		starts++
		m.panelWindowReady()
		m.syncWindows() // a reentrant callback must not create or touch a second panel
		return panel
	}
	m.syncWindows()
	if starts != 0 {
		t.Fatal("created a panel before the first click")
	}
	m.toggle()
	panel.expect(t)
	m.Fit(420)
	panel.expect(t, "position", "shield", "show", "focus")
	m.Dismiss()
	m.PanelLoading()
	m.toggle()
	m.Fit(420)
	panel.expect(t, "hide")
	m.panelWindowReady()
	panel.expect(t, "position", "shield", "show", "focus")
	if starts != 1 {
		t.Fatalf("created %d panels across reload", starts)
	}
}

func TestMenuBarPanelCancelledDuringCreation(t *testing.T) {
	for _, quit := range []bool{false, true} {
		m := NewMenuBarService(&DriveService{}, nil, nil)
		panel := &menuWindowRecorder{}
		m.tray = panel
		m.dispatch = func(fn func()) { fn() }
		m.toggle() // tray click before application activation
		m.createPanel = func() application.Window {
			m.panelWindowReady()
			m.Fit(420)
			if quit {
				m.approveQuit()
			} else {
				m.toggle()
			}
			return panel
		}
		m.syncWindows()
		panel.expect(t)
		if !quit {
			m.toggle()
			panel.expect(t, "position", "show", "focus")
		}
	}
}

func TestMenuBarColdLaunchBeforeAttach(t *testing.T) {
	m := NewMenuBarService(&DriveService{}, nil, nil)
	m.dispatch = func(fn func()) { fn() }
	m.Open("app", "", "") // second instance, before the windows exist
	m.MainPageLoading(1)
	main, panel := &menuWindowRecorder{}, &menuWindowRecorder{}
	m.main, m.panel, m.tray = main, panel, panel
	m.toggle()
	m.Fit(420)
	m.panelWindowReady()
	panel.expect(t, "position", "show", "focus")
	main.expect(t)
	m.Open("transfers", "upload", "job")
	m.Open("app", "", "")
	panel.expect(t, "hide")
	main.expect(t)
	ctx := previewTestContext(main)
	if m.NextOpen(ctx, 1) != nil {
		t.Fatal("claimed a destination before placement")
	}
	m.MainWindowReady(1)
	main.expect(t, "show", "focus")
	if main.wakes == 0 {
		t.Fatal("no wake after placement")
	}
	// Ignore every wake, as if the main page had not subscribed yet.
	m.panelWindowReady()
	main.expect(t)
	panel.expect(t)
	for _, want := range []MenuBarOpen{{Target: "app"}, {Target: "transfers", Source: "upload", Key: "job"}} {
		got := m.NextOpen(ctx, 1)
		if got == nil || got.ID == 0 || *got != *m.NextOpen(ctx, 1) {
			t.Fatalf("lost unacknowledged destination: %+v", got)
		}
		want.ID = got.ID
		if *got != want || m.FinishOpen(ctx, got.ID, true) != nil {
			t.Fatalf("delivered destination = %+v, want %+v", got, want)
		}
	}
	if got := m.NextOpen(ctx, 1); got != nil {
		t.Fatalf("duplicate delivery: %+v", got)
	}
	m.MainPageLoading(2)
	m.SetUnsaved(ctx, 2, "unsubmitted link")
	m.SetUnsaved(ctx, 1, "")
	if m.unsaved != "unsubmitted link" {
		t.Fatal("the previous page silenced the current quit warning")
	}
}

func TestMenuBarPendingActionsAndQuit(t *testing.T) {
	m := NewMenuBarService(&DriveService{}, nil, nil)
	var pending []func()
	m.dispatch = func(fn func()) { pending = append(pending, fn) }
	flush := func() {
		for _, fn := range pending {
			fn()
		}
		pending = nil
	}
	main, panel := &menuWindowRecorder{}, &menuWindowRecorder{}
	m.main, m.panel, m.tray = main, panel, panel
	m.MainPageLoading(1)
	m.MainWindowReady(1)
	initialWakes := main.wakes
	m.toggle()
	m.Dismiss()
	m.Fit(420)
	m.panelWindowReady()
	flush()
	main.expect(t, "show")
	panel.expect(t)
	m.toggle()
	m.toggle()
	flush()
	panel.expect(t)
	m.toggle()
	m.Open("files", "", "")
	m.approveQuit()
	flush()
	m.Open("app", "", "")
	m.toggle()
	flush()
	panel.expect(t)
	main.expect(t)
	if main.wakes != initialWakes || m.NextOpen(previewTestContext(main), 1) != nil {
		t.Fatal("navigation during shutdown")
	}
}

func TestMenuBarViewerReturnDuringReload(t *testing.T) {
	for _, outcome := range []string{"restored", "rejected", "timeout", "closed", "expired", "shutdown", "closed-after-switch", "reload-after-switch", "lost-renderer"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				owner := &accountSession{key: "one", client: &drive.Client{}}
				app, cancel := context.WithCancel(context.Background())
				defer cancel()
				other := &accountSession{key: "two"}
				d := &DriveService{accounts: []*accountSession{owner, other}, current: other, appDone: app.Done(), configErr: errConfigDir}
				main := &menuWindowRecorder{}
				m := NewMenuBarService(d, nil, nil)
				m.main, d.menu = main, m
				m.trayHost.Store(true)
				m.dispatch = func(fn func()) { fn() }
				m.MainPageLoading(1)
				m.MainWindowReady(1)
				m.closeMain()
				main.expect(t, "show", "hide")
				m.MainPageLoading(2)
				viewer := application.NewWindow(application.WebviewWindowOptions{Name: "viewer-test"})
				d.registerViewer(viewerWindow{window: viewer, account: owner})
				closed := 0
				d.viewerDispatch = func(func()) { closed++ }
				ctx := previewTestContext(main)
				result := make(chan error, 1)
				go func() {
					result <- d.ReturnViewerToMain(previewTestContext(viewer), ViewerWindowState{Source: "current file"})
				}()
				synctest.Wait()
				main.expect(t)
				m.MainWindowReady(1) // delayed placement of the previous page
				if m.NextOpen(ctx, 2) != nil || m.hidden.Load() {
					t.Fatal("handoff ignored the reload or left the main window hidden")
				}
				m.MainWindowReady(2)
				main.expect(t, "show", "focus")
				old := m.NextOpen(ctx, 2)
				if old == nil || old.Viewer == nil || old.Viewer.State.Source != "current file" || old.Viewer.State.WindowID != viewer.ID() {
					t.Fatalf("incorrect snapshot: %+v", old)
				}
				m.MainPageLoading(3)
				m.MainWindowReady(3)
				if m.NextOpen(ctx, 2) != nil || m.SwitchViewerAccount(ctx, old.ID) != nil {
					t.Fatal("previous document consumed a new delivery")
				}
				req := m.NextOpen(ctx, 3)
				if req == nil || req.ID == old.ID || m.OpenPending(ctx, old.ID) || !errors.Is(m.FinishOpen(ctx, old.ID, true), context.Canceled) {
					t.Fatal("late acknowledgement accepted across page reload")
				}
				if !m.OpenPending(ctx, req.ID) || closed != 0 {
					t.Fatal("viewer closed before active page acknowledgement")
				}
				switch outcome {
				case "timeout":
					// The page saw a valid request but its confirmation arrived late.
					time.Sleep(viewerReturnWait)
					synctest.Wait()
					if m.SwitchViewerAccount(ctx, req.ID) != nil || d.current != other {
						t.Fatal("late switch committed after the viewer timed out")
					}
				case "closed":
					m.closeMain()
				case "expired":
					owner.sessionEpoch.Add(1)
					d.closeUnavailableViewers()
				case "shutdown":
					cancel()
				default:
					if outcome != "rejected" {
						time.Sleep(viewerReturnWait - time.Second)
						if status := m.SwitchViewerAccount(ctx, req.ID); status == nil || status.AccountID != owner.key || !status.Configured {
							t.Fatalf("did not switch to the viewer owner: %+v", status)
						}
						time.Sleep(2 * time.Second)
						synctest.Wait()
						if !m.OpenPending(ctx, req.ID) || closed != 0 || len(main.withdrawn) != 0 {
							t.Fatal("decision timer revoked a committed switch")
						}
						if outcome == "closed-after-switch" {
							m.closeMain()
							break
						}
						if outcome == "lost-renderer" {
							m.MainPageLoading(4)
							m.Open("files", "", "")
							time.Sleep(viewerAckWait)
							synctest.Wait()
							m.MainWindowReady(4)
							next := m.NextOpen(ctx, 4)
							if next == nil || next.Target != "files" || d.current != owner || m.FinishOpen(ctx, next.ID, true) != nil {
								t.Fatal("lost renderer blocked later requests or rolled back the committed account")
							}
							main.expect(t, "show", "focus")
							break
						}
						if outcome == "reload-after-switch" {
							m.MainPageLoading(4)
							m.MainWindowReady(4)
							next := m.NextOpen(ctx, 4)
							if next == nil || next.ID == req.ID || m.FinishOpen(ctx, req.ID, true) == nil {
								t.Fatal("reload lost committed viewer or accepted stale acknowledgement")
							}
							req = next
						}
					}
					if err := m.FinishOpen(ctx, req.ID, outcome != "rejected"); err != nil {
						t.Fatal(err)
					}
				}
				err := <-result
				wantErr := outcome == "timeout" || outcome == "expired" || outcome == "shutdown" || outcome == "lost-renderer"
				if (err != nil) != wantErr || (closed == 1) != (outcome == "restored" || outcome == "reload-after-switch" || outcome == "expired") || closed > 1 {
					t.Fatalf("result=%v, closes=%d", err, closed)
				}
				if outcome == "shutdown" {
					return
				}
				if outcome == "timeout" || outcome == "closed" || outcome == "closed-after-switch" || outcome == "expired" {
					if !slices.Equal(main.withdrawn, []uint{req.ID}) || m.SwitchViewerAccount(ctx, req.ID) != nil {
						t.Fatal("withdrawn handoff could still switch accounts or left a prompt open")
					}
				}
				if d.viewerWindows[viewer.ID()].returning || m.NextOpen(ctx, 3) != nil || m.FinishOpen(ctx, req.ID, true) == nil {
					t.Fatal("stale handoff still pending after completion")
				}
				if outcome != "closed" {
					m.closeMain()
				}
				main.expect(t, "hide")
			})
		})
	}
}

func TestMenuBarCloseWhileStartingAndFullscreen(t *testing.T) {
	m := NewMenuBarService(&DriveService{}, nil, nil)
	m.trayHost.Store(true)
	m.dispatch = func(fn func()) { fn() }
	main := &menuWindowRecorder{}
	m.main = main
	m.Open("files", "", "")
	m.closeMain()
	m.MainPageLoading(1)
	m.MainWindowReady(1)
	main.expect(t)
	main.minimised = true
	m.Open("app", "", "")
	main.expect(t, "restore", "show", "focus")
	if got := m.NextOpen(previewTestContext(main), 1); got == nil || got.Target != "app" {
		t.Fatalf("stale navigation: %+v", got)
	}
	main.fullscreen = true
	m.closeMain()
	m.closeMain()
	main.expect(t, "leave fullscreen")
	main.fullscreen = false
	m.syncWindows()
	m.syncWindows()
	main.expect(t, "hide")
	m.Open("files", "", "")
	main.fullscreen = true
	m.closeMain()
	m.Open("app", "", "")
	main.fullscreen = false
	m.syncWindows()
	main.expect(t, "show", "focus", "leave fullscreen", "show", "focus")
}

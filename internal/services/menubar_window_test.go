package services

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type menuWindowRecorder struct {
	application.Window
	calls                 []string
	wakes                 int
	minimised, fullscreen bool
}

func (w *menuWindowRecorder) ID() uint { return 1 }

func (w *menuWindowRecorder) PositionWindow(application.Window, int) error {
	w.calls = append(w.calls, "position")
	return nil
}
func (w *menuWindowRecorder) NativeWindow() unsafe.Pointer { return nil }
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
	if name == EventMenuBarOpen && len(args) == 0 {
		w.wakes++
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

func TestMenuBarColdLaunchBeforeAttach(t *testing.T) {
	m := NewMenuBarService(&DriveService{}, nil, nil)
	m.dispatch = func(fn func()) { fn() }
	m.Open("app", "", "") // second instance, before the windows exist
	main, panel := &menuWindowRecorder{}, &menuWindowRecorder{}
	m.main, m.panel, m.tray = main, panel, panel
	m.toggle()
	m.panelWindowReady()
	panel.expect(t, "position", "show", "focus")
	main.expect(t)
	m.Open("transfers", "upload", "job")
	m.Open("app", "", "")
	panel.expect(t, "hide")
	main.expect(t)
	ctx := previewTestContext(main)
	if m.NextOpen(ctx) != nil {
		t.Fatal("claimed a destination before placement")
	}
	m.MainWindowPlaced()
	main.expect(t, "show", "focus")
	if main.wakes == 0 {
		t.Fatal("no wake after placement")
	}
	// Ignore every wake, as if the main page had not subscribed yet.
	m.panelWindowReady()
	main.expect(t)
	panel.expect(t)
	for _, want := range []MenuBarOpen{{Target: "app"}, {Target: "transfers", Source: "upload", Key: "job"}} {
		got := m.NextOpen(ctx)
		if got == nil || got.ID == 0 || *got != *m.NextOpen(ctx) {
			t.Fatalf("lost unacknowledged destination: %+v", got)
		}
		want.ID = got.ID
		if *got != want || m.FinishOpen(ctx, got.ID, true) != nil {
			t.Fatalf("delivered destination = %+v, want %+v", got, want)
		}
	}
	if got := m.NextOpen(ctx); got != nil {
		t.Fatalf("duplicate delivery: %+v", got)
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
	m.mainRuntimeReady()
	m.MainWindowPlaced()
	m.toggle()
	m.Dismiss()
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
	if main.wakes != 0 || m.NextOpen(previewTestContext(main)) != nil {
		t.Fatal("navigation during shutdown")
	}
}

func TestMenuBarViewerReturnDuringReload(t *testing.T) {
	for _, outcome := range []string{"restored", "rejected", "timeout", "closed", "expired", "shutdown"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				owner := &accountSession{key: "one", client: &drive.Client{}}
				app, cancel := context.WithCancel(context.Background())
				defer cancel()
				d := &DriveService{accounts: []*accountSession{owner}, current: owner, appDone: app.Done()}
				main := &menuWindowRecorder{}
				m := NewMenuBarService(d, nil, nil)
				m.main, d.menu = main, m
				m.trayHost.Store(true)
				m.dispatch = func(fn func()) { fn() }
				m.MainWindowPlaced()
				m.closeMain()
				main.expect(t, "show", "hide")
				m.PageLoading("main")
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
				if m.NextOpen(ctx) != nil || m.hidden.Load() {
					t.Fatal("handoff ignored the reload or left the main window hidden")
				}
				m.mainRuntimeReady()
				main.expect(t, "show", "focus")
				old := m.NextOpen(ctx)
				if old == nil || old.Viewer == nil || old.Viewer.State.Source != "current file" || old.Viewer.State.WindowID != viewer.ID() {
					t.Fatalf("incorrect snapshot: %+v", old)
				}
				m.PageLoading("main")
				m.mainRuntimeReady()
				req := m.NextOpen(ctx)
				if req == nil || req.ID == old.ID || m.OpenPending(ctx, old.ID) || !errors.Is(m.FinishOpen(ctx, old.ID, true), context.Canceled) {
					t.Fatal("late acknowledgement accepted across page reload")
				}
				if !m.OpenPending(ctx, req.ID) || closed != 0 {
					t.Fatal("viewer closed before active page acknowledgement")
				}
				switch outcome {
				case "timeout":
					time.Sleep(viewerReturnWait)
				case "closed":
					m.closeMain()
				case "expired":
					owner.sessionEpoch.Add(1)
					d.closeUnavailableViewers()
				case "shutdown":
					cancel()
				default:
					if err := m.FinishOpen(ctx, req.ID, outcome == "restored"); err != nil {
						t.Fatal(err)
					}
				}
				err := <-result
				wantErr := outcome == "timeout" || outcome == "expired" || outcome == "shutdown"
				if (err != nil) != wantErr || (closed == 1) != (outcome == "restored" || outcome == "expired") || closed > 1 {
					t.Fatalf("result=%v, closes=%d", err, closed)
				}
				if outcome == "shutdown" {
					return
				}
				if d.viewerWindows[viewer.ID()].returning || m.NextOpen(ctx) != nil || m.FinishOpen(ctx, req.ID, true) == nil {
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
	m.MainWindowPlaced()
	m.mainRuntimeReady()
	main.expect(t)
	main.minimised = true
	m.Open("app", "", "")
	main.expect(t, "restore", "show", "focus")
	if got := m.NextOpen(previewTestContext(main)); got == nil || got.Target != "app" {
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

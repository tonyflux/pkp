package services

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/edgedock"
	"github.com/tonyflux/pkp/internal/transferstats"
)

// EventEdgeDockState carries EdgeDockState to the desktop edge dock window and main page.
const EventEdgeDockState = "edgedock:state"

const (
	edgeDockURL      = "/?window=edgedock"
	edgeDockFileName = "edgedock.json"

	edgeDockIdleWidth       = 56
	edgeDockExpandedWidth   = 276
	edgeDockIdleHeight      = 348
	edgeDockCollapsedWidth  = 18
	edgeDockCollapsedHeight = 76

	edgeDockMinWidth  = 16
	edgeDockMaxWidth  = 340
	edgeDockMinHeight = 64
	edgeDockMaxHeight = 420

	edgeDockSettle       = 200 * time.Millisecond
	edgeDockRefreshEvery = 30 * time.Second

	edgeDockSideLeft      = "left"
	edgeDockSideRight     = "right"
	edgeDockDefaultYRatio = 0.5
)

// EdgeDockPref persists whether the desktop edge dock is enabled, collapsed, and where it sits.
type EdgeDockPref struct {
	Enabled        bool    `json:"enabled"`
	Collapsed      bool    `json:"collapsed"`
	Side           string  `json:"side"`
	YRatio         float64 `json:"yRatio"`
	LockedPosition bool    `json:"lockedPosition"`
}

// EdgeDockSync summarizes a folder sync pair's state and progress for the dock ring.
type EdgeDockSync struct {
	State     string `json:"state"`
	Done      int64  `json:"done"`
	Total     int64  `json:"total"`
	Completed int    `json:"completed"`
	Files     int    `json:"files"`
}

// EdgeDockPosition holds the lightweight edge and vertical ratio updated during drag frames.
type EdgeDockPosition struct {
	Side   string  `json:"side"`
	YRatio float64 `json:"yRatio"`
}

// EdgeTransfers combines this account's manual transfers and active cloud tasks.
type EdgeTransfers struct {
	ActiveCount int     `json:"activeCount"`
	FailedCount int     `json:"failedCount"`
	Percent     float64 `json:"percent"`
}

// EdgeDockState is the live snapshot rendered by the desktop edge floating dock.
type EdgeDockState struct {
	Enabled         bool           `json:"enabled"`
	Collapsed       bool           `json:"collapsed"`
	Side            string         `json:"side"`
	YRatio          float64        `json:"yRatio"`
	LockedPosition  bool           `json:"lockedPosition"`
	Locked          bool           `json:"locked"`
	Account         string         `json:"account"`
	Quota           *QuotaInfo     `json:"quota"`
	Transfers       EdgeTransfers  `json:"transfers"`
	Playing         bool           `json:"playing"`
	PlayPosition    float64        `json:"playPosition"`
	PlayDuration    float64        `json:"playDuration"`
	PlayName        string         `json:"playName"`
	SyncPairs       []EdgeDockSync `json:"syncPairs"`
	IndexPhase      string         `json:"indexPhase"`
	IndexReady      bool           `json:"indexReady"`
	IndexPercent    int            `json:"indexPercent"`
	PendingArrivals int            `json:"pendingArrivals"`
	AIUsed          int            `json:"aiUsed"`
	AILimit         int            `json:"aiLimit"`
}

// EdgeDockService owns the always-available desktop right-edge floating status notch window.
type EdgeDockService struct {
	drive     *DriveService
	player    *PlayerService
	menu      *MenuBarService
	lock      *AppLockService
	configDir string
	log       *slog.Logger

	app      *application.App
	dispatch func(func())
	win      edgeDockWindow
	ready    atomic.Bool

	dirty     chan struct{}
	shown     atomic.Bool
	publishMu sync.Mutex

	mu              sync.Mutex
	createWindow    func() edgeDockWindow
	pref            EdgeDockPref
	width           int
	height          int
	dragging        bool
	dragStartSide   string
	dragStartYRatio float64
	dragAnchorW     int
	dragAnchorH     int
	dragScreenW     int
	dragWorkH       int
	refreshing      bool
	refreshPending  bool
	telemetryOwner  string
	quota           *QuotaInfo
	cloud           transferstats.Progress
	pendingArrivals int
	aiUsed          int
	aiLimit         int
	sent            []byte
}

// NewEdgeDockService initializes EdgeDockService and loads persisted visibility settings.
func NewEdgeDockService(drive *DriveService, player *PlayerService, menu *MenuBarService, lock *AppLockService, configDir string) *EdgeDockService {
	pref := loadEdgeDockPref(configDir)
	w, h := defaultEdgeDockSize(pref.Collapsed)
	return &EdgeDockService{
		drive:     drive,
		player:    player,
		menu:      menu,
		lock:      lock,
		configDir: configDir,
		dispatch:  application.InvokeAsync,
		log:       slog.Default(),
		dirty:     make(chan struct{}, 1),
		pref:      pref,
		width:     w,
		height:    h,
	}
}

func defaultEdgeDockSize(collapsed bool) (int, int) {
	if collapsed {
		return edgeDockCollapsedWidth, edgeDockCollapsedHeight
	}
	return edgeDockIdleWidth, edgeDockIdleHeight
}

func clampEdgeDockSize(width, height int) (int, int) {
	return min(max(width, edgeDockMinWidth), edgeDockMaxWidth), min(max(height, edgeDockMinHeight), edgeDockMaxHeight)
}

func normalizeEdgeDockSide(side string) string {
	if strings.EqualFold(strings.TrimSpace(side), edgeDockSideLeft) {
		return edgeDockSideLeft
	}
	return edgeDockSideRight
}

func clampEdgeDockYRatio(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return edgeDockDefaultYRatio
	}
	return min(max(v, 0.0), 1.0)
}

func computeEdgeDockDragPosition(
	startSide, currentSide string,
	startYRatio, deltaX, deltaY float64,
	dockWidth, dockHeight, screenW, workH int,
) (string, float64) {
	yRatio := clampEdgeDockYRatio(startYRatio)
	if availH := workH - dockHeight; availH > 0 {
		yRatio = clampEdgeDockYRatio(startYRatio + deltaY/float64(availH))
	}

	side := normalizeEdgeDockSide(currentSide)
	if screenW > 0 {
		anchorW := float64(max(dockWidth, 0))
		var approxX float64
		if normalizeEdgeDockSide(startSide) == edgeDockSideLeft {
			approxX = anchorW/2.0 + deltaX
		} else {
			approxX = float64(screenW) - anchorW/2.0 + deltaX
		}
		mid := float64(screenW) / 2.0
		hyst := min(48.0, float64(screenW)*0.05)
		if side == edgeDockSideRight && approxX < mid-hyst {
			side = edgeDockSideLeft
		} else if side == edgeDockSideLeft && approxX > mid+hyst {
			side = edgeDockSideRight
		}
	}
	return side, yRatio
}

func loadEdgeDockPref(configDir string) EdgeDockPref {
	pref := EdgeDockPref{
		Enabled:        true,
		Collapsed:      false,
		Side:           edgeDockSideRight,
		YRatio:         edgeDockDefaultYRatio,
		LockedPosition: false,
	}
	if configDir == "" {
		return pref
	}
	data, err := os.ReadFile(filepath.Join(configDir, edgeDockFileName))
	if err != nil {
		return pref
	}
	var disk struct {
		Enabled        *bool    `json:"enabled"`
		Collapsed      *bool    `json:"collapsed"`
		Side           *string  `json:"side"`
		YRatio         *float64 `json:"yRatio"`
		LockedPosition *bool    `json:"lockedPosition"`
	}
	if json.Unmarshal(data, &disk) != nil {
		return pref
	}
	if disk.Enabled != nil {
		pref.Enabled = *disk.Enabled
	}
	if disk.Collapsed != nil {
		pref.Collapsed = *disk.Collapsed
	}
	if disk.Side != nil {
		pref.Side = normalizeEdgeDockSide(*disk.Side)
	}
	if disk.YRatio != nil {
		pref.YRatio = clampEdgeDockYRatio(*disk.YRatio)
	}
	if disk.LockedPosition != nil {
		pref.LockedPosition = *disk.LockedPosition
	}
	return pref
}

func (e *EdgeDockService) savePrefLocked() {
	if e.configDir == "" {
		return
	}
	data, err := json.MarshalIndent(e.pref, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(e.configDir, 0o755); err != nil {
		e.log.Debug("edgedock: config dir error", "error", err)
		return
	}
	if err := os.WriteFile(filepath.Join(e.configDir, edgeDockFileName), data, 0o600); err != nil {
		e.log.Debug("edgedock: pref write error", "error", err)
	}
}

// Attach watches for the first enabled account before creating the desktop dock.
//
//wails:ignore
func (e *EdgeDockService) Attach(app *application.App) {
	e.app = app
	if e.menu != nil {
		e.menu.edge = e
	}
	started := sync.OnceFunc(func() {
		// Sessions have been restored and GTK has activated by now.
		e.mu.Lock()
		e.createWindow = e.newWindow
		e.mu.Unlock()
		e.syncVisibility()
	})
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) { started() })

	if runtime.GOOS == "darwin" {
		app.Event.OnApplicationEvent(events.Mac.ApplicationDidChangeScreenParameters, func(*application.ApplicationEvent) {
			e.syncVisibility()
		})
	}

	for _, name := range []string{
		EventUploadState,
		EventDownloadState,
		EventSyncState,
		EventPlayerState,
		EventPlayerProgress,
		EventIndexProgress,
	} {
		app.Event.On(name, func(*application.CustomEvent) {
			if e.shown.Load() && (e.lock == nil || !e.lock.Locked()) {
				e.mark()
			}
		})
	}

	app.Event.On(EventAppLockState, func(*application.CustomEvent) {
		e.requestRefresh()
		e.mark()
	})

	app.Event.On(EventAccounts, func(*application.CustomEvent) {
		account := e.activeAccount()
		e.mu.Lock()
		if account != e.telemetryOwner {
			e.telemetryOwner = account
			e.quota, e.cloud, e.pendingArrivals = nil, transferstats.Progress{}, 0
		}
		e.mu.Unlock()
		shown := e.shown.Load()
		e.syncVisibility()
		if shown {
			e.requestRefresh()
		}
		e.mark()
	})

	for _, name := range []string{
		EventInboxChanged,
		EventArrivalSuggestionsChanged,
	} {
		app.Event.On(name, func(*application.CustomEvent) { e.requestRefresh() })
	}
}

func (e *EdgeDockService) newWindow() edgeDockWindow {
	e.mu.Lock()
	w, h := e.width, e.height
	e.mu.Unlock()

	win := application.NewWindow(application.WebviewWindowOptions{
		Name:             "edgedock",
		Title:            "PKP Edge Dock",
		URL:              edgeDockURL,
		Width:            w,
		Height:           h,
		MinWidth:         edgeDockMinWidth,
		MinHeight:        edgeDockMinHeight,
		MaxWidth:         edgeDockMaxWidth,
		MaxHeight:        edgeDockMaxHeight,
		Frameless:        true,
		Hidden:           true,
		DisableResize:    true,
		AlwaysOnTop:      true,
		EnableFileDrop:   true,
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			Backdrop:      application.MacBackdropTransparent,
			DisableShadow: true,
			CornerType:    application.MacWindowCornerTypeSquare,
			WindowLevel:   application.MacWindowLevelFloating,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary |
				application.MacWindowCollectionBehaviorStationary |
				application.MacWindowCollectionBehaviorIgnoresCycle,
			WindowClass:      application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{NonActivating: true},
		},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: true,
			HiddenOnTaskbar:                   true,
			DisableIcon:                       true,
			DisableMenu:                       true,
		},
	})

	win.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
		if e.stopping() {
			return
		}
		ev.Cancel()
		e.onWindowThread(e.hideWindow)
	})

	win.OnWindowEvent(events.Common.WindowFilesDropped, func(ev *application.WindowEvent) {
		if e.lock != nil && e.lock.Locked() {
			return
		}
		account := e.activeAccount()
		if account == "" || e.drive == nil {
			return
		}
		files := ev.Context().DroppedFiles()
		if len(files) == 0 {
			return
		}
		go func() {
			res, err := e.drive.UploadFiles(account, files, "")
			if err != nil {
				e.log.Warn("edgedock: drop upload failed", "error", err)
				return
			}
			for _, failure := range res.Failed {
				e.log.Warn("edgedock: drop file failed", "name", failure.Name, "error", failure.Error)
			}
		}()
	})

	win.RegisterHook(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		e.windowReady()
	})
	win.OnWindowEvent(events.Common.WindowDPIChanged, func(*application.WindowEvent) {
		e.syncVisibility()
	})
	e.app.Window.Add(win)
	win.Run()
	return wailsEdgeDock{win, e.app.Screen}
}

// ServiceStartup coalesces changes and refreshes telemetry while the dock is visible.
func (e *EdgeDockService) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	go e.loop(ctx)
	return nil
}

func (e *EdgeDockService) loop(ctx context.Context) {
	runStatusLoop(ctx, e.dirty, edgeDockSettle, edgeDockRefreshEvery, e.publishStatus, e.requestRefresh)
}

func (e *EdgeDockService) publishStatus() bool {
	state := e.publish(false)
	return state.Enabled && !state.Locked
}

func (e *EdgeDockService) mark() {
	if e.shown.Load() {
		markStatus(e.dirty)
	}
}

func (e *EdgeDockService) publish(force bool) EdgeDockState {
	e.publishMu.Lock()
	defer e.publishMu.Unlock()
	if !force && !e.shown.Load() {
		return EdgeDockState{}
	}
	state := e.State()
	data, err := json.Marshal(state)
	if err != nil {
		return state
	}
	if !force && bytes.Equal(data, e.sent) {
		return state
	}
	e.sent = data
	if e.app != nil {
		e.app.Event.Emit(EventEdgeDockState, state)
	}
	return state
}

func (e *EdgeDockService) activeAccount() string {
	if e.drive == nil {
		return ""
	}
	session, err := e.drive.active()
	if err != nil {
		return ""
	}
	return session.key
}

func edgeDockBounds(screen *application.Screen, width, height int, side string, yRatio float64) application.Rect {
	x := screen.Bounds.X + screen.Bounds.Width - width
	if normalizeEdgeDockSide(side) == edgeDockSideLeft {
		x = screen.Bounds.X
	}
	availH := max(screen.WorkArea.Height-height, 0)
	y := screen.WorkArea.Y + int(math.Round(float64(availH)*clampEdgeDockYRatio(yRatio)))
	return application.Rect{
		X:      x,
		Y:      y,
		Width:  width,
		Height: height,
	}
}

// PageLoading suspends pending native operations until the new document is ready.
//
//wails:ignore
func (e *EdgeDockService) PageLoading() { e.ready.Store(false) }

func (e *EdgeDockService) windowReady() {
	e.ready.Store(true)
	e.syncVisibility()
	e.mark()
}

func (e *EdgeDockService) stopping() bool {
	return e.menu != nil && e.menu.quitting.Load() || e.app != nil && e.app.Context().Err() != nil
}

func (e *EdgeDockService) canUseWindow() bool {
	return e.ready.Load() && !e.stopping()
}

// Serialize the decision and the native operation together. In particular, an
// account or preference change can overtake a callback waiting for the UI thread.
func (e *EdgeDockService) onWindowThread(fn func()) {
	if !e.canUseWindow() {
		return
	}
	e.mu.Lock()
	win := e.win
	e.mu.Unlock()
	if win == nil { // The runtime reported in before Run returned.
		return
	}
	win.invokeSync(func() {
		if e.canUseWindow() {
			fn()
		}
	})
}

func (e *EdgeDockService) applyNativeGeometry() {
	// A resize can arrive during Show, or wait behind a Hide.
	e.onWindowThread(func() {
		if e.shown.Load() {
			e.placeWindow()
		}
	})
}

func (e *EdgeDockService) placeWindow() bool {
	e.mu.Lock()
	w, h, side, yRatio := e.width, e.height, e.pref.Side, e.pref.YRatio
	e.mu.Unlock()
	return e.win.place(w, h, normalizeEdgeDockSide(side), clampEdgeDockYRatio(yRatio))
}

func (e *EdgeDockService) hideWindow() {
	if e.shown.Swap(false) {
		markStatus(e.dirty) // Stop polling even on a native close without a preference change.
		if e.menu != nil {
			e.menu.crashes.Window("edgedock", "hide", false)
		}
		e.win.hide()
	}
}

// Claim creation on the UI thread, after any queued account or preference
// changes. Run can pump messages, so publish the window only when it returns.
func (e *EdgeDockService) startWindow() {
	if e.stopping() || e.activeAccount() == "" {
		return
	}
	e.mu.Lock()
	create := e.createWindow
	if create == nil || !e.pref.Enabled {
		e.mu.Unlock()
		return
	}
	e.createWindow = nil
	e.mu.Unlock()
	win := create()
	e.mu.Lock()
	e.win = win
	e.mu.Unlock()
	e.syncVisibility()
}

func (e *EdgeDockService) syncVisibility() {
	if !e.ready.Load() {
		e.mu.Lock()
		needed := e.createWindow != nil && e.pref.Enabled
		e.mu.Unlock()
		if needed && !e.stopping() && e.activeAccount() != "" {
			e.dispatch(e.startWindow)
		}
		return
	}
	e.onWindowThread(func() {
		e.mu.Lock()
		enabled := e.pref.Enabled
		e.mu.Unlock()
		if !enabled || e.activeAccount() == "" {
			e.hideWindow()
			return
		}
		// DPI and screen changes still need placement when already shown.
		if e.placeWindow() && !e.shown.Load() {
			if e.menu != nil {
				e.menu.crashes.Window("edgedock", "show", false)
			}
			e.win.show(e.lock != nil && e.lock.Locked())
			e.shown.Store(true)
			e.mark()
			e.requestRefresh()
		}
	})
}

// edgeDockWindow keeps OS window operations on the UI thread.
type edgeDockWindow interface {
	invokeSync(func())
	screenMetrics() (int, int)
	place(width, height int, side string, yRatio float64) bool
	show(locked bool)
	hide()
}

type wailsEdgeDock struct {
	win     *application.WebviewWindow
	screens *application.ScreenManager
}

func (w wailsEdgeDock) invokeSync(fn func()) { application.InvokeSync(fn) }
func (w wailsEdgeDock) hide()                { w.win.Hide() }

func (w wailsEdgeDock) show(locked bool) {
	w.win.SetContentProtection(locked)
	if runtime.GOOS == "darwin" {
		edgedock.ShowNoActivate(w.win.NativeWindow())
	} else {
		w.win.Show()
	}
}

func (w wailsEdgeDock) screen() *application.Screen {
	screen, _ := w.win.GetScreen()
	if screen == nil {
		screen = w.screens.GetPrimary()
	}
	return screen
}

func (w wailsEdgeDock) screenMetrics() (int, int) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if native := w.win.NativeWindow(); native != nil {
			if sw, wh := edgedock.ScreenMetrics(native); sw > 0 && wh > 0 {
				return sw, wh
			}
		}
	}
	if screen := w.screen(); screen != nil {
		return screen.Bounds.Width, screen.WorkArea.Height
	}
	return 0, 0
}

func (w wailsEdgeDock) place(width, height int, side string, yRatio float64) bool {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		native := w.win.NativeWindow()
		if native == nil {
			return false
		}
		edgedock.PlaceEdge(native, width, height, max(width, edgeDockExpandedWidth), max(height, edgeDockIdleHeight), side == edgeDockSideLeft, yRatio)
		return true
	}
	screen := w.screen()
	if screen == nil {
		return false
	}
	w.win.SetBounds(edgeDockBounds(screen, width, height, side, yRatio))
	return true
}

// A switch or re-open during an in-flight read needs one fresh pass.
func (e *EdgeDockService) requestRefresh() {
	if !e.shown.Load() || e.app == nil || e.lock != nil && e.lock.Locked() {
		return
	}
	e.mu.Lock()
	if !e.pref.Enabled {
		e.mu.Unlock()
		return
	}
	if e.refreshing {
		e.refreshPending = true
		e.mu.Unlock()
		return
	}
	e.refreshing = true
	e.mu.Unlock()
	go func() {
		for {
			e.refreshOnce()
			e.mu.Lock()
			again := e.refreshPending && e.pref.Enabled
			e.refreshing, e.refreshPending = again, false
			e.mu.Unlock()
			if !again {
				return
			}
		}
	}()
}

func (e *EdgeDockService) refreshOnce() {
	if !e.shown.Load() || e.lock != nil && e.lock.Locked() {
		return
	}
	status := e.drive.Status()
	account := status.AccountID
	if account == "" {
		return
	}

	var quota *QuotaInfo
	if !status.NeedsPassword {
		if q, err := e.drive.quotaTotal(); err == nil {
			quota = &q
		} else {
			e.log.Debug("edgedock: quota refresh error", "error", err)
		}
	}

	if !e.shown.Load() || e.activeAccount() != account || e.lock != nil && e.lock.Locked() {
		return
	}
	var cloud transferstats.Progress
	hasCloud := false
	if !status.NeedsPassword {
		if page, err := e.drive.ActiveTasks(account); err == nil {
			cloud = edgeCloudProgress(page.Tasks)
			hasCloud = true
		} else {
			e.log.Debug("edgedock: active tasks refresh error", "error", err)
		}
	}

	pendingArrivals := 0
	hasArrivals := false
	if list, err := e.drive.Arrivals(account); err == nil {
		hasArrivals = true
		for _, item := range list {
			if item.State == ArrivalNew && item.HasSuggestions {
				pendingArrivals++
			}
		}
	}

	e.mu.Lock()
	if !e.shown.Load() || e.activeAccount() != account {
		e.mu.Unlock()
		return
	}
	if quota != nil || e.telemetryOwner != account {
		e.quota = quota
	}
	if hasCloud || e.telemetryOwner != account {
		e.cloud = cloud
	}
	if hasArrivals || e.telemetryOwner != account {
		e.pendingArrivals = pendingArrivals
	}
	e.telemetryOwner = account
	e.mu.Unlock()
	e.mark()
}

func edgeCloudProgress(tasks []TaskSummary) (p transferstats.Progress) {
	for i := range tasks {
		switch tasks[i].Phase {
		case drive.PhaseError:
			p.Failed++
		case drive.PhaseRunning, drive.PhasePending:
			p.AddCloud(tasks[i].Progress)
		}
	}
	return p
}

// State returns the current edge dock snapshot, redacted while App Lock is active.
func (e *EdgeDockService) State() EdgeDockState {
	e.mu.Lock()
	pref := e.pref
	aiUsed := e.aiUsed
	aiLimit := e.aiLimit
	owner := e.telemetryOwner
	quota, progress, pendingArrivals := e.quota, e.cloud, e.pendingArrivals
	e.mu.Unlock()

	state := EdgeDockState{
		Enabled:        pref.Enabled,
		Collapsed:      pref.Collapsed,
		Side:           normalizeEdgeDockSide(pref.Side),
		YRatio:         clampEdgeDockYRatio(pref.YRatio),
		LockedPosition: pref.LockedPosition,
		Locked:         e.lock != nil && e.lock.Locked(),
	}
	if state.Locked || !pref.Enabled {
		return state
	}
	var session *accountSession
	if e.drive != nil {
		session, _ = e.drive.active()
		if session != nil {
			state.Account = session.key
		}
	}
	account := state.Account
	state.AIUsed, state.AILimit = aiUsed, aiLimit
	if owner == account {
		if quota != nil {
			qCopy := *quota
			state.Quota = &qCopy
		}
		state.PendingArrivals = pendingArrivals
	} else {
		progress = transferstats.Progress{}
	}

	if session != nil {
		if q := session.queue(); q != nil {
			q.AddProgress(&progress)
		}
		if q := session.downloadQueue(); q != nil {
			q.AddProgress(&progress)
		}
		if manager, err := e.drive.syncManager(); err == nil {
			pairs := manager.Summaries()
			syncs := make([]EdgeDockSync, 0, len(pairs))
			for _, pair := range pairs {
				if pair.Account != account {
					continue
				}
				syncs = append(syncs, EdgeDockSync{
					State:     pair.State,
					Done:      pair.Progress.Done,
					Total:     pair.Progress.Total,
					Completed: pair.Progress.Completed,
					Files:     pair.Progress.Files,
				})
			}
			state.SyncPairs = syncs
		}
		idx := e.drive.IndexProgress()
		if idx.Account == "" || idx.Account == account {
			state.IndexPhase = idx.Phase
			state.IndexReady = idx.Ready
			state.IndexPercent = idx.Percent
		}
	}

	state.Transfers = EdgeTransfers{ActiveCount: progress.Active, FailedCount: progress.Failed, Percent: progress.Percent()}

	if e.player != nil {
		ps := e.player.State()
		if ps.Running && !ps.Idle && ps.Duration > 0 {
			state.Playing = true
			state.PlayPosition = ps.Position
			state.PlayDuration = ps.Duration
			state.PlayName = ps.Title
		}
	}

	return state
}

// SetEnabled turns the desktop right-edge dock on or off and persists the preference.
func (e *EdgeDockService) SetEnabled(enabled bool) EdgeDockState {
	e.mu.Lock()
	e.pref.Enabled = enabled
	if enabled {
		e.pref.Collapsed = false
		e.width, e.height = defaultEdgeDockSize(false)
	}
	e.savePrefLocked()
	e.mu.Unlock()

	e.syncVisibility()
	if !e.ready.Load() {
		e.mark() // During a page reload the native hide waits for windowReady.
	}
	return e.publish(true)
}

// SetCollapsed toggles compact edge-strip mode and persists the preference.
func (e *EdgeDockService) SetCollapsed(collapsed bool) EdgeDockState {
	e.mu.Lock()
	e.pref.Collapsed = collapsed
	e.width, e.height = defaultEdgeDockSize(collapsed)
	e.savePrefLocked()
	e.mu.Unlock()

	e.applyNativeGeometry()
	return e.publish(true)
}

// Resize adjusts the fitted transparent bounds while staying docked flush to the active screen edge.
func (e *EdgeDockService) Resize(width, height int) {
	w, h := clampEdgeDockSize(width, height)
	e.mu.Lock()
	e.width, e.height = w, h
	e.mu.Unlock()

	e.applyNativeGeometry()
}

// SetSide switches the dock between left and right screen edges and persists the preference.
func (e *EdgeDockService) SetSide(side string) EdgeDockState {
	e.mu.Lock()
	e.pref.Side = normalizeEdgeDockSide(side)
	e.savePrefLocked()
	e.mu.Unlock()

	e.applyNativeGeometry()
	return e.publish(true)
}

// SetYRatio updates the dock's normalized vertical position (0.0 top to 1.0 bottom) and persists it.
func (e *EdgeDockService) SetYRatio(yRatio float64) EdgeDockState {
	e.mu.Lock()
	e.pref.YRatio = clampEdgeDockYRatio(yRatio)
	e.savePrefLocked()
	e.mu.Unlock()

	e.applyNativeGeometry()
	return e.publish(true)
}

// SetLockedPosition toggles whether dragging the dock is locked and persists the preference.
func (e *EdgeDockService) SetLockedPosition(locked bool) EdgeDockState {
	e.mu.Lock()
	e.pref.LockedPosition = locked
	if locked {
		e.dragging = false
	}
	e.savePrefLocked()
	e.mu.Unlock()

	return e.publish(true)
}

// BeginDrag snapshots the dock's starting edge, vertical ratio, and screen metrics for a drag gesture.
func (e *EdgeDockService) BeginDrag() {
	var screenW, workH int
	e.onWindowThread(func() { screenW, workH = e.win.screenMetrics() })
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pref.LockedPosition {
		e.dragging = false
		return
	}
	e.dragging = true
	e.dragStartSide = normalizeEdgeDockSide(e.pref.Side)
	e.dragStartYRatio = clampEdgeDockYRatio(e.pref.YRatio)
	if e.pref.Collapsed && e.height == edgeDockCollapsedHeight {
		e.dragAnchorW = edgeDockCollapsedWidth
	} else {
		e.dragAnchorW = edgeDockIdleWidth
	}
	e.dragAnchorH = e.height
	e.dragScreenW = screenW
	e.dragWorkH = workH
}

// DragTo moves the dock along the active screen edge and snaps left/right across the screen midpoint.
func (e *EdgeDockService) DragTo(deltaX, deltaY float64) EdgeDockPosition {
	e.mu.Lock()
	if !e.dragging || e.pref.LockedPosition {
		pos := EdgeDockPosition{
			Side:   normalizeEdgeDockSide(e.pref.Side),
			YRatio: clampEdgeDockYRatio(e.pref.YRatio),
		}
		e.mu.Unlock()
		return pos
	}
	nextSide, nextY := computeEdgeDockDragPosition(
		e.dragStartSide,
		e.pref.Side,
		e.dragStartYRatio,
		deltaX,
		deltaY,
		e.dragAnchorW,
		e.dragAnchorH,
		e.dragScreenW,
		e.dragWorkH,
	)
	e.pref.Side = nextSide
	e.pref.YRatio = nextY
	e.mu.Unlock()

	e.applyNativeGeometry()
	return EdgeDockPosition{Side: nextSide, YRatio: nextY}
}

// EndDrag finalizes the drag gesture, persists the new side and vertical ratio, and broadcasts state.
func (e *EdgeDockService) EndDrag(deltaX, deltaY float64) EdgeDockState {
	e.mu.Lock()
	if !e.dragging {
		e.mu.Unlock()
		return e.State()
	}
	if !e.pref.LockedPosition {
		nextSide, nextY := computeEdgeDockDragPosition(
			e.dragStartSide,
			e.pref.Side,
			e.dragStartYRatio,
			deltaX,
			deltaY,
			e.dragAnchorW,
			e.dragAnchorH,
			e.dragScreenW,
			e.dragWorkH,
		)
		e.pref.Side = nextSide
		e.pref.YRatio = nextY
	}
	e.dragging = false
	e.savePrefLocked()
	e.mu.Unlock()

	e.applyNativeGeometry()
	return e.publish(true)
}

// Open brings PKP's main window forward and navigates to the requested target view.
func (e *EdgeDockService) Open(target string) {
	if e.menu == nil {
		return
	}
	target = strings.TrimSpace(target)
	switch target {
	case "app", "cleanup", "transfers", "player", "sync", "files", "assistant", "copilot", "cloudAdd", "settings":
	default:
		target = "app"
	}
	e.menu.Open(target, "edgedock", "")
}

// SetAIUsage updates the active assistant conversation token usage reflected in Ring 3.
func (e *EdgeDockService) SetAIUsage(used, limit int) {
	e.mu.Lock()
	e.aiUsed = max(0, used)
	e.aiLimit = max(0, limit)
	e.mu.Unlock()
	e.mark()
}

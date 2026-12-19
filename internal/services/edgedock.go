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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/tonyflux/pkp/internal/edgedock"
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
	Uploads         []UploadTask   `json:"uploads"`
	Downloads       []DownloadTask `json:"downloads"`
	CloudTasks      []TaskSummary  `json:"cloudTasks"`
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

	app   *application.App
	win   edgeDockWindow
	ready atomic.Bool

	dirty          chan struct{}
	shown          atomic.Bool
	refreshing     atomic.Bool
	refreshPending atomic.Bool
	publishMu      sync.Mutex

	mu              sync.Mutex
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
	quota           *QuotaInfo
	quotaAccount    string
	cloudTasks      []TaskSummary
	cloudAccount    string
	pendingArrivals int
	arrivalsAccount string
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

// Attach creates the non-activating transparent desktop right-edge window and hooks lifecycle events.
//
//wails:ignore
func (e *EdgeDockService) Attach(app *application.App) {
	e.app = app
	e.mu.Lock()
	w, h := e.width, e.height
	e.mu.Unlock()

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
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

	e.win = wailsEdgeDock{win, app.Screen}
	win.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
		if e.menu != nil && e.menu.quitting.Load() {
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

	// ApplicationStarted races Wails' window creation. The dock starts hidden;
	// only its own runtime can tell us when it is safe to touch the window.
	win.RegisterHook(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		e.windowReady()
	})
	win.OnWindowEvent(events.Common.WindowDPIChanged, func(*application.WindowEvent) {
		e.syncVisibility()
	})

	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go e.refreshBackground()
	})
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
		EventIndexProgress,
	} {
		app.Event.On(name, func(*application.CustomEvent) { e.mark() })
	}

	app.Event.On(EventAppLockState, func(*application.CustomEvent) {
		if e.lock == nil || !e.lock.Locked() {
			go e.refreshBackground()
		}
		e.mark()
	})

	app.Event.On(EventAccounts, func(*application.CustomEvent) {
		e.syncVisibility()
		go e.refreshBackground()
		e.mark()
	})

	for _, name := range []string{
		EventInboxChanged,
		EventArrivalSuggestionsChanged,
	} {
		app.Event.On(name, func(*application.CustomEvent) {
			go e.refreshBackground()
			e.mark()
		})
	}
}

// ServiceStartup runs the coalescing emitter and periodic background telemetry refresh loop.
func (e *EdgeDockService) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	go e.loop(ctx)
	return nil
}

func (e *EdgeDockService) loop(ctx context.Context) {
	tick := time.NewTicker(edgeDockRefreshEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.dirty:
			e.publish(false)
			select {
			case <-ctx.Done():
				return
			case <-time.After(edgeDockSettle):
			}
		case <-tick.C:
			if e.shown.Load() && (e.lock == nil || !e.lock.Locked()) {
				go e.refreshBackground()
			}
		}
	}
}

func (e *EdgeDockService) mark() {
	select {
	case e.dirty <- struct{}{}:
	default:
	}
}

func (e *EdgeDockService) publish(force bool) EdgeDockState {
	e.publishMu.Lock()
	defer e.publishMu.Unlock()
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

func (e *EdgeDockService) canUseWindow() bool {
	return e.ready.Load() && (e.menu == nil || !e.menu.quitting.Load())
}

// Serialize the decision and the native operation together. In particular, an
// account or preference change can overtake a callback waiting for the UI thread.
func (e *EdgeDockService) onWindowThread(fn func()) {
	if !e.canUseWindow() {
		return
	}
	e.win.invokeSync(func() {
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
		if e.menu != nil {
			e.menu.crashes.Window("edgedock", "hide", false)
		}
		e.win.hide()
	}
}

func (e *EdgeDockService) syncVisibility() {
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
			e.win.show()
			e.shown.Store(true)
		}
	})
}

// edgeDockWindow keeps OS window operations on the UI thread.
type edgeDockWindow interface {
	invokeSync(func())
	screenMetrics() (int, int)
	place(width, height int, side string, yRatio float64) bool
	show()
	hide()
}

type wailsEdgeDock struct {
	win     *application.WebviewWindow
	screens *application.ScreenManager
}

func (w wailsEdgeDock) invokeSync(fn func()) { application.InvokeSync(fn) }
func (w wailsEdgeDock) hide()                { w.win.Hide() }

func (w wailsEdgeDock) show() {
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

func (e *EdgeDockService) refreshBackground() {
	if e.drive == nil {
		return
	}
	if !e.refreshing.CompareAndSwap(false, true) {
		e.refreshPending.Store(true)
		return
	}

	for {
		e.refreshPending.Store(false)
		e.refreshOnce()
		if e.refreshPending.Load() {
			continue
		}
		e.refreshing.Store(false)
		if e.refreshPending.Swap(false) && e.refreshing.CompareAndSwap(false, true) {
			continue
		}
		return
	}
}

func (e *EdgeDockService) refreshOnce() {
	if e.lock != nil && e.lock.Locked() {
		return
	}
	status := e.drive.Status()
	account := status.AccountID
	if account == "" {
		e.mu.Lock()
		e.quota = nil
		e.quotaAccount = ""
		e.cloudTasks = nil
		e.cloudAccount = ""
		e.pendingArrivals = 0
		e.arrivalsAccount = ""
		e.mu.Unlock()
		e.mark()
		return
	}

	var quota *QuotaInfo
	if !status.NeedsPassword {
		if q, err := e.drive.Quota(); err == nil {
			if e.activeAccount() == account {
				qCopy := q
				quota = &qCopy
			}
		} else {
			e.log.Debug("edgedock: quota refresh error", "error", err)
		}
	}

	var cloudTasks []TaskSummary
	hasCloud := false
	if !status.NeedsPassword {
		if page, err := e.drive.ActiveTasks(account); err == nil {
			cloudTasks = slices.Clone(page.Tasks)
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
	if quota != nil {
		e.quota = quota
		e.quotaAccount = account
	} else if e.quotaAccount != account {
		e.quota = nil
		e.quotaAccount = account
	}
	if hasCloud {
		e.cloudTasks = cloudTasks
		e.cloudAccount = account
	} else if e.cloudAccount != account {
		e.cloudTasks = nil
		e.cloudAccount = account
	}
	if hasArrivals {
		e.pendingArrivals = pendingArrivals
		e.arrivalsAccount = account
	} else if e.arrivalsAccount != account {
		e.pendingArrivals = 0
		e.arrivalsAccount = account
	}
	e.mu.Unlock()
	e.mark()
}

// State returns the current edge dock snapshot, redacted while App Lock is active.
func (e *EdgeDockService) State() EdgeDockState {
	e.mu.Lock()
	pref := e.pref
	aiUsed := e.aiUsed
	aiLimit := e.aiLimit
	quota := e.quota
	quotaAccount := e.quotaAccount
	cloudTasks := slices.Clone(e.cloudTasks)
	cloudAccount := e.cloudAccount
	pendingArrivals := e.pendingArrivals
	arrivalsAccount := e.arrivalsAccount
	e.mu.Unlock()

	if e.lock != nil && e.lock.Locked() {
		return EdgeDockState{
			Enabled:        pref.Enabled,
			Collapsed:      pref.Collapsed,
			Side:           normalizeEdgeDockSide(pref.Side),
			YRatio:         clampEdgeDockYRatio(pref.YRatio),
			LockedPosition: pref.LockedPosition,
			Locked:         true,
		}
	}

	account := e.activeAccount()
	state := EdgeDockState{
		Enabled:        pref.Enabled,
		Collapsed:      pref.Collapsed,
		Side:           normalizeEdgeDockSide(pref.Side),
		YRatio:         clampEdgeDockYRatio(pref.YRatio),
		LockedPosition: pref.LockedPosition,
		Account:        account,
		AIUsed:         aiUsed,
		AILimit:        aiLimit,
	}
	if quota != nil && quotaAccount == account {
		qCopy := *quota
		state.Quota = &qCopy
	}
	if cloudAccount == account {
		state.CloudTasks = cloudTasks
	}
	if arrivalsAccount == account {
		state.PendingArrivals = pendingArrivals
	}

	if e.drive != nil && account != "" {
		for _, u := range e.drive.Uploads() {
			if u.Account == account {
				state.Uploads = append(state.Uploads, u)
			}
		}
		for _, d := range e.drive.Downloads() {
			if d.Account == account {
				state.Downloads = append(state.Downloads, d)
			}
		}
		if pairs, err := e.drive.SyncPairs(); err == nil {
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
	if enabled {
		go e.refreshBackground()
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

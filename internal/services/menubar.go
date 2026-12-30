package services

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/tonyflux/pkp/internal/crashlog"
	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/menubar"
	"github.com/tonyflux/pkp/internal/transferstats"
	"github.com/tonyflux/pkp/internal/upload"
)

// Menu Bar Residency: closing the
// main window — its close button, ⌘W — only hides it. The process, the menu
// bar item and every account's uploads and downloads, which run here in Go
// and not in the page, carry on; the item's panel says how they are doing
// and brings the same window back. Only Quit PKP, ⌘Q, the Dock's Quit and the
// system end the process, after asking when local transfers would stop or
// something typed would be lost.

// EventMenuBarState carries MenuBarState to the panel whenever it changes.
const EventMenuBarState = "menubar:state"

// EventMenuBarOpen carries the login epoch in case the hidden page missed
// the close. Destinations and file snapshots stay behind the lock gate.
const EventMenuBarOpen = "menubar:open"

// EventMenuBarWithdraw dismisses only the prompt for the withdrawn delivery.
const EventMenuBarWithdraw = "menubar:withdraw"

const (
	menuBarURL = "/?window=menubar"
	// The panel is this wide (about 340) and as tall as its page
	// says, under the item by menuBarGap, at most the screen's free height
	// less menuBarMargin above and below.
	menuBarWidth  = 340
	menuBarGap    = 6
	menuBarMargin = 12
	// menuBarSettle coalesces bursts of task events (progress comes at up
	// to five a second per file) into one state.
	menuBarSettle = 250 * time.Millisecond
	// The cloud tasks are read when the panel opens and this often while
	// it stays open; never while it is closed.
	menuBarCloudEvery = 10 * time.Second
	// A click on the item within this of the panel hiding itself — the
	// click took its focus away — is the click that closed it.
	menuBarReclick = 400 * time.Millisecond
)

// MenuBarState is what the menu bar panel shows.
type MenuBarState struct {
	// WindowOpen is false while the main window is closed to the menu bar.
	WindowOpen bool `json:"windowOpen"`
	// Account is the account the file page shows (Account.ID), "" when none
	// is signed in.
	Account string `json:"account"`
	// Running counts every account's transfers under way, waiting or paused
	// — in progress, as the transfer list groups them — with the cloud tasks
	// still moving once they were read.
	Running int `json:"running"`
	// Attention counts local uploads and downloads that failed or were
	// interrupted: they wait for the user in needs attention.
	Attention int `json:"attention"`
	// Synchronization is deliberately not counted as ordinary transfer history.
	SyncRunning   int `json:"syncRunning"`
	SyncAttention int `json:"syncAttention"`
	// Inbox counts new arrivals with actionable suggestions, across accounts.
	// They rank below Attention: a stopped transfer loses work, an arrival waits.
	Inbox int `json:"inbox"`
	// InboxItem is the newest of them, the on-screen account's first; nil
	// when there is none.
	InboxItem *Arrival `json:"inboxItem"`
	// Cloud is how the cloud tasks stand: "" not read (the panel is closed
	// or the read is under way), "ok", or "unknown" when an account's could
	// not be read — status pending sync, never 0 or done.
	Cloud string `json:"cloud"`
	// Item is the one transfer the panel shows.
	Item MenuBarItem `json:"item"`
	// Locked: App Lock holds. The panel then shows only counts: no account,
	// no file or task name.
	Locked bool `json:"locked"`
}

// MenuBarItem is the transfer the panel shows: one under way first, else
// one that needs the user, else a cloud task moving, else one waiting.
// Kind says which of the three is set; "" is none.
type MenuBarItem struct {
	Kind     string        `json:"kind"`
	Upload   *UploadTask   `json:"upload"`
	Download *DownloadTask `json:"download"`
	Task     *TaskSummary  `json:"task"`
	// Blocked marks a transfer of an account that needs signing back in.
	Blocked bool `json:"blocked"`
}

// MenuBarOpen is one main-page destination. ID identifies a delivery, not a
// window: after a reload a late reply must not acknowledge its replacement.
type MenuBarOpen struct {
	ID     uint                 `json:"id"`
	Target string               `json:"target"`
	Source string               `json:"source"`
	Key    string               `json:"key"`
	Viewer *ViewerReturnRequest `json:"viewer,omitempty"`
}

type menuRequest struct {
	MenuBarOpen
	done     chan bool // viewer handoffs only; never wait on the UI thread
	deadline *time.Timer
	switched bool
}

type mainVisibility uint8

const (
	mainHidden mainVisibility = iota
	mainShown
	mainLeavingFullscreen
)

// cloudRead is the last read of every signed-in account's moving cloud
// tasks. read is false until one finished; failed when an account's could
// not be read.
type cloudRead struct {
	read   bool
	failed bool
	tasks  []TaskSummary
}

// MenuBarService owns the menu bar item, its panel and what closing and
// quitting mean. Create it before the app (ShouldQuit goes into the app's
// options), then Attach it to the app and its main window.
type MenuBarService struct {
	drive   *DriveService
	player  *PlayerService
	log     *slog.Logger
	crashes *crashlog.Recorder
	// lock is App Lock, nil without one: closing the window locks, and the
	// panel's state is redacted while it holds.
	lock *AppLockService
	edge *EdgeDockService

	app   *application.App
	main  application.Window
	panel application.Window
	tray  interface {
		PositionWindow(application.Window, int) error
	}
	dispatch   func(func())
	mainWake   func(uint)
	pageUsable func(uint) bool

	dirty chan struct{}

	// Only the UI thread observes native visibility; hidden is the requested state.
	visibility mainVisibility
	hidden     atomic.Bool
	trayHost   atomic.Bool
	opening    atomic.Bool // external queue has not handed off its last request yet
	// shown: the panel is up.
	shown atomic.Bool
	// Once approved, reject new work and defer repeated quit requests until
	// the final playback write has finished or used its network budget.
	quitting atomic.Bool
	flushing atomic.Bool
	restart  atomic.Bool

	mu sync.Mutex
	// Armed at ApplicationStarted, consumed before entering the native creation pump.
	createPanel func() application.Window
	// Runtime readiness precedes Vue's mount and first Fit.
	panelReady, panelMounted, wantPanel bool
	panelHeight                         int
	// Only the most recently served main document can claim a delivery.
	page, delivery       uint
	mainReady, focusMain bool
	mainIntent           uint // zero before first show; explicit opens supersede pending shortcuts
	pendingOpen          []*menuRequest
	// unsaved is what the main window's page has typed and not submitted,
	// in its words; "" for nothing.
	unsaved string
	// A pending update or recovery choice belongs to one quit decision only.
	asking      bool
	pendingQuit *quitIntent
	// A modal owns the UI until its native callback has unwound. Keep at
	// most one suspended recovery, separate from a dismissed one.
	recovering       bool
	onStay, onReopen func()
	cloud            cloudRead
	// inbox is every account's new arrivals as last read; inboxRead
	// serialises the reads so an older one never lands last.
	inbox     []Arrival
	inboxRead sync.Mutex
	// cloudGen voids a read that was under way when the panel closed.
	cloudGen int
	reading  bool
	// autoHidden is when the panel last hid itself.
	autoHidden time.Time
	// sent is the last state emitted; badge the item's last dot and name.
	sent      []byte
	badgeOn   bool
	badgeText string
}

// NewMenuBarService prepares the service; Attach wires it once the app and
// its main window exist.
func NewMenuBarService(drive *DriveService, player *PlayerService, crashes *crashlog.Recorder) *MenuBarService {
	return &MenuBarService{
		crashes:  crashes,
		drive:    drive,
		player:   player,
		log:      slog.Default(),
		dirty:    make(chan struct{}, 1),
		dispatch: application.InvokeAsync,
	}
}

// Attach creates the item and takes over main's closing. Call
// it before app.Run and before anything else hooks main's WindowClosing:
// the first hook cancels a close that only hides, so later hooks — the
// player taking its video home, the frame keeper — run only on a real quit.
//
//wails:ignore
func (m *MenuBarService) Attach(app *application.App, main *application.WebviewWindow) {
	m.app = app
	m.main = main
	m.drive.menu = m
	app.OnShutdown(func() { m.quitting.Store(true) })

	main.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if m.quitting.Load() {
			return
		}
		e.Cancel()
		m.closeMain()
	})
	hideAfterFullscreen := func(*application.WindowEvent) {
		if m.hidden.Load() {
			m.syncWindows()
		}
	}
	main.OnWindowEvent(events.Common.WindowUnFullscreen, hideAfterFullscreen)
	// The Dock icon, or opening PKP again (Finder, Launchpad): the window
	// comes back as it was. A hook, cancelling the event: Wails' own
	// listener would otherwise Show() every window that is not visible —
	// the menu bar panel too, unplaced, away from the item (and the player
	// window, were it hidden).
	app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
		e.Cancel()
		go m.Open("app", "", "")
	})
	// Pause unseen playback until the main page handles the close. Don't raise
	// the library: even without a tray a normal PKP launch reopens this instance.
	app.Event.On(EventPlayerWindowClosed, func(*application.CustomEvent) {
		if m.hidden.Load() {
			go m.quiet()
		}
	})
	for _, name := range []string{EventUploadState, EventDownloadState, EventSyncState} {
		app.Event.On(name, func(ev *application.CustomEvent) {
			// The hidden panel still needs badge and lock changes. Moving
			// follows queued, so a byte update cannot change its counts.
			if !m.shown.Load() {
				switch t := ev.Data.(type) {
				case UploadTask:
					if t.State == upload.StateUploading {
						return
					}
				case DownloadTask:
					if t.State == download.StateDownloading {
						return
					}
				}
			}
			m.mark()
		})
	}
	// An account going away takes its arrivals with it.
	for _, name := range []string{EventInboxChanged, EventArrivalSuggestionsChanged, EventAccounts} {
		app.Event.On(name, func(*application.CustomEvent) { go m.readInbox() })
	}

	tray := app.SystemTray.New()
	m.tray = tray
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(menubar.Icon)
	} else {
		// No template tinting here: a black glyph on a dark taskbar is all
		// but invisible. Wails swaps the two when the taskbar's theme flips.
		tray.SetIcon(menubar.Icon).SetDarkModeIcon(menubar.IconOnDark)
	}
	tray.OnClick(m.toggle)
	tray.OnRightClick(m.toggle)

	started := sync.OnceFunc(func() {
		// A Linux tray click can arrive before GTK activation. Run must not
		// wait for that activation on the UI thread.
		m.mu.Lock()
		m.createPanel = m.newPanel
		m.mu.Unlock()
		m.syncWindows()
		// The item exists by now; give it its name even if nothing changes.
		time.AfterFunc(time.Second, func() { m.badge(m.State(), true) })
		go m.readInbox()
	})
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) { started() })
	// The item's name was drawn in the language before a switch.
	i18n.OnChange(func() { m.badge(m.State(), false) })
}

func (m *MenuBarService) newPanel() application.Window {
	panel := application.NewWindow(application.WebviewWindowOptions{
		Name:             "menubar",
		Title:            "PKP",
		URL:              menuBarURL,
		Width:            menuBarWidth,
		Height:           420,
		Frameless:        true,
		Hidden:           true,
		DisableResize:    true,
		AlwaysOnTop:      true,
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			Backdrop:     application.MacBackdropTranslucent,
			CornerRadius: 16,
			WindowLevel:  application.MacWindowLevelPopUpMenu,
			// Over whatever Space or full-screen app is in front, like a menu.
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary,
			// Opening the panel leaves the app in front where it is; only
			// what the panel opens brings PKP forward.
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
	panel.RegisterHook(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		m.panelWindowReady()
	})
	panel.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if m.quitting.Load() {
			return
		}
		e.Cancel()
		m.hidePanel(false)
	})
	// A click in another of PKP's windows takes the panel's focus; one in
	// another app is caught by menubar.WatchClicks.
	panel.OnWindowEvent(events.Common.WindowLostFocus, func(*application.WindowEvent) {
		if m.shown.Load() {
			m.hidePanel(true)
		}
	})
	// An outside click also cancels a first open while its page is loading.
	menubar.WatchClicks(func() { m.hidePanel(true) })
	m.app.Window.Add(panel)
	panel.Run()
	return panel
}

// ServiceStartup starts publishing the state.
func (m *MenuBarService) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	m.startTrayHostMonitor(ctx)
	go m.loop(ctx)
	return nil
}

func (m *MenuBarService) loop(ctx context.Context) {
	runStatusLoop(ctx, m.dirty, menuBarSettle, menuBarCloudEvery, func() bool {
		m.publish() // The native badge stays live even when the panel is hidden.
		return m.shown.Load()
	}, m.readCloud)
}

// Both utility windows mark visibility changes as well as data changes. Publish
// reports whether to poll; progress bursts must not postpone an active tick.
func runStatusLoop(ctx context.Context, dirty <-chan struct{}, settle, every time.Duration, publish func() bool, refresh func()) {
	var tick *time.Ticker
	var ticks <-chan time.Time
	var cooldown *time.Timer
	for {
		select {
		case <-ctx.Done():
			return
		case <-dirty:
			poll := publish()
			if poll && ticks == nil {
				if tick == nil {
					tick = time.NewTicker(every)
					defer tick.Stop()
				} else {
					tick.Reset(every)
				}
				ticks = tick.C
			} else if !poll && ticks != nil {
				tick.Stop()
				ticks = nil
			}
			if cooldown == nil {
				cooldown = time.NewTimer(settle)
				defer cooldown.Stop()
			} else {
				cooldown.Reset(settle)
			}
			select {
			case <-ctx.Done():
				return
			case <-cooldown.C:
			}
		case <-ticks:
			refresh()
		}
	}
}

// Removals (including assistant actions) have no replacement task to emit.
func (d *DriveService) transferRemoved() {
	if m := d.menu; m != nil {
		m.mark()
		if m.edge != nil {
			m.edge.mark()
		}
	}
}

// mark asks for the state to be worked out and sent again.
func (m *MenuBarService) mark() { markStatus(m.dirty) }

func markStatus(dirty chan<- struct{}) {
	select {
	case dirty <- struct{}{}:
	default:
	}
}

func (m *MenuBarService) publish() {
	state := m.State()
	m.mu.Lock()
	ready := m.panelReady
	m.mu.Unlock()
	if !ready {
		m.badge(state, false)
		return
	}
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	m.mu.Lock()
	same := bytes.Equal(data, m.sent)
	m.sent = data
	m.mu.Unlock()
	if same {
		return
	}
	m.badge(state, false)
	if m.app != nil {
		m.app.Event.Emit(EventMenuBarState, state)
	}
}

// badge puts the attention dot and the readable name on the item when
// they changed, or always when force is set.
func (m *MenuBarService) badge(state MenuBarState, force bool) {
	on, text := attentionOn(state), badgeLabel(state)
	m.mu.Lock()
	changed := force || on != m.badgeOn || text != m.badgeText
	m.badgeOn, m.badgeText = on, text
	m.mu.Unlock()
	if changed {
		menubar.Badge(on, text)
	}
}

// State is what the panel shows now.
func (m *MenuBarService) State() MenuBarState {
	m.mu.Lock()
	cloud, inbox := m.cloud, m.inbox
	m.mu.Unlock()
	m.drive.mu.RLock()
	sessions, active := slices.Clone(m.drive.accounts), m.drive.current
	m.drive.mu.RUnlock()
	locals := menuLocals{blocked: make(map[string]bool, len(sessions))}
	// Visit the current account first, downloads before uploads. Each queue
	// already chose its best row; a lower-ranked row can never win globally.
	for _, current := range []bool{true, false} {
		for _, s := range sessions {
			if (s == active) != current {
				continue
			}
			a := s.view(current)
			locals.account(a)
			if q := s.downloadQueue(); q != nil {
				running, attention, t := q.Summary()
				locals.download(a, running, attention, t)
			}
			if q := s.queue(); q != nil {
				running, attention, t := q.Summary()
				locals.upload(a, running, attention, t)
			}
		}
	}
	state := locals.summary(cloud, inbox)
	if manager, err := m.drive.syncManager(); err == nil {
		for _, pair := range manager.Summaries() {
			if pair.State == "scanning" || pair.State == "syncing" || pair.State == "pausing" {
				state.SyncRunning++
			}
			if pair.HasIssues || slices.Contains([]string{"disk", "auth", "permission", "delete-guard", "repair", "failed", "unknown"}, pair.State) {
				state.SyncAttention++
			}
		}
	}
	state.WindowOpen = !m.hidden.Load()
	if m.lock != nil && m.lock.Locked() {
		state = lockedMenuBarState(state)
	}
	return state
}

// lockedMenuBarState is what the panel may show while App Lock holds: whether
// the window is open and how many transfers stand where — never which
// account, file or task.
func lockedMenuBarState(s MenuBarState) MenuBarState {
	return MenuBarState{
		WindowOpen:    s.WindowOpen,
		Running:       s.Running,
		Attention:     s.Attention,
		SyncRunning:   s.SyncRunning,
		SyncAttention: s.SyncAttention,
		Inbox:         s.Inbox,
		Cloud:         s.Cloud,
		Locked:        true,
	}
}

// readCloud reads every signed-in account's moving cloud tasks. An account
// that needs signing back in is left out: its tasks cannot be read, and
// the transfer list already says status pending sync on them.
func (m *MenuBarService) readCloud() {
	m.mu.Lock()
	if m.reading || !m.shown.Load() || m.quitting.Load() {
		m.mu.Unlock()
		return
	}
	m.reading = true
	gen := m.cloudGen
	m.mu.Unlock()
	go m.fetchCloud(gen)
}

func (m *MenuBarService) fetchCloud(gen int) {
	read := cloudRead{read: true}
	for _, a := range m.drive.Accounts() {
		if a.NeedsPassword {
			continue
		}
		page, err := m.drive.ActiveTasks(a.ID)
		if err != nil {
			m.log.Debug("menubar: cloud tasks unread", "account", a.ID, "error", err)
			read.failed = true
			continue
		}
		read.tasks = append(read.tasks, page.Tasks...)
	}

	m.mu.Lock()
	m.reading = false
	if gen != m.cloudGen {
		m.mu.Unlock()
		// A reopen during the old read could not start its own refresh.
		m.readCloud()
		return
	}
	m.cloud = read
	m.mu.Unlock()
	m.mark()
}

// readInbox reads every account's arrivals waiting to be organized. Arrivals
// are this computer's record, so an account that needs signing back in
// keeps its own.
func (m *MenuBarService) readInbox() {
	m.inboxRead.Lock()
	defer m.inboxRead.Unlock()
	var waiting []Arrival
	for _, a := range m.drive.Accounts() {
		list, err := m.drive.Arrivals(a.ID)
		if err != nil {
			m.log.Debug("menubar: arrivals unread", "account", a.ID, "error", err)
			continue
		}
		for _, x := range list {
			if x.State == ArrivalNew && x.HasSuggestions {
				waiting = append(waiting, x)
			}
		}
	}
	m.mu.Lock()
	m.inbox = waiting
	m.mu.Unlock()
	m.mark()
}

/* ---------------- window lifecycle ---------------- */

// MainPageLoading invalidates acknowledgement IDs without discarding destinations.
//
//wails:ignore
func (m *MenuBarService) MainPageLoading(page uint) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if page <= m.page {
		return
	}
	// A reserved navigation can fail before the next document exists.
	// Keep the last quit warning until its replacement reports SetUnsaved.
	m.page, m.mainReady = page, false
	m.drive.CancelSignIn(uint64(page) << 32)
	if len(m.pendingOpen) > 0 {
		m.pendingOpen[0].ID = 0
	}
}

// MainHidden reports the requested visibility, including before placement.
//
//wails:ignore
func (m *MenuBarService) MainHidden() bool { return m.hidden.Load() }

// SetMainWake registers the UI-thread startup watch before app.Run.
//
//wails:ignore
func (m *MenuBarService) SetMainWake(fn func(uint)) { m.mainWake = fn }

// SetPageUsable registers a lock-free document check before app.Run.
//
//wails:ignore
func (m *MenuBarService) SetPageUsable(check func(uint) bool) { m.pageUsable = check }

// ResumeMainOpens wakes a document that pulled before it was usable.
//
//wails:ignore
func (m *MenuBarService) ResumeMainOpens(page uint) {
	m.mu.Lock()
	wake := m.page == page && m.mainReady && len(m.pendingOpen) > 0 && !m.hidden.Load()
	m.mu.Unlock()
	if wake {
		m.syncWindows()
	}
}

// MainWindowReady runs on the UI thread after mount and initial placement.
//
//wails:ignore
func (m *MenuBarService) MainWindowReady(page uint) {
	m.mu.Lock()
	if page == 0 || page != m.page || m.mainReady || m.quitting.Load() {
		m.mu.Unlock()
		return
	}
	m.mainReady = true
	wake := !m.hidden.Load() && len(m.pendingOpen) == 0
	if !m.hidden.Load() && m.mainIntent == 0 {
		m.mainIntent++
	}
	m.mu.Unlock()
	// Every new document subscribes before reporting its mount. A hidden
	// shortcut launch stays dormant until the first explicit Open.
	if wake {
		m.main.EmitEvent(EventMenuBarOpen, m.drive.currentSignInEpoch())
	}
	if m.lock != nil && m.lock.Locked() {
		m.lock.shieldAll(true)
	}
	m.syncWindows()
}

// PanelLoading suspends native operations while the tray document reloads.
//
//wails:ignore
func (m *MenuBarService) PanelLoading() {
	m.mu.Lock()
	m.panelReady, m.panelMounted, m.panelHeight = false, false, 0
	m.sent = nil
	m.mu.Unlock()
}

func (m *MenuBarService) panelWindowReady() {
	m.mu.Lock()
	m.panelReady = true
	m.mu.Unlock()
	m.syncWindows()
}

func (m *MenuBarService) syncWindows() {
	m.mu.Lock()
	started := m.mainReady || m.panelReady || m.wantPanel && m.createPanel != nil
	m.mu.Unlock()
	if started && !m.quitting.Load() {
		m.dispatch(m.applyWindows)
	}
}

// Read the latest intent on the UI thread, not when scheduling the callback.
// Never hold mu across a native call: it can dispatch another window event.
func (m *MenuBarService) applyWindows() {
	if m.quitting.Load() || (m.app != nil && m.app.Context().Err() != nil) {
		return
	}
	m.mu.Lock()
	if m.wantPanel && m.createPanel != nil {
		create := m.createPanel
		m.createPanel = nil
		m.mu.Unlock()
		// WebView2 can re-enter us during Run. Publish the panel only after
		// it returns, then re-read visibility, sizing and quit intent.
		panel := create()
		m.mu.Lock()
		m.panel = panel
		m.mu.Unlock()
		m.syncWindows()
		return
	}
	panelReady := m.panel != nil && m.panelReady && (m.panelMounted || !m.wantPanel)
	wantPanel, height := m.wantPanel, m.panelHeight
	if panelReady {
		m.panelHeight = 0
	}
	page, ready, hidden, focus := m.page, m.mainReady, m.hidden.Load(), m.focusMain
	wake := len(m.pendingOpen) != 0
	if ready {
		m.focusMain = false
	}
	m.mu.Unlock()

	if panelReady {
		if height > 0 {
			m.fitPanel(height)
		}
		if wantPanel != m.shown.Load() {
			m.setPanelVisible(wantPanel)
		}
	}
	if !ready {
		return
	}
	if hidden {
		if m.visibility == mainHidden {
			return
		}
		if !m.main.IsFullscreen() {
			m.visibility = mainHidden
			m.crashes.Window("main", "hide", false)
			m.main.Hide()
		} else if m.visibility == mainShown {
			m.visibility = mainLeavingFullscreen
			m.main.UnFullscreen()
		}
		return
	}
	if m.mainWake != nil {
		m.mainWake(page)
	}
	if m.visibility != mainShown || focus {
		m.visibility = mainShown
		if focus && m.main.IsMinimised() {
			m.main.UnMinimise()
		}
		m.crashes.Window("main", "show", false)
		m.main.Show()
		if focus {
			m.crashes.Window("main", "focus", false)
			m.main.Focus()
		}
	}
	if wake {
		m.main.EmitEvent(EventMenuBarOpen, m.drive.currentSignInEpoch())
	}
}

func (m *MenuBarService) toggle() {
	m.mu.Lock()
	if !m.wantPanel && time.Since(m.autoHidden) < menuBarReclick {
		m.mu.Unlock()
		return
	}
	m.wantPanel = !m.wantPanel
	m.mu.Unlock()
	m.syncWindows()
}

func (m *MenuBarService) setPanelVisible(show bool) {
	m.shown.Store(show)
	if !show {
		m.crashes.Window("menubar", "hide", false)
		m.panel.Hide()
		m.mu.Lock()
		m.cloudGen++
		m.cloud = cloudRead{}
		m.mu.Unlock()
		m.mark()
		return
	}
	if runtime.GOOS == "windows" {
		menubar.Prepare(m.panel.NativeWindow())
	}
	if err := m.tray.PositionWindow(m.panel, menuBarGap); err != nil {
		m.log.Warn("menubar: panel not placed", "error", err)
	}
	if m.lock != nil {
		m.panel.SetContentProtection(m.lock.Locked())
	}
	m.crashes.Window("menubar", "show", false)
	m.panel.Show()
	m.crashes.Window("menubar", "focus", false)
	m.panel.Focus()
	m.readCloud()
	m.mark()
}

// hidePanel puts the panel away; auto when it went by itself (focus left,
// a click elsewhere) rather than by the item or Esc.
func (m *MenuBarService) hidePanel(auto bool) {
	m.mu.Lock()
	if !m.wantPanel {
		m.mu.Unlock()
		return
	}
	m.wantPanel = false
	if auto {
		m.autoHidden = time.Now()
	}
	m.mu.Unlock()
	m.syncWindows()
}

// Dismiss closes the panel (Esc).
func (m *MenuBarService) Dismiss() {
	m.hidePanel(false)
}

// Fit makes the panel as tall as its page, height in points.
func (m *MenuBarService) Fit(height int) {
	m.mu.Lock()
	m.panelMounted, m.panelHeight = true, height
	m.mu.Unlock()
	m.syncWindows()
}

func (m *MenuBarService) fitPanel(height int) {
	if runtime.GOOS == "darwin" {
		menubar.Fit(m.panel.NativeWindow(), height, menuBarMargin)
		return
	}
	// Elsewhere the tray decides where the panel goes (above a bottom
	// taskbar, so its bottom edge is the one that stays): resize, then place
	// it again. Sizes are DIPs, the page's CSS pixels.
	if screen, err := m.panel.GetScreen(); err == nil && screen != nil {
		height = min(height, max(screen.WorkArea.Height-2*menuBarMargin, 120))
	}
	if _, h := m.panel.Size(); h == height {
		return
	}
	m.panel.SetSize(menuBarWidth, height)
	if m.shown.Load() {
		if err := m.tray.PositionWindow(m.panel, menuBarGap); err != nil {
			m.log.Warn("menubar: panel not placed", "error", err)
		}
	}
}

// Without a tray, keep one way back after the last content window disappears.
func (m *MenuBarService) recoverUnhosted() {
	if !m.canHideToTray() {
		m.restoreWithoutTray()
	}
}

func (m *MenuBarService) restoreWithoutTray() {
	if !m.hidden.Load() || m.quitting.Load() || m.opening.Load() {
		return
	}
	m.drive.viewerMu.Lock()
	viewing := len(m.drive.viewerWindows) != 0
	m.drive.viewerMu.Unlock()
	if !viewing && (m.player == nil || !m.player.poppedOut()) {
		m.Open("app", "", "")
	}
}

// A Finder open can arrive after ApplicationStarted but before Vue mounts.
// Suppress only the implicit first show, never a Dock click or an explicit destination.
func (m *MenuBarService) openExternal(shortcut bool) {
	if !shortcut || m.drive.shortcutLocked() || m.drive.isCurrent(nil) {
		m.Open("app", "", "")
		return
	}
	m.mu.Lock()
	if m.mainIntent == 0 {
		m.hidden.Store(true)
	}
	m.mu.Unlock()
}

// The detached window has accepted the file. This isn't a close: do not
// lock the app, pause playback, discard a menu request or move a fullscreen Space.
func (m *MenuBarService) shortcutOpened(intent uint) {
	if m.hidden.Load() || !m.canHideToTray() {
		return
	}
	m.dispatch(func() {
		if m.quitting.Load() || m.visibility != mainShown || m.main.IsMinimised() || m.main.IsFullscreen() || m.main.IsFocused() {
			return
		}
		m.mu.Lock()
		hide := m.mainReady && m.mainIntent == intent && len(m.pendingOpen) == 0 && !m.drive.shortcutLocked()
		if hide {
			m.hidden.Store(true)
		}
		m.mu.Unlock()
		if hide {
			m.applyWindows()
			m.mark()
		}
	})
}

// Open closes the panel, brings the main window back — the same window,
// where it was, on the page it showed — and tells its page what to show:
// target "app" (nothing more), "files", "transfers" (source and key pick the
// list and the task to open), "cloudAdd" or "assistant" (key is the arrival
// to organize).
func (m *MenuBarService) Open(target, source, key string) {
	if m.enqueue(&menuRequest{MenuBarOpen: MenuBarOpen{Target: target, Source: source, Key: key}}) {
		m.mu.Lock()
		reopen := m.onReopen
		m.onReopen = nil
		m.mu.Unlock()
		if reopen != nil {
			reopen()
		}
		m.syncWindows()
		m.mark()
	}
}

func (m *MenuBarService) enqueue(req *menuRequest) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quitting.Load() {
		return false
	}
	m.wantPanel, m.focusMain = false, true
	m.mainIntent++
	m.hidden.Store(false)
	// Repeated launches only need one raise. Preserve explicit destinations.
	if req.Target != "app" || len(m.pendingOpen) == 0 {
		m.pendingOpen = append(m.pendingOpen, req)
	}
	return true
}

func (m *MenuBarService) mainCaller(ctx context.Context) bool {
	caller := callerWindow(ctx)
	return caller != nil && m.main != nil && caller.ID() == m.main.ID() && !m.quitting.Load()
}

// NextOpen returns the pending destination without consuming it. The page
// pulls after bootstrap as well as on wake, so a missing listener loses nothing.
func (m *MenuBarService) NextOpen(ctx context.Context, page uint) *MenuBarOpen {
	if !m.mainCaller(ctx) {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.mainReady || page != m.page || m.hidden.Load() || len(m.pendingOpen) == 0 || (m.pageUsable != nil && !m.pageUsable(page)) {
		return nil
	}
	req := m.pendingOpen[0]
	if req.ID == 0 {
		m.delivery++
		req.ID = m.delivery
	}
	open := req.MenuBarOpen
	return &open
}

func (m *MenuBarService) pendingLocked(id uint) bool {
	return id != 0 && len(m.pendingOpen) != 0 && m.pendingOpen[0].ID == id
}

// OpenPending rechecks a delivery after waiting for a user decision.
func (m *MenuBarService) OpenPending(ctx context.Context, id uint) bool {
	if !m.mainCaller(ctx) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pendingLocked(id)
}

// SwitchViewerAccount checks the original viewer at the point of the switch.
// A prompt, App Lock or an earlier account operation can outlive its delivery.
func (m *MenuBarService) SwitchViewerAccount(ctx context.Context, id uint) *DriveStatus {
	if !m.mainCaller(ctx) {
		return nil
	}
	d := m.drive
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	// Match ReturnViewerToMain's viewerMu -> menu.mu order. No I/O under either.
	d.mu.Lock()
	d.viewerMu.Lock()
	m.mu.Lock()
	var target *accountSession
	if m.pendingLocked(id) && ctx.Err() == nil && !m.quitting.Load() && !d.shuttingDown() && (m.lock == nil || !m.lock.Locked()) {
		pending := m.pendingOpen[0]
		if req := pending.Viewer; req != nil && !pending.switched {
			view, ok := d.viewerWindows[req.State.WindowID]
			// A committed switch gets its own acknowledgement window. A dead
			// renderer must not hold either the viewer or the menu queue forever.
			if ok && view.returning && !view.expired() && d.byKeyLocked(req.Account) == view.account && pending.deadline.Stop() {
				pending.switched = true
				pending.deadline.Reset(viewerAckWait)
				target = view.account
				d.selectAccountLocked(target)
			}
		}
	}
	m.mu.Unlock()
	d.viewerMu.Unlock()
	d.mu.Unlock()
	if target == nil {
		return nil
	}
	return new(d.switchedAccount(target))
}

// FinishOpen commits only the current page's delivery. A rejected viewer
// handoff leaves the detached window open and available for another attempt.
func (m *MenuBarService) FinishOpen(ctx context.Context, id uint, restored bool) error {
	if !m.mainCaller(ctx) {
		return context.Canceled
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.pendingLocked(id) {
		return context.Canceled
	}
	req := m.pendingOpen[0]
	m.pendingOpen[0] = nil
	m.pendingOpen = m.pendingOpen[1:]
	if req.done != nil {
		req.done <- restored
	}
	return nil
}

// Remove a closed or timed-out viewer wherever it is in the queue. A timeout
// competes with FinishOpen under the same lock, never with a subsequent retry.
func (m *MenuBarService) cancelReturn(id uint, pending *menuRequest) bool {
	m.mu.Lock()
	for i, req := range m.pendingOpen {
		if req.Viewer != nil && req.Viewer.State.WindowID == id && (pending == nil || pending == req) {
			m.pendingOpen = slices.Delete(m.pendingOpen, i, i+1)
			req.done <- false
			m.mu.Unlock()
			if i == 0 {
				m.withdraw(req.ID)
				m.syncWindows()
			}
			return true
		}
	}
	m.mu.Unlock()
	return false
}

func (m *MenuBarService) withdraw(id uint) {
	if id != 0 && !m.quitting.Load() {
		m.main.EmitEvent(EventMenuBarWithdraw, id)
	}
}

// Quit is the panel's Quit PKP: the same quit as ⌘Q, question included.
func (m *MenuBarService) Quit() {
	m.hidePanel(false)
	if m.app != nil && m.app.Context().Err() == nil && m.queueQuit(&quitIntent{}) {
		m.app.Quit()
	}
}

type updateQuit struct {
	start  func() error
	cancel func()
}

type quitIntent struct {
	install func() error
	cancel  func()
	restart bool
}

func (m *MenuBarService) queueQuit(intent *quitIntent) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quitting.Load() || m.recovering || m.asking || m.pendingQuit != nil {
		return false
	}
	m.pendingQuit = intent
	return true
}

func (m *MenuBarService) requestUpdateInstall(start func() error, cancel func()) error {
	if m.app == nil || !m.queueQuit(&quitIntent{install: start, cancel: cancel}) {
		return i18n.New("更新已在进行中")
	}
	go m.app.Quit()
	return nil
}

// BeginRecovery reserves one native dialog on the UI thread. If a quit
// decision came first, only its cancellation may post another attempt.
//
//wails:ignore
func (m *MenuBarService) BeginRecovery(resume func()) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quitting.Load() || m.flushing.Load() || m.recovering {
		return false
	}
	m.onReopen = nil
	if m.asking || m.pendingQuit != nil {
		m.onStay = resume
		return false
	}
	m.recovering = true
	return true
}

// EndRecovery releases the modal. A dismissed or unavailable dialog can be
// requested again by opening PKP, never by an automatic navigation.
//
//wails:ignore
func (m *MenuBarService) EndRecovery(reopen func()) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.recovering || m.quitting.Load() {
		return false
	}
	m.recovering, m.onReopen = false, reopen
	return true
}

// QuitForRecovery transfers ownership directly to the ordinary quit path,
// including its warnings and playback save, without a gap for an installer.
//
//wails:ignore
func (m *MenuBarService) QuitForRecovery(restart bool, cancelled func()) {
	m.mu.Lock()
	if !m.recovering || m.quitting.Load() {
		m.mu.Unlock()
		return
	}
	m.recovering, m.onStay = false, cancelled
	m.pendingQuit = &quitIntent{restart: restart}
	m.mu.Unlock()
	if m.app != nil {
		go m.app.Quit()
	}
}

// RestartRequested is read by PostShutdown, never by the webview.
//
//wails:ignore
func (m *MenuBarService) RestartRequested() bool {
	return m.restart.Load() && !m.flushing.Load() && (runtime.GOOS != "windows" || !menubar.QuitBySystem())
}

func (m *MenuBarService) cancelQuit(result quitAnswer) {
	m.mu.Lock()
	pending, resume := m.pendingQuit, m.onStay
	m.pendingQuit, m.onStay, m.asking = nil, nil, false
	if result == quitUnavailable && resume != nil && !m.quitting.Load() {
		// Do not automatically reopen if native alerts themselves are failing.
		m.onReopen, resume = resume, nil
	}
	m.mu.Unlock()
	// A system quit must still abort a prepared update, but not reopen the UI.
	if pending != nil && pending.cancel != nil {
		pending.cancel()
	}
	if resume != nil && !m.quitting.Load() {
		resume()
	}
}

func (m *MenuBarService) approveQuit() bool {
	m.mu.Lock()
	if m.quitting.Load() { // system quit while the question was on screen
		m.mu.Unlock()
		return false
	}
	pending := m.pendingQuit
	m.pendingQuit, m.asking = nil, true
	install := pending != nil && pending.install != nil
	if install {
		m.mu.Unlock() // installer handoff may itself run a native modal loop
		if err := pending.install(); err != nil {
			m.cancelQuit(quitDeclined)
			return false
		}
		m.mu.Lock()
	}
	m.onStay, m.onReopen = nil, nil
	m.restart.Store(!install && pending != nil && pending.restart)
	flush := !install && m.app != nil && m.player != nil
	if flush {
		m.flushBeforeQuit(m.app.Context(), m.app.Quit)
	} else {
		m.quitting.Store(true)
	}
	m.mu.Unlock()
	return !flush
}

// Wails cancels the app context before OnShutdown and runs shutdown hooks
// on the UI thread. Decline this request and reissue it there when ready.
func (m *MenuBarService) flushBeforeQuit(app context.Context, quit func()) {
	m.flushing.Store(true)
	m.quitting.Store(true)
	go func() {
		m.drive.flushPlayback(app)
		if app.Err() == nil {
			m.dispatch(func() {
				m.flushing.Store(false)
				if app.Err() == nil {
					quit()
				}
			})
		}
	}()
}

// SetUnsaved is told by the main window's page what it has typed and not
// submitted, in its words ("cloud-added link"), "" for nothing: quitting loses it.
func (m *MenuBarService) SetUnsaved(ctx context.Context, page uint, what string) {
	if !m.mainCaller(ctx) {
		return
	}
	m.mu.Lock()
	if page == m.page {
		m.unsaved = what
	}
	m.mu.Unlock()
}

/* ---------------- closing and quitting ---------------- */

// closeMain hides the main window. In full screen it first leaves full
// screen (a hidden full-screen window would leave its Space behind) and
// hides once that is done.
func (m *MenuBarService) closeMain() {
	// A desktop without a tray host must never strand the only main window.
	if !m.canHideToTray() {
		m.Quit()
		return
	}
	// App Lock: closing the window always locks at once. Off
	// AppKit's thread: locking reads the settings and tells every window.
	if m.lock != nil {
		go m.lock.lockIfEnabled()
	}
	m.mu.Lock()
	m.hidden.Store(true)
	epoch := m.drive.invalidateSignIns()
	m.focusMain = false
	var withdrawn uint
	if len(m.pendingOpen) != 0 {
		withdrawn = m.pendingOpen[0].ID
	}
	for _, req := range m.pendingOpen {
		if req.done != nil {
			req.done <- false
		}
	}
	m.pendingOpen = nil
	m.mu.Unlock()
	m.main.EmitEvent(EventSignInClosed, epoch)
	m.withdraw(withdrawn)
	m.syncWindows()
	go m.quiet()
	m.mark()
}

// quiet pauses a video playing in the main window, which nobody sees any
// more, and writes where it is. A video in the separate player window plays
// on: that window is still open.
func (m *MenuBarService) quiet() {
	if m.player == nil || m.player.poppedOut() {
		return
	}
	if s := m.player.State(); s.Running && !s.Idle && !s.Paused {
		if err := m.player.SetPaused(true); err != nil {
			m.log.Warn("menubar: playback not paused", "error", err)
		}
	}
	if _, err := m.drive.SavePlayback(); err != nil {
		m.log.Warn("menubar: playback position not saved", "error", err)
	}
}

// ShouldQuit decides a quit: ⌘Q, the Dock's Quit, the panel's Quit PKP or the
// system. System quits never wait for the network. Ordinary quits save
// playback only after any warning has been accepted. AppKit calls this
// on the main thread; the final request must not repeat the warning.
//
//wails:ignore
func (m *MenuBarService) ShouldQuit() bool {
	return m.shouldQuit(menubar.QuitBySystem())
}

func (m *MenuBarService) shouldQuit(system bool) bool {
	m.mu.Lock()
	if system {
		m.quitting.Store(true)
		m.restart.Store(false)
		m.recovering, m.onReopen = false, nil
		m.mu.Unlock()
		m.cancelQuit(quitUnavailable)
		return true
	}
	if m.quitting.Load() {
		m.mu.Unlock()
		return !m.flushing.Load()
	}
	if m.asking || m.recovering {
		m.mu.Unlock()
		return false
	}
	m.asking = true
	restart := m.pendingQuit != nil && m.pendingQuit.restart
	unsaved := m.unsaved
	m.mu.Unlock()
	question := quitQuestion(m.drive.uploads(false), m.drive.downloads(false), unsaved)
	if manager, err := m.drive.syncManager(); err == nil {
		if n := manager.ActiveCount(); n > 0 {
			question = i18n.F("仍有 %d 组文件夹正在同步。退出将暂停本地同步，下次启动时会在重新核对后继续。", n) + question
		}
	}
	if m.quitting.Load() { // system shutdown during the transfer snapshot
		return false
	}
	if question == "" || m.app == nil {
		return m.approveQuit()
	}
	m.ask(question, restart)
	return false
}

type quitAnswer uint8

const (
	quitUnavailable quitAnswer = iota
	quitDeclined
	quitConfirmed
)

func (m *MenuBarService) ask(question string, restart bool) {
	menubar.Activate()
	title, prompt := i18n.T("退出 PKP？"), i18n.T("仍要退出 PKP 吗？")
	stayLabel, quitLabel := i18n.T("继续运行"), i18n.T("退出 PKP")
	if restart {
		title, prompt, quitLabel = i18n.T("重启 PKP？"), i18n.T("仍要重启 PKP 吗？"), i18n.T("重启 PKP")
	}
	showQuitDialog(m.app, title, question+prompt, stayLabel, quitLabel, func(result quitAnswer) {
		// GTK delivers its response on a worker.
		m.dispatch(func() { m.answerQuit(result) })
	})
}

func (m *MenuBarService) answerQuit(result quitAnswer) {
	if result == quitConfirmed {
		if m.approveQuit() {
			go m.app.Quit()
		}
		return
	}
	m.cancelQuit(result)
}

/* ---------------- the rules ---------------- */

type menuLocals struct {
	state   MenuBarState
	blocked map[string]bool
	group   transferstats.Priority
	updated string
}

func (l *menuLocals) account(a Account) {
	l.blocked[a.ID] = a.NeedsPassword
	if a.Current {
		l.state.Account = a.ID
	}
}

func (l *menuLocals) download(a Account, running, attention int, t download.Task) {
	if l.prefer(running, attention, t.State, t.UpdatedAt) {
		row := toDownloadTask(a.ID, t)
		l.state.Item = MenuBarItem{Kind: "download", Download: &row, Blocked: a.NeedsPassword}
	}
}

func (l *menuLocals) upload(a Account, running, attention int, t upload.Task) {
	if l.prefer(running, attention, t.State, t.UpdatedAt) {
		row := toUploadTask(a.ID, t)
		l.state.Item = MenuBarItem{Kind: "upload", Upload: &row, Blocked: a.NeedsPassword}
	}
}

func (l *menuLocals) prefer(running, attention int, state, updated string) bool {
	l.state.Running += running
	l.state.Attention += attention
	group := transferstats.Group(state)
	if group > l.group || group == transferstats.Attention && l.group == group && newer(updated, l.updated) {
		l.group, l.updated = group, updated
		return true
	}
	return false
}

func (locals *menuLocals) summary(cloud cloudRead, arrivals []Arrival) MenuBarState {
	state, blocked := locals.state, locals.blocked

	var cloudMoving, cloudWaiting *TaskSummary
	if cloud.read {
		state.Cloud = "ok"
		if cloud.failed {
			state.Cloud = "unknown"
		}
		state.Running += len(cloud.tasks)
		for i := range cloud.tasks {
			t := &cloud.tasks[i]
			if t.Phase == drive.PhaseRunning && cloudMoving == nil {
				cloudMoving = t
			}
			if t.Phase != drive.PhaseRunning && cloudWaiting == nil {
				cloudWaiting = t
			}
		}
	}

	if locals.group < transferstats.Attention {
		t := cloudMoving
		if t == nil && locals.group < transferstats.Waiting {
			t = cloudWaiting
		}
		if t != nil {
			state.Item = MenuBarItem{Kind: "cloud", Task: t, Blocked: blocked[t.Account]}
		}
	}

	// Arrivals of accounts still on this computer; the on-screen
	// account's newest first, then the newest of any other.
	for i := range arrivals {
		a := &arrivals[i]
		if _, known := blocked[a.Account]; !known || a.State != ArrivalNew || !a.HasSuggestions {
			continue
		}
		state.Inbox++
		best := state.InboxItem
		switch {
		case best == nil:
			state.InboxItem = a
		case (a.Account == state.Account) != (best.Account == state.Account):
			if a.Account == state.Account {
				state.InboxItem = a
			}
		case newer(a.CompletedAt, best.CompletedAt):
			state.InboxItem = a
		}
	}
	return state
}

// attentionOn is whether the item shows its dot: something waits for the
// user, a stopped transfer or an arrival to organize.
func attentionOn(s MenuBarState) bool {
	return s.Attention > 0 || s.Inbox > 0 || s.SyncAttention > 0
}

// newer reports whether RFC 3339 time a is after b; an unreadable time is
// the oldest.
func newer(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339, a)
	tb, errB := time.Parse(time.RFC3339, b)
	switch {
	case errA != nil:
		return false
	case errB != nil:
		return true
	}
	return ta.After(tb)
}

// badgeLabel is the item's name for VoiceOver and its tooltip: the state in
// words, so the dot is never the only sign.
func badgeLabel(s MenuBarState) string {
	switch {
	case s.SyncAttention > 0:
		return i18n.N(s.SyncAttention, "PKP，有 %d 组同步需要处理", s.SyncAttention)
	case s.SyncRunning > 0 && s.Running == 0:
		return i18n.N(s.SyncRunning, "PKP，正在同步 %d 组文件夹", s.SyncRunning)
	case s.Attention > 0:
		return i18n.N(s.Attention, "PKP，%d 项传输需要处理", s.Attention)
	case s.Inbox > 0:
		return i18n.N(s.Inbox, "PKP，有 %d 个新文件待整理", s.Inbox)
	case s.Running > 0:
		return i18n.N(s.Running, "PKP，%d 项传输正在进行", s.Running)
	case s.Cloud == "unknown":
		return i18n.T("PKP，任务状态待同步")
	}
	return i18n.T("PKP，暂无活动传输")
}

// quitQuestion is what quitting asks, "" when nothing would be lost: local
// uploads and downloads queued or moving stop (paused downloads stay as
// they are), and what the page has not submitted is gone. Cloud tasks are
// the server's: quitting decides nothing about them.
func quitQuestion(uploads []UploadTask, downloads []DownloadTask, unsaved string) string {
	var up, down int
	for _, t := range uploads {
		if t.Active() {
			up++
		}
	}
	for _, t := range downloads {
		if t.Active() {
			down++
		}
	}
	// Whole sentences per case, so every language orders them its own way;
	// a translation ending a sentence before another carries its own space.
	var b strings.Builder
	switch {
	case down > 0 && up > 0:
		b.WriteString(i18n.F("还有 %d 项下载和 %d 项上传正在电脑上进行，退出会直接中断；云端离线任务不受影响。", down, up))
	case down > 0:
		b.WriteString(i18n.N(down, "还有 %d 项下载正在电脑上进行，退出会直接中断；云端离线任务不受影响。", down))
	case up > 0:
		b.WriteString(i18n.N(up, "还有 %d 项上传正在电脑上进行，退出会直接中断；云端离线任务不受影响。", up))
	}
	if unsaved != "" {
		b.WriteString(i18n.F("%s还没提交，退出的话不会保留。", unsaved))
	}
	return b.String()
}

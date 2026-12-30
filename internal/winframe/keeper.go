package winframe

import (
	"log/slog"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	// saveDelay coalesces a drag or a live resize into one write.
	saveDelay = 500 * time.Millisecond
	// The screen cache can lag behind the window's own ready event.
	readyWait = 3 * time.Second
)

// Keeper places a hidden window once its runtime is ready and remembers its normal frame.
type Keeper struct {
	window *application.WebviewWindow
	// path is "" when there is no config directory: the window is still
	// placed, nothing is remembered.
	path string
	log  *slog.Logger

	mu sync.Mutex
	// placed is set once the window has its frame. Moves before that are
	// the hidden default frame and Keeper's own placement.
	placed bool
	last   Rect
	dirty  bool
	timer  *time.Timer
	page   pageWatch
}

// Attach starts a hidden window registered with Window.Add, not NewWithOptions.
// Only Run returning proves the native creation pump has unwound.
func Attach(app *application.App, window *application.WebviewWindow, path string, log *slog.Logger, hooks PageHooks) *Keeper {
	k := &Keeper{window: window, path: path, log: log}
	place := sync.OnceFunc(func() { k.place(app) })
	k.page = pageWatch{
		ctx: app.Context(), invoke: application.InvokeAsync, failed: hooks.Failed, hooks: hooks, ping: k.ping,
		ready: func(page uint) {
			go func() {
				place()
				if app.Context().Err() == nil {
					application.InvokeAsync(func() { hooks.Placed(page) })
				}
			}()
		},
		reload: func(navigation string) {
			// Windows ForceReload is a no-op. Wails owns controller rebuilds;
			// a new navigation must not accept delayed GETs from the old one.
			window.SetURL("/?pkp-retry=" + navigation)
		},
	}
	start := sync.OnceFunc(func() {
		if app.Context().Err() == nil {
			window.Run()
			k.page.started()
			// Lay out the hidden WebView while its document loads. The ready
			// callback joins the same placement even if mount won the race.
			place()
		}
	})
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) { start() })
	app.OnShutdown(k.page.stop)
	changed := func(*application.WindowEvent) {
		if app.Context().Err() != nil {
			return
		}
		application.InvokeAsync(func() {
			if app.Context().Err() == nil {
				k.changed()
			}
		})
	}
	window.OnWindowEvent(events.Common.WindowDidMove, changed)
	window.OnWindowEvent(events.Common.WindowDidResize, changed)
	// A hook runs before the window goes; it only writes what changed()
	// already read, so it never touches a closing window.
	window.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) { k.flush() })
	app.OnShutdown(k.flush)
	return k
}

// place gives the window its frame — the saved one fitted to the screens
// attached now, or the first-launch default. The tray owns visibility.
func (k *Keeper) place(app *application.App) {
	var saved *Rect
	if k.path != "" {
		var err error
		if saved, err = Load(k.path); err != nil {
			k.log.Warn("window: saved frame unreadable, using the default", "path", k.path, "error", err)
			saved = nil
		}
	}
	screens := k.awaitScreens(app)
	if app.Context().Err() != nil {
		return
	}
	application.InvokeSync(func() {
		if app.Context().Err() != nil {
			return
		}
		if frame, floor, ok := Place(saved, screens); ok {
			// Size before position (Cocoa keeps the bottom edge) and before
			// the floor (SetSize reapplies existing minimum constraints).
			k.window.SetSize(frame.Width, frame.Height)
			k.window.SetMinSize(floor.Width, floor.Height)
			k.window.SetPosition(frame.X, frame.Y)
		} else {
			k.log.Warn("window: no screens known, showing the window unplaced")
		}
		k.mu.Lock()
		if saved != nil {
			k.last = *saved
		}
		k.placed = true
		k.mu.Unlock()
	})
}

// awaitScreens waits for the screen cache, never for a window by polling its handle.
func (k *Keeper) awaitScreens(app *application.App) []Screen {
	deadline := time.Now().Add(readyWait)
	for {
		all := app.Screen.GetAll()
		if len(all) > 0 || time.Now().After(deadline) || app.Context().Err() != nil {
			screens := make([]Screen, 0, len(all))
			for _, s := range all {
				wa := s.WorkArea
				screens = append(screens, Screen{
					WorkArea: Rect{X: wa.X, Y: wa.Y, Width: wa.Width, Height: wa.Height},
					Primary:  s.IsPrimary,
				})
			}
			return screens
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// changed records the window's frame after a move or resize, unless it is
// minimised, zoomed or full screen — those are not frames to come back to —
// and schedules a write.
func (k *Keeper) changed() {
	k.mu.Lock()
	placed := k.placed
	k.mu.Unlock()
	if !placed || k.window.IsMinimised() || k.window.IsMaximised() || k.window.IsFullscreen() {
		return
	}
	b := k.window.Bounds()
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	next := Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
	if next == k.last {
		return
	}
	k.last = next
	k.dirty = true
	if k.timer == nil {
		k.timer = time.AfterFunc(saveDelay, k.flush)
	} else {
		k.timer.Reset(saveDelay)
	}
}

// flush writes the last recorded frame if it has not been written yet.
func (k *Keeper) flush() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.dirty || k.path == "" {
		return
	}
	if err := Save(k.path, k.last); err != nil {
		k.log.Warn("window: could not save the frame", "path", k.path, "error", err)
		return
	}
	k.dirty = false
}

package winframe

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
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
	// The page is local. Account and network calls, including App Lock, need
	// not finish before Vue mounts the splash or the lock screen.
	pageWait = 15 * time.Second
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
func Attach(app *application.App, window *application.WebviewWindow, path string, log *slog.Logger, ready func(uint), failed func()) *Keeper {
	k := &Keeper{window: window, path: path, log: log}
	place := sync.OnceFunc(func() { k.place(app) })
	k.page = pageWatch{
		ctx: app.Context(), invoke: application.InvokeAsync, failed: failed,
		ready: func(page uint) {
			go func() {
				place()
				if app.Context().Err() == nil {
					application.InvokeAsync(func() { ready(page) })
				}
			}()
		},
		reload: func() {
			log.Warn("window: main page not ready, reloading once")
			// ForceReload is a no-op on Windows. A fresh navigation also
			// works if JavaScript on the first page never ran.
			window.SetURL("/")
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

// PageLoading issues the identity embedded in this document, even on renderer recovery.
func (k *Keeper) PageLoading() uint { return k.page.loading() }

// Mounted comes over the same native bridge as Wails' untagged runtime:ready,
// but only after Vue mounts. Never combine signals from two documents.
func (k *Keeper) Mounted(message string) {
	if raw, ok := strings.CutPrefix(message, "pkp:mounted:"); ok {
		if id, err := strconv.ParseUint(raw, 10, strconv.IntSize); err == nil {
			k.page.mounted(uint(id))
		}
	}
}

type pageWatch struct {
	ctx            context.Context
	invoke         func(func())
	ready          func(uint)
	reload, failed func()
	mu             sync.Mutex
	generation     uint
	native, loaded bool
	retried        bool
	timer          *time.Timer
}

func (p *pageWatch) loading() uint {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation++
	p.loaded = false
	// A retry's own navigation must not replenish its budget.
	if p.native && p.timer == nil && p.ctx.Err() == nil {
		p.arm()
	}
	return p.generation
}

func (p *pageWatch) started() {
	p.mu.Lock()
	p.native = true
	p.advance()
}

func (p *pageWatch) mounted(id uint) {
	p.mu.Lock()
	if id == 0 || id != p.generation || p.loaded {
		p.mu.Unlock()
		return
	}
	p.loaded = true
	p.advance()
}

// Called with mu held. Run and the first document can finish in either order.
func (p *pageWatch) advance() {
	if !p.native || p.ctx.Err() != nil {
		p.mu.Unlock()
		return
	}
	if !p.loaded {
		p.arm()
		p.mu.Unlock()
		return
	}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	p.retried = false
	id := p.generation
	p.mu.Unlock()
	p.ready(id)
}

func (p *pageWatch) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

// Caller holds mu. Check the exact deadline on the UI thread, not only
// when the timer fires: a newer page may have already finished loading.
func (p *pageWatch) arm() {
	var timer *time.Timer
	timer = time.AfterFunc(pageWait, func() {
		if p.ctx.Err() != nil {
			return
		}
		p.invoke(func() {
			p.mu.Lock()
			if p.ctx.Err() != nil || p.timer != timer {
				p.mu.Unlock()
				return
			}
			// Invalidate the old document before SetURL, not when the next GET arrives.
			p.generation++
			if p.retried {
				p.native = false
				p.timer = nil
				p.mu.Unlock()
				p.failed()
				return
			}
			p.retried = true
			p.arm()
			p.mu.Unlock()
			p.reload()
		})
	})
	p.timer = timer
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

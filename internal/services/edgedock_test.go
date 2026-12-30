package services

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/drive"
)

type dockWindowRecorder struct {
	queue       chan func()
	calls       []string
	size        [2]int
	unavailable bool
	protected   bool
}

func (w *dockWindowRecorder) invokeSync(fn func()) {
	if w.queue == nil {
		fn()
		return
	}
	done := make(chan struct{})
	w.queue <- func() { defer close(done); fn() }
	<-done
}

func (w *dockWindowRecorder) screenMetrics() (int, int) {
	w.calls = append(w.calls, "metrics")
	return 1920, 1080
}

func (w *dockWindowRecorder) place(width, height int, _ string, _ float64) bool {
	w.calls = append(w.calls, "place")
	w.size = [2]int{width, height}
	return !w.unavailable
}

func (w *dockWindowRecorder) show(locked bool) {
	w.protected = locked
	w.calls = append(w.calls, "show")
}
func (w *dockWindowRecorder) hide() { w.calls = append(w.calls, "hide") }

func (w *dockWindowRecorder) expect(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(w.calls, want) {
		t.Fatalf("native calls = %v, want %v", w.calls, want)
	}
	w.calls = nil
}

func TestEdgeDockCreatesOnlyOnDemand(t *testing.T) {
	d := &DriveService{}
	menu := &MenuBarService{}
	e := NewEdgeDockService(d, nil, menu, &AppLockService{locked: true}, "")
	w := &dockWindowRecorder{}
	var pending []func()
	e.dispatch = func(fn func()) { pending = append(pending, fn) }
	flush := func() {
		for _, fn := range pending {
			fn()
		}
		pending = nil
	}
	starts := 0
	e.createWindow = func() edgeDockWindow {
		starts++
		e.syncVisibility()
		e.windowReady() // WebView2 pumps messages inside Run.
		e.Resize(220, 310)
		w.expect(t)
		return w
	}
	e.syncVisibility() // signed out
	e.SetEnabled(false)
	d.current = &accountSession{key: "one"}
	e.syncVisibility()
	flush()
	e.SetEnabled(true)
	d.current = nil // sign-out overtakes the creation callback
	flush()
	d.current = &accountSession{key: "two"}
	e.syncVisibility()
	e.SetEnabled(false)
	flush()
	if starts != 0 {
		t.Fatal("created a dock without a visible account")
	}
	e.SetEnabled(true)
	e.syncVisibility()
	flush()
	w.expect(t, "place", "show")
	if !w.protected || w.size != [2]int{220, 310} {
		t.Fatalf("first show lost privacy or placement: %+v", w)
	}
	e.PageLoading()
	e.SetEnabled(false)
	e.windowReady()
	e.SetEnabled(true)
	flush()
	w.expect(t, "hide", "place", "show")
	if starts != 1 {
		t.Fatalf("created %d dock windows across reload and re-enable", starts)
	}
}

func TestEdgeDockQuitBeforeCreation(t *testing.T) {
	d := &DriveService{current: &accountSession{key: "one"}}
	menu := &MenuBarService{}
	e := NewEdgeDockService(d, nil, menu, nil, "")
	var pending func()
	e.createWindow = func() edgeDockWindow {
		t.Fatal("created dock during shutdown")
		return nil
	}
	e.dispatch = func(fn func()) { pending = fn }
	e.syncVisibility()
	if pending == nil {
		t.Fatal("enabled dock did not schedule creation")
	}
	menu.quitting.Store(true)
	pending()
}

func TestEdgeDockWaitsForRuntime(t *testing.T) {
	d := &DriveService{current: &accountSession{key: "one"}, configErr: errConfigDir}
	e := NewEdgeDockService(d, nil, nil, nil, "")
	w := &dockWindowRecorder{}
	e.win = w
	e.syncVisibility()
	e.Resize(200, 300)
	e.BeginDrag()
	e.EndDrag(0, 0)
	w.expect(t)

	e.windowReady()
	w.expect(t, "place", "show")
	if w.size != [2]int{200, 300} {
		t.Errorf("first show lost early resize: %v", w.size)
	}
	e.PageLoading()
	e.syncVisibility()
	e.onWindowThread(e.hideWindow)
	w.expect(t)
	e.windowReady()    // page reload
	e.syncVisibility() // DPI change
	w.expect(t, "place", "place")
	e.onWindowThread(e.hideWindow)
	e.onWindowThread(e.hideWindow)
	w.expect(t, "hide")
	e.syncVisibility()
	w.expect(t, "place", "show")
	d.current = nil
	e.syncVisibility()
	e.syncVisibility()
	w.expect(t, "hide")
}

func TestEdgeDockHiddenStartup(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		d := &DriveService{}
		e := NewEdgeDockService(d, nil, nil, &AppLockService{locked: true}, "")
		w := &dockWindowRecorder{}
		e.win = w
		if disabled {
			d.current = &accountSession{key: "one"}
			e.SetEnabled(false)
		}
		e.syncVisibility()
		e.windowReady()
		e.Resize(180, 300)
		e.onWindowThread(e.hideWindow)
		w.expect(t)

		w.unavailable = true
		if disabled {
			e.SetEnabled(true)
		} else {
			d.current = &accountSession{key: "one"}
			e.syncVisibility()
		}
		w.expect(t, "place")
		w.unavailable = false
		e.syncVisibility()
		e.SetEnabled(false)
		e.SetEnabled(false)
		w.expect(t, "place", "show", "hide")
	}
}

func TestEdgeDockRefreshStopsOnCloseLockAndDisable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &DriveService{current: &accountSession{key: "one"}, configErr: errConfigDir}
		lock := &AppLockService{}
		e := NewEdgeDockService(d, nil, nil, lock, "")
		e.win = &dockWindowRecorder{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		reads := 0
		go runStatusLoop(ctx, e.dirty, edgeDockSettle, edgeDockRefreshEvery, e.publishStatus, func() { reads++ })
		check := func(want int) {
			t.Helper()
			time.Sleep(edgeDockRefreshEvery + edgeDockSettle)
			synctest.Wait()
			if reads != want {
				t.Fatalf("got %d refreshes, want %d", reads, want)
			}
		}
		e.windowReady()
		check(1)
		e.onWindowThread(e.hideWindow)
		check(1)
		e.syncVisibility()
		check(2)
		lock.locked = true
		e.mark()
		check(2)
		lock.locked = false
		e.mark()
		check(3)
		e.PageLoading()
		e.SetEnabled(false) // Native hide is suspended until the document is ready.
		check(3)
		e.windowReady()
		check(3)
		e.SetEnabled(true)
		check(4)
	})
}

func TestEdgeDockQueuedVisibilityUsesLatestState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &DriveService{current: &accountSession{key: "one"}}
		menu := &MenuBarService{}
		e := NewEdgeDockService(d, nil, menu, &AppLockService{locked: true}, "")
		w := &dockWindowRecorder{queue: make(chan func())}
		e.win = w

		// The initial show is queued, but a disable reaches the UI thread first.
		go e.windowReady()
		initial := <-w.queue
		go e.SetEnabled(false)
		(<-w.queue)()
		initial()
		synctest.Wait()
		w.expect(t)

		go e.SetEnabled(true)
		(<-w.queue)()
		synctest.Wait()
		w.expect(t, "place", "show")

		// A resize queued before sign-out must not touch the hidden window.
		go e.Resize(276, 348)
		resize := <-w.queue
		d.mu.Lock()
		d.current = nil
		d.mu.Unlock()
		go e.syncVisibility()
		(<-w.queue)()
		resize()
		synctest.Wait()
		w.expect(t, "hide")

		d.mu.Lock()
		d.current = &accountSession{key: "two"}
		d.mu.Unlock()
		go e.syncVisibility()
		pending := <-w.queue
		menu.quitting.Store(true)
		pending()
		synctest.Wait()
		w.expect(t)
	})
}

func TestEdgeDockPrefPersistence(t *testing.T) {
	dir := t.TempDir()
	svc := NewEdgeDockService(nil, nil, nil, nil, dir)

	initial := svc.State()
	if !initial.Enabled || initial.Collapsed || initial.Side != edgeDockSideRight || initial.YRatio != 0.5 || initial.LockedPosition {
		t.Fatalf("unexpected default state: %+v", initial)
	}

	collapsed := svc.SetCollapsed(true)
	if !collapsed.Collapsed || !collapsed.Enabled {
		t.Fatalf("SetCollapsed(true) did not stick: %+v", collapsed)
	}

	moved := svc.SetSide("left")
	if moved.Side != edgeDockSideLeft {
		t.Fatalf("SetSide(left) did not stick: %+v", moved)
	}
	movedY := svc.SetYRatio(0.25)
	if movedY.YRatio != 0.25 {
		t.Fatalf("SetYRatio(0.25) did not stick: %+v", movedY)
	}
	lockedPos := svc.SetLockedPosition(true)
	if !lockedPos.LockedPosition {
		t.Fatalf("SetLockedPosition(true) did not stick: %+v", lockedPos)
	}

	disabled := svc.SetEnabled(false)
	if disabled.Enabled {
		t.Fatalf("SetEnabled(false) did not stick: %+v", disabled)
	}

	// Reload from disk.
	reloaded := NewEdgeDockService(nil, nil, nil, nil, dir).State()
	if reloaded.Enabled || !reloaded.Collapsed || reloaded.Side != edgeDockSideLeft || reloaded.YRatio != 0.25 || !reloaded.LockedPosition {
		t.Fatalf("reloaded pref mismatch: %+v", reloaded)
	}

	// Re-enabling automatically expands from collapsed state.
	reEnabled := svc.SetEnabled(true)
	if !reEnabled.Enabled || reEnabled.Collapsed {
		t.Fatalf("SetEnabled(true) should enable and expand: %+v", reEnabled)
	}

	if _, err := os.Stat(filepath.Join(dir, edgeDockFileName)); err != nil {
		t.Fatalf("expected %s to exist: %v", edgeDockFileName, err)
	}
}

func TestEdgeDockStateRedactionWhenLocked(t *testing.T) {
	dir := t.TempDir()
	lock := &AppLockService{}
	svc := NewEdgeDockService(nil, nil, nil, lock, dir)
	svc.SetAIUsage(3200, 8000)

	svc.mu.Lock()
	svc.quota = &QuotaInfo{Limit: 1000, Usage: 500}
	svc.cloud = edgeCloudProgress([]TaskSummary{{ID: "t1", Name: "secret.mkv", Phase: drive.PhaseRunning, Progress: 42}})
	svc.pendingArrivals = 3
	svc.mu.Unlock()

	unlocked := svc.State()
	if unlocked.Locked {
		t.Fatalf("expected unlocked state")
	}
	if unlocked.AIUsed != 3200 || unlocked.AILimit != 8000 {
		t.Fatalf("unexpected AI usage: %d/%d", unlocked.AIUsed, unlocked.AILimit)
	}
	if unlocked.Quota == nil || unlocked.Transfers != (EdgeTransfers{ActiveCount: 1, Percent: 42}) || unlocked.PendingArrivals != 3 {
		t.Fatalf("expected populated telemetry when unlocked: %+v", unlocked)
	}

	svc.SetSide("left")
	svc.SetYRatio(0.2)
	svc.SetLockedPosition(true)
	lock.mu.Lock()
	lock.locked = true
	lock.mu.Unlock()

	locked := svc.State()
	if !locked.Locked {
		t.Fatalf("expected Locked=true")
	}
	if locked.Account != "" || locked.PlayName != "" || locked.Playing ||
		locked.Quota != nil || locked.Transfers != (EdgeTransfers{}) || locked.PendingArrivals != 0 ||
		locked.AIUsed != 0 || locked.AILimit != 0 {
		t.Fatalf("locked state leaked private telemetry: %+v", locked)
	}
	if !locked.Enabled || locked.Collapsed || locked.Side != edgeDockSideLeft || locked.YRatio != 0.2 || !locked.LockedPosition {
		t.Fatalf("locked state should preserve visibility and dock placement flags: %+v", locked)
	}
}

func TestClampEdgeDockSize(t *testing.T) {
	cases := []struct {
		inW, inH     int
		wantW, wantH int
	}{
		{0, 0, edgeDockMinWidth, edgeDockMinHeight},
		{18, 76, 18, 76},
		{56, 316, 56, 316},
		{276, 316, 276, 316},
		{999, 999, edgeDockMaxWidth, edgeDockMaxHeight},
	}
	for _, tc := range cases {
		w, h := clampEdgeDockSize(tc.inW, tc.inH)
		if w != tc.wantW || h != tc.wantH {
			t.Errorf("clampEdgeDockSize(%d,%d) = (%d,%d), want (%d,%d)", tc.inW, tc.inH, w, h, tc.wantW, tc.wantH)
		}
	}
}

func TestEdgeDockBounds(t *testing.T) {
	screen := &application.Screen{
		Bounds:   application.Rect{X: -1920, Y: -200, Width: 1920, Height: 1080},
		WorkArea: application.Rect{X: -1920, Y: -176, Width: 1820, Height: 1016},
	}
	for _, tc := range []struct {
		width, height int
		side          string
		yRatio        float64
		want          application.Rect
	}{
		{56, 316, "right", 0.5, application.Rect{X: -56, Y: 174, Width: 56, Height: 316}},
		{276, 316, "right", 0.5, application.Rect{X: -276, Y: 174, Width: 276, Height: 316}},
		{18, 76, "right", 0.5, application.Rect{X: -18, Y: 294, Width: 18, Height: 76}},
		{56, 316, "left", 0.0, application.Rect{X: -1920, Y: -176, Width: 56, Height: 316}},
		{56, 316, "left", 1.0, application.Rect{X: -1920, Y: 524, Width: 56, Height: 316}},
		{56, 316, "left", -2.0, application.Rect{X: -1920, Y: -176, Width: 56, Height: 316}},
		{56, 316, "left", 3.0, application.Rect{X: -1920, Y: 524, Width: 56, Height: 316}},
	} {
		if got := edgeDockBounds(screen, tc.width, tc.height, tc.side, tc.yRatio); got != tc.want {
			t.Errorf("bounds for %dx%d (%s, %.2f) = %+v, want %+v", tc.width, tc.height, tc.side, tc.yRatio, got, tc.want)
		}
	}
}

func TestComputeEdgeDockDragPosition(t *testing.T) {
	// Vertical drag moves proportionally within work area and clamps to [0, 1].
	side, y := computeEdgeDockDragPosition("right", "right", 0.5, 0, -350, 56, 316, 1440, 1016)
	if side != "right" || y != 0.0 {
		t.Fatalf("expected top clamp right@0.0, got %s@%.4f", side, y)
	}
	side, y = computeEdgeDockDragPosition("right", "right", 0.5, 0, 500, 56, 316, 1440, 1016)
	if side != "right" || y != 1.0 {
		t.Fatalf("expected bottom clamp right@1.0, got %s@%.4f", side, y)
	}

	// Small horizontal wiggle near the right edge stays on the right edge.
	side, _ = computeEdgeDockDragPosition("right", "right", 0.5, -200, 0, 56, 316, 1440, 1016)
	if side != "right" {
		t.Fatalf("small wiggle should stay right, got %s", side)
	}

	// Dragging well past screen midpoint switches right -> left, and hysteresis holds near midpoint.
	side, _ = computeEdgeDockDragPosition("right", "right", 0.5, -800, 0, 56, 316, 1440, 1016)
	if side != "left" {
		t.Fatalf("expected switch to left across midpoint, got %s", side)
	}
	side, _ = computeEdgeDockDragPosition("left", "left", 0.5, 680, 0, 56, 316, 1440, 1016)
	if side != "left" {
		t.Fatalf("expected hysteresis to keep left near midpoint, got %s", side)
	}
	side, _ = computeEdgeDockDragPosition("left", "left", 0.5, 800, 0, 56, 316, 1440, 1016)
	if side != "right" {
		t.Fatalf("expected switch to right across midpoint, got %s", side)
	}

	// Locked position ignores BeginDrag/DragTo/EndDrag.
	svc := NewEdgeDockService(nil, nil, nil, nil, t.TempDir())
	svc.SetLockedPosition(true)
	svc.BeginDrag()
	after := svc.DragTo(-900, -200)
	if after.Side != "right" || after.YRatio != 0.5 {
		t.Fatalf("locked drag mutated position: %+v", after)
	}
	afterEnd := svc.EndDrag(-900, -200)
	if afterEnd.Side != "right" || afterEnd.YRatio != 0.5 {
		t.Fatalf("locked end drag mutated position: %+v", afterEnd)
	}
}

func TestEdgeDockStateFiltersSyncPairsByAccount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = authAndTokenRoutes(w, r)
	}))
	defer srv.Close()

	cfgDir := t.TempDir()
	ownKey := drive.DeviceIDFor("user@example.com")
	syncDir := filepath.Join(cfgDir, "folder-sync")
	if err := os.MkdirAll(syncDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"version": 1,
		"pairs": []map[string]any{
			{
				"pair": map[string]any{
					"id":      "own-pair",
					"account": ownKey,
					"name":    "Active Sync",
					"state":   "syncing",
				},
				"version": "1",
			},
			{
				"pair": map[string]any{
					"id":      "foreign-pair",
					"account": "other-account",
					"name":    "Foreign Sync",
					"state":   "syncing",
				},
				"version": "1",
			},
		},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(syncDir, "pairs.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	driveSvc := NewDriveService(DriveOptions{
		ConfigDir:   cfgDir,
		APIBaseURL:  srv.URL,
		AuthBaseURL: srv.URL,
		NoIndexSync: true,
		Logger:      quiet(),
	}, nil)
	if err := driveSvc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = driveSvc.ServiceShutdown() })
	seedSession(t, driveSvc, "user@example.com")

	if overview, err := driveSvc.SyncOverview(); err != nil || len(overview.Pairs) != 2 {
		t.Fatalf("expected 2 seeded sync pairs, got %d (%v)", len(overview.Pairs), err)
	}

	svc := NewEdgeDockService(driveSvc, nil, nil, nil, t.TempDir())
	got := svc.State()
	if len(got.SyncPairs) != 1 {
		t.Fatalf("expected only active account sync pair (count 1), got %+v", got.SyncPairs)
	}
}

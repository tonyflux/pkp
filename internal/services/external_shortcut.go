package services

import "context"

// ExternalPlayback lets a replacement coordinator adopt the native session
// without starting mpv again. The playlist can be fetched from the live folder.
type ExternalPlayback struct {
	WindowID uint   `json:"windowId"`
	PlayID   int64  `json:"playId"`
	Account  string `json:"account"`
	Entry    Entry  `json:"entry"`
}

// The main coordinator processes one shortcut at a time. Keep the attempt
// through Ack: a window close is a decision, not a reason to replay the open.
// All mutable fields are protected by the queue mutex.
type shortcutDelivery struct {
	queue              *ExternalOpenService
	page, id           uint
	lockGen            int
	busy, done, closed bool
	target             ShortcutTarget
	window             uint
	playID             int64
}

func (a *shortcutDelivery) unlocked() bool {
	return a.queue.unlockedAt(a.lockGen)
}

// Recheck after network or UI-thread waits, immediately before the native
// side effect. Suspension alone does not invalidate a delivery already begun.
func (a *shortcutDelivery) current() bool {
	if a == nil {
		return true
	}
	s := a.queue
	s.mu.Lock()
	defer s.mu.Unlock()
	return a.currentLocked()
}

func (a *shortcutDelivery) currentLocked() bool {
	s := a.queue
	return s.shortcut == a && s.page == a.page && !a.closed && !s.menu.quitting.Load() && a.unlocked()
}

func (a *shortcutDelivery) bindPlayer(window uint) bool {
	if a == nil {
		return true
	}
	s := a.queue
	s.mu.Lock()
	defer s.mu.Unlock()
	if !a.currentLocked() {
		return false
	}
	a.window = window
	return true
}

func (a *shortcutDelivery) finishLocked() {
	a.busy = false
	if a.queue.page != a.page && a.queue.ready {
		a.queue.wakeLocked()
	}
}

// ResolveOpen resolves only the queued path (or the live sending folder).
// A nil target means that ownership changed, not a failed shortcut.
func (s *ExternalOpenService) ResolveOpen(ctx context.Context, page, id uint, approval string) (*ShortcutTarget, error) {
	s.mu.Lock()
	if s.menu == nil || id > s.offered || !s.consumerLocked(ctx, page) || !s.unlockedAt(s.offerLock) {
		s.mu.Unlock()
		return nil, nil
	}
	var item ExternalOpen
	for _, pending := range s.pending {
		if pending.ID == id {
			item = pending
			break
		}
	}
	a := s.shortcut
	if item.Kind != "shortcut" || a != nil && (a.id != id || a.busy || a.done) {
		s.mu.Unlock()
		return nil, nil
	}
	if a == nil || a.page != page || !a.unlocked() {
		if approval != "" {
			s.mu.Unlock()
			return nil, nil
		}
		a = &shortcutDelivery{queue: s, page: page, id: id, lockGen: s.offerLock}
		if s.shortcut != nil {
			a.window = s.shortcut.window
		}
		s.shortcut = a
	}
	a.busy = true
	d := s.menu.drive
	s.mu.Unlock()
	var target ShortcutTarget
	var err error
	if item.WindowID != 0 {
		target, err = d.ShortcutChild(ctx, item.WindowID, item.ParentID, item.Value)
	} else {
		target, err = d.resolveShortcut(ctx, item.Value, approval, a)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a.finishLocked()
	if a.page != s.page || a.closed || !a.unlocked() {
		return nil, nil
	}
	a.target = target
	return &target, err
}

func (s *ExternalOpenService) beginOpen(ctx context.Context, page, id uint, playable bool) *shortcutDelivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.shortcut
	if a == nil || a.busy || a.done || a.id != id || a.page != page || !a.currentLocked() ||
		!s.menu.mainCaller(ctx) || a.target.Entry.ID == "" || a.target.Entry.Playable != playable {
		return nil
	}
	a.busy = true
	return a
}

// OpenViewer keeps the request reserved until the detached page has mounted.
func (s *ExternalOpenService) OpenViewer(ctx context.Context, page, id uint, source string) (bool, error) {
	a := s.beginOpen(ctx, page, id, false)
	if a == nil {
		return false, nil
	}
	state := ViewerWindowState{Entry: a.target.Entry, Source: source, Sort: "name", Asc: true}
	err := s.menu.drive.openViewerWindow(ctx, a.target.Account, state, a)
	return a.finishViewer(err)
}

func (a *shortcutDelivery) finishViewer(err error) (bool, error) {
	s := a.queue
	s.mu.Lock()
	defer s.mu.Unlock()
	a.finishLocked()
	a.done = err == nil || a.closed
	if a.page != s.page || !a.unlocked() || a.closed {
		return false, nil
	}
	return err == nil, err
}

func (a *shortcutDelivery) viewerClosed() {
	if a == nil {
		return
	}
	s := a.queue
	s.mu.Lock()
	a.closed, a.done = true, true
	s.mu.Unlock()
}

// OpenPlayer reserves the actual window before progress lookup. Only PLAY,
// not the creation of an empty player, counts as a completed delivery.
func (s *ExternalOpenService) OpenPlayer(ctx context.Context, page, id uint, audio bool) (uint, error) {
	a := s.beginOpen(ctx, page, id, true)
	if a == nil {
		return 0, nil
	}
	window, err := s.menu.player.openWindow(audio, a)
	s.mu.Lock()
	defer s.mu.Unlock()
	a.finishLocked()
	if err == nil && window == 0 && a.unlocked() {
		a.done, a.closed = true, true
	}
	if a.page != s.page || !a.unlocked() || a.closed {
		return 0, nil
	}
	return window, err
}

// PlayOpen uses the target resolved by the native coordinator, not fields
// supplied by an old document. A late accepted load remains a receipt even
// if the RPC reply is never delivered.
func (s *ExternalOpenService) PlayOpen(ctx context.Context, page, id uint, position, speed float64, fallback bool) (int64, error) {
	a := s.beginOpen(ctx, page, id, true)
	if a == nil {
		return 0, nil
	}
	entry := a.target.Entry
	p := s.menu.player
	shortcut := shortcutPlay{parent: entry.ParentID, category: entry.Category, delivery: a}
	var err error
	if a.window != 0 && p.hasPopout(a.window) {
		_, err = s.menu.drive.play(a.target.Account, entry.ID, max(position, 0), &speed, fallback, &shortcut)
		if shortcut.playID != 0 {
			p.setPopoutKind(a.window, entry.Category == "audio")
		}
	}
	s.mu.Lock()
	a.finishLocked()
	a.playID = shortcut.playID
	a.done = a.closed || a.playID != 0
	closed := a.closed
	stale := s.page != page || !a.unlocked()
	s.mu.Unlock()
	if closed && shortcut.playID != 0 {
		p.stopPlayback(shortcut.playID)
	}
	if stale || closed {
		return 0, nil
	}
	return shortcut.playID, err
}

// CancelPlayer rolls back a provisional player only while the same document
// owns it. A held call released by App Lock must not close the next session.
func (s *ExternalOpenService) CancelPlayer(ctx context.Context, page, id, window uint, stop bool) error {
	s.mu.Lock()
	a := s.shortcut
	if a == nil || a.id != id || a.page != page || a.window != window || s.page != page || a.busy || !s.menu.mainCaller(ctx) || !a.unlocked() {
		s.mu.Unlock()
		return nil
	}
	p, playID := s.menu.player, a.playID
	if playID != 0 && !stop {
		s.mu.Unlock()
		return nil
	}
	a.busy = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		a.finishLocked()
		s.mu.Unlock()
	}()
	if stop && playID != 0 {
		return p.stopPlayback(playID)
	}
	return p.closeWindow(window)
}

// A native close can beat both the PLAY reply and the next coordinator's
// event subscription. Never stop a later track in the shared player.
func (s *ExternalOpenService) playerClosed(window uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.shortcut; a != nil && a.window == window {
		a.closed, a.done = true, true
		if a.playID != 0 {
			go s.menu.player.stopPlayback(a.playID)
		}
	}
}

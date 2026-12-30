package winframe

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pageWait = 15 * time.Second
	// Two attempts plus initial placement must fit the viewer handoff deadline.
	pageLimit = 20 * time.Second
)

// PageHooks connects the coordinator to the host. Only Placed and Failed run
// on the UI thread; the other callbacks must not call the window synchronously.
// Loading also reserves a new generation before navigation invalidates the old JS.
type PageHooks struct {
	Loading   func(uint)
	Placed    func(uint)
	Hidden    func() bool
	Locked    func() bool
	Usable    func(uint, string)
	Suspended func(uint)
	Failed    func(string)
}

// One navigation can have many documents (including WebView2 recovery). Their
// IDs change but they share the same absolute budget and automatic retry.
type pageWatch struct {
	ctx    context.Context
	invoke func(func())
	ready  func(uint) // coordinator mounted; place once and ask for the workspace
	reload func(string)
	failed func(string)
	hooks  PageHooks

	mu                                sync.Mutex
	native, mounted, retried, stopped bool
	surface                           string // empty until a lock screen, hidden coordinator or workspace is usable
	navigation                        string
	generation                        uint
	timer                             *time.Timer
	serial                            uint
	deadline, limit                   time.Time
	first                             string
	trace                             pageTrace
	health                            webViewCheck
	ping                              func(uint, uint64)
}

// PageLoading rejects requests delayed across a retry, including the original
// untagged navigation. The caller must not serve a stale document as page zero.
func (k *Keeper) PageLoading(navigation string) uint {
	p := &k.page
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped || p.ctx.Err() != nil || navigation != p.navigation {
		return 0
	}
	if p.surface != "" {
		p.first, p.retried = "", false
	}
	p.invalidate()
	p.trace = pageTrace{id: p.generation, start: time.Now()}
	if p.native && p.timer == nil {
		p.begin()
	}
	return p.generation
}

func (p *pageWatch) invalidate() {
	p.endCheck()
	p.generation++
	p.mounted, p.surface = false, ""
	if p.hooks.Loading != nil {
		p.hooks.Loading(p.generation)
	}
}

// DocumentServed records the native response separately from script execution.
func (k *Keeper) DocumentServed(id uint, status int, marked bool) {
	p := &k.page
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.current(id) || p.surface != "" {
		return
	}
	if status != 200 {
		p.fail(fmt.Sprintf("html HTTP %d", status), false)
	} else if !marked {
		p.fail("html missing page marker", true)
	} else {
		p.trace.mark("html")
	}
}

// StartupMessage accepts the native origin only. The HTTP fallback can
// diagnose a broken bridge but cannot establish that the bridge works.
func (k *Keeper) StartupMessage(message string) {
	if signal, ok := strings.CutPrefix(message, "pkp:startup:"); ok {
		k.signal(signal, true)
	}
}

// StartupProbe reports receipt of a particular native signal, not just a GET.
func (k *Keeper) StartupProbe(signal string) bool { return k.signal(signal, false) }

func (k *Keeper) signal(signal string, native bool) bool {
	if len(signal) > 96 {
		return false
	}
	raw, event, ok := strings.Cut(signal, ":")
	if !ok {
		return false
	}
	n, err := strconv.ParseUint(raw, 10, strconv.IntSize)
	if err != nil {
		return false
	}
	id := uint(n)
	p := &k.page
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.current(id) {
		return false
	}
	if strings.HasPrefix(event, "alive:") {
		if native && p.health.matches(event) {
			p.endCheck()
		}
		return false
	}
	if p.trace.failure != "" {
		return false
	}
	if phase, probe := strings.CutPrefix(event, "probe:"); probe {
		if native {
			return false
		}
		if phase == "shell" && p.mounted || phase != "" && p.surface == phase {
			return true
		}
		// A visible launch can finish its lock lookup before placement sends
		// the wake. The shell suffices here; only visible can release the queue.
		if phase == "dormant" && p.mounted && !p.hooks.Hidden() {
			return true
		}
		if p.surface == "" && (phase == "shell" || phase == "visible" || phase == "dormant" || phase == "locked") {
			p.trace.mark("sent")
			p.trace.awaiting = phase
		}
		return false
	}
	if p.surface == "visible" {
		return false
	}
	switch event {
	case "shell", "visible", "locked", "dormant":
		if !native {
			return false
		}
		// A final signal is also proof of the outer mount if messages were reordered.
		if !p.mounted {
			p.mounted = true
			if p.trace.awaiting == "shell" || p.trace.awaiting == "dormant" && !p.hooks.Hidden() {
				p.trace.awaiting = ""
			}
			p.trace.bridge = ""
			p.progress("shell")
			if p.native {
				p.ready(id)
			}
		}
		if event == "shell" || event == p.surface {
			return true
		}
		// Transitional receipts may arrive after the user switched state.
		// A confirmed workspace stays mounted underneath later lock screens.
		if event == "dormant" && !p.hooks.Hidden() {
			return false
		}
		if event != "visible" && (event == "locked") != p.hooks.Locked() {
			return false
		}
		if event == "locked" && p.surface == "dormant" {
			p.hooks.Suspended(id)
		}
		p.surface = event
		if p.native {
			p.complete()
		}
		return true
	case "bridge-wait", "bridge-missing":
		if !p.mounted {
			p.trace.bridge = event
		}
	case "js", "entry", "runtime", "component", "mount", "workspace":
		if event == "runtime" && !native {
			return false
		}
		if p.surface == "" {
			p.progress(event)
		}
	default:
		if stage, detail, ok := failureDetail(event); ok {
			if stage == "promise" || stage == "error" {
				if p.trace.warning == "" {
					p.trace.warning = detail
				}
			} else {
				p.fail(detail, stage == "mount" || strings.Contains(detail, "SyntaxError"))
			}
		}
	}
	return false
}

func (p *pageWatch) progress(event string) {
	if !p.trace.mark(event) || !p.native {
		return
	}
	now := time.Now()
	if !now.Before(p.deadline) {
		return
	}
	// The original timer checks this deadline when it fires. Neither late
	// progress nor a stream of duplicate GETs invalidates a posted expiry.
	next := now.Add(pageWait)
	if next.After(p.limit) {
		next = p.limit
	}
	if next.After(p.deadline) {
		p.deadline = next
	}
}

// Wake starts the first real workspace deadline after a hidden shortcut or
// unlock. A visible workspace is never put back under a startup timer.
func (k *Keeper) Wake(id uint) {
	p := &k.page
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == 0 { // App Lock state change, not a page event.
		id = p.trace.id
	}
	if !p.native || !p.current(id) || p.trace.failure != "" || p.surface != "dormant" && p.surface != "locked" || p.hooks.Locked() {
		return
	}
	if p.hooks.Hidden() && p.surface == "dormant" {
		return
	}
	p.surface, p.first, p.retried = "", "", false
	p.hooks.Suspended(id)
	p.trace = pageTrace{id: id, start: time.Now()}
	p.trace.mark("shell")
	p.begin()
}

// Never put a WebView-supplied message, URL, filename or stack in a report.
func failureDetail(event string) (string, string, bool) {
	fields := strings.Split(event, ":")
	if len(fields) != 4 {
		return "", "", false
	}
	switch fields[0] {
	case "entry", "script", "style", "import", "mount", "bridge", "promise", "error":
	default:
		return "", "", false
	}
	switch fields[1] {
	case "Error", "TypeError", "SyntaxError", "RangeError", "ReferenceError", "SecurityError", "ResourceError":
	default:
		return "", "", false
	}
	line, e1 := strconv.ParseUint(fields[2], 10, 32)
	col, e2 := strconv.ParseUint(fields[3], 10, 32)
	if e1 != nil || e2 != nil {
		return "", "", false
	}
	detail := fields[0] + " " + fields[1]
	if line != 0 {
		detail += fmt.Sprintf(" %d:%d", line, col)
	}
	return fields[0], detail, true
}

func (p *pageWatch) current(id uint) bool {
	return id != 0 && id == p.trace.id && !p.stopped && p.ctx.Err() == nil
}

func (p *pageWatch) started() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped || p.ctx.Err() != nil {
		return
	}
	p.native = true
	if p.mounted {
		p.ready(p.trace.id)
	}
	if p.surface != "" && p.trace.failure == "" {
		p.complete()
		return
	}
	p.begin()
}

func (p *pageWatch) begin() {
	now := time.Now()
	if p.trace.start.IsZero() {
		p.trace.start = now
	}
	p.limit = now.Add(pageLimit)
	p.deadline = now.Add(pageWait)
	p.serial++
	serial := p.serial
	p.timer = time.AfterFunc(pageWait, func() {
		if p.ctx.Err() == nil {
			p.invoke(func() { p.expired(serial, 0) })
		}
	})
	if p.trace.failure != "" {
		p.postFailure()
	}
}

func (p *pageWatch) complete() {
	p.clearTimer()
	p.hooks.Usable(p.trace.id, p.surface)
}

func (p *pageWatch) fail(detail string, permanent bool) {
	if p.trace.failure != "" {
		return
	}
	p.trace.failure, p.trace.permanent = detail, permanent
	if p.native {
		if p.timer == nil {
			p.begin()
		} else {
			p.postFailure()
		}
	}
}

// Errors belong to a document. Keep the independent absolute timer alive
// when a renderer replaces the document before this callback reaches the UI.
func (p *pageWatch) postFailure() {
	serial, id := p.serial, p.trace.id
	time.AfterFunc(0, func() {
		if p.ctx.Err() == nil {
			p.invoke(func() { p.expired(serial, id) })
		}
	})
}

func (p *pageWatch) clearTimer() {
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

func (p *pageWatch) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearTimer()
	p.health.cancel()
	p.stopped = true
}

func (p *pageWatch) expired(serial, failedID uint) {
	p.mu.Lock()
	if p.ctx.Err() != nil || p.timer == nil || p.serial != serial || failedID != 0 && !p.current(failedID) {
		p.mu.Unlock()
		return
	}
	if p.health.timer != nil {
		// Let Wails finish its own recovery first; a GET or confirmed heartbeat
		// will resume this same deadline, not grant another attempt.
		p.health.deferred = true
		p.mu.Unlock()
		return
	}
	if left := time.Until(p.deadline); p.trace.failure == "" && left > 0 {
		p.timer.Reset(left)
		p.mu.Unlock()
		return
	}
	p.clearTimer()
	summary := p.trace.summary()
	if !p.retried && !p.trace.permanent {
		p.first, p.retried = summary, true
		p.navigate()
		return
	}
	if p.first != "" {
		summary = p.first + "\n" + summary
	}
	p.stopped = true
	p.invalidate()
	p.mu.Unlock()
	p.failed(summary)
}

// Retry is a new user decision, not an automatic retry loop. Called on the UI thread.
func (k *Keeper) Retry() {
	p := &k.page
	p.mu.Lock()
	if !p.stopped || p.ctx.Err() != nil {
		p.mu.Unlock()
		return
	}
	p.stopped, p.retried, p.first = false, false, ""
	p.navigate()
}

// Invalidate the old page before SetURL, including the gap before the GET.
// SetURL may itself synchronously enter the asset handler, so unlock first.
func (p *pageWatch) navigate() {
	p.invalidate()
	navigation := strconv.FormatUint(uint64(p.generation), 10)
	p.navigation = navigation
	p.trace = pageTrace{}
	p.begin()
	p.mu.Unlock()
	p.reload(navigation)
}

var milestones = [...]string{"html", "js", "runtime", "entry", "component", "mount", "shell", "workspace", "sent"}

type pageTrace struct {
	id                                 uint
	start                              time.Time
	times                              [len(milestones)]time.Duration
	high                               int
	warning, failure, bridge, awaiting string
	permanent                          bool
}

func (t *pageTrace) mark(stage string) bool {
	for i, label := range milestones {
		if label == stage && t.times[i] == 0 {
			t.times[i] = max(time.Nanosecond, time.Since(t.start))
			if i+1 > t.high {
				t.high = i + 1
				return true
			}
		}
	}
	return false
}

func (t *pageTrace) summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "main #%d +%dms", t.id, time.Since(t.start).Milliseconds())
	for i, when := range t.times {
		if i%3 == 0 {
			b.WriteByte('\n')
		} else {
			b.WriteByte(' ')
		}
		b.WriteString(milestones[i] + "=")
		if when == 0 {
			b.WriteByte('-')
		} else {
			fmt.Fprintf(&b, "%d", when.Milliseconds())
		}
	}
	if t.warning != "" {
		b.WriteString("\n" + t.warning)
	}
	switch {
	case t.failure != "":
		b.WriteString("\n" + t.failure)
	case t.id == 0:
		b.WriteString("\nno document request")
	case t.bridge == "bridge-missing":
		b.WriteString("\nruntime bridge unavailable")
	case t.bridge == "bridge-wait":
		b.WriteString("\nruntime bridge threw")
	case t.awaiting != "":
		b.WriteString("\nbridge acknowledgement timeout: " + t.awaiting)
	case t.high >= 7:
		b.WriteString("\nwaiting for lock or workspace")
	default:
		b.WriteString("\nmount timeout")
	}
	return b.String()
}

package winframe

import (
	"fmt"
	"strconv"
	"time"
)

// Wails reports failures globally, with no originating window. A main-frame
// GET supersedes the probe; a responsive main must survive child failures.
// No polling outside a WebView2 incident, no competing controller rebuild.
type webViewCheck struct {
	timer      *time.Timer
	epoch      uint64
	exhausted  bool
	rebuilding bool
	deferred   bool
}

func (c *webViewCheck) cancel() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

func (p *pageWatch) endCheck() {
	p.health.cancel()
	if p.health.deferred && p.timer != nil {
		p.timer.Reset(time.Until(p.deadline))
		if p.trace.failure != "" {
			p.postFailure()
		}
	}
	p.health.deferred = false
}

func (c *webViewCheck) matches(event string) bool {
	return c.timer != nil && event == "alive:"+strconv.FormatUint(c.epoch, 10)
}

// CheckWebView is called from Wails' ProcessFailed callback. Never enter COM
// there. A browser rebuild can pump messages for 60s per attempt (beta.28);
// an explicit give-up notification starts the short confirmation immediately.
func (k *Keeper) CheckWebView(rebuilding, exhausted bool) {
	p := &k.page
	p.mu.Lock()
	defer p.mu.Unlock()
	c := &p.health
	if !p.native || p.stopped || p.ctx.Err() != nil || c.timer != nil && (!exhausted || c.exhausted) {
		return
	}
	c.cancel()
	c.epoch++
	c.exhausted, c.rebuilding = exhausted, rebuilding && !exhausted
	p.checkAfter(time.Second, 0)
}

func (p *pageWatch) checkAfter(delay time.Duration, attempt int) {
	epoch := p.health.epoch
	p.health.timer = time.AfterFunc(delay, func() {
		if p.ctx.Err() == nil {
			p.invoke(func() { p.checkMain(epoch, attempt) })
		}
	})
}

func (p *pageWatch) checkMain(epoch uint64, attempt int) {
	p.mu.Lock()
	if p.stopped || p.ctx.Err() != nil || p.health.timer == nil || p.health.epoch != epoch {
		p.mu.Unlock()
		return
	}
	if attempt == 2 {
		p.health.cancel()
		p.health.deferred = false
		p.trace.failure, p.trace.permanent = "WebView2 unavailable", true
		if p.timer == nil {
			p.begin()
		} else {
			p.postFailure()
		}
		p.mu.Unlock()
		return
	}
	id := p.trace.id
	// A quick read-only ping clears an incident in another window without
	// delaying this page's deadline. Never navigate during the embed pump.
	wait := 3 * time.Second
	if p.health.rebuilding && attempt == 0 {
		wait = 3*60*time.Second + pageWait
	} else if !p.health.exhausted {
		wait = 7 * time.Second
	}
	p.checkAfter(wait, attempt+1)
	p.mu.Unlock()
	p.ping(id, epoch)
}

func (k *Keeper) ping(page uint, epoch uint64) {
	// Only the current main document may answer, even if Wails queued the
	// script until a replacement runtime came up. Both values are host integers.
	k.window.ExecJS(fmt.Sprintf(`if (document.documentElement.dataset.pkpPage === "%d") window.chrome.webview.postMessage("pkp:startup:%d:alive:%d")`, page, page, epoch))
}

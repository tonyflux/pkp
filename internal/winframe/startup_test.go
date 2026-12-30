package winframe

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type boot struct {
	Keeper
	posted              chan func()
	tag                 string
	reloads, readyCount int
	diagnostic          string
	hidden, locked      bool
	usable              string
	pings               []string
}

func newBoot(t *testing.T) *boot {
	b := &boot{posted: make(chan func(), 16)}
	b.page = pageWatch{ctx: context.Background(), invoke: func(f func()) { b.posted <- f }, ready: func(uint) { b.readyCount++ }, reload: func(s string) { b.tag = s; b.reloads++ }, failed: func(s string) { b.diagnostic = s }}
	b.page.hooks = PageHooks{
		Hidden: func() bool { return b.hidden }, Locked: func() bool { return b.locked },
		Usable:  func(id uint, phase string) { b.usable = message(id, phase) },
		Loading: func(uint) { b.usable = "" }, Suspended: func(uint) { b.usable = "" },
	}
	b.page.ping = func(id uint, epoch uint64) { b.pings = append(b.pings, message(id, fmt.Sprintf("alive:%d", epoch))) }
	t.Cleanup(b.page.stop)
	return b
}
func (b *boot) step(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
	for len(b.posted) > 0 {
		(<-b.posted)()
	}
}
func message(id uint, what string) string { return fmt.Sprintf("%d:%s", id, what) }
func (b *boot) post(id uint, what string) { b.StartupMessage("pkp:startup:" + message(id, what)) }

func TestMainStartupBoundedProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBoot(t)
		id := b.PageLoading("")
		b.page.started()
		b.DocumentServed(id, 200, true)
		b.step(2 * time.Second)
		b.StartupProbe(message(id, "js"))
		b.step(12 * time.Second)
		b.post(id, "runtime")
		b.step(time.Second)
		if b.reloads != 0 {
			t.Fatal("real progress lost its grace period")
		}
		b.StartupProbe(message(id, "js")) // out of order
		b.step(4 * time.Second)
		b.StartupProbe(message(id, "component"))
		b.step(time.Second)
		if b.reloads != 1 || b.tag == "" {
			t.Fatal("no automatic retry at hard deadline")
		}
		if b.PageLoading("") != 0 {
			t.Fatal("delayed GET displaced the retry")
		}
		b.post(id, "visible")
		fresh := b.PageLoading(b.tag)
		b.StartupProbe(message(id, "mount:Error:1:90"))
		b.StartupProbe(message(fresh, "visible"))
		b.step(0)
		if b.readyCount != 0 || b.diagnostic != "" {
			t.Fatal("stale error or HTTP-only mount accepted")
		}
		b.post(fresh, "visible")
		b.post(fresh, "visible")
		if !b.StartupProbe(message(fresh, "probe:visible")) || b.StartupProbe(message(id, "probe:visible")) {
			t.Fatal("acknowledged the wrong page")
		}
		b.step(time.Minute)
		if b.readyCount != 1 || b.reloads != 1 || b.diagnostic != "" {
			t.Fatalf("duplicate mount changed recovery: %d %d %q", b.readyCount, b.reloads, b.diagnostic)
		}
	})
}

func TestMainStartupDoesNotRenewOnSpuriousSignals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBoot(t)
		b.page.started()
		id := b.PageLoading("")
		b.StartupProbe(message(id, "js"))
		b.step(14 * time.Second)
		b.StartupProbe(message(id, "js"))
		b.StartupProbe(message(id, "runtime"))
		b.StartupProbe(message(id, "promise:TypeError:2:33"))
		b.PageLoading("")
		b.step(time.Second)
		if b.reloads != 1 {
			t.Fatal("repeated requests extended the deadline")
		}
		b.step(pageWait)
		if !strings.Contains(b.diagnostic, "no document request") {
			t.Fatal(b.diagnostic)
		}
		b.step(time.Minute)
		if b.reloads != 1 {
			t.Fatal("automatic navigation loop")
		}
	})
}

func TestMainStartupErrorsAndManualRetry(t *testing.T) {
	for _, tc := range []struct {
		event, want string
		permanent   bool
	}{
		{"html", "html HTTP 503", false}, {"marker", "html missing page marker", true},
		{"entry:SyntaxError:2:13", "entry SyntaxError 2:13", true}, {"mount:TypeError:1:35", "mount TypeError 1:35", true},
		{"import:TypeError:1:48", "import TypeError 1:48", false}, {"style:ResourceError:0:0", "style ResourceError", false},
		{"script:ResourceError:0:0", "script ResourceError", false}, {"bridge:SecurityError:9:71", "bridge SecurityError 9:71", false},
	} {
		t.Run(tc.event, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBoot(t)
				id := b.PageLoading("")
				fail := func() {
					switch tc.event {
					case "html":
						b.DocumentServed(id, 503, false)
					case "marker":
						b.DocumentServed(id, 200, false)
					default:
						b.StartupProbe(message(id, tc.event))
					}
				}
				fail()
				b.step(time.Minute)
				if b.reloads != 0 || b.diagnostic != "" {
					t.Fatal("UI accessed during native creation")
				}
				b.page.started()
				b.step(0)
				if !tc.permanent {
					if b.reloads != 1 || b.diagnostic != "" {
						t.Fatal("transient load did not retry immediately")
					}
					id = b.PageLoading(b.tag)
					fail()
					b.step(0)
				} else if b.reloads != 0 {
					t.Fatal("retried deterministic error")
				}
				if !strings.Contains(b.diagnostic, tc.want) || b.PageLoading(b.tag) != 0 {
					t.Fatalf("not waiting for user decision: %s", b.diagnostic)
				}
				old := b.tag
				b.Retry()
				b.Retry()
				if b.tag == old || b.PageLoading(old) != 0 {
					t.Fatal("manual retry reused navigation")
				}
				id = b.PageLoading(b.tag)
				b.post(id, "visible")
				b.step(time.Minute)
				if b.readyCount != 1 || !b.StartupProbe(message(id, "probe:visible")) {
					t.Fatal("did not recover")
				}
			})
		})
	}
}

func TestMainStartupDiagnosticPrivacy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBoot(t)
		b.page.started()
		id := b.PageLoading("")
		b.DocumentServed(id, 200, true)
		b.step(30 * time.Millisecond)
		b.StartupProbe(message(id, "js"))
		b.post(id, "runtime")
		b.StartupProbe(message(id, "entry"))
		for _, event := range []string{"mount:private@example.com:1:4", "promise:Error:4:private", "import:Error:8:45:private", "bridge:Error:-1:0", "error:RangeError:12345678900:0", strings.Repeat("x", 101)} {
			b.StartupProbe(message(id, event))
		}
		b.StartupProbe(message(id, "promise:ReferenceError:1:75"))
		b.StartupProbe(message(id, "component"))
		b.StartupProbe(message(id, "mount"))
		b.StartupProbe(message(id, "probe:visible"))
		b.step(pageLimit)
		id = b.PageLoading(b.tag)
		b.StartupProbe(message(id, "bridge-missing"))
		b.step(pageLimit)
		for _, s := range []string{"main #1", "html=0 js=30 runtime=30", "entry=30 component=30 mount=30", "sent=30", "promise ReferenceError 1:75", "bridge acknowledgement timeout: visible", "runtime bridge unavailable"} {
			if !strings.Contains(b.diagnostic, s) {
				t.Errorf("missing %q: %s", s, b.diagnostic)
			}
		}
		if strings.Contains(b.diagnostic, "private") || b.readyCount != 0 {
			t.Fatal(b.diagnostic)
		}
	})
}

func TestMainStartupQueuedFailureSuperseded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBoot(t)
		b.page.started()
		id := b.PageLoading("")
		b.StartupProbe(message(id, "import:TypeError:0:0"))
		synctest.Wait()
		fresh := b.PageLoading("")
		b.step(0)
		b.StartupProbe(message(fresh, "promise:Error:1:2"))
		b.post(fresh, "visible")
		b.step(time.Minute)
		if b.reloads != 0 || b.readyCount != 1 || b.diagnostic != "" {
			t.Fatal("stale failure displaced renderer recovery")
		}
	})
}

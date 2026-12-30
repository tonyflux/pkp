package winframe

import (
	"context"
	"strconv"
	"testing"
	"testing/synctest"
	"time"
)

func TestWindowPageDeadline(t *testing.T) {
	for _, scenario := range []string{"native pump", "untagged", "entry failed", "recovery", "permanent failure", "stale callback", "shutdown"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var shown, reloads, failures int
				posted := make(chan func(), 2)
				var page uint
				var navigation string
				k := Keeper{page: pageWatch{
					ctx: ctx, invoke: func(fn func()) { posted <- fn },
					hooks: PageHooks{Usable: func(_ uint, phase string) {
						if phase != "visible" {
							t.Fatalf("accepted non-visible page: %s", phase)
						}
					}},
					ready: func(id uint) {
						if id != page {
							t.Fatalf("page %d published over %d", id, page)
						}
						shown++
					}, reload: func(tag string) { navigation = tag; reloads++ }, failed: func(string) { failures++ },
				}}
				defer k.page.stop()
				advance := func() {
					time.Sleep(pageWait)
					synctest.Wait()
				}
				flush := func() {
					for len(posted) != 0 {
						(<-posted)()
					}
				}
				mount := func(id uint) { k.StartupMessage("pkp:startup:" + strconv.Itoa(int(id)) + ":visible") }
				page = k.PageLoading(navigation)
				if scenario == "native pump" {
					mount(page)
					advance()
					if shown != 0 || len(posted) != 0 {
						t.Fatal("touched window during native creation")
					}
				}
				k.page.started()
				switch scenario {
				case "untagged":
					k.StartupMessage("wails:runtime:ready")
					k.StartupMessage("pkp:startup::visible")
					mount(0)
				case "recovery":
					mount(page)
					old := page
					page = k.PageLoading(navigation)
					mount(old)
				}
				advance()
				if scenario == "stale callback" {
					mount(page)
				}
				if scenario == "shutdown" {
					cancel()
				}
				flush()
				switch scenario {
				case "native pump", "stale callback", "shutdown":
					if reloads != 0 {
						t.Fatal("stale deadline reloaded a ready or closing window")
					}
				default:
					if reloads != 1 || failures != 0 {
						t.Fatalf("first deadline: reloads=%d failures=%d", reloads, failures)
					}
					old := page
					mount(old) // after SetURL, before the new GET
					page = k.PageLoading(navigation)
					mount(old) // stale message after the retry started
					if scenario != "permanent failure" {
						mount(page)
					}
				}
				advance()
				flush()
				mount(page) // duplicate/late callbacks must not revive a failed start
				advance()
				flush()
				wantShown, wantFailures := 1, 0
				if scenario == "recovery" {
					wantShown = 2 // one readiness notification per mounted document
				}
				if scenario == "shutdown" {
					wantShown = 0
				}
				if scenario == "permanent failure" {
					wantShown, wantFailures = 0, 1
				}
				if shown != wantShown || failures != wantFailures || reloads > 1 {
					t.Fatalf("placements=%d reloads=%d failures=%d", shown, reloads, failures)
				}
			})
		})
	}
}

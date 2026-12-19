package winframe

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestWindowPageDeadline(t *testing.T) {
	for _, scenario := range []string{"native pump", "runtime missing", "entry failed", "recovery", "permanent failure", "stale callback", "shutdown"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var shown, reloads, failures int
				posted := make(chan func(), 2)
				p := pageWatch{
					ctx: ctx, invoke: func(fn func()) { posted <- fn },
					place: func() { shown++ }, reload: func() { reloads++ }, failed: func() { failures++ },
				}
				defer p.stop()
				advance := func() {
					time.Sleep(pageWait)
					synctest.Wait()
				}
				flush := func() {
					for len(posted) != 0 {
						(<-posted)()
					}
				}
				mount := func() { p.observe(pageMounted); p.observe(runtimeUp) }
				p.observe(loading)
				if scenario == "native pump" {
					mount()
					advance()
					if shown != 0 || len(posted) != 0 {
						t.Fatal("touched window during native creation")
					}
				}
				p.observe(nativeUp)
				switch scenario {
				case "runtime missing":
					p.observe(pageMounted)
				case "entry failed":
					p.observe(runtimeUp)
				case "recovery":
					mount()
					p.observe(loading) // renderer died after first placement
				}
				advance()
				if scenario == "stale callback" {
					mount()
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
					p.observe(loading) // the retry's own document request
					if scenario == "permanent failure" {
						p.observe(runtimeUp)
					} else {
						mount()
					}
				}
				advance()
				flush()
				mount() // duplicate/late callbacks must not show twice or revive a failed start
				advance()
				flush()
				wantShown, wantFailures := 1, 0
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

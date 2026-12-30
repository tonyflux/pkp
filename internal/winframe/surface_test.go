package winframe

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestMainRequiresUsableSurface(t *testing.T) {
	for _, mode := range []string{"lock lookup pending", "workspace pending", "loading error", "rejected lock", "unlock", "hidden", "lost acknowledgement"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBoot(t)
				b.page.started()
				id := b.PageLoading("")
				b.post(id, "shell")
				if !b.StartupProbe(message(id, "probe:shell")) || b.readyCount != 1 || b.usable != "" {
					t.Fatal("outer mount must allow placement but not consume external requests")
				}
				switch mode {
				case "workspace pending":
					b.post(id, "workspace")
				case "loading error":
					b.StartupProbe(message(id, "import:TypeError:9:1"))
					b.post(id, "visible")
				case "lost acknowledgement":
					b.StartupProbe(message(id, "visible"))
					b.StartupProbe(message(id, "probe:visible"))
				case "rejected lock":
					b.post(id, "locked")
				case "unlock", "hidden":
					b.hidden, b.locked = mode == "hidden", mode == "unlock"
					phase := "locked"
					if b.hidden {
						phase = "dormant"
					}
					b.post(id, phase)
					b.step(time.Hour)
					if b.usable != message(id, phase) || b.reloads != 0 {
						t.Fatal("reloaded while waiting for the user")
					}
					b.hidden, b.locked = false, false
					b.Wake(id)
					b.post(id, phase) // delayed retry from an old state
					b.step(10 * time.Second)
					b.Wake(id)
				}
				if b.usable != "" || b.StartupProbe(message(id, "probe:visible")) {
					t.Fatal("accepted an unrendered page")
				}
				if mode == "loading error" {
					b.step(0)
				} else if mode == "unlock" || mode == "hidden" {
					b.step(5 * time.Second)
				} else {
					b.step(pageWait)
				}
				if b.reloads != 1 {
					t.Fatalf("missing retry, got %d", b.reloads)
				}
				fresh := b.PageLoading(b.tag)
				b.post(id, "visible")
				b.post(fresh, "visible") // may overtake its own shell
				b.post(fresh, "shell")
				b.Wake(fresh)
				b.step(time.Minute)
				if b.usable != message(fresh, "visible") || b.readyCount != 2 || b.diagnostic != "" {
					t.Fatalf("recovery: %+v", b)
				}
			})
		})
	}
}

func TestPostedDeadlineSurvivesDocumentChurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBoot(t)
		b.page.started()
		b.PageLoading("")
		for range 2 {
			time.Sleep(pageLimit)
			deadline := <-b.posted
			for range 50 {
				id := b.PageLoading(b.tag)
				b.post(id, "runtime")
			}
			deadline()
			if b.reloads != 1 {
				t.Fatal("duplicate GETs revoked the expiry")
			}
		}
		if b.diagnostic == "" {
			t.Fatal("final deadline not enforced")
		}
	})
}

func TestMainRendererReplacesFailedDocumentDuringRebuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBoot(t)
		b.page.started()
		id := b.PageLoading("")
		b.CheckWebView(true, false)
		b.StartupProbe(message(id, "mount:TypeError:1:35"))
		b.step(0)
		b.PageLoading("")
		b.step(0)
		if b.diagnostic != "" || b.reloads != 0 {
			t.Fatal("superseded error survived a fresh document")
		}
		b.step(pageWait)
		if b.reloads != 1 {
			t.Fatal("no deadline after superseding an error")
		}
	})
}

func TestChildRebuildDoesNotHoldMainDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBoot(t)
		b.page.started()
		b.PageLoading("")
		b.CheckWebView(true, false)
		b.step(time.Second)
		b.StartupMessage("pkp:startup:" + b.pings[0])
		b.step(pageWait - time.Second)
		if b.reloads != 1 || b.diagnostic != "" {
			t.Fatal("child rebuild delayed stalled main page")
		}
	})
}

func TestWebViewRecoveryHealth(t *testing.T) {
	for _, mode := range []string{"child", "no GET", "new document", "stale heartbeat", "rebuild", "shutdown", "slow child"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBoot(t)
				b.page.started()
				id := b.PageLoading("")
				if mode != "slow child" {
					b.post(id, "visible")
				}
				b.CheckWebView(true, false)
				b.step(45 * time.Second)
				if b.reloads != 0 || b.diagnostic != "" || len(b.pings) != 1 {
					t.Fatal("interfered with a controller rebuild")
				}
				b.pings = nil
				if mode == "rebuild" {
					fresh := b.PageLoading("")
					b.post(fresh, "visible")
					b.step(5 * time.Minute)
					if len(b.pings) > 0 || b.usable != message(fresh, "visible") {
						t.Fatal("recovery did not retire health check")
					}
					return
				}
				b.CheckWebView(true, true)
				b.step(time.Second)
				if len(b.pings) != 1 {
					t.Fatal("missing targeted main check")
				}
				switch mode {
				case "slow child", "child":
					b.StartupMessage("pkp:startup:" + b.pings[0])
				case "new document":
					b.post(b.PageLoading(""), "visible")
				case "stale heartbeat":
					b.StartupMessage("pkp:startup:" + b.pings[0])
					b.CheckWebView(false, true)
					b.step(time.Second)
					b.StartupMessage("pkp:startup:" + b.pings[0])
					b.StartupProbe(b.pings[1])
				case "shutdown":
					b.page.stop()
				}
				b.step(3 * time.Second)
				b.step(3 * time.Second)
				b.step(0)
				if mode == "slow child" {
					if b.reloads != 1 || b.diagnostic != "" {
						t.Fatal("lost an overdue startup deadline")
					}
					return
				}
				wantFailure := mode == "no GET" || mode == "stale heartbeat"
				if strings.Contains(b.diagnostic, "WebView2 unavailable") != wantFailure || b.reloads != 0 {
					t.Fatalf("reloaded or misattributed: %q", b.diagnostic)
				}
			})
		})
	}
}

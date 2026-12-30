package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/tonyflux/pkp/internal/services"
)

func TestStartupRecoveryRequiresExplicitRetry(t *testing.T) {
	for _, action := range []startupAction{startupClosed, startupFailed, startupRetry} {
		menu := services.NewMenuBarService(nil, nil, nil)
		reloads, shown := 0, 0
		post := func(fn func()) { fn() }
		startRecovery(menu, "timeout", func() { reloads++ }, post, func(d startupDialog, choose func(startupAction)) {
			shown++
			if shown > 2 {
				t.Fatal("automatic recovery dialog loop")
			}
			if action == startupFailed {
				// Both Windows APIs failed, including the second MessageBox.
				responses := []int32{7, 0}
				choose(startupFallbackChoice(d, startupTaskResult(d, -1, 0), func(string) int32 {
					id := responses[0]
					responses = responses[1:]
					return id
				}))
				return
			}
			choose(action)
		})
		if shown != 1 || menu.RestartRequested() || (action == startupRetry) != (reloads == 1) {
			t.Fatalf("choice %d: shown %d, reloaded %d", action, shown, reloads)
		}
		menu.Open("app", "", "")
		if action == startupRetry && shown != 1 || action != startupRetry && (shown != 2 || reloads != 0) {
			t.Fatalf("choice %d: after explicit reopen shown %d, reloaded %d", action, shown, reloads)
		}
	}
}

func TestStartupDiagnosticsExclusive(t *testing.T) {
	menu := services.NewMenuBarService(nil, nil, nil)
	var answer func(startupAction)
	var shown []string
	startRecovery(menu, "trace", func() { t.Fatal("unexpected retry") }, func(fn func()) { fn() }, func(d startupDialog, choose func(startupAction)) {
		shown = append(shown, d.message)
		answer = choose
	})
	answer(startupLogs)
	if len(shown) != 2 || shown[1] != "trace" || menu.BeginRecovery(nil) {
		t.Fatal("diagnostics did not own the modal")
	}
	answer(startupFailed)
	if len(shown) != 3 || shown[2] != shown[0] {
		t.Fatal("failed diagnostics did not return to recovery once")
	}
	answer(startupClosed)
	if !menu.BeginRecovery(nil) {
		t.Fatal("dismissal blocked the next modal")
	}
}

func TestStartupFallbackDismissal(t *testing.T) {
	const cancel, yes, no = 2, 6, 7
	d := recoveryDialog("timeout")
	for _, tt := range []struct {
		replies []int32
		want    startupAction
	}{
		{[]int32{0}, startupFailed},
		{[]int32{cancel}, startupClosed},
		{[]int32{yes, 0}, startupFailed},
		{[]int32{yes, cancel}, startupClosed},
		{[]int32{yes, yes}, startupRetry},
		{[]int32{yes, no}, startupRestart},
		{[]int32{no, 0}, startupFailed},
		{[]int32{no, cancel}, startupClosed},
		{[]int32{no, yes}, startupLogs},
		{[]int32{no, no}, startupQuit},
	} {
		replies := tt.replies
		got := startupFallbackChoice(d, startupFailed, func(string) int32 {
			id := replies[0]
			replies = replies[1:]
			return id
		})
		if got != tt.want || len(replies) != 0 {
			t.Errorf("responses %v: got %v, unused %v; want %v", tt.replies, got, replies, tt.want)
		}
	}
}

func TestStartupTaskDialogResponses(t *testing.T) {
	d := recoveryDialog("timeout")
	for _, tt := range []struct {
		hr, id int32
		want   startupAction
	}{
		{-1, startupFirstID, startupFailed},
		{0, 0, startupFailed},
		{0, 2, startupClosed},
		{0, startupFirstID, startupRetry},
		{0, startupFirstID + int32(len(d.actions)), startupFailed},
	} {
		if got := startupTaskResult(d, tt.hr, tt.id); got != tt.want {
			t.Errorf("HRESULT %d, button %d: got %v, want %v", tt.hr, tt.id, got, tt.want)
		}
	}
}

func TestStartupControllerExhausted(t *testing.T) {
	d := recoveryDialog("#1 reload\nmain #2 WebView2 unavailable")
	if !strings.Contains(d.message, "WebView2") || slices.Contains(d.actions, startupRetry) || d.actions[0] != startupRestart {
		t.Fatalf("suggested navigation with no controller: %+v", d)
	}
	for reply, want := range map[int32]startupAction{0: startupFailed, 2: startupClosed, 6: startupRestart} {
		if got := startupFallbackChoice(d, startupFailed, func(string) int32 { return reply }); got != want {
			t.Errorf("reply %d: got %v, want %v", reply, got, want)
		}
	}
}

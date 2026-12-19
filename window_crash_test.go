package main

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"testing"
)

func TestWebViewFatalOrigin(t *testing.T) {
	const api = "github.com/wailsapp/wails/v3/internal/webview2/pkg/edge.(*Chromium)."
	for _, tc := range []struct {
		name, want string
		frames     []string
	}{
		{"initialization via default logger", "Embed", []string{"log.Printf", "github.com/wailsapp/wails/v3/internal/webview2/pkg/edge.globalErrorHandler", api + "errorCallback", api + "Embed"}},
		{"runtime callback", "SetBackgroundColour", []string{"main.main.func1", api + "errorCallback", api + "SetBackgroundColour"}},
		{"recoverable process failure", "", []string{"main.main.func1", "github.com/wailsapp/wails/v3/pkg/application.(*windowsWebviewWindow).processFailed"}},
		{"unrelated callback", "", []string{"other.errorCallback", api + "Embed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames := tc.frames
			got := webViewOperation(func() (runtime.Frame, bool) {
				f := frames[0]
				frames = frames[1:]
				return runtime.Frame{Function: f}, len(frames) > 0
			})
			if got != tc.want {
				t.Fatalf("fatal origin = %q, want %q", got, tc.want)
			}
		})
	}
	var out bytes.Buffer
	log := webViewLog{Writer: &out}
	const message = "[WebView2 Error] not a fatal callback\n"
	if n, err := log.Write([]byte(message)); err != nil || n != len(message) || out.String() != message || webViewFatalCaller() != "" {
		t.Fatalf("log forwarding: n=%d err=%v output=%q", n, err, out.String())
	}
}

func TestWebViewFailureOmitsPrivateDetails(t *testing.T) {
	for _, tc := range []struct {
		err          error
		detail, want string
	}{
		{nil, "error creating controller with 80070005: private-file-name", "Embed: 0x80070005"},
		{nil, "failed to create WebView2 environment: HRESULT 0x80004005\n", "Embed: 0x80004005"},
		{nil, "WebView2 controller did not complete initialisation within 1m0s\n", "Embed: controller initialization timed out"},
		{nil, "error creating controller with unknown: private", "Embed failed"},
		{errors.New("user@example.com"), "", "Embed failed"},
		{fmt.Errorf("C:/private-file: %w", syscall.Errno(5)), "", "Embed: 0x00000005"},
	} {
		if got := webViewFailure("Embed", tc.err, tc.detail).Error(); got != tc.want {
			t.Errorf("diagnostic = %q, want %q", got, tc.want)
		}
	}
}

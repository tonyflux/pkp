package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/tonyflux/pkp/internal/crashlog"
)

// Register before creating any windows, including the detached player and viewers.
func watchCrashWindows(app *application.App, recorder *crashlog.Recorder) {
	if recorder == nil {
		return
	}
	app.Window.OnCreate(func(w application.Window) {
		name := w.Name()
		watchWindowEvents(w, runtime.GOOS, func(event string) {
			recorder.Window(name, event, app.Context().Err() != nil)
		})
	})
	app.OnShutdown(func() { recorder.Window("app", "shutdown", true) })
}

func watchWindowEvents(w application.Window, platform string, note func(string)) {
	note("created")
	on := func(event events.WindowEventType, label string) {
		w.RegisterHook(event, func(*application.WindowEvent) { note(label) })
	}
	if w.Name() != "main" { // Main readiness is tied to the document's mount.
		on(events.Common.WindowRuntimeReady, "ready")
	}
	if platform == "linux" {
		// Wails maps GTK load-finished to WindowShow, even for a hidden panel.
		on(events.Linux.WindowLoadFinished, "loaded")
	} else {
		on(events.Common.WindowShow, "visible")
	}
	on(events.Common.WindowHide, "hidden")
	on(events.Common.WindowClosing, "closing")
}

// Wails tags desktop asset requests with the originating window. Observing the
// document here precedes its scripts even when a dead renderer cannot run pagehide.
type mainDocument interface {
	PageLoading(navigation string) uint
	DocumentServed(page uint, status int, marked bool)
	StartupProbe(signal string) bool
}

func pageAssets(next http.Handler, keeper func() mainDocument, loading func(string, uint)) http.Handler {
	var playerPage atomic.Uint64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the desktop transport supplies a trusted source window.
		name := r.Header.Get("X-Wails-Window-Name")
		if r.URL.Path == "/pkp/startup" {
			if application.System.IsServer() || name != "main" || r.Method != http.MethodPost {
				http.NotFound(w, r)
				return
			}
			if keeper().StartupProbe(r.Header.Get("X-PKP-Startup")) {
				w.WriteHeader(http.StatusNoContent)
			} else {
				w.WriteHeader(http.StatusAccepted)
			}
			return
		}
		dest := r.Header.Get("Sec-Fetch-Dest")
		if name != "" && r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html") && (dest == "" || dest == "document") && !application.System.IsServer() {
			if r.Context().Err() != nil {
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			var page uint
			switch name {
			case "main":
				page = keeper().PageLoading(r.URL.Query().Get("pkp-retry"))
				if page == 0 {
					w.WriteHeader(http.StatusConflict)
					return
				}
			case "player":
				page = uint(playerPage.Add(1))
			}
			loading(name, page)
			if page != 0 {
				status, marked := servePlaybackDocument(w, r, next, page)
				if name == "main" && r.Context().Err() == nil {
					keeper().DocumentServed(page, status, marked)
				}
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Only buffer the main and player HTML documents. All other assets still stream.
// The marker must survive both Vite's dev proxy and the embedded file server.
type playbackDocument struct {
	http.ResponseWriter
	body   bytes.Buffer
	status int
}

func (d *playbackDocument) WriteHeader(status int)      { d.status = status }
func (d *playbackDocument) Write(b []byte) (int, error) { return d.body.Write(b) }

func servePlaybackDocument(w http.ResponseWriter, r *http.Request, next http.Handler, page uint) (int, bool) {
	for _, key := range []string{"Accept-Encoding", "Range", "If-None-Match", "If-Modified-Since"} {
		r.Header.Del(key)
	}
	d := playbackDocument{ResponseWriter: w, status: http.StatusOK}
	next.ServeHTTP(&d, r)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Del("ETag")
	w.Header().Del("Last-Modified")
	w.Header().Del("Accept-Ranges")
	// Each Write crosses the native scheme bridge. Replace just the id in
	// the buffered document and deliver it in one call.
	body := d.body.Bytes()
	const prefix = `data-pkp-page="`
	i := bytes.Index(body, []byte(prefix+`0"`))
	found := i >= 0
	if found {
		i += len(prefix)
		var digits [20]byte
		body = slices.Replace(body, i, i+1, strconv.AppendUint(digits[:0], uint64(page), 10)...)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(d.status)
	_, _ = w.Write(body)
	return d.status, found
}

// Wails beta.28 emits both forms of exhaustion (renderer and controller)
// without an owner. Never infer main-window failure from a global log alone.
func checkWindowRecovery(frame interface{ CheckWebView(bool, bool) }, message string) {
	if !strings.HasPrefix(message, "webview2: ") {
		return
	}
	exhausted := strings.Contains(message, "consecutive recovery attempts have not restored the webview; giving up") ||
		message == "webview2: no navigation available for renderer recovery"
	if exhausted || strings.HasPrefix(message, "webview2: process failed") || strings.HasPrefix(message, "webview2: controller rebuild failed;") {
		rebuilding := strings.HasPrefix(message, "webview2: process failed (kind=0)") || strings.HasPrefix(message, "webview2: controller rebuild failed;")
		frame.CheckWebView(rebuilding, exhausted)
	}
}

func recordWindowError(recorder *crashlog.Recorder, err error) {
	if recorder == nil {
		return
	}
	var fatal *application.FatalError
	if errors.As(err, &fatal) {
		// Wails includes the window title, which can be a file name.
		if strings.HasPrefix(fatal.Unwrap().Error(), "unable to initialise WebView2 for window ") {
			recorder.Record("WebView2 fatal error", errors.New("window initialization failed"))
		} else {
			recorder.Record("Wails fatal error", err)
		}
	} else if runtime.GOOS == "windows" {
		// The Wails process-failure callback has no window ID. Don't mark
		// unrelated windows unavailable; the next document identifies its owner.
		if strings.HasPrefix(err.Error(), "webview2: process failed") {
			recorder.Window("app", "recovering", false)
		}
		if op := webViewFatalCaller(); op != "" {
			recorder.Record("WebView2 fatal error", webViewFailure(op, err, ""))
		}
	}
}

// In Wails beta.28 EmbedWithError calls Close on initialization failure, which
// resets the custom callback to globalErrorHandler before errorCallback exits.
// Observe that one log entry only; never copy arbitrary log messages into reports.
type webViewLog struct {
	io.Writer
	recorder *crashlog.Recorder
}

func (l webViewLog) Write(p []byte) (int, error) {
	if _, detail, ok := bytes.Cut(p, []byte("[WebView2 Error] ")); ok {
		if op := webViewFatalCaller(); op != "" {
			l.recorder.Record("WebView2 fatal error", webViewFailure(op, nil, string(detail)))
		}
	}
	return l.Writer.Write(p)
}

// Only Chromium.errorCallback unconditionally calls os.Exit(1). Ordinary
// Wails errors (including recoverable WebView2 process failures) must not prompt.
func webViewFatalCaller() string {
	var pcs [24]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	return webViewOperation(frames.Next)
}

func webViewOperation(next func() (runtime.Frame, bool)) string {
	const chromium = "github.com/wailsapp/wails/v3/internal/webview2/pkg/edge.(*Chromium)."
	for {
		frame, more := next()
		if frame.Function == chromium+"errorCallback" {
			if more {
				caller, _ := next()
				if op, ok := strings.CutPrefix(caller.Function, chromium); ok {
					return op
				}
			}
			return "controller"
		}
		if !more {
			return ""
		}
	}
}

// Only the API operation and native status code are useful here, not paths,
// URLs or other text that might have been supplied to the failing operation.
func webViewFailure(op string, err error, detail string) error {
	var code syscall.Errno
	if errors.As(err, &code) {
		return fmt.Errorf("%s: 0x%08x", op, uint32(code))
	}
	for _, prefix := range []string{"failed to create WebView2 environment: HRESULT 0x", "error creating controller with "} {
		if text, ok := strings.CutPrefix(detail, prefix); ok && len(text) >= 8 {
			if status, e := strconv.ParseUint(text[:8], 16, 32); e == nil {
				return fmt.Errorf("%s: 0x%08x", op, status)
			}
		}
	}
	if strings.HasPrefix(detail, "WebView2 controller did not complete initialisation within ") {
		return fmt.Errorf("%s: controller initialization timed out", op)
	}
	return fmt.Errorf("%s failed", op)
}

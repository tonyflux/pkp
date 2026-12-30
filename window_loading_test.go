package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type diagnosticWindow struct {
	application.Window
	hooks map[events.WindowEventType]func(*application.WindowEvent)
}

func (w diagnosticWindow) Name() string { return "menubar" }

func (w diagnosticWindow) RegisterHook(event events.WindowEventType, f func(*application.WindowEvent)) func() {
	w.hooks[event] = f
	return func() { delete(w.hooks, event) }
}

func TestWindowLoadingDiagnostics(t *testing.T) {
	for _, platform := range []string{"linux", "windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			w := diagnosticWindow{hooks: make(map[events.WindowEventType]func(*application.WindowEvent))}
			var notes []string
			watchWindowEvents(w, platform, func(label string) { notes = append(notes, label) })
			for _, event := range []events.WindowEventType{events.Linux.WindowLoadFinished, events.Common.WindowShow, events.Common.WindowRuntimeReady, events.Common.WindowHide} {
				if f := w.hooks[event]; f != nil {
					f(application.NewWindowEvent())
				}
			}
			first := "visible"
			if platform == "linux" {
				first = "loaded" // GTK emits both even when the panel is hidden.
			}
			if !slices.Equal(notes, []string{"created", first, "ready", "hidden"}) {
				t.Fatalf("recorded %v", notes)
			}
		})
	}
}

type testDocument struct {
	page   uint
	status int
	marked bool
	probe  string
}

func (d *testDocument) PageLoading(tag string) uint {
	if tag != "" {
		return 0
	}
	d.page++
	return d.page
}
func (d *testDocument) DocumentServed(id uint, status int, marked bool) {
	if id == d.page {
		d.status, d.marked = status, marked
	}
}
func (d *testDocument) StartupProbe(signal string) bool {
	d.probe = signal
	return signal == "10:probe:visible"
}

func TestWindowStartupIsolation(t *testing.T) {
	main := &testDocument{page: 9}
	loads := 0
	h := pageAssets(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		_, _ = w.Write([]byte("invalid response"))
	}), func() mainDocument { return main }, func(string, uint) { loads++ })
	for _, tc := range []struct {
		method, path, owner, signal string
		code                        int
	}{
		{"GET", "/?pkp-retry=stale", "main", "", 409},
		{"GET", "/", "main", "", 502},
		{"POST", "/pkp/startup", "player", "10:probe:visible", 404},
		{"POST", "/pkp/startup", "", "10:probe:visible", 404},
		{"GET", "/pkp/startup", "main", "10:probe:visible", 404},
		{"POST", "/pkp/startup", "main", "9:probe:visible", 202},
		{"POST", "/pkp/startup", "main", "10:probe:visible", 204},
	} {
		main.probe = ""
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("X-Wails-Window-Name", tc.owner)
		r.Header.Set("X-PKP-Startup", tc.signal)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code || (tc.code == 404 && main.probe != "") {
			t.Fatalf("%+v: %d, forwarded %q", tc, w.Code, main.probe)
		}
	}
	if main.status != 502 || main.marked || loads != 1 {
		t.Fatalf("stale navigation or invalid HTML misclassified: %d %+v", loads, main)
	}
}

func TestWindowPageReloadPrecedesScriptExecution(t *testing.T) {
	var sequence []string
	main := &testDocument{page: 9}
	playerPage := 0
	const html = `<html data-pkp-page="0"><script></script></html>`
	h := pageAssets(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sequence = append(sequence, "serve")
		if r.Header.Get("If-None-Match") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"static"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(html)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(html[:18])) // marker split across writes
		_, _ = w.Write([]byte(html[18:]))
	}), func() mainDocument { return main }, func(name string, _ uint) {
		sequence = append(sequence, name)
	})
	for _, tc := range []struct {
		name, path, dest string
		reset            bool
	}{
		{"main", "/", "document", true}, {"player", "/?window=player", "document", true},
		{"main", "/index.html", "", true}, {"player", "/?window=player", "", true},
		{"edgedock", "/?window=edgedock", "document", true}, {"viewer-42", "/?window=viewer", "", true},
		{"main", "/", "iframe", false}, {"main", "/", "empty", false},
		{"main", "/assets/app.js", "script", false}, {"", "/", "document", false},
	} {
		sequence = nil
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		r.Header.Set("x-wails-window-name", tc.name)
		r.Header.Set("Sec-Fetch-Dest", tc.dest)
		wantHTML := html
		if tc.reset && (tc.name == "main" || tc.name == "player") {
			r.Header.Set("If-None-Match", `"static"`)
			generation := int(main.page + 1)
			if tc.name == "player" {
				playerPage++
				generation = playerPage
			}
			wantHTML = `<html data-pkp-page="` + strconv.Itoa(generation) + `"><script></script></html>`
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, r)
		if response.Code != 200 || response.Body.String() != wantHTML || response.Result().ContentLength != int64(len(wantHTML)) {
			t.Fatalf("%+v: status=%d body=%q size=%d", tc, response.Code, response.Body.String(), response.Result().ContentLength)
		}
		if tc.reset && tc.name == "main" && (!main.marked || main.status != 200) {
			t.Fatalf("did not record accepted HTML response: %+v", main)
		}
		want := []string{"serve"}
		if tc.reset {
			want = []string{tc.name, "serve"}
		}
		if !slices.Equal(sequence, want) || (response.Header().Get("Cache-Control") == "no-store") != tc.reset {
			t.Errorf("%+v: order=%v headers=%v", tc, sequence, response.Header())
		}
	}
}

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

func TestWindowPageReloadPrecedesScriptExecution(t *testing.T) {
	var sequence []string
	var page uint = 9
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
	}), func(name string) uint {
		sequence = append(sequence, name)
		if name != "main" {
			return 0
		}
		page++
		return page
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
			generation := int(page + 1)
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
		want := []string{"serve"}
		if tc.reset {
			want = []string{tc.name, "serve"}
		}
		if !slices.Equal(sequence, want) || (response.Header().Get("Cache-Control") == "no-store") != tc.reset {
			t.Errorf("%+v: order=%v headers=%v", tc, sequence, response.Header())
		}
	}
}

package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type diagnosticWindow struct {
	application.Window
	hooks map[events.WindowEventType]func(*application.WindowEvent)
}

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
	h := pageAssets(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sequence = append(sequence, "serve")
		w.WriteHeader(http.StatusOK)
	}), func(name string) { sequence = append(sequence, name) })
	for _, tc := range []struct {
		name, path, dest string
		reset            bool
	}{
		{"main", "/", "document", true}, {"main", "/index.html", "", true},
		{"edgedock", "/?window=edgedock", "document", true}, {"viewer-42", "/?window=viewer", "", true},
		{"main", "/", "iframe", false}, {"main", "/", "empty", false},
		{"main", "/assets/app.js", "script", false}, {"", "/", "document", false},
	} {
		sequence = nil
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		r.Header.Set("x-wails-window-name", tc.name)
		r.Header.Set("Sec-Fetch-Dest", tc.dest)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, r)
		want := []string{"serve"}
		if tc.reset {
			want = []string{tc.name, "serve"}
		}
		if !slices.Equal(sequence, want) || (response.Header().Get("Cache-Control") == "no-store") != tc.reset {
			t.Errorf("%+v: order=%v headers=%v", tc, sequence, response.Header())
		}
	}
}

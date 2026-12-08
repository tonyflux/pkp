//go:build windows

package services

import (
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

// windowThemeState holds the resolved UI theme: 0 = unset, 1 = light, 2 = dark.
var windowThemeState atomic.Int32

// AttachWindowThemeSync keeps standard titled Windows frames matched to PKP's resolved light/dark theme.
func AttachWindowThemeSync(app *application.App) {
	if app == nil {
		return
	}
	app.Event.On(EventUITheme, func(ev *application.CustomEvent) {
		dark, ok := parseThemeDark(ev.Data)
		if !ok {
			return
		}
		state := int32(1)
		if dark {
			state = 2
		}
		windowThemeState.Store(state)
		for _, win := range app.Window.GetAll() {
			applyWindowsTheme(win, dark)
		}
	})
}

// ApplyWindowTheme applies the latest resolved UI theme to win if one has been reported.
func ApplyWindowTheme(win *application.WebviewWindow) {
	state := windowThemeState.Load()
	if state == 0 || win == nil {
		return
	}
	applyWindowsTheme(win, state == 2)
}

func applyWindowsTheme(win application.Window, dark bool) {
	if win == nil {
		return
	}
	name := win.Name()
	if name == "edgedock" || name == "menubar" {
		return
	}
	native := win.NativeWindow()
	if native == nil {
		return
	}
	hwnd := uintptr(native)
	application.InvokeSync(func() {
		if !w32.IsWindow(hwnd) || w32.IsCurrentlyHighContrastMode() {
			return
		}
		w32.SetTheme(hwnd, dark)
		// Force non-client titlebar repaint on Windows 10 where DwmSetWindowAttribute alone can defer redraw.
		w32.SetWindowPos(hwnd, 0, 0, 0, 0, 0,
			w32.SWP_NOMOVE|w32.SWP_NOSIZE|w32.SWP_NOZORDER|w32.SWP_NOACTIVATE|w32.SWP_NOOWNERZORDER|w32.SWP_FRAMECHANGED)
	})
}

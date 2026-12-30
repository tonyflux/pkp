package services

import (
	"log/slog"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

// Wails calls os.Exit on a MessageBox error. Losing the confirmation must
// instead leave transfers running and revoke any pending restart or update.
func showQuitDialog(_ *application.App, title, message, _, _ string, answer func(quitAnswer)) {
	caption, _ := windows.UTF16PtrFromString(title)
	body, err := windows.UTF16PtrFromString(message)
	var button int32
	if err == nil {
		button, err = windows.MessageBox(0, body, caption, windows.MB_TASKMODAL|windows.MB_YESNO|windows.MB_DEFBUTTON2)
	}
	switch {
	case err != nil || button == 0:
		slog.Error("menubar: quit confirmation unavailable", "error", err)
		answer(quitUnavailable)
	case button == w32.IDYES:
		answer(quitConfirmed)
	default:
		answer(quitDeclined)
	}
}

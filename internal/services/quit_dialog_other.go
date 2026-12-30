//go:build !windows

package services

import (
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func showQuitDialog(app *application.App, title, message, stay, quit string, answer func(quitAnswer)) {
	d := app.Dialog.Question().SetTitle(title).SetMessage(message)
	cancel := d.AddButton(stay).SetAsDefault().SetAsCancel()
	confirm := d.AddButton(quit)
	if runtime.GOOS == "darwin" {
		// An unattached NSAlert is synchronous and can abort without a callback.
		result := quitUnavailable
		cancel.OnClick(func() { result = quitDeclined })
		confirm.OnClick(func() { result = quitConfirmed })
		d.Show()
		answer(result)
		return
	}
	cancel.OnClick(func() { answer(quitDeclined) })
	confirm.OnClick(func() { answer(quitConfirmed) })
	d.Show()
}

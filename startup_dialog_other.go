//go:build !windows && !darwin

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func showStartupDialog(app *application.App, dialog startupDialog, choose func(startupAction)) {
	var d *application.MessageDialog
	if dialog.actions[0] == startupBack {
		d = app.Dialog.Info()
	} else {
		d = app.Dialog.Error()
	}
	d.SetTitle(dialog.title).SetMessage(dialog.message)
	for _, action := range dialog.actions {
		button := d.AddButton(action.label()).OnClick(func() { choose(action) })
		// GTK4 routes Escape and the window close control to this button.
		if action == startupClosed || action == startupBack {
			button.SetAsCancel().SetAsDefault()
		}
	}
	d.Show()
}

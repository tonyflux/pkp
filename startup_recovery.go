package main

import (
	"log/slog"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/services"
	"github.com/tonyflux/pkp/internal/winframe"
)

func recoverMainWindow(app *application.App, menu *services.MenuBarService, frame *winframe.Keeper, diagnostic string) {
	// InvokeAsync runs inline on the UI thread. Post from a goroutine so a
	// synchronous native alert always unwinds before the next one opens.
	post := func(fn func()) {
		go application.InvokeAsync(func() {
			if app.Context().Err() == nil {
				fn()
			}
		})
	}
	startRecovery(menu, diagnostic, frame.Retry, post, func(d startupDialog, choose func(startupAction)) {
		showStartupDialog(app, d, func(action startupAction) {
			post(func() { choose(action) })
		})
	})
}

func startRecovery(menu *services.MenuBarService, diagnostic string, retry func(), post func(func()), show func(startupDialog, func(startupAction))) {
	var open func()
	back := func() { post(open) }
	open = func() {
		if !menu.BeginRecovery(back) {
			return
		}
		show(recoveryDialog(diagnostic), func(action startupAction) {
			switch action {
			case startupRetry:
				if menu.EndRecovery(nil) {
					retry()
				}
			case startupLogs:
				if menu.EndRecovery(nil) && menu.BeginRecovery(back) {
					log := startupDialog{i18n.T("PKP 启动诊断信息"), diagnostic, []startupAction{startupBack}}
					show(log, func(result startupAction) {
						if result == startupFailed {
							slog.Error("startup: diagnostics dialog unavailable")
						}
						if menu.EndRecovery(nil) {
							open()
						}
					})
				}
			case startupRestart, startupQuit:
				menu.QuitForRecovery(action == startupRestart, back)
			case startupFailed:
				slog.Error("startup: recovery dialog unavailable; waiting for explicit reopen")
				fallthrough
			case startupClosed:
				menu.EndRecovery(back)
			}
		})
	}
	open()
}

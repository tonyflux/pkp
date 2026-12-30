package main

import (
	"log/slog"
	"os"

	"github.com/tonyflux/pkp/internal/i18n"
)

// PostShutdown runs after Wails has torn down its windows and services. Never
// replay a file, URL or helper invocation from the original command line.
func restartPKP() {
	exe, err := os.Executable()
	if err == nil {
		err = launchRestart(exe)
	}
	if err != nil {
		restartFailed(err)
	}
}

func restartFailed(err error) {
	slog.Error("startup: could not restart PKP", "error", err)
	showRestartFailure(i18n.T("无法重启 PKP。请手动重新打开应用。"))
}

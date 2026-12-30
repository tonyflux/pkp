//go:build !windows && !linux

package services

import (
	"context"
	"os/exec"
	"runtime"
)

// macOS open hands off the URL and exits without waiting for the browser.
func openSignInPage(ctx context.Context, page string) error {
	if runtime.GOOS == "darwin" {
		return exec.CommandContext(ctx, "/usr/bin/open", page).Run()
	}
	return exec.CommandContext(ctx, "xdg-open", page).Run()
}

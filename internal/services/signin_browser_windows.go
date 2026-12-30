package services

import (
	"context"

	"golang.org/x/sys/windows"
)

func openSignInPage(ctx context.Context, page string) error {
	file, err := windows.UTF16PtrFromString(page)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, file, nil, nil, windows.SW_SHOWNORMAL)
}

//go:build !darwin || server

package main

import "github.com/wailsapp/wails/v3/pkg/application"

func newApplication(options application.Options) *application.App {
	return application.New(options)
}

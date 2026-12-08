//go:build !windows

package services

import "github.com/wailsapp/wails/v3/pkg/application"

// AttachWindowThemeSync is a no-op outside Windows; macOS/Linux titlebars use native appearance.
func AttachWindowThemeSync(*application.App) {}

// ApplyWindowTheme is a no-op outside Windows.
func ApplyWindowTheme(*application.WebviewWindow) {}

//go:build !darwin && !windows

package edgedock

import "unsafe"


// PlaceEdge is a no-op outside macOS and Windows.
func PlaceEdge(unsafe.Pointer, int, int, int, int, bool, float64) {}

// ScreenMetrics is a no-op outside macOS and Windows.
func ScreenMetrics(unsafe.Pointer) (int, int) { return 0, 0 }

// ShowNoActivate is a no-op outside macOS.
func ShowNoActivate(unsafe.Pointer) {}

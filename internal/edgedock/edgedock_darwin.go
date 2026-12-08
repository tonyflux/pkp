//go:build darwin

package edgedock

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework QuartzCore
#include "edgedock_darwin.h"
*/
import "C"

import "unsafe"


// PlaceEdge docks the window flush to the screen's physical left or right edge
// at the requested vertical ratio while locking the embedded WKWebView to a
// fixed edge-aligned canvas size to eliminate horizontal resize ghosting.
func PlaceEdge(nsWindow unsafe.Pointer, width, height, canvasWidth, canvasHeight int, left bool, yRatio float64) {
	if nsWindow == nil || width <= 0 || height <= 0 {
		return
	}
	isLeft := C.int(0)
	if left {
		isLeft = C.int(1)
	}
	C.pkp_edgedock_place(nsWindow, C.int(width), C.int(height), C.int(canvasWidth), C.int(canvasHeight), isLeft, C.double(yRatio))
}

// ScreenMetrics returns the screen width and visible work area height for the
// screen hosting nsWindow.
func ScreenMetrics(nsWindow unsafe.Pointer) (screenWidth, workHeight int) {
	if nsWindow == nil {
		return 0, 0
	}
	var sw, wh C.int
	C.pkp_edgedock_screen_metrics(nsWindow, &sw, &wh)
	return int(sw), int(wh)
}

// ShowNoActivate brings the floating panel forward without stealing focus from the
// currently active desktop application.
func ShowNoActivate(nsWindow unsafe.Pointer) {
	if nsWindow == nil {
		return
	}
	C.pkp_edgedock_show(nsWindow)
}

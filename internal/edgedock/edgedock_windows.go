//go:build windows

package edgedock

import (
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	dwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	procGetDpiForWindow     = user32.NewProc("GetDpiForWindow")
	procGetMonitorInfoW     = user32.NewProc("GetMonitorInfoW")
	procGetWindowLongPtrW   = user32.NewProc("GetWindowLongPtrW")
	procIsWindow            = user32.NewProc("IsWindow")
	procMonitorFromWindow   = user32.NewProc("MonitorFromWindow")
	procSetWindowLongPtrW   = user32.NewProc("SetWindowLongPtrW")
	procSetWindowPos        = user32.NewProc("SetWindowPos")
	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	gwlStyle   = ^uintptr(15) // GWL_STYLE (-16)
	gwlExStyle = ^uintptr(19) // GWL_EXSTYLE (-20)

	wsPopup = uintptr(0x80000000)
	// WS_CAPTION | WS_THICKFRAME | WS_BORDER | WS_DLGFRAME | WS_SYSMENU | WS_MINIMIZEBOX | WS_MAXIMIZEBOX
	wsStrip = uintptr(0x00CF0000)

	wsExTopmost    = uintptr(0x00000008)
	wsExToolWindow = uintptr(0x00000080)
	wsExAppWindow  = uintptr(0x00040000)

	hwndTopmost = ^uintptr(0) // HWND_TOPMOST (-1)

	swpNoActivate    = uintptr(0x0010)
	swpFrameChanged  = uintptr(0x0020)
	swpNoOwnerZOrder = uintptr(0x0200)

	monitorDefaultToNearest = uintptr(2)

	dwmwaWindowCornerPreference = uintptr(33)
	dwmwcpDoNotRound            = uint32(1)
	dwmwaBorderColor            = uintptr(34)
	dwmwaColorNone              = uint32(0xFFFFFFFE)
)

type winRect struct {
	left, top, right, bottom int32
}

type monitorInfo struct {
	size    uint32
	monitor winRect
	work    winRect
	flags   uint32
}

func applyWindowStyle(hwnd uintptr) bool {
	changed := false

	style, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlStyle)
	if style != 0 {
		// Replace WS_OVERLAPPEDWINDOW/WS_CAPTION with a bare WS_POPUP so Windows does not
		// enforce SM_CXMINTRACK (~136px minimum width), allowing 56px / 18px dock bounds.
		nextStyle := (style &^ wsStrip) | wsPopup
		if nextStyle != style {
			procSetWindowLongPtrW.Call(hwnd, gwlStyle, nextStyle)
			changed = true
		}
	}

	exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle)
	// Keep WS_EX_NOREDIRECTIONBITMAP for DirectComposition transparency and avoid
	// WS_EX_NOACTIVATE so outside-click blur and Escape handling continue working.
	nextEx := (exStyle &^ wsExAppWindow) | wsExToolWindow | wsExTopmost
	if nextEx != exStyle {
		procSetWindowLongPtrW.Call(hwnd, gwlExStyle, nextEx)
		changed = true
	}

	if procDwmSetWindowAttribute.Find() == nil {
		corner := dwmwcpDoNotRound
		_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), unsafe.Sizeof(corner))
		border := dwmwaColorNone
		_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), unsafe.Sizeof(border))
	}

	return changed
}

func windowMonitor(hwnd uintptr) (monitorInfo, int, bool) {
	hMon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest)
	if hMon == 0 {
		return monitorInfo{}, 0, false
	}
	var mi monitorInfo
	mi.size = uint32(unsafe.Sizeof(mi))
	ok, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
	if ok == 0 {
		return monitorInfo{}, 0, false
	}
	dpi := 96
	if procGetDpiForWindow.Find() == nil {
		d, _, _ := procGetDpiForWindow.Call(hwnd)
		if d > 0 {
			dpi = int(d)
		}
	}
	return mi, dpi, true
}

// PlaceEdge docks the HWND flush to the physical left or right edge of its active monitor,
// using WS_POPUP and disabled DWM corners/borders so thin dock widths render without system chrome.
func PlaceEdge(hwnd unsafe.Pointer, width, height, _ int, _ int, left bool, yRatio float64) {
	if hwnd == nil || width <= 0 || height <= 0 {
		return
	}
	h := uintptr(hwnd)
	application.InvokeSync(func() {
		if alive, _, _ := procIsWindow.Call(h); alive == 0 {
			return
		}
		changed := applyWindowStyle(h)
		mi, dpi, ok := windowMonitor(h)
		if !ok {
			return
		}
		x, y, physW, physH := computePhysicalEdgeRect(
			int(mi.monitor.left),
			int(mi.monitor.right),
			int(mi.work.top),
			int(mi.work.bottom),
			width,
			height,
			dpi,
			left,
			yRatio,
		)
		flags := swpNoActivate | swpNoOwnerZOrder
		if changed {
			flags |= swpFrameChanged
		}
		procSetWindowPos.Call(h, hwndTopmost, uintptr(x), uintptr(y), uintptr(physW), uintptr(physH), flags)
	})
}

// ScreenMetrics returns the active monitor width and work area height in DIPs for hwnd.
func ScreenMetrics(hwnd unsafe.Pointer) (screenWidth, workHeight int) {
	if hwnd == nil {
		return 0, 0
	}
	h := uintptr(hwnd)
	application.InvokeSync(func() {
		if alive, _, _ := procIsWindow.Call(h); alive == 0 {
			return
		}
		mi, dpi, ok := windowMonitor(h)
		if !ok {
			return
		}
		screenWidth, workHeight = computeLogicalScreenMetrics(
			int(mi.monitor.left),
			int(mi.monitor.right),
			int(mi.work.top),
			int(mi.work.bottom),
			dpi,
		)
	})
	return screenWidth, workHeight
}

// ShowNoActivate is a no-op on Windows; EdgeDockService shows the window via Wails
// so WebView2's composition controller becomes visible.
func ShowNoActivate(unsafe.Pointer) {}

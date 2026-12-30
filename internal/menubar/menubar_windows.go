//go:build windows

package menubar

import (
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	dwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	procGetWindowLongPtrW     = user32.NewProc("GetWindowLongPtrW")
	procIsWindow              = user32.NewProc("IsWindow")
	procSetWindowLongPtrW     = user32.NewProc("SetWindowLongPtrW")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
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

	swpNoSize        = uintptr(0x0001)
	swpNoMove        = uintptr(0x0002)
	swpNoZOrder      = uintptr(0x0004)
	swpNoActivate    = uintptr(0x0010)
	swpFrameChanged  = uintptr(0x0020)
	swpNoOwnerZOrder = uintptr(0x0200)

	dwmwaWindowCornerPreference = uintptr(33)
	dwmwcpDoNotRound            = uint32(1)
	dwmwaBorderColor            = uintptr(34)
	dwmwaColorNone              = uint32(0xFFFFFFFE)
)

// Activate does nothing on Windows; tray popups rely on Focus().
func Activate() {}

// Badge does nothing on Windows; the tray tooltip tracks status.
func Badge(bool, string) {}

// Wails routes WM_ENDSESSION through the same quit hook as a user request.
func QuitBySystem() bool { return w32.GetSystemMetrics(w32.SM_SHUTTINGDOWN) != 0 }

// WatchClicks is a no-op on Windows; WindowLostFocus closes the popup panel.
func WatchClicks(func()) {}

// Fit is handled through WebviewWindow.SetSize on Windows.
func Fit(unsafe.Pointer, int, int) {}

// Prepare strips standard frame styles and Windows 11 DWM corners/borders from
// the tray popup HWND while keeping DirectComposition transparency and focus events intact.
func Prepare(hwnd unsafe.Pointer) {
	if hwnd == nil {
		return
	}
	h := uintptr(hwnd)
	application.InvokeSync(func() {
		if alive, _, _ := procIsWindow.Call(h); alive == 0 {
			return
		}
		changed := false

		if style, _, _ := procGetWindowLongPtrW.Call(h, gwlStyle); style != 0 {
			if next := (style &^ wsStrip) | wsPopup; next != style {
				procSetWindowLongPtrW.Call(h, gwlStyle, next)
				changed = true
			}
		}

		// Keep WS_EX_NOREDIRECTIONBITMAP for transparency and avoid WS_EX_NOACTIVATE
		// so WindowLostFocus and Escape handling keep closing the tray popup.
		exStyle, _, _ := procGetWindowLongPtrW.Call(h, gwlExStyle)
		if nextEx := (exStyle &^ wsExAppWindow) | wsExToolWindow | wsExTopmost; nextEx != exStyle {
			procSetWindowLongPtrW.Call(h, gwlExStyle, nextEx)
			changed = true
		}

		if procDwmSetWindowAttribute.Find() == nil {
			corner := dwmwcpDoNotRound
			_, _, _ = procDwmSetWindowAttribute.Call(h, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), unsafe.Sizeof(corner))
			border := dwmwaColorNone
			_, _, _ = procDwmSetWindowAttribute.Call(h, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), unsafe.Sizeof(border))
		}

		if changed {
			procSetWindowPos.Call(h, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpNoOwnerZOrder|swpFrameChanged)
		}
	})
}

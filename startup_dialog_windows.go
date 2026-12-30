package main

import (
	"runtime"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"

	"github.com/tonyflux/pkp/internal/menubar"
)

// commctrl.h packs TASKDIALOGCONFIG and TASKDIALOG_BUTTON at one-byte
// alignment. A Go pointer field would add padding after each 32-bit ID.
type startupTaskPtr [unsafe.Sizeof(uintptr(0)) / 4]uint32

type startupTaskButton struct {
	id   int32
	text startupTaskPtr
}

type startupTaskConfig struct {
	size                       uint32
	parent, instance           startupTaskPtr
	flags, commonButtons       uint32
	title, icon, heading, body startupTaskPtr
	count                      uint32
	buttons                    startupTaskPtr
	defaultButton              int32
	radioCount                 uint32
	radios                     startupTaskPtr
	defaultRadio               int32
	_                          [8]startupTaskPtr // verification text through callback data
	width                      uint32
}

var startupTaskDialog = windows.NewLazySystemDLL("comctl32.dll").NewProc("TaskDialogIndirect")

// Wails on Windows only dispatches standard English MessageBox button names.
func showStartupDialog(app *application.App, d startupDialog, choose func(startupAction)) {
	if d.actions[0] == startupBack {
		if startupMessageBox(d.title, d.message, windows.MB_ICONINFORMATION|windows.MB_OK) == 0 {
			choose(startupFailed)
		} else {
			choose(startupBack)
		}
		return
	}
	choose(startupFallbackChoice(d, startupTaskChoice(d), func(message string) int32 {
		if app.Context().Err() != nil || menubar.QuitBySystem() {
			return 0
		}
		return startupMessageBox(d.title, message, windows.MB_ICONERROR|windows.MB_YESNOCANCEL|windows.MB_DEFBUTTON3)
	}))
}

func startupTaskChoice(d startupDialog) startupAction {
	if startupTaskDialog.Find() != nil {
		return startupFailed
	}
	// Packed pointers are invisible to the GC while the modal loop runs.
	var pins runtime.Pinner
	defer pins.Unpin()
	pack := func(p unsafe.Pointer) startupTaskPtr {
		pins.Pin(p)
		return *(*startupTaskPtr)(unsafe.Pointer(&p))
	}
	text := func(s string) startupTaskPtr {
		p, _ := windows.UTF16PtrFromString(s)
		return pack(unsafe.Pointer(p))
	}
	buttons := make([]startupTaskButton, len(d.actions))
	for i, action := range d.actions {
		buttons[i] = startupTaskButton{startupFirstID + int32(i), text(action.label())}
	}
	cfg := startupTaskConfig{
		size:  uint32(unsafe.Sizeof(startupTaskConfig{})),
		flags: 0x08 | 0x10,                               // TDF_ALLOW_DIALOG_CANCELLATION | TDF_USE_COMMAND_LINKS
		title: text("PKP"), icon: startupTaskPtr{0xfffe}, // TD_ERROR_ICON
		heading: text(d.title), body: text(d.message),
		count: uint32(len(buttons)), buttons: pack(unsafe.Pointer(&buttons[0])), defaultButton: buttons[len(buttons)-1].id,
	}
	var id int32
	hr, _, _ := startupTaskDialog.Call(uintptr(unsafe.Pointer(&cfg)), uintptr(unsafe.Pointer(&id)), 0, 0)
	return startupTaskResult(d, int32(hr), id)
}

func startupMessageBox(title, message string, flags uint32) int32 {
	caption, _ := windows.UTF16PtrFromString(title)
	body, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return 0
	}
	result, err := windows.MessageBox(0, body, caption, flags|windows.MB_TASKMODAL)
	if err != nil {
		return 0
	}
	return result
}

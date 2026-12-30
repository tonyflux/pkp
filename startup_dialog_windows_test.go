package main

import (
	"testing"
	"unsafe"
)

func TestStartupTaskDialogABI(t *testing.T) {
	// commctrl.h uses pack(1), even for the pointer after the button ID.
	var cfg startupTaskConfig
	var btn startupTaskButton
	ptr := unsafe.Sizeof(uintptr(0))
	if unsafe.Sizeof(cfg) != 32+16*ptr || unsafe.Offsetof(cfg.buttons) != 16+6*ptr ||
		unsafe.Sizeof(btn) != 4+ptr || unsafe.Offsetof(btn.text) != 4 {
		t.Fatal("invalid TaskDialogIndirect layout")
	}
}

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#include <stdlib.h>

static void pkp_restart_failed(const char *message) {
    @autoreleasepool {
        NSAlert *alert = [[NSAlert alloc] init];
        alert.alertStyle = NSAlertStyleCritical;
        alert.messageText = [NSString stringWithUTF8String:message];
        [alert runModal];
        [alert release];
    }
}
*/
import "C"

import (
	"os/exec"
	"unsafe"
)

func waitForRestartParent() {}

// Wails has released its flock. The install lock is shared across running
// instances; the new binary takes its own lock through normal startup.
func launchRestart(exe string) error {
	cmd := exec.Command(exe)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func showRestartFailure(message string) {
	body := C.CString(message)
	defer C.free(unsafe.Pointer(body))
	C.pkp_restart_failed(body)
}

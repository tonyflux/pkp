package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#include <stdlib.h>

// Wails truncates NSAlert to four buttons and treats every abort as the
// fourth button. Keep a separate Escape action and inspect the real result.
static int pkp_startup_dialog(const char *title, const char *body, char **labels, int count) {
    @autoreleasepool {
        NSAlert *alert = [[NSAlert alloc] init];
        alert.alertStyle = count == 1 ? NSAlertStyleInformational : NSAlertStyleCritical;
        alert.messageText = [NSString stringWithUTF8String:title];
        alert.informativeText = [NSString stringWithUTF8String:body];
        for (int i = 0; i < count; ++i) {
            NSButton *button = [alert addButtonWithTitle:[NSString stringWithUTF8String:labels[i]]];
            button.keyEquivalent = i == count - 1 ? @"\033" : @"";
        }
        NSModalResponse response = [alert runModal];
        [alert release];
        return (int)(response - NSAlertFirstButtonReturn);
    }
}
*/
import "C"

import (
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func showStartupDialog(_ *application.App, d startupDialog, choose func(startupAction)) {
	title, message := C.CString(d.title), C.CString(d.message)
	defer C.free(unsafe.Pointer(title))
	defer C.free(unsafe.Pointer(message))
	labels := make([]*C.char, len(d.actions))
	for i, action := range d.actions {
		labels[i] = C.CString(action.label())
		defer C.free(unsafe.Pointer(labels[i]))
	}
	i := int(C.pkp_startup_dialog(title, message, &labels[0], C.int(len(labels))))
	if i < 0 || i >= len(d.actions) {
		choose(startupFailed)
		return
	}
	choose(d.actions[i])
}

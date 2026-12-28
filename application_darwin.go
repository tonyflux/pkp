//go:build darwin && !server

package main

/*
#cgo LDFLAGS: -framework Cocoa
#include <stdint.h>
void *pkp_watch_launch_documents(uintptr_t handle);
void pkp_unwatch_launch_documents(void *observer);
*/
import "C"

import (
	"runtime/cgo"
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Only a second instance runs AppKit inside application.New. Its temporary
// Wails delegate handles URL schemes but not Finder's open-documents event.
// The primary returns before AppKit launches, retaining its normal delegate.
func newApplication(options application.Options) *application.App {
	single := options.SingleInstance
	documents := make(launchDocuments)
	single.AdditionalData = documents
	onLaunch := single.OnSecondInstanceLaunch
	single.OnSecondInstanceLaunch = func(data application.SecondInstanceData) {
		data.Args = launchDocuments(data.AdditionalData).appendTo(data.Args)
		onLaunch(data)
	}
	handle := cgo.NewHandle(documents)
	defer handle.Delete()
	observer := C.pkp_watch_launch_documents(C.uintptr_t(handle))
	defer C.pkp_unwatch_launch_documents(observer)
	return application.New(options)
}

// Wails snapshots argv before the event loop but serializes AdditionalData
// afterwards. Number the file URLs to preserve Finder order across JSON maps.
type launchDocuments map[string]string

func (d launchDocuments) add(url string) {
	d["document."+strconv.Itoa(len(d))] = url
}

func (d launchDocuments) appendTo(args []string) []string {
	for i := range len(d) {
		url, ok := d["document."+strconv.Itoa(i)]
		if !ok {
			break
		}
		args = append(args, url)
	}
	return args
}

//export pkpLaunchDocument
func pkpLaunchDocument(handle C.uintptr_t, url *C.char) {
	cgo.Handle(handle).Value().(launchDocuments).add(C.GoString(url))
}

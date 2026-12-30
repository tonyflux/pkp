package main

/*
#cgo pkg-config: gtk4
#include <gtk/gtk.h>
#include <stdlib.h>

static void pkp_restart_dismissed(GObject *source, GAsyncResult *result, gpointer loop) {
    g_main_loop_quit(loop);
}

static void pkp_restart_failed(const char *message) {
    GtkAlertDialog *alert = gtk_alert_dialog_new("%s", message);
    GMainLoop *loop = g_main_loop_new(NULL, FALSE);
    gtk_alert_dialog_choose(alert, NULL, NULL, pkp_restart_dismissed, loop);
    g_main_loop_run(loop);
    g_main_loop_unref(loop);
    g_object_unref(alert);
}
*/
import "C"

import (
	"os"
	"syscall"
	"unsafe"
)

func waitForRestartParent() {}

// Exec drops Wails' D-Bus connection and preserves the private AppImage
// mount namespace, whose lifetime is tied to this process.
func launchRestart(exe string) error {
	return syscall.Exec("/proc/self/exe", []string{exe}, os.Environ())
}

func showRestartFailure(message string) {
	body := C.CString(message)
	defer C.free(unsafe.Pointer(body))
	C.pkp_restart_failed(body)
}

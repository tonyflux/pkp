// Command pkp-crash-monitor drains the desktop application's crash pipe
// without linking the window, playback or application services.
package main

import "github.com/tonyflux/pkp/internal/crashlog"

func main() {
	crashlog.RunMonitor()
}

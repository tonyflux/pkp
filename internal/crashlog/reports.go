package crashlog

import (
	"crypto/rand"
	"os"
	"path/filepath"
)

// Identify the originating run from the filename, even before the helper has
// written the header. PIDs can be reused and the helper can outlive its parent.
var startupMarker = "-startup-" + rand.Text()

// StartupReportSuffix identifies only this process's recoverable startup report.
func StartupReportSuffix() string { return startupMarker + ".log" }

// ReportDirs lists the same desktop and fallback directories used by the recorder.
func ReportDirs() []string {
	var dirs []string
	if dir, err := desktopDir(); err == nil && dir != "" {
		dirs = append(dirs, dir)
	}
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		dirs = append(dirs, filepath.Join(cache, "pkp", "crash-reports"))
	}
	return dirs
}

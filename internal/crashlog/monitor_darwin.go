package crashlog

import (
	"os"
	"path/filepath"

	"github.com/tonyflux/pkp/internal/appbundle"
)

// Only packaged apps carry a dedicated monitor. A bare binary or a dev
// bundle still runs its own monitor; never search PATH or adjacent folders.
func monitorExecutable(exe string) (string, error) {
	bundle, err := appbundle.Resolve(exe)
	if err != nil || bundle == "" {
		return exe, nil
	}
	helper := filepath.Join(bundle, "Contents", "Helpers", "pkp-crash-monitor")
	if resolved, err := filepath.EvalSymlinks(helper); err != nil || resolved != helper {
		return exe, nil
	}
	if info, err := os.Stat(helper); err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return exe, nil
	}
	return helper, nil
}

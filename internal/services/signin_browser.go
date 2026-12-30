package services

import "errors"

var errPortalUnconfirmed = errors.New("desktop portal did not confirm dispatch")

// Only the outcome crosses IPC. Launcher errors may include the authorization URL.
func signInLaunchResult(err error) string {
	switch {
	case err == nil:
		return "opened"
	case errors.Is(err, errPortalUnconfirmed):
		return "unknown"
	default:
		return "failed"
	}
}

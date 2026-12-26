//go:build !darwin

package services

// Explorer uses the shell link's icon; Linux uses the shared MIME database.
func ensureShortcutIcon(string, string, *Entry) {}

//go:build !windows && !darwin

package crashlog

func monitorExecutable(exe string) (string, error) { return exe, nil }

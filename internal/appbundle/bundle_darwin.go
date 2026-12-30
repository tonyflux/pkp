// Package appbundle locates the macOS application containing a native executable.
package appbundle

import (
	"path/filepath"
	"strings"
)

// Resolve follows aliases first. A bare executable has no bundle.
func Resolve(executable string) (string, error) {
	path, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", err
	}
	macOS := filepath.Dir(path)
	contents := filepath.Dir(macOS)
	bundle := filepath.Dir(contents)
	if filepath.Base(macOS) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.EqualFold(filepath.Ext(bundle), ".app") {
		return "", nil
	}
	return bundle, nil
}

//go:build !darwin

package services

import "os"

type shortcutIdentity struct{ origin string }
type shortcutVolume struct{}

func identifyShortcut(dir string, f *os.File, _ *shortcutVolume) (shortcutIdentity, error) {
	return shortcutIdentity{origin: shortcutOrigin(dir, f)}, nil
}

func (id shortcutIdentity) matches(saved string) bool { return id.origin == saved }
func (shortcutIdentity) legacyDevice(string) bool     { return false }

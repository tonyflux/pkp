//go:build (!darwin && !linux && !windows) || (darwin && !cgo)

package syncfs

import "os"

// The native recycle API is path-based and cannot bind the checked identity to
// the item it removes. Fail closed until a safe handle-based operation exists.
func trashSkill(root, name string, expectedRoot, expectedItem os.FileInfo) error {
	return ErrUnsupported
}

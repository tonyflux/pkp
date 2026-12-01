package syncfs

import (
	"os"
	"path/filepath"
	"strings"
)

// TrashSkill moves a previously confirmed direct child to the system trash.
// expectedRoot must describe the root directory and expectedItem the child itself
// (obtained with Lstat, including for symbolic links).
func TrashSkill(root, name string, expectedRoot, expectedItem os.FileInfo) error {
	if !filepath.IsAbs(root) || name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsRune(name, 0) || expectedRoot == nil || expectedItem == nil || !expectedRoot.IsDir() || expectedRoot.Mode()&os.ModeSymlink != 0 || isReparse(expectedRoot) {
		return ErrUnsafePath
	}
	return trashSkill(filepath.Clean(root), name, expectedRoot, expectedItem)
}

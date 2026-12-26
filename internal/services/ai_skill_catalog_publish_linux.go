package services

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func catalogOpenSkillFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
}

func catalogOpenDirectory(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY, 0)
}

func catalogOpenRoot(path string) (*os.Root, error) {
	dir, err := catalogOpenDirectory(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	// Open through the held descriptor, not the replaceable directory path.
	return os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", dir.Fd()))
}

func catalogPublish(root *os.File, from, to string) error {
	return publishNoReplace(root, from, root, to)
}

func publishNoReplace(src *os.File, from string, dst *os.File, to string) error {
	return unix.Renameat2(int(src.Fd()), from, int(dst.Fd()), to, unix.RENAME_NOREPLACE)
}

//go:build !darwin && !linux && !windows

package services

import (
	"errors"
	"os"
)

func catalogOpenSkillFile(root *os.Root, name string) (*os.File, error) {
	return nil, errors.New("skill inspection is unavailable on this platform")
}

func catalogOpenDirectory(path string) (*os.File, error) {
	return nil, errors.New("skill catalog is unavailable on this platform")
}

func catalogOpenRoot(path string) (*os.Root, error) {
	return nil, errors.New("skill catalog is unavailable on this platform")
}

func catalogPublish(root *os.File, from, to string) error {
	return publishNoReplace(root, from, root, to)
}

func publishNoReplace(src *os.File, from string, dst *os.File, to string) error {
	return errors.ErrUnsupported
}

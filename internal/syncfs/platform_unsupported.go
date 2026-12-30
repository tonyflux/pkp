//go:build (!darwin && !windows && !linux) || (darwin && !cgo)

package syncfs

import (
	"context"
	"io/fs"
	"os"
)

func FileVolumeUUID(*os.File) (string, bool, error)  { return "", false, ErrUnsupported }
func platformIdentity(path string) (Identity, error) { return Identity{}, ErrUnsupported }
func platformFile(info fs.FileInfo, path string) (string, string, error) {
	return "", "", ErrUnsupported
}
func platformVersion(_ context.Context, info fs.FileInfo, path string) string { return "" }
func isReparse(info fs.FileInfo) bool                                         { return info.Mode()&os.ModeSymlink != 0 }
func openNoFollow(path string) (*os.File, error)                              { return nil, ErrUnsupported }
func Trash(path string) error                                                 { return ErrUnsupported }
func Watch(ctx context.Context, root Identity, notify func()) (func(), error) {
	return nil, ErrUnsupported
}

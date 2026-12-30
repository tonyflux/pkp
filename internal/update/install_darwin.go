package update

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/tonyflux/pkp/internal/appbundle"
)

// InstallLockPath is per installed bundle, not per account/profile.
func InstallLockPath(bundle string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "pkp", "install-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(bundle))
	return filepath.Join(dir, hex.EncodeToString(digest[:])+".lock"), nil
}

// HoldInstallLock prevents new profiles from opening a bundle while it is replaced.
func HoldInstallLock() (func(), error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	bundle, err := appbundle.Resolve(executable)
	if err != nil {
		return nil, err
	}
	if bundle == "" {
		return func() {}, nil // The bare development binary is not replaceable.
	}
	path, err := InstallLockPath(bundle)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(fd, unix.LOCK_SH|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, fmt.Errorf("%w: %w", ErrInstallInProgress, err)
		}
		return nil, fmt.Errorf("lock install file: %w", err)
	}
	return func() { _ = unix.Close(fd) }, nil
}

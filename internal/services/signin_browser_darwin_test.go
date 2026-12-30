package services

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestQRSignInLauncherExitFailure(t *testing.T) {
	// A nonexistent path exercises open's exit status without opening a window.
	err := openSignInPage(context.Background(), filepath.Join(t.TempDir(), "missing"))
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatalf("expected a nonzero launcher exit, got %v", err)
	}
}

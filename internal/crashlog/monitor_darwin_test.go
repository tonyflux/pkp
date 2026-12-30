package crashlog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMonitorStaysInsideAppBundle(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	create := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	check := func(exe, want string) {
		t.Helper()
		if got, err := monitorExecutable(exe); err != nil || got != want {
			t.Fatalf("monitor for %q = %q, %v; want %q", exe, got, err, want)
		}
	}
	outside := create(filepath.Join(root, "Helpers", "pkp-crash-monitor"))
	bare := create(filepath.Join(root, "bin", "pkp"))
	check(bare, bare)
	contents := filepath.Join(root, "Renamed.app", "Contents")
	exe := create(filepath.Join(contents, "MacOS", "pkp"))
	check(exe, exe)
	dir := filepath.Join(contents, "Helpers")
	if err := os.Symlink(filepath.Dir(outside), dir); err != nil {
		t.Fatal(err)
	}
	check(exe, exe)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	helper := create(filepath.Join(dir, filepath.Base(outside)))
	check(exe, helper)
	if err := os.Chmod(helper, 0600); err != nil {
		t.Fatal(err)
	}
	check(exe, exe)
}

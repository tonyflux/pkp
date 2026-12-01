//go:build darwin && cgo

package syncfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrashSkillDarwinStaging(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(target, "keep"), "safe")
	path := filepath.Join(root, "link")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	ri, _ := os.Lstat(root)
	ii, _ := os.Lstat(path)
	want := errors.New("recycle failed")
	err := trashSkillDarwin(root, "link", ri, ii, func(stage string) error {
		info, e := os.Lstat(filepath.Join(stage, "link"))
		if e != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("link not staged intact: %v", e)
		}
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("missing failure: %v", err)
	}
	if info, e := os.Lstat(path); e != nil || !os.SameFile(info, ii) {
		t.Fatalf("link not restored: %v", e)
	}
	if body, e := os.ReadFile(filepath.Join(target, "keep")); e != nil || string(body) != "safe" {
		t.Fatalf("target damaged: %q %v", body, e)
	}
}

func TestTrashSkillDarwinRollbackCollisionReportsRecovery(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "skill")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	ri, _ := os.Lstat(root)
	ii, _ := os.Lstat(path)
	var recovery string
	err := trashSkillDarwin(root, "skill", ri, ii, func(stage string) error {
		recovery = filepath.Join(stage, "skill")
		if e := os.Mkdir(path, 0700); e != nil {
			t.Fatal(e)
		}
		return errors.New("recycle failed")
	})
	if err == nil || !strings.Contains(err.Error(), recovery) {
		t.Fatalf("missing recovery path: %v", err)
	}
	if info, e := os.Lstat(recovery); e != nil || !os.SameFile(info, ii) {
		t.Fatalf("original missing: %v", e)
	}
}

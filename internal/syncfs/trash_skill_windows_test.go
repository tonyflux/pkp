//go:build windows

package syncfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrashSkillWindowsRejectsReplacements(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "skill")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	ri, _ := os.Lstat(root)
	ii, _ := os.Lstat(path)
	if err := os.Rename(path, path+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	called := false
	err := trashSkillWindows(root, "skill", ri, ii, func(string) error { called = true; return nil })
	if !errors.Is(err, ErrUnstable) || called {
		t.Fatalf("replacement accepted: %v", err)
	}
	if _, err := os.Stat(path + "-old"); err != nil {
		t.Fatal(err)
	}
}

func TestTrashSkillWindowsFailedRecyclePreservesItem(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "skill")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	ri, _ := os.Lstat(root)
	ii, _ := os.Lstat(path)
	if !os.SameFile(ii, ii) {
		t.Fatal("cannot pin test item identity")
	}
	want := errors.New("recycle unavailable")
	var staged string
	err := trashSkillWindows(root, "skill", ri, ii, func(stage string) error {
		staged = filepath.Join(stage, "skill")
		if content, e := os.ReadFile(filepath.Join(staged, "SKILL.md")); e != nil || string(content) != "keep" {
			t.Fatalf("staged content: %q, %v", content, e)
		}
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("missing recycle failure: %v", err)
	}
	// If rollback is unavailable, the error identifies the retained item.
	if _, statErr := os.Stat(path); statErr != nil {
		if staged == "" || !strings.Contains(err.Error(), staged) {
			t.Fatalf("missing recovery path: %v", err)
		}
		if data, e := os.ReadFile(filepath.Join(staged, "SKILL.md")); e != nil || string(data) != "keep" {
			t.Fatalf("staged recovery missing: %q, %v", data, e)
		}
		return
	}
	if data, err := os.ReadFile(filepath.Join(path, "SKILL.md")); err != nil || string(data) != "keep" {
		t.Fatalf("rollback lost content: %q, %v", data, err)
	}
}

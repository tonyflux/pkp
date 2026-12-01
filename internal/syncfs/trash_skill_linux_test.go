//go:build linux

package syncfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrashSkillLinuxLinkAndDirectory(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(t.TempDir(), "data")
	t.Setenv("XDG_DATA_HOME", data)
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(target, "keep"), "safe")
	for _, name := range []string{"link", "directory"} {
		path := filepath.Join(root, name)
		if name == "link" {
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(path, "nested")); err != nil {
				t.Fatal(err)
			}
		}
		ri, _ := os.Lstat(root)
		ii, _ := os.Lstat(path)
		if err := TrashSkill(root, name, ri, ii); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(filepath.Join(data, "Trash", "files"))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, entry := range entries {
			trashed := filepath.Join(data, "Trash", "files", entry.Name())
			info, e := os.Lstat(trashed)
			if e != nil || !os.SameFile(ii, info) {
				continue
			}
			found = true
			metadata, e := os.ReadFile(filepath.Join(data, "Trash", "info", entry.Name()+".trashinfo"))
			if e != nil || !strings.Contains(string(metadata), "Path=") {
				t.Fatalf("missing metadata: %v", e)
			}
		}
		if !found {
			t.Fatal("original inode missing from trash")
		}
		if body, e := os.ReadFile(filepath.Join(target, "keep")); e != nil || string(body) != "safe" {
			t.Fatalf("target damaged: %q %v", body, e)
		}
	}
}

func TestTrashSkillLinuxRejectsReplacementsAndFailures(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "data"))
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
	if err := TrashSkill(root, "skill", ri, ii); !errors.Is(err, ErrUnstable) {
		t.Fatalf("replacement accepted: %v", err)
	}
	for _, name := range []string{"../skill", ".", "sub/skill", ""} {
		if err := TrashSkill(root, name, ri, ii); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	newInfo, _ := os.Lstat(path)
	oldRoot := root + "-old"
	if err := os.Rename(root, oldRoot); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(oldRoot) })
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := TrashSkill(root, "skill", ri, newInfo); !errors.Is(err, ErrRootChanged) {
		t.Fatalf("root replacement accepted: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(oldRoot, "skill")); err != nil {
		t.Fatal(err)
	}
}

func TestTrashSkillLinuxUnsafeTrashPreservesItem(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	trash := filepath.Join(data, "Trash")
	if err := os.Mkdir(trash, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(trash, 0777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "skill")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	ri, _ := os.Lstat(root)
	ii, _ := os.Lstat(path)
	if err := TrashSkill(root, "skill", ri, ii); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("unsafe trash accepted: %v", err)
	}
	if current, err := os.Lstat(path); err != nil || !os.SameFile(current, ii) {
		t.Fatalf("item not preserved: %v", err)
	}
}

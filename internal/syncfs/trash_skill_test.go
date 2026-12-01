package syncfs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTrashSkillRejectsInvalidBoundary(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "skill")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	ri, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	ii, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", "..", "../skill", "child/skill", "\x00"} {
		if err := TrashSkill(root, name, ri, ii); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	if err := TrashSkill("relative", "skill", ri, ii); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("relative root: %v", err)
	}
	if err := TrashSkill(root, "skill", nil, ii); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("nil root: %v", err)
	}
	if err := TrashSkill(root, "skill", ri, nil); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("nil item: %v", err)
	}
}

package services

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillRemovalConfirmationAndSettings(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root, other := t.TempDir(), t.TempDir()
	writeSkillTestFile(t, root, "example/SKILL.md", "---\nname: example\ndescription: test\n---\nbody")
	writeSkillTestFile(t, root, "keep/SKILL.md", "---\nname: keep\ndescription: test\n---\nkeep")
	writeSkillTestFile(t, other, "example/SKILL.md", "---\nname: example\ndescription: test\n---\nother")
	if _, err := service.SetAISkillsPath(root); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetAISkillEnabled("example", false); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetAISkillEnabled("keep", false); err != nil {
		t.Fatal(err)
	}
	settings, err := service.skillsSettingsLocked()
	if err != nil {
		t.Fatal(err)
	}
	settings.Installs = map[string]skillInstall{
		filepath.Join(root, "example"):  {Source: "owner/example"},
		filepath.Join(root, "keep"):     {Source: "owner/keep"},
		filepath.Join(other, "example"): {Source: "other/example"},
	}
	settings.DisabledByRoot[filepath.Clean(other)] = []string{"example"}
	if err := service.saveSkillsSettingsLocked(settings); err != nil {
		t.Fatal(err)
	}
	preview, err := service.AIPrepareSkillRemoval("example", root)
	if err != nil || preview.Name != "example" || preview.Link || preview.Token == "" {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil || preview.Path != filepath.Join(canonical, "example") {
		t.Fatalf("preview path: %+v, %v", preview, err)
	}
	moved := filepath.Join(t.TempDir(), "recoverable-example")
	move := func(gotRoot, name string, rootInfo, itemInfo os.FileInfo) error {
		if gotRoot != canonical || name != "example" {
			t.Fatalf("wrong removal target: %q %q", gotRoot, name)
		}
		rootNow, err := os.Stat(gotRoot)
		if err != nil || !os.SameFile(rootNow, rootInfo) {
			t.Fatal("wrong root identity")
		}
		itemNow, err := os.Lstat(filepath.Join(gotRoot, name))
		if err != nil || !os.SameFile(itemNow, itemInfo) {
			t.Fatal("wrong item identity")
		}
		return os.Rename(filepath.Join(gotRoot, name), moved)
	}
	result, err := service.trashSkill(preview.Token, move)
	if err != nil || len(result.Skills) != 1 || result.Skills[0].Name != "keep" || result.Skills[0].Enabled {
		t.Fatalf("removal result: %+v, %v", result, err)
	}
	if data, err := os.ReadFile(filepath.Join(moved, "SKILL.md")); err != nil || !strings.Contains(string(data), "body") {
		t.Fatalf("moved content: %q, %v", data, err)
	}
	if _, err := service.trashSkill(preview.Token, move); err == nil {
		t.Fatal("reused removal confirmation")
	}
	settings, err = service.skillsSettingsLocked()
	if err != nil || len(settings.DisabledByRoot[root]) != 1 || settings.DisabledByRoot[root][0] != "keep" || len(settings.DisabledByRoot[other]) != 1 {
		t.Fatalf("wrong disabled state: %+v, %v", settings.DisabledByRoot, err)
	}
	if _, ok := settings.Installs[filepath.Join(root, "example")]; ok || len(settings.Installs) != 2 {
		t.Fatalf("wrong installation records: %+v", settings.Installs)
	}
}

func TestSkillRemovalRejectsChangedTargets(t *testing.T) {
	for _, change := range []string{"item", "root", "configured", "failure"} {
		t.Run(change, func(t *testing.T) {
			service := &DriveService{configDir: t.TempDir()}
			root := t.TempDir()
			writeSkillTestFile(t, root, "example/SKILL.md", "---\nname: example\ndescription: test\n---\noriginal")
			if _, err := service.SetAISkillsPath(root); err != nil {
				t.Fatal(err)
			}
			if _, err := service.AIPrepareSkillRemoval("../example", root); err == nil {
				t.Fatal("accepted traversal")
			}
			if _, err := service.AIPrepareSkillRemoval("example", root+"-stale"); err == nil {
				t.Fatal("accepted stale displayed root")
			}
			preview, err := service.AIPrepareSkillRemoval("example", root)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "item":
				if err := os.Rename(filepath.Join(root, "example"), filepath.Join(root, "original")); err != nil {
					t.Fatal(err)
				}
				writeSkillTestFile(t, root, "example/SKILL.md", "replacement")
			case "root":
				if err := os.Rename(root, root+"-old"); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(root + "-old") })
				writeSkillTestFile(t, root, "example/SKILL.md", "replacement")
			case "configured":
				if _, err := service.SetAISkillsPath(t.TempDir()); err != nil {
					t.Fatal(err)
				}
			}
			called := false
			_, err = service.trashSkill(preview.Token, func(string, string, os.FileInfo, os.FileInfo) error {
				called = true
				return errors.New("trash unavailable")
			})
			if err == nil || called != (change == "failure") {
				t.Fatalf("wrong removal outcome: called %v, err %v", called, err)
			}
			if change == "failure" && !strings.Contains(err.Error(), "trash unavailable") {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(root, "example")); err != nil {
				t.Fatalf("unexpected removal: %v", err)
			}
		})
	}
}

func TestSkillRemovalPreviewsSymbolicLinkWithoutFollowingIt(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root, target := t.TempDir(), t.TempDir()
	writeSkillTestFile(t, target, "SKILL.md", "---\nname: link\ndescription: test\n---\nkeep")
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := service.SetAISkillsPath(root); err != nil {
		t.Fatal(err)
	}
	preview, err := service.AIPrepareSkillRemoval("link", root)
	if err != nil || !preview.Link {
		t.Fatalf("link preview: %+v, %v", preview, err)
	}
	moved := filepath.Join(t.TempDir(), "link")
	_, err = service.trashSkill(preview.Token, func(root, name string, _, _ os.FileInfo) error {
		return os.Rename(filepath.Join(root, name), moved)
	})
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(moved); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link not moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "SKILL.md")); err != nil {
		t.Fatalf("link target was affected: %v", err)
	}
}

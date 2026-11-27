package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkillTestFile(t *testing.T, root, path, content string) {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAISkillsDiscoveryAndResources(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root := t.TempDir()
	writeSkillTestFile(t, root, "分析/SKILL.md", "---\nname: 分析\ndescription: >-\n  搜索资源并\n  阅读资料\n---\n# 指令\n")
	writeSkillTestFile(t, root, "分析/references/guide.txt", "参考资料")
	config, err := service.AISkillsSettings()
	if err != nil || config.Path != "" || len(config.Skills) != 0 {
		t.Fatalf("empty configuration: %#v, %v", config, err)
	}
	config, err = service.SetAISkillsPath(root)
	if err != nil || config.Path != root || len(config.Skills) != 1 || config.Skills[0].Name != "分析" || !strings.Contains(config.Skills[0].Description, "阅读资料") {
		t.Fatalf("discovery: %#v, %v", config, err)
	}
	service = &DriveService{configDir: service.configDir}
	config, err = service.AISkillsSettings()
	if err != nil || len(config.Skills) != 1 {
		t.Fatalf("persisted discovery: %#v, %v", config, err)
	}
	content, err := service.AIReadSkill("分析", "")
	if err != nil || !strings.Contains(content, "# 指令") {
		t.Fatalf("instructions: %q, %v", content, err)
	}
	content, err = service.AIReadSkill("分析", "references/guide.txt")
	if err != nil || content != "参考资料" {
		t.Fatalf("reference: %q, %v", content, err)
	}
	config, err = service.SetAISkillsPath("")
	if err != nil || config.Path != "" || len(config.Skills) != 0 {
		t.Fatalf("clearing: %#v, %v", config, err)
	}
	if _, err := service.AIReadSkill("分析", ""); err == nil {
		t.Fatal("read after clearing directory")
	}
}

func TestAISkillsRejectTraversalAndEscapingSymlinks(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root, outside := t.TempDir(), t.TempDir()
	writeSkillTestFile(t, root, "safe/SKILL.md", "---\nname: safe\ndescription: valid\n---\ninstructions\n")
	writeSkillTestFile(t, outside, "secret.txt", "secret-value")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "safe", "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := service.SetAISkillsPath(root); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../secret.txt", "sub/../SKILL.md", filepath.Join(outside, "secret.txt"), "escape"} {
		if content, err := service.AIReadSkill("safe", path); err == nil || strings.Contains(content, "secret-value") {
			t.Errorf("path %q: got %q, %v", path, content, err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AIReadSkill("outside", "secret.txt"); err == nil {
		t.Fatal("read through escaping skill directory symlink")
	}
}

func TestAISkillsMalformedMetadata(t *testing.T) {
	for _, tc := range []struct{ name, contents string }{
		{"missing", "plain text"},
		{"invalid-yaml", "---\nname: [\n---\ntext"},
		{"wrong-name", "---\nname: different\ndescription: valid\n---\ntext"},
		{"empty-description", "---\nname: empty-description\ndescription: ''\n---\ntext"},
		{"big", "---\nname: big\ndescription: " + strings.Repeat("x", 1025) + "\n---\ntext"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &DriveService{configDir: t.TempDir()}
			root := t.TempDir()
			writeSkillTestFile(t, root, tc.name+"/SKILL.md", tc.contents)
			config, err := service.SetAISkillsPath(root)
			if err == nil || !strings.Contains(err.Error(), tc.name) || len(config.Skills) != 0 {
				t.Fatalf("invalid installation: %#v, %v", config, err)
			}
			if _, err := service.AIReadSkill(tc.name, ""); err == nil {
				t.Fatal("read invalid installation")
			}
			if config, err := service.AISkillsSettings(); err == nil || config.Path != root {
				t.Fatalf("configured path after failure: %#v, %v", config, err)
			}
			if config, err := service.SetAISkillsPath(""); err != nil || config.Path != "" {
				t.Fatalf("clear after failure: %#v, %v", config, err)
			}
		})
	}
}

func TestAISkillsBoundFileSize(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root := t.TempDir()
	writeSkillTestFile(t, root, "safe/SKILL.md", "---\nname: safe\ndescription: valid\n---\ntext")
	writeSkillTestFile(t, root, "safe/large.txt", strings.Repeat("x", aiSkillFileLimit+1))
	if _, err := service.SetAISkillsPath(root); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AIReadSkill("safe", "large.txt"); err == nil {
		t.Fatal("oversized resource accepted")
	}
}

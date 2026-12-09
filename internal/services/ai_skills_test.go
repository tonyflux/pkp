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
func discoverAISkills(path string) (AISkillsConfig, error) {
	return discoverAISkillsWithSettings(skillsSettings{Path: path})
}

func TestAISkillsInspectionNoRecordAndUnknown(t *testing.T) {
	root := t.TempDir()
	writeSkillTestFile(t, root, "local/SKILL.md", "---\nname: local\ndescription: local\n---\nbody")
	writeSkillTestFile(t, root, "recorded/SKILL.md", "---\nname: recorded\ndescription: recorded\n---\nbody")
	if err := os.Symlink("missing", filepath.Join(root, "recorded", "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	settings := skillsSettings{Path: root, Installs: map[string]skillInstall{filepath.Join(root, "recorded"): {Source: "owner/repo", Digest: "digest"}}}
	config, err := discoverAISkillsWithSettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range config.Skills {
		if skill.Change != "unknown" {
			t.Fatalf("uninspected skill: %+v", skill)
		}
	}
	settings.Inspect = true
	config, err = discoverAISkillsWithSettings(settings)
	if err != nil || len(config.Skills) != 2 {
		t.Fatalf("inspection: %+v, %v", config, err)
	}
	for _, skill := range config.Skills {
		switch skill.Name {
		case "local":
			if skill.Change != "no_record" {
				t.Fatalf("local skill: %+v", skill)
			}
		case "recorded":
			if skill.Change != "unknown" || skill.Source != "owner/repo" {
				t.Fatalf("unverifiable skill: %+v", skill)
			}
		default:
			t.Fatalf("unexpected skill: %+v", skill)
		}
	}
	if err := os.Remove(filepath.Join(root, "recorded", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	config, err = discoverAISkillsWithSettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range config.Skills {
		if skill.Name == "recorded" && (skill.Change != "unknown" || skill.Source != "owner/repo") {
			t.Fatalf("unreadable skill: %+v", skill)
		}
	}
}

func TestAISkillsDiscoveryAndResources(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root := t.TempDir()
	writeSkillTestFile(t, root, "分析/SKILL.md", "---\nname: 分析\ndescription: >-\n  搜索资源并\n  阅读资料\n---\n# 指令\n")
	writeSkillTestFile(t, root, "分析/references/guide.txt", "参考资料")
	config, err := service.AISkillsSettings()
	if err != nil || config.Path != filepath.Join(service.configDir, "skills") || len(config.Skills) != 0 {
		t.Fatalf("default configuration: %#v, %v", config, err)
	}
	if info, err := os.Stat(config.Path); err != nil || !info.IsDir() {
		t.Fatalf("default skills directory: %#v, %v", info, err)
	}
	defaultPath := config.Path
	writeSkillTestFile(t, defaultPath, "default/SKILL.md", "---\nname: default\ndescription: default skill\n---\ninstructions")
	config, err = service.AISkillsSettings()
	if err != nil || len(config.Skills) != 1 || config.Skills[0].Name != "default" {
		t.Fatalf("default discovery: %#v, %v", config, err)
	}
	if content, err := service.AIReadSkill("default", ""); err != nil || !strings.Contains(content, "instructions") {
		t.Fatalf("default skill read: %q, %v", content, err)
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
	if err != nil || config.Path != defaultPath || len(config.Skills) != 1 || config.Skills[0].Name != "default" {
		t.Fatalf("restoring default on empty path: %#v, %v", config, err)
	}
	service = &DriveService{configDir: service.configDir}
	if config, err := service.AISkillsSettings(); err != nil || config.Path != defaultPath || len(config.Skills) != 1 || config.Skills[0].Name != "default" {
		t.Fatalf("restored default did not persist: %#v, %v", config, err)
	}
	if content, err := service.AIReadSkill("default", ""); err != nil || !strings.Contains(content, "instructions") {
		t.Fatalf("read after restoring default directory: %q, %v", content, err)
	}
	if _, err := service.AIReadSkill("分析", ""); err == nil {
		t.Fatal("read custom skill after restoring default directory")
	}
}

func TestAISkillsDefaultPathFailureCanBeOverridden(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	bad := filepath.Join(service.configDir, "skills")
	if err := os.WriteFile(bad, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AISkillsSettings(); err == nil {
		t.Fatal("accepted an invalid default root")
	}
	root := t.TempDir()
	if config, err := service.SetAISkillsPath(root); err != nil || config.Path != root {
		t.Fatalf("override after default failure: %#v, %v", config, err)
	}
}

func TestAISkillsRestoreDefaultPath(t *testing.T) {
	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, aiSkillsConfigFile), []byte(`{"path":"","disabled":["disabled"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	defaultPath := filepath.Join(configDir, "skills")
	writeSkillTestFile(t, defaultPath, "disabled/SKILL.md", "---\nname: disabled\ndescription: test\n---\ncontent")
	service := &DriveService{configDir: configDir}
	config, err := service.AISkillsSettings()
	if err != nil || config.Path != defaultPath || len(config.Skills) != 1 || config.Skills[0].Enabled {
		t.Fatalf("empty root did not auto-default: %#v, %v", config, err)
	}
	service = &DriveService{configDir: configDir}
	if config, err := service.AISkillsSettings(); err != nil || config.Path != defaultPath || len(config.Skills) != 1 || config.Skills[0].Enabled {
		t.Fatalf("default not persisted: %#v, %v", config, err)
	}
	custom := t.TempDir()
	if config, err := service.SetAISkillsPath(custom); err != nil || config.Path != custom {
		t.Fatalf("set custom root: %#v, %v", config, err)
	}
	config, err = service.SetAISkillsDefaultPath()
	if err != nil || config.Path != defaultPath || len(config.Skills) != 1 || config.Skills[0].Enabled {
		t.Fatalf("restore default from custom: %#v, %v", config, err)
	}
	if _, err := service.SetAISkillsPath(custom); err != nil {
		t.Fatal(err)
	}
	config, err = service.SetAISkillsPath("")
	if err != nil || config.Path != defaultPath || len(config.Skills) != 1 || config.Skills[0].Enabled {
		t.Fatalf("restore default with empty path: %#v, %v", config, err)
	}
	service = &DriveService{configDir: configDir}
	if config, err := service.AISkillsSettings(); err != nil || config.Path != defaultPath || len(config.Skills) != 1 || config.Skills[0].Enabled {
		t.Fatalf("restored default not persisted: %#v, %v", config, err)
	}
}

func TestAISkillsRestoreDefaultRejectsUnlistableRoot(t *testing.T) {
	configDir := t.TempDir()
	service := &DriveService{configDir: configDir}
	custom := t.TempDir()
	if _, err := service.SetAISkillsPath(custom); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(configDir, "skills")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= aiSkillCountLimit; i++ {
		f, err := os.CreateTemp(root, "entry-")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.SetAISkillsDefaultPath(); err == nil {
		t.Fatal("accepted an unlistable default root")
	}
	if _, err := service.SetAISkillsPath(""); err == nil {
		t.Fatal("accepted an unlistable default root via empty path")
	}
	if config, err := service.AISkillsSettings(); err != nil || config.Path != custom {
		t.Fatalf("failed restore changed settings: %#v, %v", config, err)
	}
}

func TestAISkillIgnoresEnabledMetadata(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root := t.TempDir()
	writeSkillTestFile(t, root, "example/SKILL.md", "---\nname: example\ndescription: valid\nenabled: auto\n---\ninstructions")
	config, err := service.SetAISkillsPath(root)
	if err != nil || len(config.Skills) != 1 || !config.Skills[0].Enabled || len(config.Problems) != 0 {
		t.Fatalf("discovery with unrelated metadata: %#v, %v", config, err)
	}
	if content, err := service.AIReadSkill("example", ""); err != nil || !strings.Contains(content, "instructions") {
		t.Fatalf("reading skill with unrelated metadata: %q, %v", content, err)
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
			if err != nil || len(config.Problems) != 1 || config.Problems[0] != tc.name || len(config.Skills) != 1 || !config.Skills[0].Enabled {
				t.Fatalf("invalid installation: %#v, %v", config, err)
			}
			if _, err := service.AIReadSkill(tc.name, ""); err == nil {
				t.Fatal("read invalid installation")
			}
			if config, err := service.AISkillsSettings(); err != nil || config.Path != root || len(config.Problems) != 1 {
				t.Fatalf("configured path after failure: %#v, %v", config, err)
			}
			if config, err := service.SetAISkillsPath(""); err != nil || config.Path != filepath.Join(service.configDir, "skills") || len(config.Problems) != 0 {
				t.Fatalf("restore default after failure: %#v, %v", config, err)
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

func TestAISkillsIgnoresImportStaging(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".pkp-skill-"+strings.Repeat("a", 64)), 0700); err != nil {
		t.Fatal(err)
	}
	writeSkillTestFile(t, root, "example/SKILL.md", "---\nname: example\ndescription: valid\n---\ntext")
	config, err := discoverAISkills(root)
	if err != nil || len(config.Skills) != 1 || config.Skills[0].Name != "example" {
		t.Fatalf("discovery with staging directory: %#v, %v", config, err)
	}
	if err := os.Mkdir(filepath.Join(root, ".pkp-skill-user"), 0700); err != nil {
		t.Fatal(err)
	}
	if config, err := discoverAISkills(root); err != nil || len(config.Problems) != 1 || config.Problems[0] != ".pkp-skill-user" {
		t.Fatalf("invalid directory was hidden: %#v, %v", config, err)
	}
}

func TestAISkillEnabledPersistenceAndBrokenDirectories(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root := t.TempDir()
	writeSkillTestFile(t, root, "good/SKILL.md", "---\nname: good\ndescription: valid\n---\ntext")
	writeSkillTestFile(t, root, "broken/SKILL.md", "invalid")
	config, err := service.SetAISkillsPath(root)
	if err != nil || len(config.Problems) != 1 || config.Problems[0] != "broken" {
		t.Fatalf("initial: %#v %v", config, err)
	}
	config, err = service.SetAISkillEnabled("broken", false)
	if err != nil || len(config.Problems) != 0 {
		t.Fatalf("disable: %#v %v", config, err)
	}
	service = &DriveService{configDir: service.configDir}
	config, err = service.AISkillsSettings()
	if err != nil || config.Path != root || len(config.Problems) != 0 || len(config.Skills) != 2 {
		t.Fatalf("persisted: %#v %v", config, err)
	}
	for _, skill := range config.Skills {
		if skill.Enabled != (skill.Name == "good") {
			t.Fatalf("wrong enabled state: %#v", config)
		}
	}
	config, err = service.SetAISkillEnabled("broken", true)
	if err != nil || len(config.Problems) != 1 || config.Problems[0] != "broken" {
		t.Fatalf("reenable: %#v %v", config, err)
	}
	if _, err = service.SetAISkillEnabled("../broken", false); err == nil {
		t.Fatal("accepted traversal")
	}
	if _, err = service.SetAISkillEnabled("good", false); err != nil {
		t.Fatal(err)
	}
	if _, err = service.SetAISkillsPath(root); err != nil {
		t.Fatal(err)
	}
	config, err = service.AISkillsSettings()
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range config.Skills {
		if skill.Name == "good" && skill.Enabled {
			t.Fatalf("path update lost disabled state: %#v", config)
		}
	}
}
func TestAISkillEnabledStateIsScopedToRoot(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	a, b := t.TempDir(), t.TempDir()
	for _, root := range []string{a, b} {
		writeSkillTestFile(t, root, "shared/SKILL.md", "---\nname: shared\ndescription: test\n---\ntext")
	}
	if _, err := service.SetAISkillsPath(a); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetAISkillEnabled("shared", false); err != nil {
		t.Fatal(err)
	}
	config, err := service.SetAISkillsPath(b)
	if err != nil || len(config.Skills) != 1 || !config.Skills[0].Enabled {
		t.Fatalf("new root inherited disabled state: %+v, %v", config, err)
	}
	if _, err := service.SetAISkillEnabled("shared", false); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetAISkillEnabled("shared", true); err != nil {
		t.Fatal(err)
	}
	service = &DriveService{configDir: service.configDir}
	config, err = service.SetAISkillsPath(a)
	if err != nil || len(config.Skills) != 1 || config.Skills[0].Enabled {
		t.Fatalf("original root lost disabled state: %+v, %v", config, err)
	}
}

func TestAISkillLegacyDisabledStateFollowsOriginalRoot(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	a, b := t.TempDir(), t.TempDir()
	for _, root := range []string{a, b} {
		writeSkillTestFile(t, root, "shared/SKILL.md", "---\nname: shared\ndescription: test\n---\ntext")
	}
	if err := service.saveSkillsSettingsLocked(skillsSettings{Path: a, Disabled: []string{"shared"}}); err != nil {
		t.Fatal(err)
	}
	config, err := service.SetAISkillsPath(b)
	if err != nil || len(config.Skills) != 1 || !config.Skills[0].Enabled {
		t.Fatalf("legacy state followed new root: %+v, %v", config, err)
	}
	service = &DriveService{configDir: service.configDir}
	config, err = service.SetAISkillsPath(a)
	if err != nil || len(config.Skills) != 1 || config.Skills[0].Enabled {
		t.Fatalf("legacy state lost for original root: %+v, %v", config, err)
	}
}

func TestAISkillsRejectNonUTF8DirectoryName(t *testing.T) {
	root := t.TempDir()
	name := string([]byte{'b', 'a', 'd', 0xff})
	if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
		t.Skipf("filesystem does not support non-UTF-8 names: %v", err)
	}
	config, err := discoverAISkills(root)
	if err == nil || !strings.Contains(err.Error(), "rename or remove") || len(config.Skills) != 0 || len(config.Problems) != 0 {
		t.Fatalf("invalid name: %#v, %v", config, err)
	}
}

func TestSetAISkillsPathDiscoveryFailurePreservesSettings(t *testing.T) {
	service := &DriveService{configDir: t.TempDir()}
	root := t.TempDir()
	writeSkillTestFile(t, root, "good/SKILL.md", "---\nname: good\ndescription: valid\n---\ntext")
	if _, err := service.SetAISkillsPath(root); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetAISkillEnabled("good", false); err != nil {
		t.Fatal(err)
	}
	badRoot := t.TempDir()
	for i := 0; i <= aiSkillCountLimit; i++ {
		f, err := os.CreateTemp(badRoot, "entry-")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.SetAISkillsPath(badRoot); err == nil || !strings.Contains(err.Error(), "too many entries") {
		t.Fatalf("expected discovery error, got %v", err)
	}
	service = &DriveService{configDir: service.configDir}
	config, err := service.AISkillsSettings()
	if err != nil || config.Path != root || len(config.Skills) != 1 || config.Skills[0].Enabled {
		t.Fatalf("settings changed after failure: %#v, %v", config, err)
	}
}

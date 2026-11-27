package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"
	"gopkg.in/yaml.v3"
)

const (
	aiSkillsConfigFile   = "ai-skills.json"
	aiSkillFileLimit     = 1024 * 1024
	aiSkillCountLimit    = 256
	aiSkillMetadataLimit = 64 * 1024
)

type AISkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type AISkillsConfig struct {
	Path   string    `json:"path"`
	Skills []AISkill `json:"skills"`
}

// skillsPathLocked and setSkillsPathLocked use settingsMu to serialize the
// separate skills configuration along with the other service settings.
func (d *DriveService) skillsPathLocked() (string, error) {
	if d.configErr != nil {
		return "", errors.New("skills configuration is unavailable")
	}
	f, err := os.Open(filepath.Join(d.configDir, aiSkillsConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("cannot read skills configuration")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64*1024+1))
	if err != nil || len(data) > 64*1024 {
		return "", errors.New("cannot read skills configuration")
	}
	var config struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(data, &config) != nil || (config.Path != "" && !filepath.IsAbs(config.Path)) {
		return "", errors.New("invalid skills configuration")
	}
	return config.Path, nil
}

func (d *DriveService) setSkillsPathLocked(path string) error {
	if d.configErr != nil {
		return errors.New("skills configuration is unavailable")
	}
	data, err := json.Marshal(struct {
		Path string `json:"path"`
	}{path})
	if err != nil || len(data) > 64*1024 {
		return errors.New("invalid skills configuration")
	}
	if err := os.MkdirAll(d.configDir, 0o700); err != nil {
		return errors.New("cannot save skills configuration")
	}
	f, err := os.CreateTemp(d.configDir, ".ai-skills-*")
	if err != nil {
		return errors.New("cannot save skills configuration")
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil || os.Rename(f.Name(), filepath.Join(d.configDir, aiSkillsConfigFile)) != nil {
		return errors.New("cannot save skills configuration")
	}
	return nil
}

func (d *DriveService) AISkillsSettings() (AISkillsConfig, error) {
	if application.System.IsServer() {
		return AISkillsConfig{Skills: []AISkill{}}, nil
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	path, err := d.skillsPathLocked()
	if err != nil {
		return AISkillsConfig{Skills: []AISkill{}}, err
	}
	return discoverAISkills(path)
}

func (d *DriveService) SetAISkillsPath(path string) (AISkillsConfig, error) {
	if path != "" && application.System.IsServer() {
		return AISkillsConfig{}, errors.New("local skills are unavailable in server mode")
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	if path != "" {
		if !filepath.IsAbs(path) {
			return AISkillsConfig{}, errors.New("skills directory must be an absolute path")
		}
		path = filepath.Clean(path)
		root, err := os.OpenRoot(path)
		if err != nil {
			return AISkillsConfig{}, errors.New("cannot open skills directory")
		}
		root.Close()
	}
	if err := d.setSkillsPathLocked(path); err != nil {
		return AISkillsConfig{}, err
	}
	return discoverAISkills(path)
}

func discoverAISkills(path string) (AISkillsConfig, error) {
	config := AISkillsConfig{Path: path, Skills: []AISkill{}}
	if path == "" {
		return config, nil
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return config, errors.New("cannot open skills directory")
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return config, errors.New("cannot list skills directory")
	}
	entries, err := dir.ReadDir(aiSkillCountLimit + 1)
	dir.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return config, errors.New("cannot list skills directory")
	}
	if len(entries) > aiSkillCountLimit {
		return config, errors.New("too many entries in skills directory")
	}
	var broken []string
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		if !validAISkillName(entry.Name()) {
			broken = append(broken, fmt.Sprintf("%q", entry.Name()))
			continue
		}
		skillRoot, err := root.OpenRoot(entry.Name())
		if err != nil {
			broken = append(broken, fmt.Sprintf("%q", entry.Name()))
			continue
		}
		data, err := readAISkillFile(skillRoot, "SKILL.md")
		skillRoot.Close()
		if err != nil {
			broken = append(broken, fmt.Sprintf("%q", entry.Name()))
			continue
		}
		skill, err := parseAISkill(data, entry.Name())
		if err != nil {
			broken = append(broken, fmt.Sprintf("%q", entry.Name()))
			continue
		}
		config.Skills = append(config.Skills, skill)
	}
	if len(broken) != 0 {
		return config, fmt.Errorf("invalid or inaccessible SKILL.md metadata for skills: %s", strings.Join(broken, ", "))
	}
	return config, nil
}

func validAISkillName(name string) bool {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 64 || strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") || strings.Contains(name, "--") {
		return false
	}
	for _, r := range name {
		if r != '-' && !(unicode.IsLetter(r) && !unicode.IsUpper(r) && !unicode.IsTitle(r)) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func parseAISkill(data []byte, directory string) (AISkill, error) {
	if !utf8.Valid(data) {
		return AISkill{}, errors.New("skill is not UTF-8")
	}
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return AISkill{}, errors.New("missing skill frontmatter")
	}
	end := bytes.Index(data[4:], []byte("\n---\n"))
	if end < 0 && bytes.HasSuffix(data, []byte("\n---")) {
		end = len(data) - 4 - len("\n---")
	}
	if end < 0 || end > aiSkillMetadataLimit {
		return AISkill{}, errors.New("invalid skill frontmatter")
	}
	var skill AISkill
	if err := yaml.Unmarshal(data[4:4+end], &skill); err != nil {
		return AISkill{}, errors.New("invalid skill frontmatter")
	}
	if !validAISkillName(skill.Name) || skill.Name != directory || strings.TrimSpace(skill.Description) == "" || utf8.RuneCountInString(skill.Description) > 1024 {
		return AISkill{}, errors.New("invalid skill metadata")
	}
	return skill, nil
}

func readAISkillFile(root *os.Root, path string) ([]byte, error) {
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > aiSkillFileLimit {
		return nil, errors.New("skill file is inaccessible or too large")
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, errors.New("skill file is inaccessible")
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("skill file is not regular")
	}
	data, err := io.ReadAll(io.LimitReader(f, aiSkillFileLimit+1))
	if err != nil || len(data) > aiSkillFileLimit || !utf8.Valid(data) {
		return nil, errors.New("skill file is unreadable, too large, or not UTF-8")
	}
	return data, nil
}

func (d *DriveService) AIReadSkill(name, path string) (string, error) {
	if application.System.IsServer() {
		return "", errors.New("local skills are unavailable in server mode")
	}
	if !validAISkillName(name) {
		return "", errors.New("invalid skill name")
	}
	if path == "" {
		path = "SKILL.md"
	}
	if !filepath.IsLocal(path) || strings.Contains(path, "\\") {
		return "", errors.New("invalid skill resource path")
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." {
			return "", errors.New("invalid skill resource path")
		}
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	skillsPath, err := d.skillsPathLocked()
	if err != nil {
		return "", err
	}
	if skillsPath == "" {
		return "", errors.New("skills directory is not configured")
	}
	root, err := os.OpenRoot(skillsPath)
	if err != nil {
		return "", errors.New("cannot open skills directory")
	}
	defer root.Close()
	skillRoot, err := root.OpenRoot(name)
	if err != nil {
		return "", errors.New("skill is unavailable")
	}
	defer skillRoot.Close()
	metadata, err := readAISkillFile(skillRoot, "SKILL.md")
	if err != nil {
		return "", err
	}
	if _, err := parseAISkill(metadata, name); err != nil {
		return "", errors.New("invalid skill metadata")
	}
	if path == "SKILL.md" {
		return string(metadata), nil
	}
	data, err := readAISkillFile(skillRoot, path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

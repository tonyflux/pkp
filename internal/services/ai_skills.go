package services

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"
	"gopkg.in/yaml.v3"
)

const (
	aiSkillsConfigFile    = "ai-skills.json"
	aiSkillFileLimit      = 1024 * 1024
	aiSkillCountLimit     = 256
	aiSkillMetadataLimit  = 64 * 1024
	aiSkillsSettingsLimit = 16 * 1024 * 1024
)

type AISkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled" yaml:"-"`
	Source      string `json:"source" yaml:"-"`
	Revision    string `json:"revision" yaml:"-"`
	Change      string `json:"change" yaml:"-"`
}

type AISkillsConfig struct {
	Path     string    `json:"path"`
	Skills   []AISkill `json:"skills"`
	Problems []string  `json:"problems"`
}

type skillsSettings struct {
	Path           string                  `json:"path"`
	Disabled       []string                `json:"disabled,omitempty"`
	DisabledByRoot map[string][]string     `json:"disabledByRoot,omitempty"`
	Installs       map[string]skillInstall `json:"installs,omitempty"`
	Inspect        bool                    `json:"-"`
}

type skillInstall struct {
	Source   string `json:"source"`
	Revision string `json:"revision"`
	Digest   string `json:"digest"`
}

func skillFilesDigest(files map[string][]byte) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		fmt.Fprintf(h, "%d:%s:%d:%x", len(name), name, len(files[name]), sum)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func skillCurrentDigest(root *os.Root) (string, error) {
	var names []string
	count := 0
	var collect func(string) error
	collect = func(dir string) error {
		f, err := root.Open(dir + "/.")
		if err != nil {
			return err
		}
		entries, err := f.ReadDir(catalogFileLimit + 1 - count)
		f.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		count += len(entries)
		if count > catalogFileLimit {
			return errors.New("too many skill entries")
		}
		for _, entry := range entries {
			name := entry.Name()
			if dir != "." {
				name = dir + "/" + name
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return errors.New("skill contains a link")
			}
			if entry.IsDir() {
				if err := collect(name); err != nil {
					return err
				}
			} else if entry.Type().IsRegular() {
				names = append(names, name)
			} else {
				return errors.New("skill contains a special file")
			}
		}
		return nil
	}
	if err := collect("."); err != nil {
		return "", err
	}
	sort.Strings(names)
	h := sha256.New()
	var total int64
	for _, name := range names {
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > aiSkillFileLimit || total+info.Size() > catalogArchiveLimit {
			return "", errors.New("unverifiable skill file")
		}
		f, err := catalogOpenSkillFile(root, name)
		if err != nil {
			return "", err
		}
		opened, err := f.Stat()
		if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			f.Close()
			return "", errors.New("skill file changed")
		}
		fileHash := sha256.New()
		n, err := io.Copy(fileHash, io.LimitReader(f, aiSkillFileLimit+1))
		f.Close()
		if err != nil || n != info.Size() {
			return "", errors.New("skill file changed")
		}
		total += n
		fmt.Fprintf(h, "%d:%s:%d:%x", len(name), name, n, fileHash.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func skillProvenance(skill *AISkill, settings skillsSettings, skillRoot *os.Root) {
	skill.Change = "unknown"
	record, ok := settings.Installs[filepath.Join(filepath.Clean(settings.Path), skill.Name)]
	if !ok {
		skill.Change = "no_record"
		return
	}
	skill.Source, skill.Revision = record.Source, record.Revision
	if skillRoot == nil {
		return
	}
	digest, err := skillCurrentDigest(skillRoot)
	if err != nil {
		return
	}
	if digest == record.Digest {
		skill.Change = "unchanged"
	} else {
		skill.Change = "changed"
	}
}

// skillsPathLocked and setSkillsPathLocked use settingsMu to serialize the
// separate skills configuration along with the other service settings.
func (d *DriveService) skillsSettingsLocked() (skillsSettings, error) {
	var config skillsSettings
	if d.configErr != nil {
		return config, errors.New("skills configuration is unavailable")
	}
	f, err := os.Open(filepath.Join(d.configDir, aiSkillsConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, errors.New("cannot read skills configuration")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, aiSkillsSettingsLimit+1))
	if err != nil || len(data) > aiSkillsSettingsLimit {
		return config, errors.New("cannot read skills configuration")
	}
	if json.Unmarshal(data, &config) != nil || (config.Path != "" && !filepath.IsAbs(config.Path)) {
		return skillsSettings{}, errors.New("invalid skills configuration")
	}
	if len(config.Disabled) != 0 {
		if config.DisabledByRoot == nil {
			config.DisabledByRoot = make(map[string][]string)
		}
		// Legacy disabled names applied to whichever root was active when saved.
		if config.Path != "" {
			root := filepath.Clean(config.Path)
			config.DisabledByRoot[root] = append(config.DisabledByRoot[root], config.Disabled...)
			config.Disabled = nil
		}
	}
	return config, nil
}

func (d *DriveService) skillsPathLocked() (string, error) {
	config, err := d.skillsSettingsLocked()
	return config.Path, err
}

func (d *DriveService) setSkillsPathLocked(path string) error {
	config, err := d.skillsSettingsLocked()
	if err != nil {
		return err
	}
	config.Path = path
	return d.saveSkillsSettingsLocked(config)
}

func (d *DriveService) saveSkillsSettingsLocked(config skillsSettings) error {
	if d.configErr != nil {
		return errors.New("skills configuration is unavailable")
	}
	data, err := json.Marshal(config)
	if err != nil || len(data) > aiSkillsSettingsLimit {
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

// initDefaultSkillsLocked runs only while no explicit settings file exists.
func (d *DriveService) initDefaultSkillsLocked(settings skillsSettings) (skillsSettings, error) {
	_, err := os.Stat(filepath.Join(d.configDir, aiSkillsConfigFile))
	if err == nil {
		return settings, nil
	}
	if !errors.Is(err, os.ErrNotExist) || !filepath.IsAbs(d.configDir) {
		return skillsSettings{}, errors.New("skills configuration is unavailable")
	}
	settings, err = d.useDefaultSkillsLocked(settings)
	if err != nil {
		return skillsSettings{}, err
	}
	if err := d.saveSkillsSettingsLocked(settings); err != nil {
		return skillsSettings{}, err
	}
	return settings, nil
}

func (d *DriveService) useDefaultSkillsLocked(settings skillsSettings) (skillsSettings, error) {
	if !filepath.IsAbs(d.configDir) {
		return skillsSettings{}, errors.New("skills configuration is unavailable")
	}
	if err := os.MkdirAll(d.configDir, 0o700); err != nil {
		return skillsSettings{}, errors.New("cannot create skills directory")
	}
	settings.Path = filepath.Join(d.configDir, "skills")
	if err := os.Mkdir(settings.Path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return skillsSettings{}, errors.New("cannot create skills directory")
	}
	root, err := catalogOpenDirectory(settings.Path)
	if err != nil {
		return skillsSettings{}, errors.New("cannot open skills directory")
	}
	info, err := root.Stat()
	root.Close()
	if err != nil || !info.IsDir() {
		return skillsSettings{}, errors.New("skills path is not a directory")
	}
	return settings, nil
}

func (d *DriveService) AISkillsSettings() (AISkillsConfig, error) {
	return d.listAISkills(false)
}

func (d *DriveService) AIInspectSkills() (AISkillsConfig, error) {
	return d.listAISkills(true)
}

func (d *DriveService) listAISkills(inspect bool) (AISkillsConfig, error) {
	if application.System.IsServer() {
		return AISkillsConfig{Skills: []AISkill{}}, nil
	}
	d.settingsMu.Lock()
	// Snapshot the settings before reading any third-party files.
	settings, err := d.skillsSettingsLocked()
	if err == nil {
		settings, err = d.initDefaultSkillsLocked(settings)
	}
	d.settingsMu.Unlock()
	if err != nil {
		return AISkillsConfig{Skills: []AISkill{}}, err
	}
	settings.Inspect = inspect
	return discoverAISkillsWithSettings(settings)
}

func (d *DriveService) SetAISkillsDefaultPath() (AISkillsConfig, error) {
	if application.System.IsServer() {
		return AISkillsConfig{}, errors.New("local skills are unavailable in server mode")
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		return AISkillsConfig{}, err
	}
	if settings.Path != "" {
		return AISkillsConfig{}, errors.New("skills directory is already configured")
	}
	settings, err = d.useDefaultSkillsLocked(settings)
	if err != nil {
		return AISkillsConfig{}, err
	}
	if len(settings.Disabled) != 0 {
		if settings.DisabledByRoot == nil {
			settings.DisabledByRoot = make(map[string][]string)
		}
		root := filepath.Clean(settings.Path)
		settings.DisabledByRoot[root] = append(settings.DisabledByRoot[root], settings.Disabled...)
		settings.Disabled = nil
	}
	settings.Inspect = true
	config, err := discoverAISkillsWithSettings(settings)
	if err != nil {
		return config, err
	}
	if err := d.saveSkillsSettingsLocked(settings); err != nil {
		return AISkillsConfig{}, err
	}
	return config, nil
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
	}
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		return AISkillsConfig{}, err
	}
	if path != "" && settings.Path == "" && len(settings.Disabled) != 0 {
		if settings.DisabledByRoot == nil {
			settings.DisabledByRoot = make(map[string][]string)
		}
		settings.DisabledByRoot[path] = append(settings.DisabledByRoot[path], settings.Disabled...)
		settings.Disabled = nil
	}
	settings.Path = path
	settings.Inspect = true
	config, err := discoverAISkillsWithSettings(settings)
	if err != nil {
		return AISkillsConfig{}, err
	}
	if err := d.saveSkillsSettingsLocked(settings); err != nil {
		return AISkillsConfig{}, err
	}
	return config, nil
}

func (d *DriveService) SetAISkillEnabled(name string, enabled bool) (AISkillsConfig, error) {
	if application.System.IsServer() {
		return AISkillsConfig{}, errors.New("local skills are unavailable in server mode")
	}
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) || strings.ContainsAny(name, "/\x00") {
		return AISkillsConfig{}, errors.New("invalid skill directory name")
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		return AISkillsConfig{}, err
	}
	config, err := discoverAISkillsWithSettings(settings)
	if err != nil {
		return config, err
	}
	found := false
	for _, skill := range config.Skills {
		if skill.Name == name {
			found = true
			break
		}
	}
	if !found {
		return config, errors.New("skill directory is unavailable")
	}
	root := filepath.Clean(settings.Path)
	disabled := make([]string, 0, len(settings.DisabledByRoot[root])+1)
	for _, item := range settings.DisabledByRoot[root] {
		if item != name {
			disabled = append(disabled, item)
		}
	}
	if !enabled {
		disabled = append(disabled, name)
	}
	if settings.DisabledByRoot == nil {
		settings.DisabledByRoot = make(map[string][]string)
	}
	if len(disabled) == 0 {
		delete(settings.DisabledByRoot, root)
	} else {
		settings.DisabledByRoot[root] = disabled
	}
	if err := d.saveSkillsSettingsLocked(settings); err != nil {
		return config, err
	}
	settings.Inspect = true
	return discoverAISkillsWithSettings(settings)
}

func discoverAISkillsWithSettings(settings skillsSettings) (AISkillsConfig, error) {
	path := settings.Path
	config := AISkillsConfig{Path: path, Skills: []AISkill{}, Problems: []string{}}
	if path == "" {
		return config, nil
	}
	root, err := catalogOpenRoot(path)
	if err != nil {
		return config, errors.New("cannot open skills directory")
	}
	defer root.Close()
	return discoverAISkillsInRoot(settings, root)
}

func openAISkillRoot(root *os.Root, name string) (*os.Root, error) {
	// An intermediate component is opened as a directory, so a FIFO cannot block.
	return root.OpenRoot(name + "/.")
}

func discoverAISkillsInRoot(settings skillsSettings, root *os.Root) (AISkillsConfig, error) {
	path := settings.Path
	config := AISkillsConfig{Path: path, Skills: []AISkill{}, Problems: []string{}}
	disabled := make(map[string]bool, len(settings.DisabledByRoot[filepath.Clean(path)]))
	for _, name := range settings.DisabledByRoot[filepath.Clean(path)] {
		disabled[name] = true
	}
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
	addBroken := func(name string) {
		enabled := !disabled[name]
		skill := AISkill{Name: name, Enabled: enabled, Change: "unknown"}
		if settings.Inspect {
			skillProvenance(&skill, settings, nil)
		}
		config.Skills = append(config.Skills, skill)
		if enabled {
			config.Problems = append(config.Problems, name)
		}
	}
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		if !utf8.ValidString(entry.Name()) {
			return AISkillsConfig{Path: path, Skills: []AISkill{}, Problems: []string{}}, errors.New("skills directory contains a name that is not UTF-8; rename or remove that entry")
		}
		if token, ok := strings.CutPrefix(entry.Name(), ".pkp-skill-"); entry.IsDir() && ok && len(token) == 64 && strings.Trim(token, "0123456789abcdef") == "" {
			continue
		}
		if !validAISkillName(entry.Name()) {
			addBroken(entry.Name())
			continue
		}
		skillRoot, err := openAISkillRoot(root, entry.Name())
		if err != nil {
			addBroken(entry.Name())
			continue
		}
		data, err := readAISkillFile(skillRoot, "SKILL.md")
		if err != nil {
			skillRoot.Close()
			addBroken(entry.Name())
			continue
		}
		skill, err := parseAISkill(data, entry.Name())
		if err != nil {
			skillRoot.Close()
			addBroken(entry.Name())
			continue
		}
		skill.Change = "unknown"
		if settings.Inspect {
			skillProvenance(&skill, settings, skillRoot)
		}
		skillRoot.Close()
		skill.Enabled = !disabled[entry.Name()]
		config.Skills = append(config.Skills, skill)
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
	if !validAISkillName(skill.Name) || (directory != "" && skill.Name != directory) || strings.TrimSpace(skill.Description) == "" || utf8.RuneCountInString(skill.Description) > 1024 {
		return AISkill{}, errors.New("invalid skill metadata")
	}
	return skill, nil
}

func readAISkillFile(root *os.Root, path string) ([]byte, error) {
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > aiSkillFileLimit {
		return nil, errors.New("skill file is inaccessible or too large")
	}
	f, err := catalogOpenSkillFile(root, path)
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
	root, err := catalogOpenRoot(skillsPath)
	if err != nil {
		return "", errors.New("cannot open skills directory")
	}
	defer root.Close()
	skillRoot, err := openAISkillRoot(root, name)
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

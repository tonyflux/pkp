package services

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/syncfs"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type AISkillRemovalPreview struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	Path  string `json:"path"`
	Link  bool   `json:"link"`
}

type skillRemovalStage struct {
	owner      *DriveService
	expires    time.Time
	configured string
	root       string
	name       string
	rootInfo   os.FileInfo
	itemInfo   os.FileInfo
}

var skillRemovalStages = struct {
	sync.Mutex
	entries map[string]skillRemovalStage
}{entries: make(map[string]skillRemovalStage)}

func (d *DriveService) AIPrepareSkillRemoval(name, expectedRoot string) (AISkillRemovalPreview, error) {
	if application.System.IsServer() {
		return AISkillRemovalPreview{}, i18n.New("服务器模式不支持移除本机技能")
	}
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) || strings.ContainsAny(name, "/\x00") || !filepath.IsLocal(name) || filepath.Base(name) != name {
		return AISkillRemovalPreview{}, i18n.New("技能目录名称无效")
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		return AISkillRemovalPreview{}, err
	}
	if settings.Path == "" || settings.Path != expectedRoot {
		return AISkillRemovalPreview{}, i18n.New("技能目录已变化，请重新打开移除确认")
	}
	root, err := catalogOpenRoot(settings.Path)
	if err != nil {
		return AISkillRemovalPreview{}, i18n.New("无法打开技能目录")
	}
	defer root.Close()
	rootInfo, err := root.Stat(".")
	if err != nil {
		return AISkillRemovalPreview{}, i18n.New("无法检查技能目录")
	}
	canonical, err := filepath.EvalSymlinks(settings.Path)
	if err != nil {
		return AISkillRemovalPreview{}, i18n.New("无法解析技能目录")
	}
	canonicalInfo, err := os.Stat(canonical)
	if err != nil || !os.SameFile(rootInfo, canonicalInfo) {
		return AISkillRemovalPreview{}, i18n.New("技能目录已变化，请重新打开移除确认")
	}
	list, err := root.Open(".")
	if err != nil {
		return AISkillRemovalPreview{}, i18n.New("无法列出技能目录")
	}
	entries, readErr := list.ReadDir(aiSkillCountLimit + 1)
	list.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) || len(entries) > aiSkillCountLimit {
		return AISkillRemovalPreview{}, i18n.New("无法列出技能目录")
	}
	found := false
	for _, entry := range entries {
		if entry.Name() == name && (entry.IsDir() || entry.Type()&os.ModeSymlink != 0) {
			found = true
			break
		}
	}
	if !found {
		return AISkillRemovalPreview{}, i18n.New("技能目录不可用")
	}
	itemInfo, err := root.Lstat(name)
	if err != nil || (!itemInfo.IsDir() && itemInfo.Mode()&os.ModeSymlink == 0) {
		return AISkillRemovalPreview{}, i18n.New("技能目录已变化，请重新打开移除确认")
	}
	if !os.SameFile(itemInfo, itemInfo) {
		return AISkillRemovalPreview{}, i18n.New("无法确认技能目录身份")
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return AISkillRemovalPreview{}, err
	}
	token := hex.EncodeToString(random[:])
	now := time.Now()
	skillRemovalStages.Lock()
	oldest := ""
	for key, stage := range skillRemovalStages.entries {
		if !now.Before(stage.expires) {
			delete(skillRemovalStages.entries, key)
		} else if oldest == "" || stage.expires.Before(skillRemovalStages.entries[oldest].expires) {
			oldest = key
		}
	}
	if len(skillRemovalStages.entries) >= 16 {
		delete(skillRemovalStages.entries, oldest)
	}
	skillRemovalStages.entries[token] = skillRemovalStage{owner: d, expires: now.Add(10 * time.Minute), configured: settings.Path, root: canonical, name: name, rootInfo: rootInfo, itemInfo: itemInfo}
	skillRemovalStages.Unlock()
	return AISkillRemovalPreview{Token: token, Name: name, Path: filepath.Join(canonical, name), Link: itemInfo.Mode()&os.ModeSymlink != 0}, nil
}

func (d *DriveService) AITrashSkill(token string) (AISkillsConfig, error) {
	return d.trashSkill(token, syncfs.TrashSkill)
}

func (d *DriveService) trashSkill(token string, move func(string, string, os.FileInfo, os.FileInfo) error) (AISkillsConfig, error) {
	if application.System.IsServer() {
		return AISkillsConfig{}, i18n.New("服务器模式不支持移除本机技能")
	}
	skillRemovalStages.Lock()
	stage, ok := skillRemovalStages.entries[token]
	if ok && stage.owner == d {
		delete(skillRemovalStages.entries, token)
	}
	skillRemovalStages.Unlock()
	if !ok || stage.owner != d || !time.Now().Before(stage.expires) {
		return AISkillsConfig{}, i18n.New("移除确认已失效，请重新操作")
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		return AISkillsConfig{}, err
	}
	if settings.Path != stage.configured {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新打开移除确认")
	}
	root, err := catalogOpenRoot(settings.Path)
	if err != nil {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新打开移除确认")
	}
	defer root.Close()
	rootInfo, err := root.Stat(".")
	if err != nil || !os.SameFile(rootInfo, stage.rootInfo) {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新打开移除确认")
	}
	itemInfo, err := root.Lstat(stage.name)
	if err != nil || !os.SameFile(itemInfo, stage.itemInfo) {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新打开移除确认")
	}
	if err := move(stage.root, stage.name, stage.rootInfo, stage.itemInfo); err != nil {
		return AISkillsConfig{}, i18n.Errorf("移入系统回收站未完成：%w", err)
	}
	delete(settings.Installs, filepath.Join(filepath.Clean(settings.Path), stage.name))
	key := filepath.Clean(settings.Path)
	disabled := settings.DisabledByRoot[key][:0]
	for _, name := range settings.DisabledByRoot[key] {
		if name != stage.name {
			disabled = append(disabled, name)
		}
	}
	if len(disabled) == 0 {
		delete(settings.DisabledByRoot, key)
	} else {
		settings.DisabledByRoot[key] = disabled
	}
	if err := d.saveSkillsSettingsLocked(settings); err != nil {
		return AISkillsConfig{}, i18n.Errorf("技能已移入系统回收站，但设置未能保存：%w", err)
	}
	settings.Inspect = true
	config, err := discoverAISkillsWithSettings(settings)
	if err != nil {
		return AISkillsConfig{}, i18n.Errorf("技能已移入系统回收站，但列表未能刷新：%w", err)
	}
	return config, nil
}

package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/syncfs"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// AISkillUpdateStatus describes update availability for one catalog-installed skill.
type AISkillUpdateStatus struct {
	Name            string `json:"name"`
	Source          string `json:"source"`
	CurrentRevision string `json:"currentRevision"`
	LatestRevision  string `json:"latestRevision"`
	Status          string `json:"status"` // "up_to_date" | "update_available" | "error"
	Error           string `json:"error,omitempty"`
}

// AISkillUpgradePreview carries remote files, diff summary, and a one-time confirmation token.
type AISkillUpgradePreview struct {
	Token           string   `json:"token"`
	Name            string   `json:"name"`
	Source          string   `json:"source"`
	SourceURL       string   `json:"sourceURL"`
	CurrentRevision string   `json:"currentRevision"`
	Revision        string   `json:"revision"`
	Description     string   `json:"description"`
	Instructions    string   `json:"instructions"`
	License         string   `json:"license"`
	Files           []string `json:"files"`
	AddedFiles      []string `json:"addedFiles"`
	ChangedFiles    []string `json:"changedFiles"`
	RemovedFiles    []string `json:"removedFiles"`
	LocalChange     string   `json:"localChange"` // "unchanged" | "changed" | "unknown"
	UpToDate        bool     `json:"upToDate"`
	FilesUnchanged  bool     `json:"filesUnchanged"`
	TargetPath      string   `json:"targetPath"`
}

type skillUpgradeStage struct {
	owner               *DriveService
	expires             time.Time
	configured          string
	root                string
	name                string
	rootInfo            os.FileInfo
	itemInfo            os.FileInfo
	expectedSource      string
	expectedRevision    string
	expectedLocalDigest string
	files               map[string][]byte
	preview             AISkillUpgradePreview
}

var skillUpgradeStages = struct {
	sync.Mutex
	entries map[string]*skillUpgradeStage
}{entries: make(map[string]*skillUpgradeStage)}

type checkableSkill struct {
	name     string
	source   string
	origin   string
	revision string
}

// AICheckSkillUpdates compares catalog-installed skills in expectedRoot against upstream revisions.
func (d *DriveService) AICheckSkillUpdates(id, expectedRoot string) ([]AISkillUpdateStatus, error) {
	if application.System.IsServer() {
		return nil, i18n.New("服务器模式不支持检查本机技能更新")
	}
	d.settingsMu.Lock()
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		d.settingsMu.Unlock()
		return nil, err
	}
	if settings.Path == "" || settings.Path != expectedRoot {
		d.settingsMu.Unlock()
		return nil, i18n.New("技能目录已变化，请刷新后重试")
	}
	root, err := catalogOpenRoot(settings.Path)
	if err != nil {
		d.settingsMu.Unlock()
		return nil, i18n.New("无法打开技能目录")
	}
	settings.Inspect = true
	config, discoverErr := discoverAISkillsInRoot(settings, root)
	root.Close()
	d.settingsMu.Unlock()
	if discoverErr != nil {
		return nil, discoverErr
	}

	var checkable []checkableSkill
	for _, skill := range config.Skills {
		if skill.Source == "" {
			continue
		}
		origin := catalogOrigin(skill.Source)
		if origin == "" {
			continue
		}
		checkable = append(checkable, checkableSkill{
			name:     skill.Name,
			source:   skill.Source,
			origin:   origin,
			revision: skill.Revision,
		})
	}
	if len(checkable) == 0 {
		return []AISkillUpdateStatus{}, nil
	}

	ctx, done, err := d.startAICall(id)
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	ghClient := catalogClient()
	type cachedRev struct {
		rev string
		err error
	}
	ghCache := make(map[string]cachedRev)
	out := make([]AISkillUpdateStatus, 0, len(checkable))

	for _, item := range checkable {
		if ctx.Err() != nil {
			return nil, errAICancelled
		}
		var latest string
		var fetchErr error
		if item.origin == "github" {
			cached, ok := ghCache[item.source]
			if !ok {
				cached.rev, cached.err = catalogGitHubRevision(ctx, ghClient, item.source)
				ghCache[item.source] = cached
			}
			latest, fetchErr = cached.rev, cached.err
		} else {
			latest, fetchErr = catalogSiteRevision(ctx, item.source, item.name)
		}
		if ctx.Err() != nil {
			return nil, errAICancelled
		}
		entry := AISkillUpdateStatus{
			Name:            item.name,
			Source:          item.source,
			CurrentRevision: item.revision,
			LatestRevision:  latest,
		}
		if fetchErr != nil {
			entry.Status = "error"
			entry.Error = fetchErr.Error()
		} else if item.revision != "" && latest == item.revision {
			entry.Status = "up_to_date"
		} else {
			entry.Status = "update_available"
		}
		out = append(out, entry)
	}
	return out, nil
}

// AIPrepareSkillUpgrade fetches the latest upstream files for name, compares them with local files,
// and stages an upgrade preview for user inspection before applying.
func (d *DriveService) AIPrepareSkillUpgrade(id, name, expectedRoot string) (AISkillUpgradePreview, error) {
	if application.System.IsServer() {
		return AISkillUpgradePreview{}, i18n.New("服务器模式不支持升级本机技能")
	}
	if !validAISkillName(name) || !filepath.IsLocal(name) {
		return AISkillUpgradePreview{}, i18n.New("技能目录名称无效")
	}

	d.settingsMu.Lock()
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, err
	}
	if settings.Path == "" || settings.Path != expectedRoot {
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("技能目录已变化，请刷新后重试")
	}
	key := filepath.Join(filepath.Clean(settings.Path), name)
	record, ok := settings.Installs[key]
	if !ok || record.Source == "" {
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("该技能缺少安装来源记录，无法检查更新")
	}
	origin := catalogOrigin(record.Source)
	if origin == "" {
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("技能来源格式无效，无法检查更新")
	}
	root, err := catalogOpenRoot(settings.Path)
	if err != nil {
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("无法打开技能目录")
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		root.Close()
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("无法检查技能目录")
	}
	canonical, err := filepath.EvalSymlinks(settings.Path)
	if err != nil {
		root.Close()
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("无法解析技能目录")
	}
	canonicalInfo, err := os.Stat(canonical)
	if err != nil || !os.SameFile(rootInfo, canonicalInfo) {
		root.Close()
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("技能目录已变化，请刷新后重试")
	}
	itemInfo, err := root.Lstat(name)
	if err != nil {
		root.Close()
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("技能目录不可用")
	}
	if itemInfo.Mode()&os.ModeSymlink != 0 {
		root.Close()
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("符号链接技能不支持直接升级，请手动更新目标目录")
	}
	if !itemInfo.IsDir() || !os.SameFile(itemInfo, itemInfo) {
		root.Close()
		d.settingsMu.Unlock()
		return AISkillUpgradePreview{}, i18n.New("技能目录不可用")
	}
	var localHashes map[string][32]byte
	var localDigest string
	var hashErr error
	skillRoot, openErr := openAISkillRoot(root, name)
	if openErr != nil {
		hashErr = openErr
	} else {
		localHashes, localDigest, hashErr = skillFileHashes(skillRoot)
		skillRoot.Close()
	}
	root.Close()
	configured := settings.Path
	d.settingsMu.Unlock()

	localChange := "unknown"
	expectedLocalDigest := ""
	if hashErr == nil {
		expectedLocalDigest = localDigest
		if record.Digest != "" {
			if localDigest == record.Digest {
				localChange = "unchanged"
			} else {
				localChange = "changed"
			}
		}
	}

	ctx, done, err := d.startAICall(id)
	if err != nil {
		return AISkillUpgradePreview{}, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	var files map[string][]byte
	var license, sourceURL, revision string
	if origin == "github" {
		files, license, sourceURL, revision, err = catalogGitHub(ctx, record.Source, name)
	} else {
		files, license, sourceURL, revision, err = catalogSite(ctx, record.Source, name)
	}
	if err != nil {
		if ctx.Err() != nil {
			return AISkillUpgradePreview{}, errAICancelled
		}
		return AISkillUpgradePreview{}, err
	}
	if len(files["SKILL.md"]) > aiSkillFileLimit {
		return AISkillUpgradePreview{}, errors.New("SKILL.md exceeds size limit")
	}
	skill, err := parseAISkill(files["SKILL.md"], name)
	if err != nil {
		return AISkillUpgradePreview{}, err
	}

	names := make([]string, 0, len(files))
	for fileName := range files {
		names = append(names, fileName)
	}
	sort.Strings(names)

	added := []string{}
	changed := []string{}
	removed := []string{}
	if hashErr == nil {
		for _, fileName := range names {
			if oldSum, exists := localHashes[fileName]; !exists {
				added = append(added, fileName)
			} else if sha256.Sum256(files[fileName]) != oldSum {
				changed = append(changed, fileName)
			}
		}
		for fileName := range localHashes {
			if _, exists := files[fileName]; !exists {
				removed = append(removed, fileName)
			}
		}
		sort.Strings(removed)
	}

	newDigest := skillFilesDigest(files)
	filesUnchanged := record.Digest != "" && newDigest == record.Digest
	upToDate := filesUnchanged || (record.Digest == "" && record.Revision != "" && revision == record.Revision)

	// In monorepos, unrelated commits bump the repo revision even when this skill's files did not
	// change; sync the stored revision so subsequent batch checks stop flagging an update.
	if filesUnchanged && revision != "" && revision != record.Revision {
		d.settingsMu.Lock()
		if cur, err := d.skillsSettingsLocked(); err == nil && cur.Path == configured {
			if curRec, ok := cur.Installs[key]; ok && curRec.Source == record.Source && curRec.Digest == record.Digest {
				curRec.Revision = revision
				cur.Installs[key] = curRec
				_ = d.saveSkillsSettingsLocked(cur)
			}
		}
		d.settingsMu.Unlock()
	}

	preview := AISkillUpgradePreview{
		Name:            name,
		Source:          record.Source,
		SourceURL:       sourceURL,
		CurrentRevision: record.Revision,
		Revision:        revision,
		Description:     skill.Description,
		Instructions:    string(files["SKILL.md"]),
		License:         license,
		Files:           names,
		AddedFiles:      added,
		ChangedFiles:    changed,
		RemovedFiles:    removed,
		LocalChange:     localChange,
		UpToDate:        upToDate,
		FilesUnchanged:  filesUnchanged,
		TargetPath:      filepath.Join(canonical, name),
	}
	if upToDate {
		return preview, nil
	}

	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		return AISkillUpgradePreview{}, err
	}
	token := hex.EncodeToString(tokenBytes[:])
	preview.Token = token

	now := time.Now()
	skillUpgradeStages.Lock()
	oldest := ""
	for k, v := range skillUpgradeStages.entries {
		if !now.Before(v.expires) {
			delete(skillUpgradeStages.entries, k)
			continue
		}
		if oldest == "" || v.expires.Before(skillUpgradeStages.entries[oldest].expires) {
			oldest = k
		}
	}
	if len(skillUpgradeStages.entries) >= 8 {
		delete(skillUpgradeStages.entries, oldest)
	}
	skillUpgradeStages.entries[token] = &skillUpgradeStage{
		owner:               d,
		expires:             now.Add(10 * time.Minute),
		configured:          configured,
		root:                canonical,
		name:                name,
		rootInfo:            rootInfo,
		itemInfo:            itemInfo,
		expectedSource:      record.Source,
		expectedRevision:    record.Revision,
		expectedLocalDigest: expectedLocalDigest,
		files:               files,
		preview:             preview,
	}
	skillUpgradeStages.Unlock()
	return preview, nil
}

// AISkillUpgradeReadFile reads one UTF-8 file from a staged skill upgrade preview.
func (d *DriveService) AISkillUpgradeReadFile(token, name string) (string, error) {
	if application.System.IsServer() {
		return "", i18n.New("服务器模式不支持升级本机技能")
	}
	if !catalogSafePath(name) {
		return "", errors.New("invalid skill resource path")
	}
	skillUpgradeStages.Lock()
	defer skillUpgradeStages.Unlock()
	stage := skillUpgradeStages.entries[token]
	if stage == nil || stage.owner != d || !time.Now().Before(stage.expires) {
		return "", i18n.New("升级预览已失效，请重新检查更新")
	}
	data, ok := stage.files[name]
	if !ok || len(data) > aiSkillFileLimit || !utf8.Valid(data) {
		return "", errors.New("skill file is unavailable, too large, or not UTF-8")
	}
	return string(data), nil
}

// AIApplySkillUpgrade atomically replaces the installed skill with the staged upgrade and moves
// the previous folder to the system trash.
func (d *DriveService) AIApplySkillUpgrade(token string) (AISkillsConfig, error) {
	return d.applySkillUpgrade(token, syncfs.TrashSkill)
}

func (d *DriveService) applySkillUpgrade(token string, trashMove func(string, string, os.FileInfo, os.FileInfo) error) (AISkillsConfig, error) {
	if application.System.IsServer() {
		return AISkillsConfig{}, i18n.New("服务器模式不支持升级本机技能")
	}
	skillUpgradeStages.Lock()
	stage := skillUpgradeStages.entries[token]
	if stage != nil && stage.owner == d {
		delete(skillUpgradeStages.entries, token)
	}
	skillUpgradeStages.Unlock()
	if stage == nil || stage.owner != d || !time.Now().Before(stage.expires) {
		return AISkillsConfig{}, i18n.New("升级预览已失效，请重新检查更新")
	}

	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()

	settings, err := d.skillsSettingsLocked()
	if err != nil {
		return AISkillsConfig{}, err
	}
	if settings.Path == "" || settings.Path != stage.configured {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新检查更新")
	}
	key := filepath.Join(filepath.Clean(settings.Path), stage.name)
	record, ok := settings.Installs[key]
	if !ok || record.Source != stage.expectedSource || record.Revision != stage.expectedRevision {
		return AISkillsConfig{}, i18n.New("技能安装记录已变化，请重新检查更新")
	}

	root, err := catalogOpenRoot(settings.Path)
	if err != nil {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新检查更新")
	}
	defer root.Close()

	rootInfo, err := root.Stat(".")
	if err != nil || !os.SameFile(rootInfo, stage.rootInfo) {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新检查更新")
	}
	canonicalInfo, err := os.Stat(stage.root)
	if err != nil || !os.SameFile(canonicalInfo, rootInfo) {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新检查更新")
	}

	itemInfo, err := root.Lstat(stage.name)
	if err != nil || !itemInfo.IsDir() || itemInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(itemInfo, stage.itemInfo) {
		return AISkillsConfig{}, i18n.New("技能目录已变化，请重新检查更新")
	}

	if stage.expectedLocalDigest != "" {
		skillRoot, openErr := openAISkillRoot(root, stage.name)
		if openErr != nil {
			return AISkillsConfig{}, i18n.New("技能目录已变化，请重新检查更新")
		}
		_, curDigest, hashErr := skillFileHashes(skillRoot)
		skillRoot.Close()
		if hashErr != nil || curDigest != stage.expectedLocalDigest {
			return AISkillsConfig{}, i18n.New("技能目录已变化，请重新检查更新")
		}
	}

	dir, err := root.Open(".")
	if err != nil {
		return AISkillsConfig{}, i18n.New("无法打开技能目录")
	}
	defer dir.Close()

	var backupBytes [32]byte
	if _, err := rand.Read(backupBytes[:]); err != nil {
		return AISkillsConfig{}, err
	}
	// Both transient directories use .pkp-skill-<64-hex> so discoverAISkillsInRoot ignores them.
	tmp := ".pkp-skill-" + token
	backup := ".pkp-skill-" + hex.EncodeToString(backupBytes[:])

	defer root.RemoveAll(tmp)
	if err := writeCatalogFiles(root, tmp, stage.files); err != nil {
		return AISkillsConfig{}, err
	}

	if err := catalogPublish(dir, stage.name, backup); err != nil {
		return AISkillsConfig{}, i18n.Errorf("无法备份现有技能目录：%w", err)
	}
	if err := catalogPublish(dir, tmp, stage.name); err != nil {
		if rbErr := catalogPublish(dir, backup, stage.name); rbErr != nil {
			return AISkillsConfig{}, i18n.Errorf("升级未完成且未能恢复原技能（旧版本保留于 %s）：%w", filepath.Join(stage.root, backup), errors.Join(err, rbErr))
		}
		return AISkillsConfig{}, i18n.Errorf("升级未完成，已保留原技能：%w", err)
	}

	if settings.Installs == nil {
		settings.Installs = make(map[string]skillInstall)
	}
	settings.Installs[key] = skillInstall{
		Source:   stage.preview.Source,
		Revision: stage.preview.Revision,
		Digest:   skillFilesDigest(stage.files),
	}
	saveErr := d.saveSkillsSettingsLocked(settings)

	var trashErr error
	backupInfo, statErr := root.Lstat(backup)
	if statErr != nil {
		trashErr = statErr
	} else {
		trashErr = trashMove(stage.root, backup, rootInfo, backupInfo)
	}
	if trashErr != nil {
		if stage.preview.LocalChange == "unchanged" {
			_ = root.RemoveAll(backup)
			trashErr = nil
		} else {
			return AISkillsConfig{}, i18n.Errorf("技能已升级，但旧版本未能移入系统回收站（已保留于 %s）：%w", filepath.Join(stage.root, backup), trashErr)
		}
	}
	if saveErr != nil {
		return AISkillsConfig{}, i18n.Errorf("技能已升级，但安装记录未能保存：%w", saveErr)
	}

	settings.Inspect = true
	config, err := discoverAISkillsInRoot(settings, root)
	if err != nil {
		return AISkillsConfig{}, i18n.Errorf("技能已升级，但列表未能刷新：%w", err)
	}
	return config, nil
}

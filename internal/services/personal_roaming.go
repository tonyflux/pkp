package services

import (
	"context"
	"encoding/json"
	"maps"
	"strconv"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/i18n"
)

var (
	errRoamingDisable = i18n.New("本次运行已关闭自动同步，但未能保存。重启后可能恢复，请重试。")
	errRoamingSave    = i18n.New("无法保存同步设置，请检查本机存储权限后重试")
)

// Exactly these portable fields may cross the device boundary. The native
// subset is read locally, never accepted from the WebView.
const roamingWebFields = 14
const roamingFieldCount = roamingWebFields + 5

// Legacy snapshots predate sort direction. Do not relax the allowlist for
// any other missing field. A history-only device may have seeded no profile.
func validRoamingFields(values map[string]roamingValue) bool {
	_, asc := values["asc"]
	return len(values) == 0 || len(values) == roamingFieldCount || !asc && len(values) == roamingFieldCount-1
}

func webRoamingValue(k, v string) bool {
	switch k {
	case "theme":
		return v == "light" || v == "dark" || v == "system"
	case "layout":
		return v == "list" || v == "grid"
	case "skin":
		return v == "cobalt" || v == "teal" || v == "violet" || v == "amber" || v == "rose" || v == "graphite"
	case "sort":
		return v == "name" || v == "modified" || v == "size"
	case "asc", "reduceTransparency", "compact", "panel", "wrap":
		return v == "true" || v == "false"
	case "opacity", "seek":
		n, err := strconv.Atoi(v)
		return err == nil && strconv.Itoa(n) == v && (k == "opacity" && n >= 0 && n <= 100 || k == "seek" && n >= 1 && n <= 999)
	case "resume":
		return v == "ask" || v == "auto" || v == "start"
	case "speed":
		return v == "off" || v == "0.5" || v == "0.75" || v == "1" || v == "1.25" || v == "1.5" || v == "2"
	case "mode":
		return v == "sequential" || v == "shuffle" || v == "one" || v == "stop"
	}
	return false
}

func validRoamingValue(k, v string) bool {
	return validNativeRoamingValue(k, v) || webRoamingValue(k, v)
}

func validNativeRoamingValue(k, v string) bool {
	switch k {
	case "language":
		_, ok := i18n.Supported(v)
		return v == "" || ok
	case "quality":
		return validChoice(v)
	case "subtitles":
		var style SubtitleStyle
		if json.Unmarshal([]byte(v), &style) != nil || style.check() != nil {
			return false
		}
		encoded, _ := json.Marshal(style)
		return v == string(encoded)
	case "audioLanguage", "subtitleLanguage":
		return validTrackLanguage(v, k == "subtitleLanguage")
	}
	return false
}

type nativePreferences struct {
	language, quality, audioLanguage, subtitleLanguage string
	style                                              SubtitleStyle
}

func nativeRoamingValues(s LocalSettings) nativePreferences {
	return nativePreferences{s.Language, s.PlaybackQuality, s.AudioLanguage, s.SubtitleLanguage, s.SubtitleStyle}
}

func (v nativePreferences) fields() map[string]string {
	style, _ := json.Marshal(v.style)
	return map[string]string{"language": v.language, "quality": v.quality, "subtitles": string(style), "audioLanguage": v.audioLanguage, "subtitleLanguage": v.subtitleLanguage}
}

// Pin consent before waiting on a settings write. Switching the workspace
// cannot give the new account ownership of an earlier edit.
type nativeOwner struct {
	session    *accountSession
	login      string
	epoch      string
	generation uint64
}

func (d *DriveService) nativeOwner() nativeOwner {
	d.mu.RLock()
	defer d.mu.RUnlock()
	s := d.current
	if s == nil {
		return nativeOwner{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.rec.Roaming || d.loginChoice(s.rec) != "on" || s.client == nil || s.needsPassword {
		return nativeOwner{}
	}
	return nativeOwner{s, s.rec.PersonalLogin, s.rec.RoamingEpoch, s.cloudGeneration}
}

// Keep all portable edits in the same durable journal. The original web
// version (integer microseconds, safe in JS) survives clock promotion and
// deduplicates a WebView retry after a lost receipt.
type nativeJournal struct {
	Login       string                  `json:"login"`
	Epoch       string                  `json:"epoch"`
	Edits       map[string]roamingValue `json:"edits"`
	WebVersions map[string]int64        `json:"webVersions,omitempty"`
}

func (j nativeJournal) matches(rec accountRecord) bool {
	return j.Login == rec.PersonalLogin && j.Epoch == rec.RoamingEpoch
}

func (s *LocalSettings) journal(rec accountRecord) nativeJournal {
	if s.nativePending == nil {
		s.nativePending = make(map[string]nativeJournal)
	}
	j := s.nativePending[rec.Key]
	if !j.matches(rec) || j.Edits == nil {
		j = nativeJournal{Login: rec.PersonalLogin, Epoch: rec.RoamingEpoch, Edits: make(map[string]roamingValue)}
	}
	return j
}

func (s *LocalSettings) stageNativeChanges(rec accountRecord, before, after nativePreferences) {
	j := s.journal(rec)
	old := before.fields()
	for k, value := range after.fields() {
		if old[k] != value {
			last := max(j.Edits[k].Time, rec.RoamingEdits[k].Time, rec.RoamingSeen[k])
			j.Edits[k] = changedRoamingValue(value, roamingValue{Time: last})
		}
	}
	s.nativePending[rec.Key] = j
}

// On restart, restore only the original versions, never a new timestamp
// derived from the current (possibly another account's) global preferences.
func (d *DriveService) recordNativeChanges(s *accountSession, j nativeJournal, owner *nativeOwner) bool {
	d.accountsMu.Lock()
	defer d.accountsMu.Unlock()
	d.mu.RLock()
	s.mu.Lock()
	allowed := d.byKeyLocked(s.key) == s && (owner == nil || owner.generation == s.cloudGeneration)
	d.mu.RUnlock()
	if !allowed || !s.rec.Roaming || !j.matches(s.rec) || d.loginChoice(s.rec) != "on" || s.client == nil || s.needsPassword || d.shuttingDown() {
		s.mu.Unlock()
		return false
	}
	var edits map[string]roamingValue
	for k, v := range j.Edits {
		if v.Time <= max(s.rec.RoamingSeen[k], s.rec.RoamingEdits[k].Time) || !validRoamingValue(k, v.Value) {
			continue
		}
		if edits == nil {
			edits = make(map[string]roamingValue, len(s.rec.RoamingEdits)+len(j.Edits))
			maps.Copy(edits, s.rec.RoamingEdits)
		}
		edits[k] = v
	}
	if edits != nil {
		s.rec.RoamingEdits = edits
	}
	s.mu.Unlock()
	// Recovery feeds the imminent exchange; its ack saves the account.
	if edits != nil && owner != nil && d.saveAccountsLocked() != nil {
		d.log.Warn("PKP: account journal unavailable; native edits staged in settings.json")
	}
	return edits != nil
}

func emitNativeChanges(key string) {
	if app := application.Get(); app != nil {
		app.Event.Emit("personal:settings", key)
	}
}

// SetPersonalRoaming is separate from sign-in: an older approval never
// authorized automatic uploads, and turning sync off must work offline.
func (d *DriveService) SetPersonalRoaming(ctx context.Context, account string, on bool) (PersonalStatus, error) {
	s, err := d.personalAccount(ctx, account)
	if err != nil {
		return PersonalStatus{}, err
	}
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	if !d.isCurrent(s) || ctx.Err() != nil || d.shuttingDown() || d.appLock != nil && d.appLock.Locked() {
		return PersonalStatus{}, errLicenseIdentity
	}
	d.accountsMu.Lock()
	s.mu.Lock()
	if d.loginChoice(s.rec) != "on" || s.client == nil || s.needsPassword {
		s.mu.Unlock()
		d.accountsMu.Unlock()
		return PersonalStatus{}, errPersonalOff
	}
	epoch := s.rec.RoamingEpoch
	if on && !s.rec.Roaming {
		epoch = randomLocalID()
	}
	if !on {
		epoch = ""
		if s.personalCancel != nil {
			s.personalCancel()
		}
		s.rec.Roaming, s.rec.RoamingEpoch, s.rec.RoamingEdits = false, "", nil
		s.roamingRead = nil
	}
	s.mu.Unlock()
	file := d.accountsSnapshot()
	for i := range file.Accounts {
		if file.Accounts[i].Key == s.key {
			file.Accounts[i].Roaming, file.Accounts[i].RoamingEpoch = on, epoch
		}
	}
	if d.configErr != nil || d.writeAccounts(file) != nil {
		err = errRoamingSave
		if !on {
			if d.unsavedOptOuts == nil {
				d.unsavedOptOuts = make(map[string]bool)
			}
			d.unsavedOptOuts[s.key] = true
			err = errRoamingDisable
		}
	} else {
		d.unsavedOptOuts = nil
		s.mu.Lock()
		s.rec.Roaming, s.rec.RoamingEpoch = on, epoch
		s.mu.Unlock()
	}
	d.accountsMu.Unlock()
	d.emitAccounts()
	return d.personalStatus(s), err
}

// RecordPersonalChanges journals edits before the debounced network job.
// Merely switching to a different account never dirties its preferences.
func (d *DriveService) RecordPersonalChanges(ctx context.Context, account string, changes map[string]string, epoch string, versions map[string]int64) error {
	s, err := d.personalAccount(ctx, account)
	if err != nil {
		return err
	}
	if len(versions) != len(changes) || len(changes) == 0 {
		return errRoamingSave
	}
	latest := time.Now().Add(24 * time.Hour).UnixMicro()
	for k, v := range changes {
		if !webRoamingValue(k, v) || versions[k] <= 0 || versions[k] > latest {
			return errRoamingSave
		}
	}
	d.signInCommitMu.Lock()
	defer d.signInCommitMu.Unlock()
	d.native.mu.Lock()
	defer d.native.mu.Unlock()
	owner := d.nativeOwner()
	if owner.session != s || owner.epoch != epoch || ctx.Err() != nil || d.shuttingDown() || d.appLock != nil && d.appLock.Locked() {
		return errPersonalOff
	}
	rec := s.record()
	d.settingsMu.Lock()
	settings, err := d.readSettingsStrict()
	if err != nil {
		d.settingsMu.Unlock()
		return errRoamingSave
	}
	if err := settings.roamingJournalError(); err != nil {
		d.settingsMu.Unlock()
		return err
	}
	j := settings.journal(rec)
	if j.WebVersions == nil {
		j.WebVersions = make(map[string]int64, len(changes))
	}
	changed := false
	for k, v := range changes {
		version := versions[k]
		if version <= j.WebVersions[k] {
			continue
		}
		last := max(j.Edits[k].Time, rec.RoamingEdits[k].Time, rec.RoamingSeen[k])
		if version == 1 && last > 0 {
			// An unversioned legacy draft must not supersede a known choice.
			continue
		}
		j.Edits[k] = roamingValue{Value: v, Time: max(version*1000, last+1)}
		j.WebVersions[k] = version
		changed = true
	}
	if changed {
		settings.nativePending[rec.Key] = j
		err = d.writeSettings(settings)
	}
	d.settingsMu.Unlock()
	if err != nil {
		return errRoamingSave
	}
	// settings.json is the durable receipt. The next cloud ack persists
	// account watermarks; don't write a second file for each slider edit.
	d.recordNativeChanges(s, j, nil)
	return nil
}

type PlaybackSyncResult struct {
	HistoryChanged bool     `json:"historyChanged"`
	ClearedAt      string   `json:"clearedAt,omitempty"`
	Forgotten      []string `json:"forgotten,omitempty"`
}

func (result *PlaybackSyncResult) apply(log *playLog, history roamingHistory) error {
	var err error
	result.HistoryChanged, result.ClearedAt, result.Forgotten, err = log.applyRoamingChanges(history)
	if err != nil {
		return errRoamingSave
	}
	return nil
}

type PersonalSyncResult struct {
	Status      PersonalStatus    `json:"status"`
	Preferences map[string]string `json:"preferences"`
	PlaybackSyncResult
}

// SyncPersonal snapshots only PKP's own history. Official drive events and
// live URLs never enter the roaming document or the identity service.
func (d *DriveService) SyncPersonal(ctx context.Context, account string, web map[string]string) (PersonalSyncResult, error) {
	return d.syncPersonal(ctx, account, web, personalRoam)
}

// RecoverPersonal gives an explicit Sync Now enough time to verify a backlog.
func (d *DriveService) RecoverPersonal(ctx context.Context, account string, web map[string]string) (PersonalSyncResult, error) {
	return d.syncPersonal(ctx, account, web, personalRecovery)
}

func (d *DriveService) syncPersonal(ctx context.Context, account string, web map[string]string, mode personalMode) (PersonalSyncResult, error) {
	var result PersonalSyncResult
	if len(web) != roamingWebFields {
		return result, errRoamingSave
	}
	for k, v := range web {
		if !webRoamingValue(k, v) {
			return result, errRoamingSave
		}
	}
	status, err := d.withPersonal(ctx, account, mode, func(ctx context.Context, p *personalOp) error {
		log := p.s.playLog()
		if log == nil {
			return errLicenseIdentity
		}
		native, edits := p.before, p.edits
		values := native.fields()
		maps.Copy(values, web)
		merged, err := p.exchangeRoaming(ctx, values, edits, d.playbackSnapshot(p.s, log))
		if err != nil {
			return err
		}
		p.commit = func(commitCtx context.Context) error {
			if err := p.live(commitCtx); err != nil || d.appLock != nil && d.appLock.Locked() {
				return errLicenseIdentity
			}
			if err := d.applyNativeRoaming(p.s, native, edits, merged.Values); err != nil {
				if err == errRoamingJournal {
					return err
				}
				return errRoamingSave
			}
			result.Preferences = make(map[string]string, roamingWebFields)
			for k := range web {
				result.Preferences[k] = merged.Values[k].Value
			}
			// A failed preference commit must not consume a removal notice.
			return result.apply(log, merged.History)
		}
		return nil
	})
	if err != nil {
		return PersonalSyncResult{}, err
	}
	result.Status = status
	return result, nil
}

// Capture sub-step progress, including a pause or seek less than 15 seconds
// after the last save. Never sample a different account's player.
func (d *DriveService) playbackSnapshot(s *accountSession, log *playLog) roamingHistory {
	if d.player != nil {
		t := d.player.lastPlayed()
		if t.valid && t.account == s.key && !t.sampledAt.IsZero() {
			s.mu.RLock()
			if s.playLogLocked() == log && s.client != nil && s.rec.Roaming {
				log.mu.Lock()
				fresh := t.sampledAt.After(log.lastSample)
				log.mu.Unlock()
				if fresh {
					if _, err := log.progress(t, t.sampledAt); err != nil {
						d.log.Warn("PKP: live position could not be saved locally")
					}
				}
			}
			s.mu.RUnlock()
		}
	}
	return log.roamingSnapshot()
}

// SyncPlaybackHistory neither imports nor seeds global preferences for a
// background account. It never enables sign-in or creates a login credential.
func (d *DriveService) SyncPlaybackHistory(ctx context.Context, account string) (PlaybackSyncResult, error) {
	return d.syncPlaybackHistory(ctx, account, personalPlays)
}

func (d *DriveService) syncPlaybackHistory(ctx context.Context, account string, mode personalMode) (PlaybackSyncResult, error) {
	var result PlaybackSyncResult
	_, err := d.withPersonal(ctx, account, mode, func(ctx context.Context, p *personalOp) error {
		log := p.s.playLog()
		if log == nil {
			return errLicenseIdentity
		}
		merged, err := p.exchangeRoaming(ctx, nil, nil, d.playbackSnapshot(p.s, log))
		if err != nil {
			return err
		}
		p.commit = func(commitCtx context.Context) error {
			if err := p.live(commitCtx); err != nil || d.appLock != nil && d.appLock.Locked() {
				return errLicenseIdentity
			}
			return result.apply(log, merged.History)
		}
		return nil
	})
	return result, err
}

// A new local edit must follow the version already accepted on this device,
// even across restarts or when the writer's wall clock is ahead of ours.
func (d *DriveService) ackRoaming(s *accountSession, sent, merged map[string]roamingValue) error {
	d.accountsMu.Lock()
	defer d.accountsMu.Unlock()
	rec := s.record()
	var seen map[string]int64
	pending := rec.RoamingEdits
	for k, v := range merged {
		if v.Time > rec.RoamingSeen[k] {
			if seen == nil {
				seen = make(map[string]int64, len(merged))
				maps.Copy(seen, rec.RoamingSeen)
			}
			seen[k] = v.Time
		}
	}
	if seen == nil && len(sent) == 0 {
		return nil
	}
	if seen == nil {
		seen = rec.RoamingSeen
	}
	if len(pending) > 0 {
		pending = maps.Clone(pending)
		for k, edit := range pending {
			if edit == sent[k] {
				delete(pending, k)
			} else if edit.Time <= seen[k] {
				// Edited during the exchange: the renderer kept the live value.
				edit.Time = seen[k] + 1
				pending[k] = edit
			}
		}
	}
	s.mu.Lock()
	s.rec.RoamingEdits, s.rec.RoamingSeen = pending, seen
	s.mu.Unlock()
	if d.saveAccountsLocked() != nil {
		s.mu.Lock()
		s.rec.RoamingEdits, s.rec.RoamingSeen = rec.RoamingEdits, rec.RoamingSeen
		s.mu.Unlock()
		return errRoamingSave
	}
	return nil
}

// The journal uses copy-on-write, so the captured field versions stay stable
// while the request runs without any local locks.
func (d *DriveService) nativeSnapshot(account *accountSession) (nativePreferences, map[string]roamingValue, error) {
	d.native.mu.Lock()
	defer d.native.mu.Unlock()
	d.settingsMu.Lock()
	s, err := d.readSettingsStrict()
	d.settingsMu.Unlock()
	if err != nil {
		return nativePreferences{}, nil, err
	}
	if err := s.roamingJournalError(); err != nil {
		return nativePreferences{}, nil, err
	}
	if j, ok := s.nativePending[account.key]; ok {
		d.recordNativeChanges(account, j, nil)
	}
	return nativeRoamingValues(s), account.record().RoamingEdits, nil
}

func (d *DriveService) applyNativeRoaming(account *accountSession, before nativePreferences, sent, values map[string]roamingValue) error {
	var languageChanged bool
	defer func() {
		if languageChanged {
			state := d.ApplyLanguage()
			if app := application.Get(); app != nil {
				app.Event.Emit(EventLanguageState, state)
			}
		}
	}()
	d.native.mu.Lock()
	defer d.native.mu.Unlock()
	// Compare the version too: a local A → B → A is still a newer choice.
	rec := account.record()
	pending := rec.RoamingEdits
	d.settingsMu.Lock()
	s, err := d.readSettingsStrict()
	if err != nil {
		d.settingsMu.Unlock()
		return err
	}
	if err := s.roamingJournalError(); err != nil {
		d.settingsMu.Unlock()
		return err
	}
	current := nativeRoamingValues(s)
	if current.language == before.language && pending["language"] == sent["language"] {
		s.Language = values["language"].Value
	}
	if current.quality == before.quality && pending["quality"] == sent["quality"] {
		s.PlaybackQuality = values["quality"].Value
	}
	if current.audioLanguage == before.audioLanguage && pending["audioLanguage"] == sent["audioLanguage"] {
		s.AudioLanguage = values["audioLanguage"].Value
	}
	if current.subtitleLanguage == before.subtitleLanguage && pending["subtitleLanguage"] == sent["subtitleLanguage"] {
		s.SubtitleLanguage = values["subtitleLanguage"].Value
	}
	if current.style == before.style && pending["subtitles"] == sent["subtitles"] {
		_ = json.Unmarshal([]byte(values["subtitles"].Value), &s.SubtitleStyle)
	}
	// A concurrent edit can predate a fast remote clock. Stage the same
	// promotion as ackRoaming before an accounts.json failure can lose it.
	promoted := false
	if j := s.nativePending[account.key]; j.matches(rec) {
		for k, edit := range j.Edits {
			if edit == pending[k] && edit != sent[k] && edit.Time <= values[k].Time {
				edit.Time = values[k].Time + 1
				j.Edits[k] = edit
				promoted = true
			}
		}
	}
	if promoted || nativeRoamingValues(s) != current {
		err = d.writeSettings(s)
	}
	d.settingsMu.Unlock()
	if err != nil {
		return err
	}
	languageChanged = s.Language != current.language
	// The preferences are durable. Retain the observed clocks even if the
	// player needs a retry, or a concurrent edit could lose to clock skew.
	ackErr := d.ackRoaming(account, sent, values)
	if err := d.native.applyStyle(s.SubtitleStyle); err != nil {
		return err
	}
	return ackErr
}

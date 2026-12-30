package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestPersonalRoamingNativeDamagedJournalIsolation(t *testing.T) {
	f, d, id, _ := recoveryDevice(t)
	account := d.byKey(id)
	before, sent, err := d.nativeSnapshot(account)
	if err != nil {
		t.Fatal(err)
	}
	writes := len(f.writes)
	login := account.record().PersonalLogin
	for _, raw := range []string{
		`[ "<unrecognized>" ]`, `null`, `{"key": { "edits":"invalid" }}`,
		`{"key":{"login":"` + login + `","edits":{"quality":{"value":"bogus","time":1}}}}`,
		`{"key":{"login":"` + login + `","edits":{"quality":{"value":"720","time":1}},"webVersions":{"theme":1}}}`,
	} {
		data := `{"appLock":true,"appLockMethod":"password","appLockPassword":true,"usageStatsEnabled":false,"proxyMode":"direct","playbackQuality":"480","nativePending":` + raw + `}`
		if err := os.WriteFile(d.settingsPath(), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := d.SetParallelUploads(3); err != nil {
			t.Fatal("unrelated save failed", err)
		}
		s := d.LocalSettings()
		if s.settingsUnreadable || !s.AppLock || !s.AppLockPassword || s.AppLockMethod != lockMethodPassword || s.UsageStatsEnabled || s.ProxyMode != "direct" || s.PlaybackQuality != "480" || s.ParallelUploads != 3 {
			t.Fatal("bad journal changed core settings", s)
		}
		if out, err := json.Marshal(s); err != nil || bytes.Contains(out, []byte("nativePending")) || bytes.Contains(out, []byte(login)) {
			t.Fatal("damaged journal exposed to renderer", err)
		}
		if err := d.SetPlaybackQuality("720"); !errors.Is(err, errRoamingJournal) {
			t.Fatal("new journal entry overwrote bad data", err)
		}
		if _, err := d.SyncPersonal(t.Context(), id, roamingWeb()); !errors.Is(err, errRoamingJournal) || len(f.writes) != writes {
			t.Fatal("sync proceeded without a readable journal", err)
		}
		if _, err := d.SyncPlaybackHistory(t.Context(), id); !errors.Is(err, errRoamingJournal) || len(f.writes) != writes {
			t.Fatal("history synced with damaged journal", err)
		}
		if err := d.RecordPersonalChanges(t.Context(), id, map[string]string{"theme": "dark"}, account.record().RoamingEpoch, webVersions("theme")); !errors.Is(err, errRoamingJournal) {
			t.Fatal("web edit overwrote damaged journal", err)
		}
		if err := d.applyNativeRoaming(account, before, sent, nil); !errors.Is(err, errRoamingJournal) {
			t.Fatal("sync committed after journal damage", err)
		}
		if got, err := os.ReadFile(d.settingsPath()); err != nil || !bytes.Contains(got, []byte(`"nativePending":`+raw)) || d.LocalSettings().PlaybackQuality != "480" {
			t.Fatal("pending data changed", string(got), err)
		}
	}
	if err := os.WriteFile(d.settingsPath(), []byte(`{"usageStatsEnabled":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SyncPersonal(t.Context(), id, roamingWeb()); err != nil {
		t.Fatal("sync did not recover after repair", err)
	}
}

func TestPersonalRoamingNativeStaleQueuedOwner(t *testing.T) {
	_, d, id, _ := recoveryDevice(t)
	owner := d.nativeOwner()
	if owner.session == nil {
		t.Fatal("missing original owner")
	}
	commit := func(quality string) {
		t.Helper()
		if err := d.commitSettings(owner, func(s *LocalSettings) { s.PlaybackQuality = quality }, false); err != nil {
			t.Fatal(err)
		}
		if s := d.LocalSettings(); s.PlaybackQuality != quality || len(s.nativePending) != 0 {
			t.Fatal("stale queued edit resurrected an account journal", quality, s.nativePending)
		}
	}
	// A live re-login reuses the session but advances cloudGeneration.
	signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"})
	if d.byKey(id) != owner.session {
		t.Fatal("expected in-place re-login")
	}
	commit("480")
	owner = d.nativeOwner()
	if owner.session == nil {
		t.Fatal("lost roaming consent on re-login")
	}
	if _, err := d.RemoveAccount(id); err != nil {
		t.Fatal(err)
	}
	commit("720")
	again := signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	if again != id || d.byKey(id) == owner.session {
		t.Fatal("expected reused key with a new session")
	}
	if err := d.SetPlaybackQuality("1080"); err != nil {
		t.Fatal(err)
	}
	commit("480")
}

func TestPersonalRoamingNativeStrictRead(t *testing.T) {
	ctx := t.Context()
	f, d, id, _ := recoveryDevice(t)
	path := d.settingsPath()
	writes := len(f.writes)
	for _, data := range []string{`{"appLock":true,`, `{"appLock":true,"parallelUploads":"bad"}`, " null\n"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := d.SyncPersonal(ctx, id, roamingWeb()); !errors.Is(err, errRoamingSave) || len(f.writes) != writes {
			t.Fatalf("unreadable settings seeded cloud preferences: %v", err)
		}
		if err := d.SetPlaybackQuality("720"); err == nil {
			t.Fatal("saved a preference over a damaged file")
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != data {
			t.Fatal("damaged file replaced", string(got), err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SyncPersonal(ctx, id, roamingWeb()); !errors.Is(err, errRoamingSave) || len(f.writes) != writes {
		t.Fatal("read error treated as missing", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".offline", path); err == nil {
		if _, err := d.SyncPersonal(ctx, id, roamingWeb()); !errors.Is(err, errRoamingSave) || len(f.writes) != writes {
			t.Fatal("dangling settings link treated as a new installation", err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.SyncPersonal(ctx, id, roamingWeb()); err != nil {
		t.Fatal("missing settings should allow initial synchronization", err)
	}
}

func TestPersonalRoamingNativeStrictCommitAndStyleRetry(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	var damage atomic.Bool
	var path string
	const broken = `{"appLock":true,"usageStatsEnabled":false,`
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cloud-content/sibling-000" && damage.CompareAndSwap(true, false) {
			if err := os.WriteFile(path, []byte(broken), 0600); err != nil {
				t.Error(err)
			}
		}
		f.serveDrive(w, r)
	})
	d, id := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	path = d.settingsPath()
	style := SubtitleStyle{Scale: 1.25, Raise: 24, Color: "#EFAA00"}
	future := time.Now().Add(time.Hour).UnixNano()
	seedRoamingSiblings(t, f, d, id, 1, func(int) roamingSnapshot {
		settings := d.LocalSettings()
		settings.SubtitleStyle = style
		fields := nativeRoamingValues(settings).fields()
		maps.Copy(fields, roamingWeb())
		values := make(map[string]roamingValue, len(fields))
		for key, v := range fields {
			values[key] = roamingValue{v, future}
		}
		return roamingSnapshot{Values: values}
	})
	attempts := 0
	d.native.setStyle = func(got SubtitleStyle) error {
		attempts++
		// A player callback may read the saved settings itself.
		if got != style || d.LocalSettings().SubtitleStyle != style {
			t.Fatal("player applied a style other than the committed one", got)
		}
		if attempts == 1 {
			return errors.New("mpv rejected sub-color")
		}
		return nil
	}
	damage.Store(true)
	if _, err := d.SyncPersonal(ctx, id, roamingWeb()); !errors.Is(err, errRoamingSave) || attempts != 0 {
		t.Fatal("accepted a corrupt settings file at commit", err, attempts)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != broken || len(d.byKey(id).record().RoamingSeen) != 0 {
		t.Fatal("replaced damaged file or acknowledged a failed commit", string(raw), err)
	}
	if err := os.WriteFile(path, []byte(`{"appLock":true,"usageStatsEnabled":false,"downloadDir":"/private/files"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SyncPersonal(ctx, id, roamingWeb()); !errors.Is(err, errRoamingSave) || attempts != 1 {
		t.Fatal("player rejection not surfaced", err, attempts)
	}
	if s := d.LocalSettings(); s.SubtitleStyle != style || !s.AppLock || s.UsageStatsEnabled || s.DownloadDir != "/private/files" {
		t.Fatal("native commit lost local choices", s)
	}
	// No further settings writes are possible. Retry only the player, once.
	if err := os.Mkdir(path+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := d.SyncPersonal(ctx, id, roamingWeb()); err != nil || attempts != 2 {
			t.Fatal("missing or redundant style retry", err, attempts)
		}
	}
	if err := d.SetSubtitleStyle(style); err != nil || attempts != 2 {
		t.Fatal("unchanged manual style caused a write", err, attempts)
	}
	if err := os.Remove(path + ".tmp"); err != nil {
		t.Fatal(err)
	}
	// A partial mpv failure also invalidates the previously applied style.
	other := style
	other.Raise++
	d.native.setStyle = func(got SubtitleStyle) error {
		attempts++
		if got == other {
			return errors.New("mpv accepted sub-pos but rejected sub-color")
		}
		return nil
	}
	if err := d.SetSubtitleStyle(other); err == nil || d.LocalSettings().SubtitleStyle != other {
		t.Fatal("manual style was not committed before player rejection", err)
	}
	if err := d.SetSubtitleStyle(style); err != nil || attempts != 4 {
		t.Fatal("returning to previous style left partial changes in mpv", err, attempts)
	}
}

func TestPersonalRoamingNativeAccountAndCommitOrder(t *testing.T) {
	ctx := t.Context()
	_, d, a, _ := recoveryDevice(t)
	b := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	server, _ := personalServer(t)
	d.opts.PersonalAPIURL = server.URL
	if _, err := d.SetPersonalLogin(ctx, b, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SwitchAccount(a); err != nil {
		t.Fatal(err)
	}
	started, proceed := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- d.updateSettings(func(s *LocalSettings) {
			s.PlaybackQuality = "720"
			close(started)
			<-proceed
		})
	}()
	select {
	case <-started:
	case err := <-first:
		t.Fatal("first edit did not reach commit", err)
	case <-time.After(3 * time.Second):
		close(proceed)
		t.Fatal("settings edit blocked")
	}
	// An account switch must not wait for settings.json, and the original
	// authorization must survive until the edit is journaled.
	switched := make(chan error, 1)
	go func() { _, err := d.SwitchAccount(b); switched <- err }()
	select {
	case err := <-switched:
		if err != nil {
			close(proceed)
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		close(proceed)
		t.Fatal("switch blocked on a settings write")
	}
	second := make(chan error, 1)
	go func() { second <- d.SetPlaybackQuality("1080") }()
	close(proceed)
	if err := errors.Join(<-first, <-second); err != nil {
		t.Fatal(err)
	}
	if x, y := d.byKey(a).record().RoamingEdits["quality"], d.byKey(b).record().RoamingEdits["quality"]; x.Value != "720" || y.Value != "1080" || d.LocalSettings().PlaybackQuality != y.Value {
		t.Fatal("edits attributed to the wrong account", x, y)
	}
}

func TestPersonalRoamingNativeJournalRestart(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	dir := t.TempDir()
	d, a := personalDevice(t, f, server, dir)
	if _, err := d.SetPersonalLogin(ctx, a, true); err != nil {
		t.Fatal(err)
	}
	if err := d.SetPlaybackQuality("480"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SyncPersonal(ctx, a, roamingWeb()); err != nil {
		t.Fatal(err)
	}
	b := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	other, _ := personalServer(t)
	d.opts.PersonalAPIURL = other.URL
	if _, err := d.SetPersonalLogin(ctx, b, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SwitchAccount(a); err != nil {
		t.Fatal(err)
	}
	blocked := d.accountsPath() + ".tmp"
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := d.updateSettings(func(s *LocalSettings) {
		s.PlaybackQuality, s.AudioLanguage = "720", "ja"
	}); err != nil {
		t.Fatal(err)
	}
	aEdit := d.byKey(a).record().RoamingEdits["quality"]
	if _, err := d.SwitchAccount(b); err != nil {
		t.Fatal(err)
	}
	if err := d.SetPlaybackQuality("1080"); err != nil {
		t.Fatal(err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	d, _ = personalDevice(t, f, server, dir)
	if _, err := d.SwitchAccount(b); err != nil {
		t.Fatal(err)
	}
	if _, edits, err := d.nativeSnapshot(d.byKey(b)); err != nil || edits["quality"].Value != "1080" || edits["audioLanguage"].Time != 0 {
		t.Fatal("recovered another account's edits", edits, err)
	}
	if _, err := d.SwitchAccount(a); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SyncPersonal(ctx, a, roamingWeb()); err != nil {
		t.Fatal(err)
	}
	if got := d.LocalSettings(); got.PlaybackQuality != "720" || got.AudioLanguage != "ja" || d.byKey(a).record().RoamingSeen["quality"] != aEdit.Time {
		t.Fatal("old cloud settings or the other account replaced the original edit", got.PlaybackQuality, got.AudioLanguage)
	}
	if _, edits, err := d.nativeSnapshot(d.byKey(a)); err != nil || len(edits) != 0 {
		t.Fatal("acknowledged edits replayed", edits, err)
	}
}

func TestPersonalRoamingNativeJournalRevoked(t *testing.T) {
	for _, action := range []string{"roaming", "login"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			f, _ := newLicenseFixture(t)
			server, _ := personalServer(t)
			dir := t.TempDir()
			d, id := personalDevice(t, f, server, dir)
			if _, err := d.SetPersonalLogin(ctx, id, true); err != nil {
				t.Fatal(err)
			}
			if _, err := d.SyncPersonal(ctx, id, roamingWeb()); err != nil {
				t.Fatal(err)
			}
			blocked := d.accountsPath() + ".tmp"
			if err := os.Mkdir(blocked, 0700); err != nil {
				t.Fatal(err)
			}
			if err := d.SetPlaybackQuality("720"); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(blocked); err != nil {
				t.Fatal(err)
			}
			toggle := d.SetPersonalRoaming
			if action == "login" {
				toggle = d.SetPersonalLogin
			}
			for _, on := range []bool{false, true} {
				if _, err := toggle(ctx, id, on); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.ServiceShutdown(); err != nil {
				t.Fatal(err)
			}
			d, id = personalDevice(t, f, server, dir)
			if _, err := d.SyncPersonal(ctx, id, roamingWeb()); err != nil || d.LocalSettings().PlaybackQuality != AutoQuality {
				t.Fatal("replayed a native edit from a revoked consent", err)
			}
		})
	}
}

func TestPersonalRoamingNativeJournalLateEdit(t *testing.T) {
	f, d, id, _ := recoveryDevice(t)
	account := d.byKey(id)
	before, sent, err := d.nativeSnapshot(account)
	if err != nil {
		t.Fatal(err)
	}
	blocked := d.accountsPath() + ".tmp"
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.settingsPath()+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	if err := d.SetPlaybackQuality("480"); err == nil || d.LocalSettings().PlaybackQuality != before.quality || len(account.record().RoamingEdits) != 0 {
		t.Fatal("reported success or journaled an uncommitted edit", err)
	}
	if err := os.Remove(d.settingsPath() + ".tmp"); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"480", "720"} {
		if err := d.SetPlaybackQuality(v); err != nil {
			t.Fatal(err)
		}
	}
	future := time.Now().Add(time.Hour).UnixNano()
	values := make(map[string]roamingValue)
	for k, v := range before.fields() {
		values[k] = roamingValue{v, future}
	}
	if err := d.applyNativeRoaming(account, before, sent, values); !errors.Is(err, errRoamingSave) {
		t.Fatal("acknowledged without saving the account", err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	d = startAccounts(t, d.configDir, f.api, &memoryVault{})
	if _, edits, err := d.nativeSnapshot(d.byKey(id)); err != nil || edits["quality"].Value != "720" || edits["quality"].Time <= future {
		t.Fatal("late edit lost its new version across restart", edits, err)
	}
}

func TestPersonalRoamingNativeABA(t *testing.T) {
	_, d, id, _ := recoveryDevice(t)
	s := d.byKey(id)
	if err := d.SetPlaybackQuality("720"); err != nil {
		t.Fatal(err)
	}
	before, sent, err := d.nativeSnapshot(s)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour).UnixNano()
	values := make(map[string]roamingValue)
	for k, v := range before.fields() {
		values[k] = roamingValue{v, future}
	}
	values["quality"] = roamingValue{"1080", future}
	values["audioLanguage"] = roamingValue{"ja", future}
	for _, quality := range []string{"480", "720"} {
		if err := d.SetPlaybackQuality(quality); err != nil {
			t.Fatal(err)
		}
	}
	values["subtitles"] = roamingValue{`{"scale":1.2,"raise":5,"color":"#ABABAB"}`, future}
	d.native.setStyle = func(SubtitleStyle) error { return errors.New("mpv rejected sub-scale") }
	if err := d.applyNativeRoaming(s, before, sent, values); err == nil {
		t.Fatal("player failure hidden")
	}
	if got := d.LocalSettings(); got.PlaybackQuality != "720" || got.AudioLanguage != "ja" {
		t.Fatal("reverted a new choice or skipped an untouched field", got)
	}
	if edit := s.record().RoamingEdits["quality"]; edit.Value != "720" || edit.Time <= future {
		t.Fatal("reverted choice cannot survive the next exchange", edit)
	}
}

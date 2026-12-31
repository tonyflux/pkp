package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func webVersions(keys ...string) map[string]int64 {
	versions := make(map[string]int64, len(keys))
	for _, k := range keys {
		versions[k] = time.Now().UnixMicro()
	}
	return versions
}

func roamingWeb() map[string]string {
	return map[string]string{
		"theme": "system", "layout": "grid", "skin": "cobalt", "sort": "modified", "asc": "false", "opacity": "80", "reduceTransparency": "false",
		"compact": "false", "panel": "true", "wrap": "true", "resume": "ask", "speed": "off", "seek": "15", "mode": "sequential",
	}
}

func TestPersonalRoamingTwoDevices(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	dir := t.TempDir()
	a, first := personalDevice(t, f, server, dir)
	if _, err := a.SyncPersonal(ctx, first, roamingWeb()); !errors.Is(err, errPersonalOff) || f.cloudRequests() != 0 {
		t.Fatal("no consent", err)
	}
	if st, err := a.SetPersonalLogin(ctx, first, true); err != nil || !st.Roaming {
		t.Fatal(st, err)
	}
	manual := PersonalPreferences{Theme: "light", Layout: "list"}
	if _, err := a.BackupPreferences(ctx, first, manual); err != nil {
		t.Fatal(err)
	}
	web := roamingWeb()
	web["theme"], web["seek"], web["speed"], web["resume"], web["compact"] = "dark", "8", "1.5", "auto", "true"
	web["asc"] = "true"
	style := SubtitleStyle{Scale: 1.5, Raise: 10, Color: "#CAFE00"}
	if err := a.updateSettings(func(s *LocalSettings) {
		s.PlaybackQuality, s.SubtitleStyle, s.AudioLanguage, s.SubtitleLanguage = "720", style, "ja", "zh-Hans"
		s.ProxyHost, s.DownloadDir, s.AppLockPassword = "private.example.test", "/private/downloads", true
	}); err != nil {
		t.Fatal(err)
	}
	for i := range maxPlays {
		if err := a.byKey(first).playLog().opened(playRecord{FileID: fmt.Sprintf("file%d", i), Name: strings.Repeat("Z", 400) + ".mp4", Position: float64(i), Duration: 600, Thumbnail: "https://private.example.test/secret", PlayedAt: time.Unix(100000+int64(i), 0).UTC().Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.SyncPersonal(ctx, first, web); err != nil {
		t.Fatal(err)
	}
	writes := len(f.writes)
	b, second := personalDevice(t, f, server, t.TempDir())
	if _, err := b.SetPersonalLogin(ctx, second, true); err != nil {
		t.Fatal(err)
	}
	got, err := b.SyncPersonal(ctx, second, roamingWeb())
	if err != nil || !got.HistoryChanged || !maps.Equal(got.Preferences, web) || len(f.writes) != writes {
		t.Fatalf("fresh device overwrote defaults or failed to import: %+v %v", got, err)
	}
	if s := b.LocalSettings(); s.PlaybackQuality != "720" || s.AudioLanguage != "ja" || s.SubtitleLanguage != "zh-Hans" || s.SubtitleStyle != style || s.ProxyHost != "" || s.DownloadDir == "/private/downloads" || s.AppLockPassword {
		t.Fatal("unsafe or incomplete native prefs", s)
	}
	if list, err := b.LocalPlayHistory(second); err != nil || len(list) != 50 || list[0].FileID != "file49" || list[0].Thumbnail != "" {
		t.Fatal("missing history or leaked signed link", err)
	}
	if pos, err := b.PlaybackPosition(second, "file49"); err != nil || pos == nil || pos.Position != 49 {
		t.Fatal("resume did not use roaming", pos, err)
	}
	if err := b.ClearPlays(); err != nil {
		t.Fatal(err)
	}
	if err := b.RecordPersonalChanges(ctx, second, map[string]string{"theme": "light"}, got.Status.RoamingEpoch, webVersions("theme")); err != nil {
		t.Fatal(err)
	}
	if _, err = b.SyncPersonal(ctx, second, got.Preferences); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordPersonalChanges(ctx, first, map[string]string{"mode": "one"}, a.byKey(first).record().RoamingEpoch, webVersions("mode")); err != nil {
		t.Fatal(err)
	}
	f.failUpload = true
	if _, err := a.SyncPersonal(ctx, first, web); err == nil {
		t.Fatal("failed upload acknowledged")
	}
	f.failUpload = false
	if err := a.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	a, first = personalDevice(t, f, server, dir)
	got, err = a.SyncPersonal(ctx, first, web)
	if err != nil || got.Preferences["theme"] != "light" || got.Preferences["mode"] != "one" || !got.HistoryChanged || got.ClearedAt != b.byKey(second).playLog().cleared || got.ClearedAt == "" || len(a.byKey(first).playLog().list()) != 0 {
		t.Fatalf("lost offline edits or revived clear: %+v %v", got, err)
	}
	if old, err := a.RestorePreferences(ctx, first); err != nil || old != manual {
		t.Fatalf("manual backup: %+v, %v", old, err)
	}
	if len(f.files["user-a"]) != 4 {
		t.Fatalf("expected folder, credential, manual backup and one roaming file, got %v", f.files["user-a"])
	}
	for id, file := range f.files["user-a"] {
		if !strings.HasSuffix(file.Name, ".bin") {
			continue
		}
		data := f.data[id]
		if bytes.Contains(data, []byte("theme")) || bytes.Contains(data, []byte("zh-Hans")) {
			t.Fatal("plaintext document")
		}
		data[len(data)-1] ^= 1
		if _, err := b.SyncPersonal(ctx, second, web); !errors.Is(err, errPersonalDrive) || len(f.files["user-a"]) != 4 {
			t.Fatal("tamper accepted or overwritten", err)
		}
	}
}

func TestPersonalRoamingInheritsCloudClockAndLegacySort(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	dir := t.TempDir()
	d, id := personalDevice(t, f, server, dir)
	if _, err := d.SetPersonalLogin(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(3 * time.Hour).UnixNano()
	seedRoamingSiblings(t, f, d, id, 1, func(int) roamingSnapshot {
		legacy := nativeRoamingValues(d.LocalSettings()).fields()
		maps.Copy(legacy, roamingWeb())
		delete(legacy, "asc")
		legacy["theme"], legacy["sort"], legacy["quality"] = "light", "size", "720"
		values := make(map[string]roamingValue, len(legacy))
		for k, v := range legacy {
			values[k] = roamingValue{v, future}
		}
		return roamingSnapshot{Values: values}
	})
	local := roamingWeb()
	local["asc"] = "true"
	got, err := d.SyncPersonal(ctx, id, local)
	if err != nil || got.Preferences["asc"] != "true" || got.Preferences["sort"] != "size" || got.Preferences["theme"] != "light" {
		t.Fatal(got, err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	d, id = personalDevice(t, f, server, dir)
	if err := d.RecordPersonalChanges(ctx, id, map[string]string{"theme": "dark", "asc": "false"}, got.Status.RoamingEpoch, webVersions("theme", "asc")); err != nil {
		t.Fatal(err)
	}
	if err := d.SetPlaybackQuality("480"); err != nil {
		t.Fatal(err)
	}
	got, err = d.SyncPersonal(ctx, id, got.Preferences)
	if err != nil || got.Preferences["theme"] != "dark" || got.Preferences["asc"] != "false" || d.LocalSettings().PlaybackQuality != "480" {
		t.Fatal(got, err)
	}
	peer, key := personalDevice(t, f, server, t.TempDir())
	if _, err := peer.SetPersonalLogin(ctx, key, true); err != nil {
		t.Fatal(err)
	}
	got, err = peer.SyncPersonal(ctx, key, local)
	if err != nil || got.Preferences["theme"] != "dark" || got.Preferences["asc"] != "false" || peer.LocalSettings().PlaybackQuality != "480" {
		t.Fatal(got, err)
	}
}

func TestPersonalRoamingLateEditsAndFailedAck(t *testing.T) {
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	d, id := personalDevice(t, f, server, t.TempDir())
	ctx := t.Context()
	if _, err := d.SetPersonalLogin(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	s := d.byKey(id)
	first := webVersions("theme")
	if err := d.RecordPersonalChanges(ctx, id, map[string]string{"theme": "light"}, s.record().RoamingEpoch, first); err != nil {
		t.Fatal(err)
	}
	sent := s.record().RoamingEdits
	if err := d.RecordPersonalChanges(ctx, id, map[string]string{"theme": "dark"}, s.record().RoamingEpoch, map[string]int64{"theme": first["theme"] + 1}); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour).UnixNano()
	cloud := map[string]roamingValue{"theme": {"light", future}}
	tmp := d.accountsPath() + ".tmp"
	if err := os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(d.ackRoaming(s, sent, cloud), errRoamingSave) || s.record().RoamingSeen["theme"] != 0 || s.record().RoamingEdits["theme"].Value != "dark" {
		t.Fatal("failed write consumed an edit or its retry")
	}
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	if err := d.ackRoaming(s, sent, cloud); err != nil {
		t.Fatal(err)
	}
	if v := s.record().RoamingEdits["theme"]; v.Value != "dark" || v.Time <= future {
		t.Fatal("later edit lost to clock skew", v)
	}
}

func TestPersonalRoamingWebOriginalVersion(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	dir := t.TempDir()
	d, key := personalDevice(t, f, server, dir)
	st, err := d.SetPersonalLogin(ctx, key, true)
	if err != nil {
		t.Fatal(err)
	}
	peer, owner := personalDevice(t, f, server, t.TempDir())
	other, err := peer.SetPersonalLogin(ctx, owner, true)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour).UnixMicro()
	if err := peer.RecordPersonalChanges(ctx, owner, map[string]string{"theme": "light"}, other.RoamingEpoch, map[string]int64{"theme": old + 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.SyncPersonal(ctx, owner, roamingWeb()); err != nil {
		t.Fatal(err)
	}
	changes := map[string]string{"theme": "dark", "layout": "list"}
	versions := map[string]int64{"theme": old, "layout": old + 2}
	if err := d.RecordPersonalChanges(ctx, key, changes, st.RoamingEpoch, versions); err != nil {
		t.Fatal(err)
	}
	if got, err := d.SyncPersonal(ctx, key, roamingWeb()); err != nil || got.Preferences["theme"] != "light" || got.Preferences["layout"] != "list" {
		t.Fatal("recovery restamped an old field or lost a newer one", got, err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	d, _ = personalDevice(t, f, server, dir)
	if err := d.RecordPersonalChanges(ctx, key, changes, st.RoamingEpoch, versions); err != nil {
		t.Fatal(err)
	}
	if got := d.byKey(key).record().RoamingEdits; len(got) != 0 {
		t.Fatal("replayed an already acknowledged receipt", got)
	}
	if err := d.RecordPersonalChanges(ctx, key, map[string]string{"asc": "true"}, st.RoamingEpoch, map[string]int64{"asc": 1}); err != nil || len(d.byKey(key).record().RoamingEdits) != 0 {
		t.Fatal("legacy draft replaced a known choice", err)
	}
	for _, bad := range []map[string]int64{nil, {"layout": 0}, {"theme": old}, {"layout": time.Now().Add(48 * time.Hour).UnixMicro()}} {
		if err := d.RecordPersonalChanges(ctx, key, map[string]string{"layout": "grid"}, st.RoamingEpoch, bad); !errors.Is(err, errRoamingSave) {
			t.Fatal("accepted invalid field clocks", bad, err)
		}
	}
}

func TestPersonalRoamingWebEditSurvivesFailedAck(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprint("restart=", restart), func(t *testing.T) {
			ctx := t.Context()
			f, _ := newLicenseFixture(t)
			server, _ := personalServer(t)
			dir := t.TempDir()
			var intercept atomic.Bool
			var duringRead func()
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cloud-content/sibling-000" && intercept.CompareAndSwap(true, false) {
					duringRead()
				}
				f.serveDrive(w, r)
			})
			d, id := personalDevice(t, f, server, dir)
			st, err := d.SetPersonalLogin(ctx, id, true)
			if err != nil {
				t.Fatal(err)
			}
			future := time.Now().Add(time.Hour).UnixNano()
			seedRoamingSiblings(t, f, d, id, 1, func(int) roamingSnapshot {
				fields := nativeRoamingValues(d.LocalSettings()).fields()
				maps.Copy(fields, roamingWeb())
				values := make(map[string]roamingValue)
				for k, v := range fields {
					values[k] = roamingValue{v, future}
				}
				return roamingSnapshot{Values: values}
			})
			blocked := d.accountsPath() + ".tmp"
			versions := webVersions("theme")
			initial := d
			duringRead = func() {
				if err := initial.RecordPersonalChanges(ctx, id, map[string]string{"theme": "dark"}, st.RoamingEpoch, versions); err != nil {
					t.Error(err)
				}
				if err := os.Mkdir(blocked, 0700); err != nil {
					t.Error(err)
				}
			}
			intercept.Store(true)
			if _, err := d.SyncPersonal(ctx, id, roamingWeb()); !errors.Is(err, errRoamingSave) || intercept.Load() {
				t.Fatal("missing ack failure", err)
			}
			if restart {
				if err := d.ServiceShutdown(); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Remove(blocked); err != nil {
				t.Fatal(err)
			}
			if restart {
				d, _ = personalDevice(t, f, server, dir)
			}
			got, err := d.SyncPersonal(ctx, id, roamingWeb())
			if err != nil || got.Preferences["theme"] != "dark" || d.byKey(id).record().RoamingSeen["theme"] <= future {
				t.Fatal("full resync lost the concurrent web edit", got, err)
			}
		})
	}
}

func TestPersonalRoamingConcurrentSnapshots(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	var hold atomic.Bool
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hold.Load() && r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/bucket/") {
			ready <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		f.serveDrive(w, r)
	})
	a, ka := personalDevice(t, f, server, t.TempDir())
	b, kb := personalDevice(t, f, server, t.TempDir())
	if _, err := a.SetPersonalLogin(ctx, ka, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetPersonalLogin(ctx, kb, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SyncPersonal(ctx, ka, roamingWeb()); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordPersonalChanges(ctx, ka, map[string]string{"layout": "list"}, a.byKey(ka).record().RoamingEpoch, webVersions("layout")); err != nil {
		t.Fatal(err)
	}
	if err := b.RecordPersonalChanges(ctx, kb, map[string]string{"speed": "2"}, b.byKey(kb).record().RoamingEpoch, webVersions("speed")); err != nil {
		t.Fatal(err)
	}
	hold.Store(true)
	done := make(chan error, 2)
	for _, d := range []*DriveService{a, b} {
		go func() { _, err := d.SyncPersonal(ctx, d.Status().AccountID, roamingWeb()); done <- err }()
	}
	for range 2 {
		select {
		case <-ready:
		case err := <-done:
			close(release)
			t.Fatalf("early result: %v", err)
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("writers did not overlap")
		}
	}
	hold.Store(false)
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []*DriveService{b, a} {
		got, err := d.SyncPersonal(ctx, d.Status().AccountID, roamingWeb())
		if err != nil || got.Preferences["layout"] != "list" || got.Preferences["speed"] != "2" || len(f.files["user-a"]) != 3 {
			t.Fatalf("sibling updates did not converge: %+v %v", got, err)
		}
	}
}

func TestPersonalRoamingShortcutOwner(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	f.paginateRoot()
	server, _ := personalServer(t)
	d, a := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(ctx, a, true); err != nil {
		t.Fatal(err)
	}
	b := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	if _, err := d.SyncPersonal(ctx, a, roamingWeb()); !errors.Is(err, errLicenseIdentity) {
		t.Fatal("allowed global settings for inactive account", err)
	}
	if _, err := d.SyncPlaybackHistory(ctx, b); !errors.Is(err, errPersonalOff) {
		t.Fatal("synced disabled owner", err)
	}
	log := d.byKey(a).playLog()
	if err := log.opened(playRecord{FileID: "film", Name: "film.mp4", Position: 16, Duration: 180, PlayedAt: "2026-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	d.player = &PlayerService{track: playTrack{account: a, fileID: "film", record: log.active, valid: true, position: 23, duration: 180, sampledAt: time.Now()}}
	if _, err := d.SyncPlaybackHistory(ctx, a); err != nil {
		t.Fatal(err)
	}
	if len(f.files["user-b"]) != 0 || d.Status().AccountID != b {
		t.Fatal("wrong cloud or active account")
	}
	d.player = nil
	other, key := personalDevice(t, f, server, t.TempDir())
	if _, err := other.SetPersonalLogin(ctx, key, true); err != nil {
		t.Fatal(err)
	}
	web := roamingWeb()
	web["skin"] = "rose"
	if got, err := other.SyncPersonal(ctx, key, web); err != nil || got.Preferences["skin"] != "rose" || !got.HistoryChanged {
		t.Fatal(got, err)
	}
	if pos, err := other.PlaybackPosition(key, "film"); err != nil || pos == nil || pos.Position != 23 {
		t.Fatal(pos, err)
	}
	if err := other.ForgetPlay("film"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.SyncPersonal(ctx, key, web); err != nil {
		t.Fatal(err)
	}
	if delta, err := d.SyncPlaybackHistory(ctx, a); err != nil || !delta.HistoryChanged || delta.ClearedAt != "" || len(delta.Forgotten) != 1 || delta.Forgotten[0] != "film" || len(log.list()) != 0 {
		t.Fatal("revived a forgotten record", delta, err)
	}
	if again, err := d.SyncPlaybackHistory(ctx, a); err != nil || again.HistoryChanged || len(again.Forgotten) != 0 {
		t.Fatal("unchanged marker cancelled a new replay", again, err)
	}
}

func TestPersonalRoamingNativeJournalRemoval(t *testing.T) {
	_, d, id, _ := recoveryDevice(t)
	if err := d.SetPlaybackQuality("720"); err != nil {
		t.Fatal(err)
	}
	settings := d.LocalSettings()
	if settings.nativePending[id].Edits["quality"].Value != "720" {
		t.Fatal("missing on-disk edit")
	}
	bridge, err := json.Marshal(settings)
	if err != nil || bytes.Contains(bridge, []byte("nativePending")) || bytes.Contains(bridge, []byte(d.byKey(id).record().PersonalLogin)) {
		t.Fatal("private edit journal exposed to renderer", err)
	}
	if _, err := d.RemoveAccount(id); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.LocalSettings().nativePending[id]; ok {
		t.Fatal("removed account left portable edits behind")
	}
}

func TestPersonalRoamingRequiresSeparateApproval(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	dir := t.TempDir()
	d, id := personalDevice(t, f, server, dir)
	if _, err := d.SetPersonalLogin(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	original := d.Accounts()[0].RoamingEpoch
	if st, err := d.SetPersonalRoaming(ctx, id, false); err != nil || st.Roaming || !st.SignedIn {
		t.Fatal(st, err)
	}
	if err := d.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	d, id = personalDevice(t, f, server, dir)
	reads := f.cloudRequests()
	if _, err := d.SyncPersonal(ctx, id, roamingWeb()); !errors.Is(err, errPersonalOff) || f.cloudRequests() != reads {
		t.Fatal("legacy approval authorized sync", err)
	}
	if err := d.RecordPersonalChanges(ctx, id, map[string]string{"speed": "2"}, original, webVersions("speed")); !errors.Is(err, errPersonalOff) {
		t.Fatal("recorded edit without consent", err)
	}
	blocked := d.accountsPath() + ".tmp"
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if st, err := d.SetPersonalRoaming(ctx, id, true); !errors.Is(err, errRoamingSave) || st.Roaming {
		t.Fatal("unpersisted opt-in", st, err)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if st, err := d.SetPersonalRoaming(ctx, id, true); err != nil || !st.Roaming {
		t.Fatal(st, err)
	}
	epoch := d.Accounts()[0].RoamingEpoch
	for _, stale := range []string{original, ""} {
		if err := d.RecordPersonalChanges(ctx, id, map[string]string{"theme": "dark"}, stale, webVersions("theme")); !errors.Is(err, errPersonalOff) || len(d.byKey(id).record().RoamingEdits) != 0 {
			t.Fatal("stale renderer submitted an edit after reauthorization", err)
		}
	}
	if err := d.RecordPersonalChanges(ctx, id, map[string]string{"theme": "light"}, epoch, webVersions("theme")); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"proxy": "private", "audioLanguage": "ja", "speed": "12", "seek": "0", "opacity": "101", "mode": "wrong", "asc": "1"} {
		if err := d.RecordPersonalChanges(ctx, id, map[string]string{k: v}, epoch, webVersions(k)); !errors.Is(err, errRoamingSave) {
			t.Fatal("accepted invalid value", k, v)
		}
	}
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if st, err := d.SetPersonalRoaming(ctx, id, false); !errors.Is(err, errRoamingDisable) || st.Roaming || st.DisableWarning == "" {
		t.Fatal(st, err)
	}
	if _, err := d.SyncPersonal(ctx, id, roamingWeb()); !errors.Is(err, errPersonalOff) || reads != f.cloudRequests() {
		t.Fatal("opt-out failed open", err)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if st, err := d.SetPersonalRoaming(ctx, id, false); err != nil || st.DisableWarning != "" {
		t.Fatal(st, err)
	}
}

func TestPersonalRoamingIgnoresLateResponses(t *testing.T) {
	for _, action := range []string{"switch", "lock", "disable", "edit"} {
		t.Run(action, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			ctx := t.Context()
			server, _ := personalServer(t)
			var hold atomic.Bool
			started, release := make(chan struct{}), make(chan struct{})
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/cloud-content/") && hold.CompareAndSwap(true, false) {
					close(started)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				f.serveDrive(w, r)
			})
			d, id := personalDevice(t, f, server, t.TempDir())
			b := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
			if _, err := d.SwitchAccount(id); err != nil {
				t.Fatal(err)
			}
			if _, err := d.SetPersonalLogin(ctx, id, true); err != nil {
				t.Fatal(err)
			}
			if _, err := d.SyncPersonal(ctx, id, roamingWeb()); err != nil {
				t.Fatal(err)
			}
			lock := NewAppLockService(d, nil, nil)
			hold.Store(true)
			done := make(chan error, 1)
			go func() { _, err := d.SyncPersonal(ctx, id, roamingWeb()); done <- err }()
			select {
			case <-started:
			case err := <-done:
				t.Fatal(err)
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("no request")
			}
			switch action {
			case "switch":
				_, _ = d.SwitchAccount(b)
				_, _ = d.SwitchAccount(id)
			case "lock":
				lock.lock()
				lock.releaseLock()
			case "disable":
				_, _ = d.SetPersonalRoaming(ctx, id, false)
			case "edit":
				if err := d.SetPlaybackQuality("480"); err != nil {
					close(release)
					t.Fatal(err)
				}
			}
			close(release)
			err := <-done
			if action == "edit" {
				if err != nil || d.LocalSettings().PlaybackQuality != "480" {
					t.Fatal("live edit lost", err)
				}
			} else if err == nil {
				t.Fatal("stale response committed")
			}
		})
	}
}

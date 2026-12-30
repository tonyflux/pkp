package services

import (
	"os"
	"testing"
)

func TestSettingsEditsAndCapabilitiesStayIsolated(t *testing.T) {
	d := &DriveService{configDir: t.TempDir(), log: quiet()}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(d.settingsPath(), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"language":"en","aiCapabilities":{"local":{"tools":"yes"}},"usageStatsChoiceMade":true}`)
	info, err := os.Stat(d.settingsPath())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s := d.LocalSettings()
		if s.AICapabilities["local"].Tools != "yes" || s.UsageStatsEnabled || !s.UsageStatsNoticeSeen {
			t.Fatalf("preferences changed without a save: %+v", s)
		}
		delete(s.AICapabilities, "local")
	}
	write(`{"language":"ja","aiCapabilities":{"local":{"tools":"yes"}},"usageStatsChoiceMade":true}`)
	if err := os.Chtimes(d.settingsPath(), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if d.LocalSettings().Language != "ja" {
		t.Fatal("missed an in-place edit with the same length and timestamp")
	}
	write(`{`)
	if got := d.LocalSettings(); got.Language != "" || got.AICapabilities != nil || !got.settingsUnreadable || !got.AppLock || got.UsageStatsEnabled {
		t.Fatal("unreadable settings returned a previous or unrestricted configuration")
	}
	write(`{"nativePending":{"owner":{"login":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","edits":{"theme":{"value":"dark","time":1}},"webVersions":{"theme":1}}}}`)
	for range 2 {
		s := d.LocalSettings()
		j := s.nativePending["owner"]
		if j.Edits["theme"].Value != "dark" || j.WebVersions["theme"] != 1 {
			t.Fatal("unsaved edits changed the on-disk roaming journal")
		}
		delete(j.Edits, "theme")
		delete(j.WebVersions, "theme")
		delete(s.nativePending, "owner")
	}
	write(`{"nativePending":[1]}`)
	for range 2 {
		s := d.LocalSettings()
		if string(s.brokenJournal) != "[1]" {
			t.Fatal("damaged journal bytes changed between reads")
		}
		s.brokenJournal[1] = '2'
	}
}

package services

import (
	"testing"
	"time"
)

func TestTrackLanguagePortable(t *testing.T) {
	for raw, want := range map[string]string{
		"eng": "en", "JPN": "ja", "chi": "zh", "zho": "zh", "zh_hant": "zh-Hant",
		"fre": "fr", "chiSimplified": "zh-Hans", "chiTraditional": "zh-Hant",
		"korSDH": "ko", "porBrazilian": "pt-BR", "spaLatinAmerican": "es-419",
		"": "", "und": "", "mul": "", "zxx": "", "mis": "", "qaa": "",
		"日本語": "", "commentary": "", "en-x-secret": "", "en-US-x-secret": "",
		"ai:ja": "", "/Users/test/en.srt": "", "https://example.org": "", "off": "",
	} {
		if got := trackLanguage(raw); got != want {
			t.Errorf("language of %q = %q, want %q", raw, got, want)
		}
		for _, sub := range []bool{false, true} {
			if !validTrackLanguage(want, sub) {
				t.Errorf("canonical language %q rejected", want)
			}
			if validTrackLanguage(raw, sub) != (raw == want || sub && raw == "off") {
				t.Errorf("incorrect validation of %q (subtitle=%t)", raw, sub)
			}
		}
	}
}

func TestTrackLanguageSelection(t *testing.T) {
	tracks := []Track{
		{Type: "audio", ID: 1, Lang: "eng", Selected: true},
		{Type: "audio", ID: 2, Lang: "ja-JP"},
		{Type: "sub", ID: 1, Lang: "chiTraditional", Selected: true},
		{Type: "sub", ID: 2, Lang: "zh-Hans"},
		{Type: "sub", ID: 3, Lang: "und", Title: "English"},
	}
	for _, tc := range []struct {
		kind, lang string
		id         int
	}{
		{"sub", "zh-Hans", 2}, {"sub", "zh-CN", 2}, {"sub", "zh", 1}, {"audio", "ja", 2},
		{"audio", "zh-Hans", 0}, {"sub", "en", 0}, {"sub", "", 0}, {"sub", "off", 0},
	} {
		if id := preferredTrack(tracks, tc.kind, tc.lang); id != tc.id {
			t.Errorf("%s %q = %d, want %d", tc.kind, tc.lang, id, tc.id)
		}
	}
}

func waitForTrackLoad(t *testing.T, p *PlayerService) {
	t.Helper()
	waitFor(t, 10*time.Second, "new play to select its tracks", func() bool {
		return p.State().LoadID != 0
	})
}

func TestTrackMenuRejectsReusedIDs(t *testing.T) {
	media, _ := serveClip(t, mustRead(t, fixture))
	d, p := playingDrive(t, func() string { return videoJSON(media.URL+"/origin", media.URL+"/t480") })
	open := func(file, language string) TrackList {
		t.Helper()
		if _, err := p.openVideo(playTrack{fileID: file}, media.URL+"/"+file, nil, QualityState{Current: "480"}, trackLanguages{}, 0, nil, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
		waitForTrackLoad(t, p)
		p.setExtracted(p.State().PlayID, []extSub{
			{lang: "chi", data: "1\n00:00:00,000 --> 00:00:02,000\nDefault\n"},
			{lang: language, data: "1\n00:00:00,000 --> 00:00:02,000\nSecond\n"},
		})
		list, err := p.Tracks()
		if err != nil || selectedID(list.Tracks, "sub") != 1 || preferredTrack(list.Tracks, "sub", language) != 2 {
			t.Fatalf("expected %s at ID 2 and ID 1 playing: %+v, %v", language, list, err)
		}
		return list
	}
	old := open("first", "ja")
	p.setLoading(true)
	if _, err := p.Tracks(); err != errNotPlaying {
		t.Fatalf("menu during lookup: %v", err)
	}
	if err := p.SelectTrack("subtitle", 2, old.PlayID, old.LoadID); err != errNotPlaying {
		t.Fatalf("selection during lookup: %v", err)
	}
	current := open("second", "en")
	for _, stale := range []TrackList{
		old,
		{PlayID: old.PlayID, LoadID: current.LoadID},
		{PlayID: current.PlayID, LoadID: old.LoadID},
		{PlayID: current.PlayID},
	} {
		if err := p.SelectTrack("subtitle", 2, stale.PlayID, stale.LoadID); err != errNotPlaying {
			t.Fatalf("accepted stale play/load %d/%d: %v", stale.PlayID, stale.LoadID, err)
		}
	}
	if list, err := p.Tracks(); err != nil || selectedID(list.Tracks, "sub") != 1 || d.LocalSettings().SubtitleLanguage != "" {
		t.Fatalf("stale request changed playback or saved a language: %+v, %v", list, err)
	}
	if err := p.SelectTrack("subtitle", 2, current.PlayID, current.LoadID); err != nil || d.LocalSettings().SubtitleLanguage != "en" {
		t.Fatalf("fresh menu did not save English: %v", err)
	}
}

// Simulate extracted subtitles arriving after playback has already begun.
func TestTrackLanguageLateSubtitles(t *testing.T) {
	media, _ := serveClip(t, mustRead(t, fixture))
	d, p := playingDrive(t, func() string { return videoJSON(media.URL+"/origin", media.URL+"/t480") })
	if err := d.SetPlaybackQuality("480"); err != nil {
		t.Fatal(err)
	}
	play := func() int64 {
		t.Helper()
		if _, err := d.PlayFile("", "f1"); err != nil {
			t.Fatal(err)
		}
		waitForTrackLoad(t, p)
		return p.State().PlayID
	}
	check := func(want string) TrackList {
		t.Helper()
		list, err := p.Tracks()
		if err != nil {
			t.Fatal(err)
		}
		if got := selectedTrack(list.Tracks, "sub"); !got.known || got.lang != want || got.off != (want == "") {
			t.Fatalf("subtitle = %+v, want %q; tracks: %+v", got, want, list)
		}
		return list
	}
	subs := []extSub{
		{lang: "chiSimplified", data: "1\n00:00:00,000 --> 00:00:02,000\n你好\n"},
		{lang: "eng", data: "1\n00:00:00,000 --> 00:00:02,000\nHello\n"},
		{lang: "und", data: "1\n00:00:00,000 --> 00:00:02,000\nUnknown\n"},
	}
	first := play()
	p.setExtracted(first, subs)
	list := check("chiSimplified")
	if err := p.SelectTrack("subtitle", 2, list.PlayID, list.LoadID); err != nil {
		t.Fatal(err)
	}
	if err := p.SelectTrack("subtitle", 3, list.PlayID, list.LoadID); err != nil {
		t.Fatal(err)
	}
	if err := p.selectTrack("subtitle", 0); err != nil {
		t.Fatal(err)
	}
	if lang := d.LocalSettings().SubtitleLanguage; lang != "en" {
		t.Fatalf("untagged or internal changes overwrote the user language: %q", lang)
	}
	second := play()
	p.setExtracted(first, subs)
	if current, err := p.Tracks(); err != nil || selectedTrack(current.Tracks, "sub").known {
		t.Fatalf("stale extraction changed the next play: %v, %v", current, err)
	}
	if err := p.SelectTrack("subtitle", 0, list.PlayID, list.LoadID); err != errNotPlaying {
		t.Fatalf("old Off before extraction: %v", err)
	}
	p.setExtracted(second, subs)
	list = check("eng")
	if err := p.SelectTrack("subtitle", 0, list.PlayID, list.LoadID); err != nil {
		t.Fatal(err)
	}
	p.setExtracted(play(), subs)
	check("")
	if err := d.updateSettings(func(s *LocalSettings) { s.SubtitleLanguage = "ja" }); err != nil {
		t.Fatal(err)
	}
	p.setExtracted(play(), subs)
	check("chiSimplified")
	if lang := d.LocalSettings().SubtitleLanguage; lang != "ja" {
		t.Fatalf("automatic fallback overwrote the user language: %q", lang)
	}
	// Even a late extraction must keep the user's language while a first
	// AI session connects: the service might still refuse it.
	if err := d.updateSettings(func(s *LocalSettings) { s.SubtitleLanguage = "en" }); err != nil {
		t.Fatal(err)
	}
	id := play()
	p.setAI(func(s *AISubtitleState) { s.On, s.Status = true, "connecting" })
	p.setExtracted(id, subs)
	check("eng")
	if lang := d.LocalSettings().SubtitleLanguage; lang != "en" {
		t.Fatalf("AI activation overwrote the user language: %q", lang)
	}
}

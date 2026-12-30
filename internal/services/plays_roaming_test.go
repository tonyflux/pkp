package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func (l *playLog) applyRoaming(r roamingHistory) (bool, error) {
	changed, _, _, err := l.applyRoamingChanges(r)
	return changed, err
}

func TestRoamingHistoryMerge(t *testing.T) {
	var a, b roamingHistory
	for i := range maxPlays {
		id := fmt.Sprintf("f%02d", i)
		at := int64(1000 - i*2)
		a.Plays = append(a.Plays, roamingPlay{id, "old", 80, 100, at, 0, 0})
		b.Plays = append(b.Plays, roamingPlay{"b" + id, "other", 5, 100, at - 1, 0, 0})
	}
	b.Plays[0] = roamingPlay{"f00", "rewind", 1, 100, 500, 1001, 0}
	b.Plays[1] = roamingPlay{"f01", "simultaneous", 90, 100, 998, 0, 0}
	b.Forgotten = map[string]int64{"f02": 996}
	merged := mergeRoamingHistory(a, b)
	if !merged.valid() || len(merged.Plays) != maxPlays || merged.Plays[0].Position != 1 ||
		merged.Plays[1].Position != 90 || merged.Plays[maxPlays-1].PlayedAt != 948 {
		t.Fatalf("not the latest distinct plays: %+v", merged)
	}
	for _, p := range merged.Plays {
		if p.FileID == "f02" {
			t.Fatal("deletion lost a timestamp tie")
		}
	}
	if !reflect.DeepEqual(merged, mergeRoamingHistory(b, a)) || !reflect.DeepEqual(merged, mergeRoamingHistory(merged, merged)) {
		t.Fatal("merging again or in reverse order diverged")
	}
	merged.Forgotten["f02"]++
	merged.Plays[0].Position++
	if b.Forgotten["f02"] != 996 || b.Plays[0].Position != 1 {
		t.Fatal("merge aliased the incoming snapshot")
	}
}

func TestRoamingHistoryLegacyAndResume(t *testing.T) {
	svc := playsService(t, `{"events":[`+playEvent("official", "2020-02-01T00:00:00Z", 8, 100, liveRef("official"))+`]}`, 0)
	s, _ := svc.active()
	l := s.playLog()
	legacy := `{"version":1,"clearedAt":"2020-01-01T00:00:00.6Z","plays":[{"fileId":"same","name":"原名","thumbnail":"https://local/secret","position":40,"duration":100,"playedAt":"2020-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(l.path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	l = openPlayLog(l.path, quiet())
	s.mu.Lock()
	s.plays = l
	s.mu.Unlock()
	if recent, err := svc.RecentPlays(5); err != nil || len(recent) != 2 {
		t.Fatalf("legacy replay and cloud event: %+v, %v", recent, err)
	}
	snap := l.roamingSnapshot()
	raw, err := json.Marshal(snap)
	if err != nil || !snap.valid() || len(snap.Plays) != 1 || snap.Plays[0].Position != 40 ||
		snap.Plays[0].PlayedAt != playNanos("2020-01-01T00:00:00Z") || snap.Plays[0].Revision <= snap.ClearedAt ||
		bytes.Contains(raw, []byte("thumbnail")) || bytes.Contains(raw, []byte("secret")) || bytes.Contains(raw, []byte("official")) {
		t.Fatalf("wire history: %s, %v", raw, err)
	}
	var incoming roamingHistory
	if err := json.Unmarshal(raw, &incoming); err != nil || !reflect.DeepEqual(incoming, snap) {
		t.Fatalf("history changed on round trip: %+v, %v", incoming, err)
	}
	incoming.Plays[0].Name = "new.mkv"
	incoming.Plays[0].Revision++
	incoming.Plays[0].Position = 15
	if changed, err := l.applyRoaming(incoming); err != nil || !changed {
		t.Fatalf("apply: %t, %v", changed, err)
	}
	if changed, err := l.applyRoaming(incoming); err != nil || changed {
		t.Fatalf("redundant apply: %t, %v", changed, err)
	}
	if got, err := svc.PlaybackPosition(s.key, "same"); err != nil || got == nil || got.Position != 15 || got.Name != "new.mkv" || got.Thumbnail != "https://local/secret" {
		t.Fatalf("resume: %+v, %v", got, err)
	}
	restored := openPlayLog(l.path, quiet())
	if !reflect.DeepEqual(restored.roamingSnapshot(), incoming) || restored.list()[0].Thumbnail != "https://local/secret" {
		t.Fatal("merged history or local thumbnail was lost on restart")
	}
}

func TestRoamingHistoryLegacyWireAfterProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plays.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"plays":[{"fileId":"film","name":"film.mp4","position":5,"duration":100,"playedAt":"2020-01-01T00:00:00Z"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	l := openPlayLog(path, quiet())
	old := l.roamingSnapshot()
	rec := l.beginOpen("film")
	rec.Name = "film.mp4"
	if err := l.activate(rec, true); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(rec)
	at := playedAt("2020-01-02T00:00:00Z")
	if saved, err := l.progress(playTrack{record: rec, position: 2, duration: 100}, at); !saved || err != nil {
		t.Fatal(saved, err)
	}
	got := mergeRoamingHistory(old, openPlayLog(path, quiet()).roamingSnapshot())
	raw, err := json.Marshal(got)
	if err != nil || bytes.Contains(raw, []byte(`"revision"`)) || got.play("film").Position != 2 || got.play("film").revision() != at.UnixNano() {
		t.Fatalf("ordinary rewind not readable by legacy clients: %s, %v", raw, err)
	}
}

func TestRoamingHistoryApplyDuringPlayback(t *testing.T) {
	svc := playsService(t, `{"events":[]}`, 0)
	s, _ := svc.active()
	l := s.playLog()
	at := time.Now().Add(-time.Hour).UTC()
	if err := l.opened(playRecord{FileID: "same", Name: "one", PlayedAt: at.Format(time.RFC3339Nano), Position: 10, Duration: 100}); err != nil {
		t.Fatal(err)
	}
	inFlight := l.roamingSnapshot()
	inFlight.Plays = append(inFlight.Plays, roamingPlay{"second", "other", 20, 100, at.UnixNano() - 1, 0, 0})
	track := playTrack{record: l.active, account: s.key, fileID: "same", valid: true, position: 38, duration: 100, sampledAt: at.Add(time.Second)}
	svc.player = &PlayerService{track: track}
	if saved, err := svc.SavePlayback(); !saved || err != nil {
		t.Fatalf("save during sync: %v %v", saved, err)
	}
	if changed, err := l.applyRoaming(inFlight); !changed || err != nil {
		t.Fatalf("apply while playing: %v %v", changed, err)
	}
	if got := openPlayLog(l.path, quiet()).list(); len(got) != 2 || got[0].Position != 38 || got[1].FileID != "second" {
		t.Fatalf("lost progress made during sync: %+v", got)
	}
	inFlight.Plays[0].PlayedAt = time.Now().Add(time.Hour).UnixNano()
	inFlight.Plays[0].Position = 4
	if changed, err := l.applyRoaming(inFlight); !changed || err != nil {
		t.Fatalf("apply rewind: %v %v", changed, err)
	}
	if saved, err := svc.SavePlayback(); saved || err != nil {
		t.Fatalf("paused player overwrote a remote rewind: %v %v", saved, err)
	}
	if got, err := svc.PlaybackPosition(s.key, "same"); err != nil || got == nil || got.Position != 4 {
		t.Fatalf("paused sample masked resume: %+v %v", got, err)
	}
	svc.player.track.observe("same", PlayerState{Position: 38, Duration: 100, Paused: true})
	svc.notePlayback(svc.player.track)
	if got := l.list()[0].Position; got != 4 {
		t.Fatalf("late close restored %v", got)
	}
	svc.player.track.observe("same", PlayerState{Position: 53, Duration: 100})
	if got, err := svc.PlaybackPosition(s.key, "same"); err != nil || got == nil || got.Position != 53 {
		t.Fatalf("fast clock masked unsaved movement: %+v %v", got, err)
	}
	if saved, err := svc.SavePlayback(); !saved || err != nil || l.list()[0].Position != 53 || l.list()[0].Revision <= inFlight.Plays[0].PlayedAt {
		t.Fatalf("new playback didn't resume saving: %v %v", saved, err)
	}
	svc.notePlayback(track)
	if got := l.list()[0].Position; got != 53 {
		t.Fatalf("late save rewound to %v", got)
	}
}

func TestRoamingHistoryUpdateDuringOpen(t *testing.T) {
	for _, action := range []string{"resume", "seek", "restart"} {
		t.Run(action, func(t *testing.T) {
			d := playsService(t, `{"events":[]}`, 0)
			s, _ := d.active()
			l := s.playLog()
			old := roamingPlay{FileID: "film", Name: "film.mp4", PlayedAt: 100, Position: 60, Duration: 600}
			if _, err := l.applyRoaming(roamingHistory{Plays: []roamingPlay{old}}); err != nil {
				t.Fatal(err)
			}
			rec := l.beginOpen(old.FileID)
			newer := old
			newer.Position = 240 // A tie can change the winning position, too.
			if _, err := l.applyRoaming(roamingHistory{Plays: []roamingPlay{newer}}); err != nil {
				t.Fatal(err)
			}
			rec.Name, rec.Duration = old.Name, old.Duration
			if action != "restart" {
				rec.Position = old.Position
			}
			if err := l.activate(rec, false); err != nil {
				t.Fatal(err)
			}
			l.releaseOpen(rec)
			if action == "restart" {
				if got := openPlayLog(l.path, quiet()).roamingSnapshot().play("film"); got.Position != 0 || got.revision() <= newer.revision() {
					t.Fatalf("explicit restart lost: %+v", got)
				}
				return
			}
			d.player = &PlayerService{track: playTrack{record: rec, account: s.key, fileID: old.FileID}}
			tr := &d.player.track
			for _, pos := range []float64{0, 60, 60.2} {
				tr.observe("film", PlayerState{Position: pos, Duration: 600})
			}
			if got, err := d.LocalPlaybackPosition(s.key, "film"); err != nil || got == nil || got.Position != newer.Position {
				t.Fatalf("stale initial position masked newer resume: %+v, %v", got, err)
			}
			if saved, err := d.SavePlayback(); saved || err != nil || openPlayLog(l.path, quiet()).roamingSnapshot().play("film") != newer {
				t.Fatalf("opening and immediately closing published a stale position: %+v, %v", l.list(), err)
			}
			want := 76.0
			if action == "seek" {
				want = 0
				tr.position, tr.valid = want, true
				tr.sampledAt, tr.lastMotion = l.remoteAt.Add(time.Nanosecond), l.remoteAt.Add(time.Nanosecond)
			} else if !tr.observe("film", PlayerState{Position: want, Duration: 600}) {
				t.Fatal("continued playback never became eligible to save")
			}
			if saved, err := d.SavePlayback(); !saved || err != nil || l.list()[0].Position != want {
				t.Fatalf("genuine local progress lost: %+v, %v", l.list(), err)
			}
		})
	}
}

func TestRoamingHistoryFallbackAndLateSeek(t *testing.T) {
	l := openPlayLog("", quiet())
	remote := roamingHistory{Plays: []roamingPlay{{"same", "clip.mp4", 68, 100, time.Now().Add(time.Hour).UnixNano(), 0, 0}}}
	if _, err := l.applyRoaming(remote); err != nil {
		t.Fatal(err)
	}
	rec := l.beginOpen("same")
	rec.Name = "clip.mp4"
	if err := l.activate(rec, true); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(rec)
	tr := playTrack{fileID: "same", record: rec, fallback: true}
	if tr.observe("same", PlayerState{Position: 4, Duration: 100}) || tr.valid || l.list()[0].Position != 68 {
		t.Fatal("provisional fallback displaced known progress")
	}
	if !tr.observe("same", PlayerState{Position: 16, Duration: 100}) {
		t.Fatal("first real movement did not request persistence")
	}
	if saved, err := l.progress(tr, tr.sampledAt); err != nil || !saved || rec.Revision <= remote.Plays[0].PlayedAt {
		t.Fatalf("first movement lost to known fast clock: %+v %v", l.list(), err)
	}
	tr.observe("same", PlayerState{Position: 18, Duration: 100})
	remote.Plays[0].PlayedAt = rec.Revision + 1
	if _, err := l.applyRoaming(remote); err != nil {
		t.Fatal(err)
	}
	tr.observe("same", PlayerState{Position: 18.1, Duration: 100, Paused: true})
	if saved, err := l.progress(tr, tr.sampledAt); saved || err != nil || l.list()[0].Position != 68 {
		t.Fatalf("late fallback sample beat incoming progress: %+v %v", l.list(), err)
	}
	// An accepted seek is authoritative even before mpv resumes or reports a tick.
	tr.position, tr.sampledAt = 0, l.remoteAt.Add(time.Nanosecond)
	tr.lastMotion, tr.paused = tr.sampledAt, false
	remote.Plays = append(remote.Plays, roamingPlay{"other", "other.mp4", 2, 100, 100, 0, 0})
	if _, err := l.applyRoaming(remote); err != nil {
		t.Fatal(err)
	}
	if saved, err := l.progress(tr, tr.sampledAt); !saved || err != nil || l.list()[0].Position != 0 || rec.Revision <= remote.Plays[0].PlayedAt {
		t.Fatalf("unrelated sync or fast clock blocked restart: %+v %v", l.list(), err)
	}
}

func TestRoamingHistoryNewPlayAfterFullFastClock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plays.json")
	l := openPlayLog(path, quiet())
	now := time.Now()
	ahead := now.Add(time.Hour).UnixNano()
	var fast roamingHistory
	for i := range maxPlays {
		id := fmt.Sprintf("other%02d", i)
		fast.Plays = append(fast.Plays, roamingPlay{id, id, 40, 100, ahead - int64(i), 0, 0})
	}
	if _, err := l.applyRoaming(fast); err != nil {
		t.Fatal(err)
	}
	l = openPlayLog(path, quiet())
	rec := l.beginOpen("new")
	rec.Name, rec.Position, rec.Duration = "new.mp4", 47, 100
	if err := l.activate(rec, false); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(rec)
	if _, err := l.applyRoaming(fast); err != nil {
		t.Fatal(err)
	}
	if got := l.roamingSnapshot(); len(got.Plays) != maxPlays || got.Plays[0].FileID != "new" || got.Plays[0].Revision <= ahead || got.Plays[0].PlayedAt >= ahead {
		t.Fatalf("new play displaced by previously synced history: %+v", got)
	}
	// A different file advances the clock between the open and a rewind.
	fast.Plays[0].PlayedAt = rec.Revision + 10
	if _, err := l.applyRoaming(fast); err != nil {
		t.Fatal(err)
	}
	track := playTrack{record: rec, fileID: "new", position: 12, duration: 100}
	if saved, err := l.progress(track, now); !saved || err != nil {
		t.Fatal(saved, err)
	}
	got := mergeRoamingHistory(fast, openPlayLog(path, quiet()).roamingSnapshot())
	if !got.valid() || len(got.Plays) != maxPlays || got.Plays[0].FileID != "new" || got.Plays[0].Position != 12 ||
		got.Plays[0].PlayedAt != now.UnixNano() || got.Plays[0].Revision <= fast.Plays[0].PlayedAt {
		t.Fatalf("new progress was not newest after restart: %+v", got)
	}
	if err := l.clear(now); err != nil {
		t.Fatal(err)
	}
	unknown := roamingHistory{Plays: []roamingPlay{{"offline", "offline.mp4", 30, 100, now.UnixNano() + 1, 0, 0}}}
	if _, err := l.applyRoaming(unknown); err != nil {
		t.Fatal(err)
	}
	l = openPlayLog(path, quiet())
	replay := l.beginOpen("another")
	replay.Name = "another.mp4"
	if err := l.activate(replay, false); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(replay)
	if after := mergeRoamingHistory(l.roamingSnapshot(), got); len(after.Plays) != 2 || after.Plays[1].FileID != "offline" || after.Plays[0].Revision <= got.Plays[0].Revision {
		t.Fatalf("clear lost the account clock or hid an unknown file: %+v", after)
	}
}

func TestRoamingHistoryOfficialAfterFastClock(t *testing.T) {
	now := time.Now()
	ahead := now.Add(time.Hour).UnixNano()
	phone := playStamp(now.Add(20 * time.Minute).UnixNano())
	d := playsService(t, `{"events":[`+playEvent("film", phone, 3600, 7200, liveRef("film"))+`]}`, 0)
	s, _ := d.active()
	l := s.playLog()
	if _, err := l.applyRoaming(roamingHistory{Plays: []roamingPlay{{"other", "other.mp4", 8, 100, ahead, 0, 0}}}); err != nil {
		t.Fatal(err)
	}
	rec := l.beginOpen("film")
	rec.Name = "film.mp4"
	if err := l.activate(rec, false); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(rec)
	at := now.Add(5 * time.Minute)
	track := playTrack{record: rec, fileID: "film", account: s.key, position: 600, duration: 7200, valid: true, sampledAt: at}
	if saved, err := l.progress(track, at); !saved || err != nil {
		t.Fatal(saved, err)
	}
	if rows, err := d.LocalPlayHistory(s.key); err != nil || len(rows) != 2 || rows[0].FileID != "film" ||
		rows[0].PlayedAt != playStamp(at.UnixNano()) || playNanos(rows[0].Revision) <= ahead {
		t.Fatalf("logical order or displayed time lost: %+v %v", rows, err)
	}
	for _, live := range []bool{false, true} {
		if live {
			d.player = &PlayerService{track: track}
		}
		got, err := d.PlaybackPosition(s.key, "film")
		if err != nil || got == nil || got.Position != 3600 || got.PlayedAt != phone || !got.Local || got.Revision != "" {
			t.Fatalf("logical clock beat later phone event (live=%t): %+v %v", live, got, err)
		}
	}
	d.player.track.position, d.player.track.sampledAt = 15, now.Add(25*time.Minute)
	if got, err := d.PlaybackPosition(s.key, "film"); err != nil || got == nil || got.Position != 15 || got.Revision == "" || got.PlayedAt != playStamp(d.player.track.sampledAt.UnixNano()) {
		t.Fatalf("new live rewind lost to older phone event: %+v %v", got, err)
	}
}

func TestRoamingHistoryPauseAfterSync(t *testing.T) {
	for _, remoteFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("remoteFirst=%t", remoteFirst), func(t *testing.T) {
			d := playsService(t, `{"events":[]}`, 0)
			s, _ := d.active()
			s.mu.Lock()
			s.rec.Roaming = true
			s.mu.Unlock()
			l := s.playLog()
			if err := l.opened(playRecord{FileID: "film", Name: "film.mp4", PlayedAt: "2020-01-01T00:00:00Z"}); err != nil {
				t.Fatal(err)
			}
			d.player = &PlayerService{track: playTrack{record: l.active, account: s.key, fileID: "film"}}
			tr := &d.player.track
			tr.observe("film", PlayerState{Position: 120, Duration: 600})
			moving := d.playbackSnapshot(s, l).play("film")
			if moving.Position != 120 || moving.revision() != moving.PlayedAt {
				t.Fatalf("playing position not synchronized: %+v", moving)
			}
			remote := roamingHistory{Plays: []roamingPlay{{"film", "film.mp4", 300, 600, time.Now().Add(time.Hour).UnixNano(), 0, 0}}}
			if remoteFirst {
				if _, err := l.applyRoaming(remote); err != nil {
					t.Fatal(err)
				}
			}
			tr.observe("film", PlayerState{Position: 121, Duration: 600, Paused: true})
			if !remoteFirst {
				landing := d.playbackSnapshot(s, l).play("film")
				if landing.Position != 121 || landing.revision() <= moving.revision() || openPlayLog(l.path, quiet()).list()[0].Position != 121 {
					t.Fatalf("pause after sync lost: %+v", landing)
				}
				tr.observe("film", PlayerState{Position: 121.2, Duration: 600, Paused: true})
				if got := d.playbackSnapshot(s, l).play("film"); got != landing {
					t.Fatalf("paused refresh counted as movement: %+v", got)
				}
				if _, err := l.applyRoaming(remote); err != nil {
					t.Fatal(err)
				}
			}
			tr.observe("film", PlayerState{Position: 121.4, Duration: 600, Paused: true})
			if got := d.playbackSnapshot(s, l).play("film"); got != remote.Plays[0] {
				t.Fatalf("pause overwrote incoming progress: %+v", got)
			}
			if saved, err := d.SavePlayback(); saved || err != nil {
				t.Fatalf("stale pause saved at close: %t %v", saved, err)
			}
			tr.observe("film", PlayerState{Position: 122, Duration: 600})
			tr.observe("film", PlayerState{Position: 123, Duration: 600, Paused: true})
			if got := d.playbackSnapshot(s, l).play("film"); got.Position != 123 || got.Revision <= remote.Plays[0].PlayedAt {
				t.Fatalf("pause after genuine motion lost: %+v", got)
			}
		})
	}
}

func TestRoamingHistoryFirstPausedSample(t *testing.T) {
	for _, remoteFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("remoteFirst=%t", remoteFirst), func(t *testing.T) {
			d := playsService(t, `{"events":[]}`, 0)
			s, _ := d.active()
			s.mu.Lock()
			s.rec.Roaming = true
			s.mu.Unlock()
			l := s.playLog()
			if err := l.opened(playRecord{FileID: "film", Name: "film.mp4", Position: 3, Duration: 100, PlayedAt: "2020-01-01T00:00:00Z"}); err != nil {
				t.Fatal(err)
			}
			d.player = &PlayerService{track: playTrack{record: l.active, account: s.key, fileID: "film"}}
			remote := roamingHistory{Plays: []roamingPlay{{"film", "film.mp4", 75, 100, time.Now().Add(time.Hour).UnixNano(), 0, 0}}}
			if remoteFirst {
				if _, err := l.applyRoaming(remote); err != nil {
					t.Fatal(err)
				}
			}
			d.player.track.observe("film", PlayerState{Position: 8, Duration: 100, Paused: true})
			if !remoteFirst {
				if got := d.playbackSnapshot(s, l).play("film"); got.Position != 8 {
					t.Fatalf("first pause missing from live snapshot: %+v", got)
				}
				if _, err := l.applyRoaming(remote); err != nil {
					t.Fatal(err)
				}
			}
			d.player.track.observe("film", PlayerState{Position: 8.1, Duration: 100, Paused: true})
			if got := d.playbackSnapshot(s, l).play("film"); got != remote.Plays[0] {
				t.Fatalf("late paused sample replaced remote: %+v", got)
			}
			if saved, err := d.SavePlayback(); saved || err != nil {
				t.Fatalf("late pause saved on close: %t %v", saved, err)
			}
			d.player.track.observe("film", PlayerState{Position: 9, Duration: 100})
			if got := d.playbackSnapshot(s, l).play("film"); got.Position != 9 || got.Revision <= remote.Plays[0].PlayedAt {
				t.Fatalf("resuming did not supersede remote: %+v", got)
			}
		})
	}
}

func TestRoamingHistorySameTickRewind(t *testing.T) {
	l := openPlayLog("", quiet())
	if err := l.opened(playRecord{FileID: "same", Name: "video.mp4", PlayedAt: "2020-01-01T00:00:00Z", Duration: 100}); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 0)
	if saved, err := l.progress(playTrack{record: l.active, position: 60}, at); err != nil || !saved {
		t.Fatalf("initial save: %t, %v", saved, err)
	}
	inFlight := l.roamingSnapshot()
	if saved, err := l.progress(playTrack{record: l.active, position: 2}, at); err != nil || !saved {
		t.Fatalf("rewind: %t, %v", saved, err)
	}
	if changed, err := l.applyRoaming(inFlight); changed || err != nil || l.list()[0].Position != 2 {
		t.Fatalf("sync undid a same-tick rewind: %+v %v", l.list(), err)
	}
}

func TestRoamingHistoryDeletionAndReplay(t *testing.T) {
	for _, action := range []string{"clear", "forget"} {
		t.Run(action, func(t *testing.T) {
			l := openPlayLog(filepath.Join(t.TempDir(), "plays.json"), quiet())
			for _, id := range []string{"keep", "same"} {
				if err := l.opened(playRecord{FileID: id, Name: id, PlayedAt: "2020-01-01T00:00:00Z", Position: 40, Duration: 100}); err != nil {
					t.Fatal(err)
				}
			}
			stale := l.roamingSnapshot()
			active := playTrack{record: l.active, position: 70}
			pending := l.beginOpen("same")
			other := l.beginOpen("keep")
			device := openPlayLog(filepath.Join(t.TempDir(), "other.json"), quiet())
			if _, err := device.applyRoaming(stale); err != nil {
				t.Fatal(err)
			}
			var err error
			if action == "forget" {
				err = device.forget("same")
			} else {
				err = device.clear(time.Now())
			}
			if err != nil {
				t.Fatal(err)
			}
			removed := openPlayLog(device.path, quiet()).roamingSnapshot()
			if changed, err := l.applyRoaming(removed); !changed || err != nil {
				t.Fatalf("apply removal: %t, %v", changed, err)
			}
			if err := l.activate(pending, false); err != nil || l.isActive(pending) {
				t.Fatalf("delayed open restored %s: %v", action, err)
			}
			if saved, err := l.progress(active, time.Now()); saved || err != nil {
				t.Fatalf("delayed save restored %s: %t, %v", action, saved, err)
			}
			if err := l.activate(other, true); err != nil || l.isActive(other) != (action == "forget") {
				t.Fatalf("wrong pending opens revoked by %s: %v", action, err)
			}
			l = openPlayLog(l.path, quiet())
			if changed, err := l.applyRoaming(stale); changed || err != nil || !reflect.DeepEqual(removed, l.roamingSnapshot()) {
				t.Fatalf("offline copy revived %s: %+v, %v", action, l.list(), err)
			}
			fresh := l.beginOpen("same")
			fresh.Name, fresh.Position = "replay", 2
			if err := l.activate(fresh, false); err != nil {
				t.Fatal(err)
			}
			if changed, err := device.applyRoaming(l.roamingSnapshot()); !changed || err != nil || device.list()[0].Position != 2 {
				t.Fatalf("deliberate replay blocked by %s: %+v %v", action, device.list(), err)
			}
		})
	}
}

func TestRoamingHistoryFastClockPendingDeletion(t *testing.T) {
	for _, action := range []string{"clear", "forget", "clear unseen"} {
		t.Run(action, func(t *testing.T) {
			a, b := openPlayLog("", quiet()), openPlayLog("", quiet())
			ahead := time.Now().Add(time.Hour).UnixNano()
			old := roamingHistory{Plays: []roamingPlay{{"film", "film.mp4", 60, 100, ahead, 0, 0}}}
			if _, err := a.applyRoaming(old); err != nil {
				t.Fatal(err)
			}
			if action != "clear unseen" {
				if _, err := b.applyRoaming(old); err != nil {
					t.Fatal(err)
				}
			}
			pending := a.beginOpen("film")
			var err error
			if action == "forget" {
				err = b.forget("film")
			} else {
				err = b.clear(time.Now())
			}
			if err != nil {
				t.Fatal(err)
			}
			removed := b.roamingSnapshot()
			if _, err := a.applyRoaming(removed); err != nil {
				t.Fatal(err)
			}
			before := a.roamingSnapshot()
			pending.Name, pending.Position = "delayed.mp4", 20
			if err := a.activate(pending, false); err != nil || a.isActive(pending) || !before.equal(a.roamingSnapshot()) {
				t.Fatalf("late metadata revived removed history: %+v %v", a.list(), err)
			}
			a.releaseOpen(pending)
			if action != "clear unseen" && len(before.Plays) != 0 {
				t.Fatalf("fast play survived removal: %+v", before)
			}
			// A subsequent open has seen the tombstone. Repeating it alongside
			// a different file must not invalidate a pending or provisional replay.
			replay := a.beginOpen("film")
			replay.Name = "new.mp4"
			removed.Plays = []roamingPlay{{"other", "other.mp4", 12, 100, ahead + 2, 0, 0}}
			if _, err := a.applyRoaming(removed); err != nil {
				t.Fatal(err)
			}
			if err := a.activate(replay, true); err != nil || !a.isActive(replay) {
				t.Fatalf("repeat removal revoked newer reservation: %v", err)
			}
			a.releaseOpen(replay)
			removed.Plays[0].PlayedAt++
			if _, err := a.applyRoaming(removed); err != nil {
				t.Fatal(err)
			}
			if saved, err := a.progress(playTrack{record: replay, position: 17}, time.Now()); !saved || err != nil {
				t.Fatalf("repeat removal revoked provisional replay: %t %v", saved, err)
			}
			if got := mergeRoamingHistory(a.roamingSnapshot(), old).play("film"); got.Position != 17 || got.Revision <= ahead || got.PlayedAt >= ahead {
				t.Fatalf("genuine replay lost: %+v", got)
			}
		})
	}
}

func TestRoamingHistoryReservationAfterReplay(t *testing.T) {
	l := openPlayLog("", quiet())
	ahead := time.Now().Add(time.Hour).UnixNano()
	if _, err := l.applyRoaming(roamingHistory{Plays: []roamingPlay{{"film", "replay.mp4", 7, 100, 100, ahead, 0}}}); err != nil {
		t.Fatal(err)
	}
	pending := l.beginOpen("film")
	pending.Name = "film.mp4"
	var older roamingHistory
	older.forget("film", ahead-1)
	if _, err := l.applyRoaming(older); err != nil {
		t.Fatal(err)
	}
	if err := l.activate(pending, false); err != nil || !l.isActive(pending) || pending.Revision <= ahead {
		t.Fatalf("stale deletion revoked a replay it predates: %+v %v", l.list(), err)
	}
}

func TestRoamingHistoryClearCoversOnlyObservedFutureWrites(t *testing.T) {
	l := openPlayLog("", quiet())
	observed := roamingHistory{Plays: []roamingPlay{{"first", "ahead", 80, 100, 90, 300, 0}}}
	if _, err := l.applyRoaming(observed); err != nil {
		t.Fatal(err)
	}
	if err := l.clear(time.Unix(0, 100)); err != nil {
		t.Fatal(err)
	}
	observed.Plays = append(observed.Plays, roamingPlay{"other", "new", 2, 100, 200, 0, 0})
	if _, err := l.applyRoaming(observed); err != nil {
		t.Fatal(err)
	}
	if got := l.list(); len(got) != 1 || got[0].FileID != "other" {
		t.Fatalf("clear allowed stale progress or hid later plays: %+v", got)
	}
}

func TestRoamingHistoryClearWithUnrelatedFastRevision(t *testing.T) {
	l := openPlayLog(filepath.Join(t.TempDir(), "plays.json"), quiet())
	cutoff := time.Now().Add(time.Hour).UnixNano()
	fast := roamingPlay{FileID: "fast", Name: "future.mp4", PlayedAt: cutoff + int64(time.Hour)}
	if _, err := l.applyRoaming(roamingHistory{Plays: []roamingPlay{fast}}); err != nil {
		t.Fatal(err)
	}
	rec := l.beginOpen("offline")
	rec.Name, rec.Duration, rec.Position = "film.mp4", 100, 18
	if err := l.activate(rec, false); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(rec)
	pending := l.beginOpen("offline")
	offline := l.roamingSnapshot()
	stale := offline.play("offline")
	if stale.PlayedAt >= cutoff || stale.revision() <= fast.PlayedAt {
		t.Fatalf("expected an inflated offline write: %+v", stale)
	}
	clear := roamingHistory{ClearedAt: cutoff}
	for _, merged := range []roamingHistory{mergeRoamingHistory(offline, clear), mergeRoamingHistory(clear, offline)} {
		if len(merged.Plays) != 1 || merged.Plays[0] != fast {
			t.Fatalf("clear missed an unknown pre-clear write or lost an unknown future one: %+v", merged)
		}
	}
	// A lower logical revision can win once the covered row is discarded.
	fresh := roamingPlay{FileID: "offline", Name: "film.mp4", Position: 4, Duration: 100, PlayedAt: cutoff + 1}
	clear.Plays = []roamingPlay{fresh}
	if _, err := l.applyRoaming(clear); err != nil {
		t.Fatal(err)
	}
	if saved, err := l.progress(playTrack{record: rec, position: 55, lastMotion: time.Now()}, time.Now()); saved || err != nil || l.isActive(rec) {
		t.Fatalf("live save recreated cleared progress: %t, %v", saved, err)
	}
	if err := l.activate(pending, false); err != nil || l.isActive(pending) {
		t.Fatalf("clear failed to revoke a pending open: %v", err)
	}
	if got := openPlayLog(l.path, quiet()).roamingSnapshot(); got.play("offline") != fresh || got.play("fast") != fast {
		t.Fatalf("offline write shadowed post-clear playback: %+v", got)
	}
}

func TestRoamingHistorySlowReplaySeesOnlyCurrentClear(t *testing.T) {
	d := playsService(t, `{"events":[]}`, 0)
	s, _ := d.active()
	l := s.playLog()
	cutoff := time.Now().Add(time.Hour).UnixNano()
	clear := roamingHistory{ClearedAt: cutoff}
	clear.forget("film", cutoff+100)
	if _, err := l.applyRoaming(clear); err != nil {
		t.Fatal(err)
	}
	rec := l.beginOpen("film")
	rec.Name, rec.Position, rec.Duration = "film.mp4", 2, 100
	if err := l.activate(rec, false); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(rec)
	d.player = &PlayerService{track: playTrack{record: rec, fileID: "film", account: s.key, valid: true, position: 8, duration: 100, sampledAt: time.Now()}}
	if got, err := d.LocalPlaybackPosition(s.key, "film"); err != nil || got == nil || got.Position != 8 || got.SeenClear != playStamp(cutoff) || playNanos(got.PlayedAt) >= cutoff {
		t.Fatalf("slow live replay lost cutoff proof or real time: %+v %v", got, err)
	}
	if saved, err := d.SavePlayback(); !saved || err != nil {
		t.Fatal(saved, err)
	}
	replay := openPlayLog(l.path, quiet()).roamingSnapshot()
	p := replay.play("film")
	if !replay.valid() || p.SeenClear != cutoff || p.PlayedAt >= cutoff || p.Revision <= clear.forgottenAt("film") || p.Position != 8 {
		t.Fatalf("replay lost causal proof across restart: %+v", replay)
	}
	peer := openPlayLog("", quiet())
	if _, err := peer.applyRoaming(replay); err != nil || !peer.roamingSnapshot().equal(replay) {
		t.Fatalf("could not import slow-clock replay: %+v %v", peer.list(), err)
	}
	if err := peer.clear(time.Now()); err != nil {
		t.Fatal(err)
	}
	newClear := peer.roamingSnapshot()
	if newClear.ClearedAt <= cutoff || len(mergeRoamingHistory(newClear, replay).Plays) != 0 {
		t.Fatalf("second slow-clock clear didn't supersede first: %+v", newClear)
	}
	if _, err := l.applyRoaming(roamingHistory{ClearedAt: cutoff + 1}); err != nil || l.isActive(rec) || len(l.list()) != 0 {
		t.Fatalf("proof for a previous clear exempted a live replay from a newer clear: %+v %v", l.list(), err)
	}
	var exact roamingHistory
	exact.forget("film", p.Revision)
	if got := mergeRoamingHistory(exact, replay); len(got.Plays) != 0 {
		t.Fatalf("a proof must not bypass an exact deletion: %+v", got)
	}
}

func TestRoamingHistoryLegacyInflatedRowsAtStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plays.json")
	legacy := `{"version":1,"clearedAt":"1970-01-01T00:00:00.0000001Z","plays":[
		{"fileId":"old","name":"old","playedAt":"1970-01-01T00:00:00.00000009Z","revision":500},
		{"fileId":"previous","name":"previous","playedAt":"1970-01-01T00:00:00.00000008Z","revision":400,"seenClear":99},
		{"fileId":"fresh","name":"fresh","playedAt":"1970-01-01T00:00:00.000000101Z"}]}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	l := openPlayLog(path, quiet())
	if rows := l.list(); len(rows) != 1 || rows[0].FileID != "fresh" {
		t.Fatalf("stale records visible before first sync: %+v", rows)
	}
	legacyWire := roamingHistory{ClearedAt: 100, Plays: []roamingPlay{
		{FileID: "old", Name: "old", PlayedAt: 90, Revision: 500},
		{FileID: "other", Name: "other", PlayedAt: 102},
	}}
	if _, err := l.applyRoaming(legacyWire); err != nil || len(l.list()) != 2 || l.list()[0].FileID != "other" {
		t.Fatalf("legacy wire should drop only the covered row: %+v %v", l.list(), err)
	}
}

func TestRoamingHistoryReplayDuringClear(t *testing.T) {
	l := openPlayLog("", quiet())
	if err := l.opened(playRecord{FileID: "same", PlayedAt: "2020-01-01T00:00:00Z", Position: 70}); err != nil {
		t.Fatal(err)
	}
	pending := l.beginOpen("same")
	pending.Name = "new"
	incoming := roamingHistory{ClearedAt: playNanos("2020-01-02T00:00:00Z")}
	if _, err := l.applyRoaming(incoming); err != nil {
		t.Fatal(err)
	}
	if err := l.activate(pending, false); err != nil {
		t.Fatal(err)
	}
	if saved, err := l.progress(playTrack{record: pending, position: 15}, time.Now()); err != nil || !saved {
		t.Fatalf("old remote clear revoked the newer open: %t, %v", saved, err)
	}
	if changed, err := l.applyRoaming(incoming); changed || err != nil || l.list()[0].Position != 15 {
		t.Fatalf("repeated clear removed replay: %+v %v", l.list(), err)
	}
}

func TestRoamingHistoryKeepsUnshareableRowsLocal(t *testing.T) {
	l := openPlayLog("", quiet())
	row := playRecord{FileID: "old", Name: "legacy.mp4", Position: 35, Duration: 100}
	if err := l.opened(row); err != nil {
		t.Fatal(err)
	}
	incoming := roamingHistory{Plays: []roamingPlay{{"remote", "video.mp4", 8, 20, 1, 0, 0}}}
	if _, err := l.applyRoaming(incoming); err != nil {
		t.Fatal(err)
	}
	if got := l.list(); len(got) != 2 || got[1] != row || !reflect.DeepEqual(l.roamingSnapshot(), incoming) {
		t.Fatalf("unrelated sync lost or published local-only progress: %+v", got)
	}
}

func TestRoamingHistoryFailureKeepsLiveOpens(t *testing.T) {
	l := openPlayLog("", quiet())
	if err := l.opened(playRecord{FileID: "same", Name: "one", PlayedAt: "2020-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	active, pending := l.active, l.beginOpen("same")
	before := l.roamingSnapshot()
	l.path = filepath.Join(t.TempDir(), "missing", "plays.json")
	if changed, cleared, ids, err := l.applyRoamingChanges(roamingHistory{ClearedAt: time.Now().UnixNano()}); changed || cleared != "" || ids != nil || err == nil || !reflect.DeepEqual(before, l.roamingSnapshot()) {
		t.Fatalf("failed write changed history: %+v %v", l.list(), err)
	}
	l.path = ""
	if saved, err := l.progress(playTrack{record: active, position: 35}, time.Now()); !saved || err != nil {
		t.Fatalf("failed write broke active save: %t %v", saved, err)
	}
	if err := l.activate(pending, true); err != nil || !l.isActive(pending) {
		t.Fatalf("failed write revoked pending open: %v", err)
	}
}

func TestRoamingHistoryCompaction(t *testing.T) {
	l := openPlayLog(filepath.Join(t.TempDir(), "plays.json"), quiet())
	for _, id := range []string{"keep", "forgotten"} {
		if err := l.opened(playRecord{FileID: id, Name: id, PlayedAt: "2020-01-01T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}
	}
	offline := l.roamingSnapshot()
	// Force compaction on the local deletion without relying on clock ticks.
	var others roamingHistory
	at := time.Now().Add(time.Hour).UnixNano()
	for i := range maxForgotten {
		others.forget(fmt.Sprint("extra", i), at)
	}
	if _, err := l.applyRoaming(others); err != nil {
		t.Fatal(err)
	}
	if err := l.forget("forgotten"); err != nil {
		t.Fatal(err)
	}
	l = openPlayLog(l.path, quiet())
	snap := l.roamingSnapshot()
	if !snap.valid() || snap.PrunedAt != 0 || snap.ClearedAt != 0 || snap.Archived["forgotten"] == 0 {
		t.Fatalf("lost archived deletion or introduced a global cutoff: %+v", snap)
	}
	offline.Plays = append(offline.Plays, roamingPlay{"unseen", "offline.mp4", 3, 100, 1, 0, 0})
	if _, err := l.applyRoaming(offline); err != nil {
		t.Fatal(err)
	}
	if rows := l.list(); len(rows) != 2 || rows[0].FileID != "keep" || rows[1].FileID != "unseen" {
		t.Fatalf("compaction lost an offline play or revived a deletion: %+v", rows)
	}
	snap.Archived["forgotten"]++
	if snap.Archived["forgotten"] == l.roamingSnapshot().Archived["forgotten"] {
		t.Fatal("published archive aliases the live log")
	}
}

func TestRoamingHistoryLegacyPruning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plays.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"prunedAt":100,"forgotten":{"deleted":110}}`), 0600); err != nil {
		t.Fatal(err)
	}
	l := openPlayLog(path, quiet())
	var legacy roamingHistory
	if err := json.Unmarshal([]byte(`{"prunedAt":200,"forgotten":{"remote":201}}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := l.applyRoaming(legacy); err != nil {
		t.Fatal(err)
	}
	offline := roamingHistory{Plays: []roamingPlay{{"deleted", "a", 5, 100, 100, 0, 0}, {"remote", "b", 2, 100, 90, 0, 0}, {"unknown", "c", 9, 100, 80, 0, 0}}}
	if _, err := l.applyRoaming(offline); err != nil {
		t.Fatal(err)
	}
	if got := openPlayLog(path, quiet()).roamingSnapshot(); got.PrunedAt != 0 || len(got.Plays) != 1 || got.Plays[0].FileID != "unknown" {
		t.Fatalf("legacy cutoff erased an unknown ID or discarded an exact deletion: %+v", got)
	}
}

func TestRoamingHistoryBoundedArchive(t *testing.T) {
	var a, b roamingHistory
	for i := range maxForgotten + maxArchived + 1 {
		id := fmt.Sprintf("f%04d", i)
		if i%2 == 0 {
			a.forget(id, 100)
		} else {
			b.forget(id, 100)
		}
	}
	a.compact()
	b.compact()
	merged := mergeRoamingHistory(a, b)
	if !merged.valid() || !merged.equal(mergeRoamingHistory(b, a)) || !merged.equal(mergeRoamingHistory(merged, a)) {
		t.Fatal("equal-time compaction failed to converge")
	}
	last := fmt.Sprintf("f%04d", maxForgotten+maxArchived-1)
	evicted := fmt.Sprintf("f%04d", maxForgotten+maxArchived)
	deleted := func(id string, at int64) bool {
		return (roamingPlay{FileID: id, PlayedAt: at}).deleted(merged.ClearedAt, merged.forgottenAt(id))
	}
	if !deleted(last, 100) || deleted(last, 101) || deleted(evicted, 1) || deleted("unseen", 1) {
		t.Fatal("archive did not retain a bounded prefix of exact deletions")
	}
	changed := mergeRoamingHistory(merged, merged)
	changed.Archived[last]++
	if merged.equal(changed) {
		t.Fatal("archive change missed by snapshot comparison")
	}
}

func TestRoamingHistoryArchivedDeletionAndLiveReplay(t *testing.T) {
	d := playsService(t, `{"events":[]}`, 0)
	s, _ := d.active()
	l := s.playLog()
	if err := l.opened(playRecord{FileID: "same", Name: "clip.mp4", Position: 45, Duration: 100, PlayedAt: "2020-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	old := playTrack{account: s.key, fileID: "same", record: l.active, valid: true, position: 46, duration: 100, sampledAt: time.Now()}
	d.player = &PlayerService{track: old}
	var incoming roamingHistory
	at := time.Now().Add(time.Hour).UnixNano()
	incoming.forget("same", at)
	for i := range maxForgotten {
		incoming.forget(fmt.Sprint("other", i), at+1)
	}
	incoming.compact()
	_, cleared, ids, err := l.applyRoamingChanges(incoming)
	if err != nil || cleared != "" || len(ids) != maxForgotten+1 || ids[len(ids)-1] != "same" || l.isActive(old.record) {
		t.Fatalf("archived deletion missed active file: %q %v %v", cleared, ids, err)
	}
	fresh := l.beginOpen("same")
	fresh.Name, fresh.Position, fresh.Duration = "clip.mp4", 5, 100
	if err := l.activate(fresh, false); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(fresh)
	if got, err := d.PlaybackPosition(s.key, "same"); err != nil || got == nil || got.Position != 5 {
		t.Fatalf("old handle masked replay: %+v %v", got, err)
	}
	d.player.track.record = fresh
	d.player.track.position, d.player.track.sampledAt = 7, time.Now()
	incoming.Plays = []roamingPlay{{"unrelated", "other.mp4", 8, 100, 100, 0, 0}}
	if _, cleared, ids, err := l.applyRoamingChanges(incoming); err != nil || cleared != "" || ids != nil {
		t.Fatalf("repeated archived deletion recalled replay: %q %v %v", cleared, ids, err)
	}
	if got, err := d.PlaybackPosition(s.key, "same"); err != nil || got == nil || got.Position != 7 {
		t.Fatalf("future tombstone masked unsaved replay: %+v %v", got, err)
	}
	d.notePlayback(old)
	if saved, err := d.SavePlayback(); err != nil || !saved || fresh.Revision <= at || l.list()[0].Position != 7 {
		t.Fatalf("replay did not survive stale handle or deletion: %+v %v", l.list(), err)
	}
}

func TestRoamingHistoryRemovalNotifications(t *testing.T) {
	l := openPlayLog("", quiet())
	if _, err := l.applyRoaming(roamingHistory{Plays: []roamingPlay{{"newer", "new", 8, 100, 20, 200, 0}, {"old", "old", 30, 100, 50, 0, 0}}}); err != nil {
		t.Fatal(err)
	}
	incoming := roamingHistory{Plays: []roamingPlay{{"old", "replayed", 2, 100, 150, 0, 0}}}
	incoming.Forgotten = map[string]int64{"newer": 100, "pending": 100, "old": 100}
	changed, cleared, ids, err := l.applyRoamingChanges(incoming)
	if !changed || cleared != "" || err != nil || !reflect.DeepEqual(ids, []string{"old", "pending"}) {
		t.Fatalf("wrong replay or pending invalidations: %t %q %v %v", changed, cleared, ids, err)
	}
	incoming.Plays[0].Position++
	incoming.Plays[0].PlayedAt++
	if changed, cleared, ids, err := l.applyRoamingChanges(incoming); !changed || cleared != "" || ids != nil || err != nil {
		t.Fatalf("progress after replay reissued a deletion: %t %q %v %v", changed, cleared, ids, err)
	}
	incoming.Forgotten["pending"]++
	if _, _, ids, err := l.applyRoamingChanges(incoming); err != nil || !reflect.DeepEqual(ids, []string{"pending"}) {
		t.Fatalf("newer deletion missed: %v %v", ids, err)
	}
	if changed, cleared, ids, err := l.applyRoamingChanges(roamingHistory{ClearedAt: 300}); !changed || cleared != "1970-01-01T00:00:00.0000003Z" || ids != nil || err != nil {
		t.Fatalf("missing clear: %t %q %v %v", changed, cleared, ids, err)
	}
	incoming = roamingHistory{ClearedAt: 300, Plays: []roamingPlay{{"other", "other", 6, 100, 200, 301, 300}}}
	if changed, cleared, ids, err := l.applyRoamingChanges(incoming); !changed || cleared != "" || ids != nil || err != nil {
		t.Fatalf("unrelated playback reissued clear: %t %q %v %v", changed, cleared, ids, err)
	}
}

func TestRoamingHistoryRejectsUnsafeData(t *testing.T) {
	l := openPlayLog("", quiet())
	p := roamingPlay{"file", "video.mkv", 3, 100, 100, 0, 0}
	for _, bad := range []roamingHistory{
		{ClearedAt: time.Now().Add(48 * time.Hour).UnixNano()},
		{ClearedAt: 100, Plays: []roamingPlay{{"file", "name", 0, 0, 1, 102, 101}}},
		{ClearedAt: 100, Plays: []roamingPlay{{"file", "name", 0, 0, 101, 102, 100}}},
		{Plays: []roamingPlay{p, p}},
		{Plays: []roamingPlay{{"../file", "name", 0, 0, 1, 0, 0}}},
		{Plays: []roamingPlay{{"file", "https://example.com/signed", 0, 0, 1, 0, 0}}},
		{Plays: []roamingPlay{{"file", "name", math.NaN(), 0, 1, 0, 0}}},
		{Plays: []roamingPlay{{"file", "name", -1, 0, 1, 0, 0}}},
		{Plays: []roamingPlay{{"file", "name", 1, math.Inf(1), 1, 0, 0}}},
		{Plays: []roamingPlay{{"file", strings.Repeat("&", 2000), 0, 0, 1, 0, 0}}},
		{Plays: []roamingPlay{{"file", "name", 0, 0, 1, -1, 0}}},
		{Plays: []roamingPlay{{"file", "name", 0, 0, 2, 1, 0}}},
		{Plays: []roamingPlay{{"file", "name", 0, 0, 1, time.Now().Add(48 * time.Hour).UnixNano(), 0}}},
		{playTombstones: playTombstones{Forgotten: map[string]int64{"https://example.com": 1}}},
		{playTombstones: playTombstones{Archived: map[string]int64{"../invalid": 1}}},
		{playTombstones: playTombstones{Archived: map[string]int64{"file": 100}}, Plays: []roamingPlay{p}},
		{playTombstones: playTombstones{Forgotten: map[string]int64{"file": 100}, Archived: map[string]int64{"file": 90}}},
	} {
		if changed, err := l.applyRoaming(bad); changed || err == nil {
			t.Errorf("accepted unsafe history: %+v", bad)
		}
	}
	if got := l.roamingSnapshot(); !got.valid() || !reflect.DeepEqual(got, roamingHistory{}) {
		t.Fatalf("rejected data left state behind: %+v", got)
	}
	large := roamingHistory{ClearedAt: 1699999999999999999}
	for i := range maxPlays {
		large.Plays = append(large.Plays, roamingPlay{fmt.Sprintf("%0256d", i), strings.Repeat("&", 512), 1, 100, large.ClearedAt, 1700000000000000001, large.ClearedAt})
	}
	for i := range maxForgotten + maxArchivedBytes/256 {
		large.forget(fmt.Sprintf("%0256d", i+maxPlays), 1700000000000000000)
	}
	large.compact()
	if raw, err := json.Marshal(large); err != nil || !large.valid() || len(raw) > roamingLimit-6*1024 {
		t.Fatalf("wire size %d bytes, %v", len(raw), err)
	}
	large.Archived[strings.Repeat("x", 256)] = large.ClearedAt + 1
	if large.valid() {
		t.Fatal("accepted an oversized deletion archive")
	}
}

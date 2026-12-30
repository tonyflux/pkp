package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/index"
	"github.com/tonyflux/pkp/internal/mpv"
)

// Seed a confirmed play with the test's timestamp.
func (l *playLog) opened(rec playRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active = &rec
	l.lastSample, l.remoteAt = time.Time{}, time.Time{}
	return l.putLocked(rec, l.indexLocked(rec.FileID))
}

func TestPlayLogRoundTripsAndCaps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plays-dev.json")
	l := openPlayLog(path, quiet())
	for i := range maxPlays + 5 {
		l.opened(playRecord{FileID: fmt.Sprint("f", i), Name: fmt.Sprint("v", i, ".mkv"), Duration: 100, PlayedAt: "2026-10-13T00:00:00Z"})
	}
	// Reopening moves a file to the top instead of duplicating it.
	l.opened(playRecord{FileID: "f10", Name: "v10.mkv", Position: 5, Duration: 100})
	l.progress(playTrack{fileID: "f10", record: l.active, position: 42}, time.Date(2026, 10, 13, 1, 0, 0, 0, time.UTC))
	l.progress(playTrack{fileID: "unknown", position: 1, duration: 1}, time.Now())
	l.forget("f53")

	got := openPlayLog(path, quiet()).list()
	if len(got) != maxPlays-1 {
		t.Fatalf("records = %d, want %d (capped, then one forgotten)", len(got), maxPlays-1)
	}
	if got[0].FileID != "f10" || got[0].Position != 42 || got[0].Duration != 100 || got[0].PlayedAt != "2026-10-13T01:00:00Z" {
		t.Errorf("top = %+v, want f10 at 42s of 100s", got[0])
	}
	if got[1].FileID != "f54" {
		t.Errorf("second = %s, want the newest other play f54", got[1].FileID)
	}
	for _, r := range got {
		switch r.FileID {
		case "unknown", "f53", "f0", "f4":
			t.Errorf("%s should not be recorded", r.FileID)
		}
	}
}

func TestPlayLogMovesAnUnreadableFileAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plays-dev.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openPlayLog(path, quiet()).list(); len(got) != 0 {
		t.Errorf("records = %v, want none", got)
	}
	if _, err := os.Stat(path + ".bad"); err != nil {
		t.Errorf("the unreadable file was not kept aside: %v", err)
	}
}

func TestPlayLogWithoutPathStaysInMemory(t *testing.T) {
	l := openPlayLog("", quiet())
	l.opened(playRecord{FileID: "f1"})
	if got := l.list(); len(got) != 1 {
		t.Errorf("records = %v", got)
	}
}

func TestPlayTrackReportsEveryStepAndTheEnd(t *testing.T) {
	var tr playTrack
	if tr.observe("f1", PlayerState{Position: 30, Duration: 100}) {
		t.Error("a file other than the tracked one must not report")
	}
	tr = playTrack{fileID: "f1"}
	steps := []struct {
		state PlayerState
		want  bool
	}{
		{PlayerState{Loading: true, Position: 500, Duration: 900}, false}, // still the old file's figures
		{PlayerState{Position: 3, Duration: 0}, false},                    // mpv has not said the runtime yet
		{PlayerState{Position: 10, Duration: 100}, false},
		{PlayerState{Position: 15, Duration: 100}, true},
		{PlayerState{Position: 29, Duration: 100}, false},
		{PlayerState{Position: 31, Duration: 100}, true},
		{PlayerState{Position: 35, Duration: 100, EOF: true}, true},
		{PlayerState{Position: 35, Duration: 100, EOF: true}, false},
	}
	for i, s := range steps {
		if got := tr.observe("f1", s.state); got != s.want {
			t.Errorf("step %d (%+v) reported %v, want %v", i, s.state, got, s.want)
		}
	}
	if got := tr.end(); !got.valid || got.fileID != "f1" || got.position != 35 || got.duration != 100 || got.account != "" {
		t.Errorf("end = %+v", got)
	}
	if tr.end().valid {
		t.Error("end must forget the file")
	}
}

func TestShortcutFallbackProtectsCloudUntilProgress(t *testing.T) {
	for _, start := range []float64{0, 60} {
		t.Run(fmt.Sprint(start), func(t *testing.T) {
			events := `{"events":[` + playEvent("f1", "2020-01-02T08:00:00Z", 2895, 6600, liveRef("f1")) + `]}`
			d := playsService(t, events, 0)
			owner, _ := d.active()
			l := owner.playLog()
			if start != 0 {
				if err := l.opened(playRecord{FileID: "f1", Position: start, PlayedAt: "2020-01-01T08:00:00Z"}); err != nil {
					t.Fatal(err)
				}
			}
			before := l.list()
			rec := l.beginOpen("f1")
			rec.Name = "clip.mp4"
			if err := l.activate(rec, true); err != nil {
				t.Fatal(err)
			}
			l.releaseOpen(rec)
			p := &PlayerService{onPlayback: d.notePlayback}
			d.player = p
			p.track = playTrack{fileID: "f1", account: owner.key, saved: start, record: rec, fallback: true}
			for _, pos := range []float64{0, start, start + 4} {
				if p.track.observe("f1", PlayerState{Position: pos, Duration: 6600}) {
					t.Fatal("brief fallback requested a periodic write")
				}
			}
			if saved, err := d.SavePlayback(); saved || err != nil {
				t.Fatalf("save on lock = %t, %v", saved, err)
			}
			if got, err := d.PlaybackPosition(owner.key, "f1"); err != nil || got == nil || got.Position != 2895 {
				t.Fatalf("live fallback masked recovered cloud position: %+v, %v", got, err)
			}
			brief := p.track.end()
			p.reportPlayback(brief)
			if got := l.list(); len(got) != len(before) || len(got) > 0 && got[0] != before[0] {
				t.Fatalf("brief fallback changed local history: %+v -> %+v", before, got)
			}
			if got, err := d.PlaybackPosition(owner.key, "f1"); err != nil || got == nil || got.Position != 2895 {
				t.Fatalf("closed fallback masked recovered cloud position: %+v, %v", got, err)
			}
			p.track = brief
			if !p.track.observe("f1", PlayerState{Position: start + 15, Duration: 6600}) {
				t.Fatal("continued playback did not request a save")
			}
			p.reportPlayback(p.track)
			p.track.observe("f1", PlayerState{Position: start + 17, Duration: 6600})
			p.reportPlayback(p.track.end())
			if got := openPlayLog(l.path, quiet()).list(); len(got) != 1 || got[0].Position != start+17 || got[0].Name != "clip.mp4" {
				t.Fatalf("real playback not persisted: %+v", got)
			}
		})
	}
}

func TestShortcutFallbackCannotReviveClearedHistory(t *testing.T) {
	for _, action := range []string{"clear", "forget", "reopen"} {
		t.Run(action, func(t *testing.T) {
			l := openPlayLog("", quiet())
			track := playTrack{fileID: "f1", record: l.beginOpen("f1"), fallback: true}
			if err := l.activate(track.record, true); err != nil {
				t.Fatal(err)
			}
			l.releaseOpen(track.record)
			if !track.observe("f1", PlayerState{Position: 8, Duration: 8, EOF: true}) {
				t.Fatal("finished short track was not saved")
			}
			switch action {
			case "clear":
				l.clear(time.Now())
			case "forget":
				l.forget("f1")
			case "reopen":
				l.opened(playRecord{FileID: "f1", Position: 50})
			}
			if saved, err := l.progress(track, time.Now()); saved || err != nil {
				t.Fatalf("late save accepted after %s: %t, %v", action, saved, err)
			}
		})
	}
}

func TestPlayLogInvalidatesOnlyDeletedOpens(t *testing.T) {
	for _, action := range []string{"clear", "forget", "other", "failed clear", "failed forget"} {
		t.Run(action, func(t *testing.T) {
			l := openPlayLog("", quiet())
			if err := l.opened(playRecord{FileID: "f1", Position: 9}); err != nil {
				t.Fatal(err)
			}
			old := playTrack{record: l.active, position: 13}
			pending := l.beginOpen("f1")
			defer l.releaseOpen(pending)
			failed := action == "failed clear" || action == "failed forget"
			if failed {
				l.path = filepath.Join(t.TempDir(), "missing", "plays.json")
			}
			var err error
			switch action {
			case "clear", "failed clear":
				err = l.clear(time.Now())
			case "forget", "failed forget":
				err = l.forget("f1")
			case "other":
				err = l.forget("f2")
			}
			if (err != nil) != failed {
				t.Fatalf("%s: %v", action, err)
			}
			l.path = ""
			keep := failed || action == "other"
			if saved, err := l.progress(old, time.Now()); saved != keep || err != nil {
				t.Fatalf("outgoing save = %t, %v", saved, err)
			}
			if err := l.activate(pending, true); err != nil {
				t.Fatal(err)
			}
			late := playTrack{record: pending, position: 26}
			if saved, err := l.progress(late, time.Now()); saved != keep || err != nil {
				t.Fatalf("pending save = %t, %v", saved, err)
			}
			if err := l.opened(playRecord{FileID: "f1", Position: 32}); err != nil {
				t.Fatal(err)
			}
			for _, stale := range []playTrack{old, late} {
				if saved, err := l.progress(stale, time.Now()); saved || err != nil {
					t.Fatalf("stale save after replay = %t, %v", saved, err)
				}
			}
			if rows := l.list(); len(rows) != 1 || rows[0].Position != 32 {
				t.Fatalf("replay lost: %+v", rows)
			}
		})
	}
}

// activePlays is the play record of the account on screen.
func activePlays(t *testing.T, svc *DriveService) *playLog {
	t.Helper()
	s, err := svc.active()
	if err != nil {
		t.Fatal(err)
	}
	return s.playLog()
}

// playsService serves the cloud play history from events, or fails with
// status when it is non-zero.
func playsService(t *testing.T, events string, status int) *DriveService {
	return newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		if r.URL.Path != "/drive/v1/events" {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var filters map[string]map[string]any
		if err := json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters); err != nil || filters["type"]["in"] != drive.EventTypePlay {
			t.Errorf("filters = %q", r.URL.Query().Get("filters"))
		}
		if status != 0 {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":"permission_denied","error_code":10}`)
			return
		}
		io.WriteString(w, events)
	})
}

func playEvent(id, at string, seconds, duration int, ref string) string {
	if ref != "" {
		ref = `,"reference_resource":` + ref
	}
	return fmt.Sprintf(`{"id":"e-%s","type":"TYPE_PLAY","file_id":%q,"file_name":"%s.mkv","updated_time":%q,
		"params":{"play_seconds":"%d","play_duration":"%d"}%s}`, id, id, id, at, seconds, duration, ref)
}

func liveRef(id string) string {
	return fmt.Sprintf(`{"kind":"drive#file","id":%q,"name":"%s-now.mkv","thumbnail_link":"https://thumb/%s"}`, id, id, id)
}

func TestRecentPlaysMergesCloudAndLocal(t *testing.T) {
	events := `{"events":[` +
		playEvent("both", "2026-10-12T20:00:00+08:00", 600, 7200, liveRef("both")) + "," + // local is newer
		playEvent("cloud", "2026-10-12T19:00:00+08:00", 100, 3600, liveRef("cloud")) + "," +
		playEvent("done", "2026-10-12T18:00:00+08:00", 3595, 3600, liveRef("done")) + "," + // within 10 s of the end
		playEvent("binned", "2026-10-12T17:00:00+08:00", 50, 3600, `{"kind":"drive#file","id":"binned","trashed":true}`) + "," +
		playEvent("deleted", "2026-10-12T16:00:00+08:00", 50, 3600, "") + "," +
		playEvent("opened", "2026-10-12T15:00:00+08:00", 2, 0, liveRef("opened")) + // no progress yet: still listed
		`]}`
	svc := playsService(t, events, 0)

	s := activeIndex(svc)
	if err := s.store.Upsert([]index.Row{
		{ID: "indexed", Kind: drive.KindFile, Name: "renamed.mkv", Category: "video", ThumbnailLink: "https://thumb/fresh"},
		{ID: "trashed", Kind: drive.KindFile, Name: "t.mkv", Category: "video", Trashed: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetMeta(index.MetaFullAt, "2026-10-13T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	plays := activePlays(t, svc)
	for _, r := range []playRecord{
		{FileID: "both", Name: "both.mkv", Position: 900, Duration: 0, PlayedAt: "2026-10-12T13:00:00Z"},
		{FileID: "indexed", Name: "old.mkv", Thumbnail: "https://thumb/stale", Position: 300, Duration: 1000, PlayedAt: "2026-10-12T10:00:00Z"},
		{FileID: "trashed", Name: "t.mkv", Position: 300, Duration: 1000, PlayedAt: "2026-10-12T09:00:00Z"},
		{FileID: "absent", Name: "a.mkv", Position: 300, Duration: 1000, PlayedAt: "2026-10-12T08:00:00Z"},
		{FileID: "binned", Name: "binned.mkv", Position: 60, Duration: 3600, PlayedAt: "2026-10-12T06:30:00Z"},
		{FileID: "finished", Name: "f.mkv", Position: 990, Duration: 1000, PlayedAt: "2026-10-12T06:00:00Z"},
	} {
		plays.opened(r)
	}

	got, err := svc.RecentPlays(20)
	if err != nil {
		t.Fatalf("recent plays: %v", err)
	}
	want := []RecentPlay{
		// Local was played after the cloud event: its position wins, the
		// cloud keeps the runtime it knows, the name and the thumbnail.
		{FileID: "both", Name: "both-now.mkv", Thumbnail: "https://thumb/both", Position: 900, Duration: 7200, PlayedAt: "2026-10-12T13:00:00Z", Revision: "2026-10-12T13:00:00Z", Available: true, Local: true},
		{FileID: "cloud", Name: "cloud-now.mkv", Thumbnail: "https://thumb/cloud", Position: 100, Duration: 3600, PlayedAt: "2026-10-12T11:00:00Z", Available: true},
		{FileID: "indexed", Name: "renamed.mkv", Thumbnail: "https://thumb/fresh", Position: 300, Duration: 1000, PlayedAt: "2026-10-12T10:00:00Z", Revision: "2026-10-12T10:00:00Z", Available: true, Local: true},
		{FileID: "trashed", Name: "t.mkv", Position: 300, Duration: 1000, PlayedAt: "2026-10-12T09:00:00Z", Revision: "2026-10-12T09:00:00Z", Local: true},
		{FileID: "absent", Name: "a.mkv", Position: 300, Duration: 1000, PlayedAt: "2026-10-12T08:00:00Z", Revision: "2026-10-12T08:00:00Z", Local: true},
		{FileID: "opened", Name: "opened-now.mkv", Thumbnail: "https://thumb/opened", Position: 2, PlayedAt: "2026-10-12T07:00:00Z", Available: true},
		// The cloud says it is in the bin: kept for remove, not offered to play.
		{FileID: "binned", Name: "binned.mkv", Position: 60, Duration: 3600, PlayedAt: "2026-10-12T06:30:00Z", Revision: "2026-10-12T06:30:00Z", Local: true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries:\n%+v\nwant %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d:\n got  %+v\n want %+v", i, got[i], want[i])
		}
	}

	if limited, _ := svc.RecentPlays(2); len(limited) != 2 || limited[0].FileID != "both" {
		t.Errorf("limit 2 = %+v", limited)
	}

	if err := svc.ForgetPlay("absent"); err != nil {
		t.Fatal(err)
	}
	after, _ := svc.RecentPlays(20)
	for _, p := range after {
		if p.FileID == "absent" {
			t.Error("a forgotten play is still listed")
		}
	}
}

// Before the index has walked the drive it cannot say a file is gone, so a
// local play stays available.
func TestRecentPlaysTrustsLocalRecordsBeforeTheIndexIsReady(t *testing.T) {
	svc := playsService(t, `{"events":[]}`, 0)
	activePlays(t, svc).opened(playRecord{FileID: "absent", Name: "a.mkv", Position: 30, Duration: 100, PlayedAt: "2026-10-12T08:00:00Z"})
	got, err := svc.RecentPlays(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Available || !got[0].Local {
		t.Errorf("got %+v, want one available local entry", got)
	}
}

func TestRecentPlaysFallsBackToLocalWhenTheCloudFails(t *testing.T) {
	svc := playsService(t, "", http.StatusForbidden)
	activePlays(t, svc).opened(playRecord{FileID: "f1", Name: "a.mkv", Position: 30, Duration: 100, PlayedAt: "2026-10-12T08:00:00Z"})
	got, err := svc.RecentPlays(5)
	if err != nil {
		t.Fatalf("a cloud failure with a local record must not fail: %v", err)
	}
	if len(got) != 1 || got[0].FileID != "f1" {
		t.Errorf("got %+v", got)
	}

	if _, err := svc.RemoveAccount(svc.Status().AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RecentPlays(5); err == nil {
		t.Error("with no account there is neither source; want an error")
	}
	if err := svc.ForgetPlay("f1"); err == nil {
		t.Error("ForgetPlay with no account: want an error")
	}
}

// The local record survives a restart: it is per account, in the config dir.
func TestPlayRecordIsPerAccountOnDisk(t *testing.T) {
	svc := playsService(t, `{"events":[]}`, 0)
	activePlays(t, svc).opened(playRecord{FileID: "f1", Name: "a.mkv", Position: 30, Duration: 100, PlayedAt: "2026-10-12T08:00:00Z"})
	path := filepath.Join(svc.configDir, "plays-"+drive.DeviceIDFor("user@example.com")+".json")
	if got := openPlayLog(path, quiet()).list(); len(got) != 1 || got[0].FileID != "f1" {
		t.Errorf("read back from %s: %+v", path, got)
	}
	seedSession(t, svc, "other@example.com")
	if got := activePlays(t, svc).list(); len(got) != 0 {
		t.Errorf("another account sees %+v", got)
	}
}

// Clear hides this computer's record and cloud events at or before that
// moment. A later cloud event and a later local play still show, including
// one watched to the end. Files are not involved.
func TestClearPlaysHidesOlderHistoryOnThisComputer(t *testing.T) {
	events := `{"events":[` +
		playEvent("new", "2026-10-20T08:00:00Z", 40, 100, liveRef("new")) + "," +
		playEvent("done", "2026-10-21T08:00:00Z", 100, 100, liveRef("done")) + "," +
		playEvent("edge", "2026-10-12T00:00:00Z", 20, 100, liveRef("edge")) + "," +
		playEvent("old", "2026-10-01T08:00:00Z", 30, 100, liveRef("old")) +
		`]}`
	svc := playsService(t, events, 0)
	log := activePlays(t, svc)
	if err := log.opened(playRecord{FileID: "local", Name: "local.mkv", Position: 10, Duration: 100, PlayedAt: "2026-10-02T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if err := log.clear(time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	got, err := svc.PlayHistoryPage(svc.Status().AccountID, "")
	if err != nil {
		t.Fatal(err)
	}
	if ids := playIDs(got.Plays); len(ids) != 2 || ids[0] != "done" || ids[1] != "new" {
		t.Fatalf("history after clear = %v, want done, new (finished included, older hidden)", ids)
	}
	recent, err := svc.RecentPlays(10)
	if err != nil {
		t.Fatal(err)
	}
	if ids := playIDs(recent); len(ids) != 1 || ids[0] != "new" {
		t.Fatalf("continue watching = %v, want only the unfinished later play", ids)
	}

	if err := log.opened(playRecord{FileID: "after", Name: "after.mkv", Position: 5, Duration: 100, PlayedAt: "2026-10-22T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	got, err = svc.PlayHistoryPage(svc.Status().AccountID, "")
	if err != nil {
		t.Fatal(err)
	}
	if ids := playIDs(got.Plays); len(ids) != 3 || ids[0] != "after" {
		t.Fatalf("history after a new play = %v, want after first", ids)
	}

	path := filepath.Join(svc.configDir, "plays-"+drive.DeviceIDFor("user@example.com")+".json")
	restored := openPlayLog(path, quiet())
	_, cutoff := restored.snapshot()
	if cutoff.IsZero() || len(restored.list()) != 1 || restored.list()[0].FileID != "after" {
		t.Fatalf("cleared record on disk = %+v at %s", restored.list(), restored.cleared)
	}
}

func TestClearPlaysPersistsAndIsAccountScoped(t *testing.T) {
	svc := playsService(t, `{"events":[]}`, 0)
	first := activePlays(t, svc)
	if err := first.opened(playRecord{FileID: "same", Name: "first.mp4"}); err != nil {
		t.Fatal(err)
	}
	seedSession(t, svc, "second@example.com")
	second := activePlays(t, svc)
	if err := second.opened(playRecord{FileID: "same", Name: "second.mp4"}); err != nil {
		t.Fatal(err)
	}
	old := second.active
	if err := svc.ClearPlays(); err != nil {
		t.Fatal(err)
	}
	if rows := first.list(); len(rows) != 1 || rows[0].Name != "first.mp4" {
		t.Fatalf("clear affected the other account: %+v", rows)
	}
	rows, cutoff := openPlayLog(second.path, quiet()).snapshot()
	if len(rows) != 0 || cutoff.IsZero() {
		t.Fatalf("clear did not survive restart: %+v, %s", rows, cutoff)
	}
	if saved, err := second.progress(playTrack{fileID: "same", record: old, position: 30, duration: 100}, time.Now()); saved || err != nil {
		t.Fatalf("the running video resurrected a cleared record: %t, %v", saved, err)
	}
}

func TestClearPlaysKeepsHistoryWhenSavingFails(t *testing.T) {
	l := openPlayLog("", quiet())
	if err := l.opened(playRecord{FileID: "keep"}); err != nil {
		t.Fatal(err)
	}
	l.path = filepath.Join(t.TempDir(), "missing", "plays.json")
	if err := l.clear(time.Now()); err == nil {
		t.Fatal("want a save error")
	}
	rows, cutoff := l.snapshot()
	if len(rows) != 1 || rows[0].FileID != "keep" || !cutoff.IsZero() {
		t.Fatalf("failed clear changed in-memory history: %+v, %s", rows, cutoff)
	}
}

func TestClearPlaysNeedsAnAccount(t *testing.T) {
	svc := playsService(t, `{"events":[]}`, 0)
	if _, err := svc.RemoveAccount(svc.Status().AccountID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ClearPlays(); err == nil {
		t.Error("ClearPlays with no account: want an error")
	}
}

func TestLocalPlayHistoryNeverFetchesCloud(t *testing.T) {
	var requests atomic.Int32
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if !authAndTokenRoutes(w, r) {
			t.Errorf("local history made a remote request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	owner, _ := svc.active()
	for _, record := range []playRecord{
		{FileID: "one", Position: 99, Duration: 100, PlayedAt: "2026-10-22T08:00:00Z"},
		{FileID: "gone", Position: 20, Duration: 100, PlayedAt: "2026-10-21T08:00:00Z"},
	} {
		if err := owner.playLog().opened(record); err != nil {
			t.Fatal(err)
		}
	}
	fillIndex(t, svc, []index.Row{indexedVideo("one", "", "current.mkv", 1, "")})
	other := seedSession(t, svc, "other@example.com")
	before := requests.Load()
	plays, err := svc.LocalPlayHistory(owner.key)
	if err != nil || len(plays) != 2 {
		t.Fatalf("local history = %+v, %v", plays, err)
	}
	if plays[0].FileID != "one" || plays[0].Name != "current.mkv" || !plays[0].Available || !plays[0].Local || !finished(plays[0].Position, plays[0].Duration) || plays[1].Available {
		t.Fatalf("local history visibility = %+v", plays)
	}
	if plays, err := svc.LocalPlayHistory(other.key); err != nil || len(plays) != 0 {
		t.Fatalf("other account history = %+v, %v", plays, err)
	}
	if got, err := svc.LocalPlaybackPosition(owner.key, "gone"); err != nil || got == nil || got.Available {
		t.Fatalf("indexed removal ignored by local resume: %+v %v", got, err)
	}
	if got, err := svc.LocalPlaybackPosition(other.key, "one"); err != nil || got != nil {
		t.Fatalf("local resume crossed accounts: %+v %v", got, err)
	}
	for _, account := range []string{"", "missing"} {
		if _, err := svc.LocalPlayHistory(account); err == nil {
			t.Fatalf("invalid owner %q accepted", account)
		}
	}
	if requests.Load() != before {
		t.Fatal("local history contacted the network")
	}
}

type playHistoryPageResult struct {
	page PlayHistoryPage
	err  error
}

func requestPlayHistoryPage(svc *DriveService, account, token string) <-chan playHistoryPageResult {
	result := make(chan playHistoryPageResult, 1)
	go func() {
		page, err := svc.PlayHistoryPage(account, token)
		result <- playHistoryPageResult{page, err}
	}()
	return result
}

func awaitPlayHistoryPage(t *testing.T, result <-chan playHistoryPageResult) PlayHistoryPage {
	t.Helper()
	select {
	case result := <-result:
		if result.err != nil {
			t.Fatal(result.err)
		}
		return result.page
	case <-time.After(5 * time.Second):
		t.Fatal("history page did not return")
		return PlayHistoryPage{}
	}
}

func TestPlayHistoryPageReturnsBeforeDelayedNextPage(t *testing.T) {
	var requests atomic.Int32
	entered, release := make(chan struct{}, 1), make(chan struct{}, 1)
	defer close(release)
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		requests.Add(1)
		if r.URL.Path != "/drive/v1/events" || r.URL.Query().Get("limit") != "50" {
			t.Errorf("unexpected history request %s", r.URL)
		}
		switch r.URL.Query().Get("page_token") {
		case "":
			io.WriteString(w, `{"events":[`+playEvent("a", "2026-10-20T08:00:00Z", 10, 100, liveRef("a"))+`],"next_page_token":"p2"}`)
		case "p2":
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			io.WriteString(w, `{"events":[`+playEvent("b", "2026-10-19T08:00:00Z", 99, 100, liveRef("b"))+`]}`)
		default:
			t.Errorf("unexpected page token %q", r.URL.Query().Get("page_token"))
		}
	})
	account := svc.Status().AccountID
	first := awaitPlayHistoryPage(t, requestPlayHistoryPage(svc, account, ""))
	if first.Account != account || first.NextPageToken != "p2" || len(first.Plays) != 1 || first.Plays[0].FileID != "a" || requests.Load() != 1 {
		t.Fatalf("first page = %+v, requests = %d", first, requests.Load())
	}
	next := requestPlayHistoryPage(svc, account, first.NextPageToken)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("next page was not requested")
	}
	release <- struct{}{}
	second := awaitPlayHistoryPage(t, next)
	if second.Account != account || second.NextPageToken != "" || len(second.Plays) != 1 || second.Plays[0].FileID != "b" || !finished(second.Plays[0].Position, second.Plays[0].Duration) {
		t.Fatalf("next page = %+v", second)
	}
}

func TestPlayHistoryPageKeepsExplicitOwnerAndLatestLocalProgress(t *testing.T) {
	entered, release := make(chan string, 1), make(chan struct{}, 1)
	defer close(release)
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		entered <- r.Header.Get("X-Device-Id")
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, `{"events":[`+playEvent("same", "2026-10-21T08:00:00Z", 20, 100, liveRef("same"))+`]}`)
	})
	owner, _ := svc.active()
	if err := owner.playLog().opened(playRecord{FileID: "same", Position: 30, Duration: 100, PlayedAt: "2026-10-22T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	other := seedSession(t, svc, "other@example.com")
	if err := other.playLog().opened(playRecord{FileID: "foreign", PlayedAt: "2026-10-24T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	result := requestPlayHistoryPage(svc, owner.key, "")
	select {
	case account := <-entered:
		if account != owner.key {
			t.Fatalf("cloud request owner = %q, want %q", account, owner.key)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("history request did not start")
	}
	if _, err := svc.SwitchAccount(owner.key); err != nil {
		t.Fatal(err)
	}
	if saved, err := owner.playLog().progress(playTrack{fileID: "same", record: owner.playLog().active, position: 65, duration: 100}, time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)); err != nil || !saved {
		t.Fatalf("progress while fetching = %t, %v", saved, err)
	}
	if err := owner.playLog().opened(playRecord{FileID: "during", Position: 10, Duration: 100, PlayedAt: "2026-10-24T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SwitchAccount(other.key); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	page := awaitPlayHistoryPage(t, result)
	if page.Account != owner.key || len(page.Plays) != 2 || page.Plays[0].FileID != "during" || page.Plays[1].FileID != "same" || page.Plays[1].Position != 65 || !page.Plays[1].Local {
		t.Fatalf("history after switches and local progress = %+v", page)
	}
}

func TestPlayHistoryPageHonorsClearDuringCloudRequest(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan time.Time, 1)
	defer close(release)
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		entered <- struct{}{}
		var cutoff time.Time
		select {
		case cutoff = <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, `{"events":[`+
			playEvent("new", cutoff.Add(time.Second).Format(time.RFC3339Nano), 40, 100, liveRef("new"))+","+
			playEvent("edge", cutoff.Format(time.RFC3339Nano), 20, 100, liveRef("edge"))+","+
			playEvent("old", cutoff.Add(-time.Second).Format(time.RFC3339Nano), 30, 100, liveRef("old"))+","+
			playEvent("gone", cutoff.Format(time.RFC3339Nano), 20, 100, "")+`]}`)
	})
	account := svc.Status().AccountID
	log := activePlays(t, svc)
	if err := log.opened(playRecord{FileID: "before", PlayedAt: "2026-10-01T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	result := requestPlayHistoryPage(svc, account, "")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("history request did not start")
	}
	if err := svc.ClearPlays(); err != nil {
		t.Fatal(err)
	}
	_, cutoff := log.snapshot()
	if err := log.opened(playRecord{FileID: "after", Position: 5, Duration: 100, PlayedAt: cutoff.Add(2 * time.Second).Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	release <- cutoff
	page := awaitPlayHistoryPage(t, result)
	if ids := playIDs(page.Plays); len(ids) != 2 || ids[0] != "after" || ids[1] != "new" {
		t.Fatalf("in-flight clear restored old history: %v", ids)
	}
	if len(page.UnavailableIDs) != 0 {
		t.Fatalf("clear did not hide unavailable events: %v", page.UnavailableIDs)
	}
}

func TestPlayHistoryPageReturnsCloudErrorsAndRequiresOwner(t *testing.T) {
	svc := playsService(t, "", http.StatusForbidden)
	account := svc.Status().AccountID
	if err := activePlays(t, svc).opened(playRecord{FileID: "keep", Position: 30, Duration: 100, PlayedAt: "2026-10-22T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PlayHistoryPage(account, ""); err == nil {
		t.Fatal("cloud failure was suppressed despite the caller owning local fallback")
	}
	local, err := svc.LocalPlayHistory(account)
	if err != nil || len(local) != 1 || local[0].FileID != "keep" {
		t.Fatalf("local history after cloud failure = %+v, %v", local, err)
	}
	for _, account := range []string{"", "missing"} {
		if _, err := svc.PlayHistoryPage(account, ""); !errors.Is(err, errNoSuchAccount) {
			t.Errorf("invalid owner %q: want no-such-account, got %v", account, err)
		}
	}
}

func TestPlayHistoryPageCarriesUnavailableFilesAcrossPages(t *testing.T) {
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		if r.URL.Query().Get("page_token") == "" {
			io.WriteString(w, `{"events":[`+
				playEvent("gone", "2026-10-22T08:00:00Z", 20, 100, "")+","+
				playEvent("local", "2026-10-22T08:00:00Z", 20, 100, `{"id":"local","trashed":true}`)+","+
				playEvent("gone", "2026-10-21T08:00:00Z", 20, 100, liveRef("gone"))+`],"next_page_token":"p2"}`)
			return
		}
		io.WriteString(w, `{"events":[`+playEvent("gone", "2026-10-20T08:00:00Z", 20, 100, liveRef("gone"))+`]}`)
	})
	account := svc.Status().AccountID
	if err := activePlays(t, svc).opened(playRecord{FileID: "local", PlayedAt: "2026-10-23T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	first, err := svc.PlayHistoryPage(account, "")
	if err != nil || len(first.UnavailableIDs) != 2 || first.UnavailableIDs[0] != "gone" || first.UnavailableIDs[1] != "local" || len(first.Plays) != 1 || first.Plays[0].FileID != "local" || first.Plays[0].Available || !first.Plays[0].Local {
		t.Fatalf("unavailable first page = %+v, %v", first, err)
	}
	second, err := svc.PlayHistoryPage(account, first.NextPageToken)
	if err != nil || len(second.UnavailableIDs) != 0 || len(second.Plays) != 2 {
		t.Fatalf("older page = %+v, %v", second, err)
	}
}

func TestPlaybackPositionMergeAndAccounts(t *testing.T) {
	var requests atomic.Int32
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		requests.Add(1)
		if r.URL.Query().Get("page_token") == "" {
			io.WriteString(w, `{"events":[`+playEvent("other", "2026-10-24T08:00:00Z", 5, 100, liveRef("other"))+`],"next_page_token":"p2"}`)
			return
		}
		io.WriteString(w, `{"events":[`+playEvent("same", "2026-10-22T08:00:00Z", 40, 100, liveRef("same"))+`],"next_page_token":"p3"}`)
	})
	owner, _ := svc.active()
	if err := owner.playLog().opened(playRecord{FileID: "same", Position: 60, Duration: 100, PlayedAt: "2026-10-23T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	other := seedSession(t, svc, "other@example.com")
	if err := other.playLog().opened(playRecord{FileID: "same", Position: 10, Duration: 100, PlayedAt: "2026-10-21T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.PlaybackPosition(owner.key, "same")
	if err != nil || got == nil || got.Position != 60 || !got.Local || !got.Available || requests.Load() != 2 {
		t.Fatalf("owner = %+v, %v, requests %d", got, err, requests.Load())
	}
	got, err = svc.PlaybackPosition(other.key, "same")
	if err != nil || got == nil || got.Position != 40 || !got.Local {
		t.Fatalf("other = %+v, %v", got, err)
	}
	for _, account := range []string{"", "missing"} {
		if _, err := svc.PlaybackPosition(account, "same"); !errors.Is(err, errNoSuchAccount) {
			t.Errorf("account %q: %v", account, err)
		}
	}
}

func TestPlaybackPositionNoRecordClearAndLive(t *testing.T) {
	events := `{"events":[` + playEvent("same", "2026-10-22T08:00:00Z", 30, 100, liveRef("same")) + `]}`
	svc := playsService(t, events, 0)
	owner, _ := svc.active()
	if got, err := svc.PlaybackPosition(owner.key, "missing"); err != nil || got != nil {
		t.Fatalf("missing = %+v, %v", got, err)
	}
	if err := owner.playLog().opened(playRecord{FileID: "same", Position: 50, Duration: 100, PlayedAt: "2026-10-23T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	svc.player = &PlayerService{track: playTrack{account: owner.key, fileID: "same", record: owner.playLog().active, position: 57, duration: 100, valid: true}}
	got, err := svc.PlaybackPosition(owner.key, "same")
	if err != nil || got == nil || got.Position != 57 {
		t.Fatalf("live = %+v, %v", got, err)
	}
	svc.player.track.account = "another-account"
	got, err = svc.PlaybackPosition(owner.key, "same")
	if err != nil || got == nil || got.Position != 50 {
		t.Fatalf("foreign live = %+v, %v", got, err)
	}
	if err := owner.playLog().clear(time.Date(2026, 10, 22, 8, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	svc.player.track.account = owner.key
	if got, err := svc.PlaybackPosition(owner.key, "same"); err != nil || got != nil {
		t.Fatalf("cleared = %+v, %v", got, err)
	}
	if err := owner.playLog().opened(playRecord{FileID: "same", Position: 21, Duration: 100}); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.PlaybackPosition(owner.key, "same"); err != nil || got == nil || got.Position != 21 {
		t.Fatalf("old live position masked the replay: %+v, %v", got, err)
	}
}

func TestLocalPlaybackPositionAfterCloudFailure(t *testing.T) {
	var requests atomic.Int32
	d := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if !authAndTokenRoutes(w, r) {
			requests.Add(1)
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"permission_denied","error_code":10}`)
		}
	})
	s, _ := d.active()
	l := s.playLog()
	if err := l.opened(playRecord{FileID: "same", Name: "same.mp4", Position: 5, Duration: 100, PlayedAt: "2020-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	d.player = &PlayerService{track: playTrack{account: s.key, fileID: "same", record: l.active}}
	d.player.track.observe("same", PlayerState{Position: 10, Duration: 100, Paused: true})
	remote := roamingHistory{Plays: []roamingPlay{{"same", "same.mp4", 60, 100, time.Now().Add(time.Hour).UnixNano(), 0, 0}}}
	if _, err := l.applyRoaming(remote); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PlaybackPosition(s.key, "same"); err == nil {
		t.Fatal("expected failed official lookup")
	}
	before := requests.Load()
	check := func(want float64) {
		t.Helper()
		got, err := d.LocalPlaybackPosition(s.key, "same")
		if err != nil || got == nil || !got.Local || !got.Available || got.Position != want {
			t.Fatalf("local resume = %+v, %v; want %v", got, err, want)
		}
	}
	check(60)
	d.player.track.observe("same", PlayerState{Position: 11, Duration: 100})
	check(11)
	if err := l.forget("same"); err != nil {
		t.Fatal(err)
	}
	if got, err := d.LocalPlaybackPosition(s.key, "same"); err != nil || got != nil {
		t.Fatalf("forgotten play restored from live state: %+v %v", got, err)
	}
	rec := l.beginOpen("same")
	rec.Name, rec.Position, rec.Duration = "again.mp4", 20, 100
	if err := l.activate(rec, false); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(rec)
	check(20) // The player still has the revoked handle.
	pending := l.beginOpen("unseen")
	pending.Name = "unseen.mp4"
	if err := l.activate(pending, true); err != nil {
		t.Fatal(err)
	}
	l.releaseOpen(pending)
	d.player.track = playTrack{account: s.key, fileID: "unseen", record: pending, fallback: true}
	d.player.track.observe("unseen", PlayerState{Position: 7, Duration: 100})
	if got, err := d.LocalPlaybackPosition(s.key, "unseen"); err != nil || got != nil {
		t.Fatalf("provisional play published before confirmation: %+v %v", got, err)
	}
	d.player.track.observe("unseen", PlayerState{Position: 18, Duration: 100})
	if got, err := d.LocalPlaybackPosition(s.key, "unseen"); err != nil || got == nil || got.Position != 18 || got.Duration != 100 {
		t.Fatalf("confirmed progress missing before first write: %+v %v", got, err)
	}
	if err := l.clear(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, err := d.LocalPlaybackPosition(s.key, "unseen"); err != nil || got != nil {
		t.Fatalf("revoked provisional handle restored after clear: %+v %v", got, err)
	}
	for _, account := range []string{"", "missing"} {
		if _, err := d.LocalPlaybackPosition(account, "same"); !errors.Is(err, errNoSuchAccount) {
			t.Fatalf("invalid owner %q: %v", account, err)
		}
	}
	if requests.Load() != before {
		t.Fatal("local resume contacted the cloud")
	}
}

func TestPlaybackPositionCloudFailureOnLaterPage(t *testing.T) {
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		if r.URL.Query().Get("page_token") == "" {
			io.WriteString(w, `{"events":[`+playEvent("other", "2026-10-24T08:00:00Z", 5, 100, liveRef("other"))+`],"next_page_token":"p2"}`)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":"permission_denied","error_code":10}`)
	})
	owner, _ := svc.active()
	if err := owner.playLog().opened(playRecord{FileID: "same", Position: 30}); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.PlaybackPosition(owner.key, "same"); err == nil || got != nil {
		t.Fatalf("cloud failure = %+v, %v", got, err)
	}
}

func TestPlaybackPositionFollowsEmptyPage(t *testing.T) {
	d := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		if r.URL.Query().Get("page_token") == "older" {
			io.WriteString(w, `{"events":[`+playEvent("f1", "2020-01-02T08:00:00Z", 2895, 6600, liveRef("f1"))+`]}`)
			return
		}
		io.WriteString(w, `{"events":[],"next_page_token":"older"}`)
	})
	if got, err := d.PlaybackPosition(d.Status().AccountID, "f1"); err != nil || got == nil || got.Position != 2895 {
		t.Fatalf("missing progress after empty page: %+v, %v", got, err)
	}
}

func TestPlaybackPositionHistoryBoundAndFirstPageFailure(t *testing.T) {
	var requests atomic.Int32
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		n := requests.Add(1)
		io.WriteString(w, fmt.Sprintf(`{"events":[%s],"next_page_token":"p%d"}`,
			playEvent("other", "2026-10-24T08:00:00Z", 5, 100, liveRef("other")), n))
	})
	owner, _ := svc.active()
	if got, err := svc.PlaybackPosition(owner.key, "missing"); err == nil || got != nil || requests.Load() != historyPages {
		t.Fatalf("bounded lookup = %+v, %v, requests %d; want incomplete-history error", got, err, requests.Load())
	}
	failing := playsService(t, "", http.StatusForbidden)
	if got, err := failing.PlaybackPosition(failing.Status().AccountID, "missing"); err == nil || got != nil {
		t.Fatalf("first-page failure = %+v, %v", got, err)
	}
}

func TestPlaybackPositionStopsAtClearCutoff(t *testing.T) {
	var requests atomic.Int32
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		n := requests.Add(1)
		at := "2026-10-24T08:00:00Z"
		if n >= 2 {
			at = "2026-10-23T08:00:00Z"
		}
		io.WriteString(w, fmt.Sprintf(`{"events":[%s],"next_page_token":"p%d"}`,
			playEvent("other", at, 5, 100, liveRef("other")), n))
	})
	owner, _ := svc.active()
	if err := owner.playLog().clear(time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := owner.playLog().opened(playRecord{FileID: "same", Position: 60, Duration: 100, PlayedAt: "2026-10-24T09:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.PlaybackPosition(owner.key, "same")
	if err != nil || got == nil || got.Position != 60 || !got.Local || requests.Load() != 2 {
		t.Fatalf("cleared history = %+v, %v, requests %d", got, err, requests.Load())
	}
}

func TestPlaybackPositionIncompleteAfterClear(t *testing.T) {
	var requests atomic.Int32
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		n := requests.Add(1)
		io.WriteString(w, fmt.Sprintf(`{"events":[%s],"next_page_token":"p%d"}`,
			playEvent("other", "2026-10-24T08:00:00Z", 5, 100, liveRef("other")), n))
	})
	owner, _ := svc.active()
	if err := owner.playLog().clear(time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.PlaybackPosition(owner.key, "missing"); err == nil || got != nil || requests.Load() != historyPages {
		t.Fatalf("incomplete after clear = %+v, %v, requests %d", got, err, requests.Load())
	}
}

func TestPlaybackPositionHonorsClearDuringCloudRequest(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	defer close(release)
	var requests atomic.Int32
	svc := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		requests.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, `{"events":[`+playEvent("other", "2026-10-23T08:00:00Z", 5, 100, liveRef("other"))+`],"next_page_token":"p2"}`)
	})
	owner, _ := svc.active()
	type result struct {
		play *RecentPlay
		err  error
	}
	done := make(chan result, 1)
	go func() {
		play, err := svc.PlaybackPosition(owner.key, "same")
		done <- result{play, err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("history request did not start")
	}
	if err := owner.playLog().clear(time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := owner.playLog().opened(playRecord{FileID: "same", Position: 60, Duration: 100, PlayedAt: "2026-10-25T08:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	release <- struct{}{}
	select {
	case got := <-done:
		if got.err != nil || got.play == nil || got.play.Position != 60 || !got.play.Local || requests.Load() != 1 {
			t.Fatalf("in-flight clear = %+v, %v, requests %d", got.play, got.err, requests.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("playback lookup did not return")
	}
}

func playIDs(plays []RecentPlay) []string {
	ids := make([]string, len(plays))
	for i, p := range plays {
		ids[i] = p.FileID
	}
	return ids
}

func TestHistoryRemovalDuringNativeOpen(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	media, _ := serveClip(t, clip)
	for _, tc := range []struct {
		name             string
		fallback, forget bool
	}{
		{"clear confirmed", false, false},
		{"clear fallback", true, false},
		{"forget fallback", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var first atomic.Bool
			d, p := playingDrive(t, func() string {
				if !first.Swap(true) {
					close(entered)
					<-release
				}
				return videoJSON(media.URL+"/origin", media.URL+"/t480")
			})
			owner, _ := d.active()
			result := make(chan error, 1)
			go func() {
				_, err := d.PlayShortcut(owner.key, "f1", "", "video", 0, 1, tc.fallback)
				result <- err
			}()
			select {
			case <-entered:
			case err := <-result:
				t.Fatalf("open returned before PLAY: %v", err)
			}
			var err error
			if tc.forget {
				err = d.ForgetPlay("f1") // No record yet.
			} else {
				err = d.ClearPlays()
			}
			close(release)
			if openErr := <-result; err != nil || openErr != nil {
				t.Fatalf("remove: %v, open: %v", err, openErr)
			}
			late := p.lastPlayed()
			if !late.observe("f1", PlayerState{Position: late.saved + playSaveStep, Duration: 100}) {
				t.Fatal("expected progress to be eligible to save")
			}
			d.notePlayback(late)
			if rows := owner.playLog().list(); len(rows) != 0 {
				t.Fatalf("late open restored history: %+v", rows)
			}
			previous := p.State().PlayID
			id, err := d.PlayShortcut(owner.key, "f1", "", "video", 1, 1, false)
			if err != nil || id <= previous || p.State().PlayID != id {
				t.Fatalf("replay id = %d, previous = %d, state = %d, err = %v", id, previous, p.State().PlayID, err)
			}
			d.notePlayback(late)
			if rows := owner.playLog().list(); len(rows) != 1 || rows[0].Position != 1 {
				t.Fatalf("stale save overwrote replay: %+v", rows)
			}
		})
	}
}

func TestShortcutFallbackCloseAndExplicitRestart(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	media, _ := serveClip(t, clip)
	var offline atomic.Bool
	offline.Store(true)
	d, p := playingDriveWith(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/drive/v1/events" {
			return false
		}
		if offline.Load() {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"permission_denied","error_code":10}`)
		} else {
			io.WriteString(w, `{"events":[`+playEvent("f1", "2020-01-02T08:00:00Z", 2895, 6600, liveRef("f1"))+`]}`)
		}
		return true
	}, func() string { return videoJSON(media.URL+"/origin", media.URL+"/t480") })
	owner, _ := d.active()
	if _, err := d.PlaybackPosition(owner.key, "f1"); err == nil {
		t.Fatal("expected failed history lookup")
	}
	open := func(start float64, fallback bool) {
		t.Helper()
		if _, err := d.PlayShortcut(owner.key, "f1", "", "video", start, 0.25, fallback); err != nil {
			t.Fatal(err)
		}
	}
	open(0, true)
	waitFor(t, 5*time.Second, "brief playback", func() bool { return p.State().Position > 0 })
	if err := p.StopPlayback(); err != nil {
		t.Fatal(err)
	}
	offline.Store(false)
	if got, err := d.PlaybackPosition(owner.key, "f1"); err != nil || got == nil || got.Position != 2895 || got.Local {
		t.Fatalf("after recovery: %+v, %v", got, err)
	}
	// Reserve the idle clock so no tick can run between seek and stop. Leave
	// the engine, listener and shutdown hooks live for subsequent opens.
	waitFor(t, 5*time.Second, "idle playback clock", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.emitting {
			return false
		}
		p.emitting = true
		return true
	})
	for _, fallback := range []bool{true, false} {
		open(1, fallback)
		waitFor(t, 5*time.Second, "resume", func() bool { return !p.State().Loading && p.State().Position >= 0.9 })
		if err := p.SetPaused(true); err != nil {
			t.Fatal(err)
		}
		p.samplePlayback()
		if err := p.SeekTo(0); err != nil {
			t.Fatal(err)
		}
		if err := p.StopPlayback(); err != nil {
			t.Fatal(err)
		}
		if got := owner.playLog().list(); len(got) != 1 || got[0].Position != 0 {
			t.Fatalf("explicit restart not kept (fallback=%t): %+v", fallback, got)
		}
		if err := owner.playLog().forget("f1"); err != nil {
			t.Fatal(err)
		}
	}
	open(0, false)
	if got := owner.playLog().list(); len(got) != 1 || got[0].Position != 0 {
		t.Fatalf("confirmed start was deferred: %+v", got)
	}
	// Keep landing events out of the way: rapid relative steps must build on
	// the last accepted target, not on the same old time-pos for every step.
	waitFor(t, 5*time.Second, "confirmed playback", func() bool { return !p.State().Loading && p.State().Duration > 1.5 })
	if err := p.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "pause", func() bool { return p.State().Paused && !p.State().Seeking })
	p.mpv.SetEventHandler(nil)
	if err := p.SeekTo(0.25); err != nil {
		t.Fatal(err)
	}
	steps := make(chan error, 3)
	for range cap(steps) {
		go func() { steps <- p.Seek(0.25) }()
	}
	for range cap(steps) {
		if err := <-steps; err != nil {
			t.Fatal(err)
		}
	}
	if err := p.StopPlayback(); err != nil {
		t.Fatal(err)
	}
	if got := owner.playLog().list(); len(got) != 1 || got[0].Position != 1 {
		t.Fatalf("lost a relative step before close: %+v", got)
	}
	if pos := p.State().Position; pos != 0 {
		t.Fatalf("stopped player retained the outgoing seek target %v", pos)
	}
}

func TestSeekHistoryWaitsForFreshPosition(t *testing.T) {
	p := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	p.fileID = "f1"
	p.state = PlayerState{Position: 60, Duration: 120}
	p.track = playTrack{record: &playRecord{}, fileID: "f1", position: 0, valid: true}
	p.seek = seekHold{pending: true, target: 0, since: time.Now(), awaitingPosition: true}
	// A rejected command must not replace an earlier accepted restart.
	if err := p.Seek(15); err == nil {
		t.Fatal("seek on a stopped engine succeeded")
	}
	p.samplePlayback()
	p.onMpvEvent(mpv.Event{Name: mpv.EventPlaybackRestart})
	p.samplePlayback()
	if got := p.lastPlayed(); !got.valid || got.position != 0 {
		t.Fatalf("failed command or pre-restart position replaced the restart: %+v", got)
	}
	p.onMpvEvent(mpv.Event{Name: mpv.EventPropertyChange, Property: "time-pos", Data: json.RawMessage("2")})
	p.samplePlayback()
	if got := p.lastPlayed(); got.position != 2 {
		t.Fatalf("fresh progress ignored after restart: %+v", got)
	}
}

// ResumeFile opens the video where it was left, and what PKP plays lands in
// its own record: on open, then where playback stood when it stopped.
func TestResumeFileStartsThereAndIsRecorded(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	media, _ := serveClip(t, clip)
	d, p := playingDrive(t, func() string { return videoJSON(media.URL+"/origin", media.URL+"/t480") })

	if _, err := d.ResumeFile("", "f1", 1.0); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := activePlays(t, d).list(); len(got) != 1 || got[0].FileID != "f1" || got[0].Name != "clip.mp4" || got[0].Position != 1.0 {
		t.Fatalf("record on open = %+v", got)
	}
	waitFor(t, 20*time.Second, "the resumed video to load", func() bool {
		s := p.State()
		return !s.Loading && s.Duration > 1.5
	})
	if err := p.SetPaused(true); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if pos := p.State().Position; pos < 0.9 {
		t.Errorf("position = %.2f, want playback to have started at 1.0", pos)
	}
	waitFor(t, 5*time.Second, "the player to sample the video", func() bool {
		return p.lastPlayed().valid
	})
	if err := p.StopPlayback(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	got := activePlays(t, d).list()
	if len(got) != 1 || got[0].Position < 0.9 || got[0].Duration <= 1.5 {
		t.Errorf("record after stop = %+v, want the position and runtime mpv reported", got)
	}
}

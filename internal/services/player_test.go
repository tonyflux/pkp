package services

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/mpv"
	"github.com/tonyflux/pkp/internal/stream"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// fixture is shared with the mpv package: a 2 second H.264/AAC clip.
const fixture = "../mpv/testdata/clip.mp4"

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, what)
}

func TestPlayerWakesForStalledLoadAndPausedSeek(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
		var stalls int
		p.onStall = func() { stalls++ }
		if err := p.ServiceStartup(t.Context(), application.ServiceOptions{}); err != nil {
			t.Fatal(err)
		}
		defer p.ServiceShutdown()
		p.setLoading(true)
		p.mu.Lock()
		p.fileID, p.track.fileID = "video", "video"
		p.state.Quality.Choice = AutoQuality
		p.loadSince = time.Now()
		p.mu.Unlock()
		// No property changes arrive during a stalled open.
		time.Sleep(initialLoadLimit + 3*stateInterval)
		synctest.Wait()
		if stalls != 1 {
			t.Fatalf("stalled load triggered %d step-downs, want one", stalls)
		}
		p.onMpvEvent(mpv.Event{Name: mpv.EventFileLoaded})
		p.onMpvEvent(mpv.Event{Name: mpv.EventPropertyChange, Property: "duration", Data: []byte("60")})
		p.onMpvEvent(mpv.Event{Name: mpv.EventPropertyChange, Property: "pause", Data: []byte("true")})
		time.Sleep(3 * stateInterval)
		synctest.Wait()
		// An accepted seek allows one fresh landing during a pause. A single
		// time-pos must wake the idle sampler and outlive the save debounce.
		var saved playTrack
		p.mu.Lock()
		p.onPlayback = func(track playTrack) { saved = track }
		p.track.paused = false
		p.seek.awaitingPosition = true
		p.seekSaveAt = time.Now().Add(pausedSeekDelay)
		p.mu.Unlock()
		p.onMpvEvent(mpv.Event{Name: mpv.EventPropertyChange, Property: "time-pos", Data: []byte("12")})
		time.Sleep(pausedSeekDelay + stateInterval)
		synctest.Wait()
		if got := p.lastPlayed(); !got.valid || got.position != 12 || !saved.valid || saved.position != 12 {
			t.Fatalf("paused playback record after seek: got %+v, saved %+v", got, saved)
		}
	})
}

func TestPlayerFirstCommandAndShutdown(t *testing.T) {
	p := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	if err := p.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.ServiceShutdown() })
	if err := p.StopPlayback(); err != nil {
		t.Fatal(err)
	}
	style := SubtitleStyle{Scale: 1.5, Raise: 25, Color: "#FFD60A"}
	if err := p.setSubtitleStyle(style); err != nil {
		t.Fatal(err)
	}
	if s := p.State(); s.Running || !s.Idle || s.SubtitleStyle != style {
		t.Fatalf("preferences or stop started playback or lost the style: %+v", s)
	}
	if base := p.ProxyBaseURL(); base == "" || p.State().Running {
		t.Fatalf("proxy-only diagnostics: base=%q, running=%v", base, p.State().Running)
	}
	if err := p.SetVolume(35); err != nil {
		t.Fatal(err)
	}
	var pos float64
	if err := p.mpv.GetProperty(context.Background(), "sub-pos", &pos); err != nil || pos != 75 {
		t.Fatalf("stored subtitle position on first use: %v, %v", pos, err)
	}
	waitFor(t, time.Second, "volume from the first command", func() bool { return p.State().Volume == 35 })
	if err := p.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.MpvVersion(); err == nil || p.State().Running {
		t.Fatalf("late command restarted a stopped player: %v", err)
	}
	if url, err := p.openPreview(previewOwnerKey{}, "https://example.org", nil, ""); err == nil || url != "" {
		t.Fatalf("a late preview obtained a URL after shutdown: %q, %v", url, err)
	}
}

// TestPlaybackThroughProxy exercises the full chain the desktop client relies
// on: publish an authenticated remote URL on the loopback proxy, hand the
// local URL to mpv, and drive it from the service API. The upstream only ever
// sees the injected credentials, and mpv only ever sees 127.0.0.1.
func TestPlaybackThroughProxy(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	var mu sync.Mutex
	var auth string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(clip))
	}))
	defer origin.Close()

	svc := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	localURL, err := svc.Open(origin.URL, map[string]string{"Authorization": "Bearer tok"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if base := svc.ProxyBaseURL(); base == "" || localURL[:len(base)] != base {
		t.Fatalf("local url %q is not served by the proxy at %q", localURL, base)
	}

	waitFor(t, 20*time.Second, "duration to be known", func() bool {
		return svc.State().Duration > 1.5
	})

	if state := svc.State(); state.Source != origin.URL {
		t.Errorf("Source = %q, want the upstream url %q", state.Source, origin.URL)
	}

	// Pause first so the 2 second clip cannot run to EOF while we seek.
	if err := svc.SetPaused(true); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if err := svc.SeekTo(1.0); err != nil {
		t.Fatalf("seek: %v", err)
	}
	waitFor(t, 10*time.Second, "position to reach the seek target", func() bool {
		pos := svc.State().Position
		return pos >= 0.8 && pos <= 1.4
	})

	paused, err := svc.TogglePause()
	if err != nil {
		t.Fatalf("toggle pause: %v", err)
	}
	if paused {
		t.Error("TogglePause left playback paused, want resumed")
	}

	list, err := svc.Tracks()
	if err != nil {
		t.Fatalf("tracks: %v", err)
	}
	if state := svc.State(); list.PlayID != state.PlayID || list.LoadID != state.LoadID || list.LoadID == 0 {
		t.Fatalf("menu %d/%d does not identify playback %d/%d", list.PlayID, list.LoadID, state.PlayID, state.LoadID)
	}
	var kinds []string
	for _, tr := range list.Tracks {
		kinds = append(kinds, tr.Type)
	}
	if len(list.Tracks) < 2 {
		t.Errorf("tracks = %v, want at least a video and an audio track", kinds)
	}

	mu.Lock()
	gotAuth := auth
	mu.Unlock()
	if gotAuth != "Bearer tok" {
		t.Errorf("upstream Authorization = %q, want %q", gotAuth, "Bearer tok")
	}

	stats := svc.StreamStats()
	if stats.Requests == 0 {
		t.Error("proxy served no requests")
	}
	if stats.BytesServed == 0 {
		t.Error("proxy served no bytes")
	}
}

// The picture comes from the render surface, which a headless player has
// not got: nothing is written and the error says why. Naming is pure:
// "<stem> HH.MM.SS.png", " (n)" while taken, separators and extension
// stripped from the stem.
func TestScreenshotNeedsSurfaceAndNamesByPosition(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(clip))
	}))
	defer origin.Close()

	svc := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	if _, err := svc.Screenshot("clip.mp4"); err == nil || !strings.Contains(err.Error(), "现在没有在播放") {
		t.Errorf("Screenshot with nothing playing: %v, want nothing is playing", err)
	}
	if _, err := svc.Open(origin.URL, nil); err != nil {
		t.Fatalf("open: %v", err)
	}
	waitFor(t, 20*time.Second, "duration to be known", func() bool { return svc.State().Duration > 1.5 })
	if _, err := svc.Screenshot("clip.mp4"); err == nil || !strings.Contains(err.Error(), "surface") {
		t.Errorf("headless Screenshot: %v, want a no-surface error", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(home, "Pictures", "PKP")); len(entries) != 0 {
		t.Errorf("a failed screenshot left files behind: %v", entries)
	}

	dir := t.TempDir()
	want := filepath.Join(dir, "a_b 01.02.03.png")
	if got := screenshotPath(dir, "a/b.mp4", 3723.9); got != want {
		t.Errorf("screenshotPath = %q, want %q", got, want)
	}
	if err := os.WriteFile(want, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := screenshotPath(dir, "a/b.mp4", 3723.9), filepath.Join(dir, "a_b 01.02.03 (2).png"); got != want {
		t.Errorf("screenshotPath with the name taken = %q, want %q", got, want)
	}
	if got, want := screenshotPath(dir, ".mp4", 0), filepath.Join(dir, "截图 00.00.00.png"); got != want {
		t.Errorf("screenshotPath with an empty stem = %q, want %q", got, want)
	}
}

// Show in Finder after a screenshot: the file selected while it is there, the
// folder once it is gone, and never a path outside the screenshot folder —
// the page hands the path back.
func TestRevealScreenshotStaysInItsFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var revealed []string
	reveal := revealPath
	revealPath = func(path string, selectFile bool) error {
		revealed = append(revealed, fmt.Sprintf("%s|%v", path, selectFile))
		return nil
	}
	t.Cleanup(func() { revealPath = reveal })

	dir := filepath.Join(home, "Pictures", "PKP")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(dir, "clip 00.00.01.png")
	if err := os.WriteFile(shot, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	svc := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	for _, path := range []string{shot, filepath.Join(dir, "gone.png")} {
		if err := svc.RevealScreenshot(path); err != nil {
			t.Fatalf("RevealScreenshot(%q): %v", path, err)
		}
	}
	for _, path := range []string{filepath.Join(home, "secret.txt"), filepath.Join(dir, "..", "secret.txt"), dir} {
		if err := svc.RevealScreenshot(path); err == nil {
			t.Errorf("RevealScreenshot(%q) went ahead, want refused", path)
		}
	}
	if want := []string{shot + "|true", dir + "|false"}; !slices.Equal(revealed, want) {
		t.Errorf("revealed %v, want %v", revealed, want)
	}
}

// An MP4 names its tracks where mpv does not look: the udta name, or a
// handler name such as Mandarin — but not the muxer's own SoundHandler.
func TestTrackTitleFromMP4Metadata(t *testing.T) {
	for _, c := range []struct {
		metadata map[string]string
		want     string
	}{
		{map[string]string{"handler_name": "国语", "language": "chi"}, "国语"},
		{map[string]string{"handler_name": "SoundHandler", "name": "导演评论"}, "导演评论"},
		{map[string]string{"handler_name": "SoundHandler"}, ""},
		{map[string]string{"handler_name": "Core Media Audio"}, ""},
		{map[string]string{"handler_name": "ISO Media file produced by Google Inc."}, ""},
		{map[string]string{"handler_name": "GPAC ISO Audio Handler"}, ""},
		{nil, ""},
	} {
		if got := trackTitle(c.metadata); got != c.want {
			t.Errorf("trackTitle(%v) = %q, want %q", c.metadata, got, c.want)
		}
	}
}

// A click gets its feedback from Loading: raised before the link lookup,
// held while the previous file is still what the state describes, lowered
// when mpv has the new file open — or when the new file fails, so the
// indicator never sticks over an error.
func TestLoadingSpansRequestUntilFileLoaded(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(clip))
	}))
	defer origin.Close()

	svc := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	svc.setLoading(true)
	if !svc.State().Loading {
		t.Fatal("Loading should be raised before the link lookup")
	}
	if _, err := svc.Open(origin.URL, nil); err != nil {
		t.Fatalf("open: %v", err)
	}
	waitFor(t, 20*time.Second, "mpv to report the file loaded", func() bool {
		return !svc.State().Loading
	})
	if s := svc.State(); s.Duration <= 1.5 || s.Error != "" {
		t.Errorf("state after load = %+v, want the clip open without error", s)
	}

	firstID := svc.State().PlayID
	// Switching to a file that cannot play: Loading rises on the request and
	// falls with the error, while the first clip's duration is still in the
	// state — which is exactly why Loading exists.
	if _, err := svc.Open(origin.URL+"/broken", nil); err != nil {
		t.Fatalf("open broken: %v", err)
	}
	waitFor(t, 20*time.Second, "the failed load to finish", func() bool {
		s := svc.State()
		return !s.Loading && s.Error != ""
	})
	if _, err := svc.Tracks(); err != errNotPlaying {
		t.Fatalf("failed replacement offered the previous file's tracks: %v", err)
	}
	failedID := svc.State().PlayID
	if failedID <= firstID {
		t.Fatalf("error belongs to play %d, previous was %d", failedID, firstID)
	}
	if _, err := svc.Open(origin.URL, nil); err != nil {
		t.Fatal(err)
	}
	if s := svc.State(); s.PlayID <= failedID || s.Error != "" {
		t.Fatalf("reopen retained failed play %d: %+v", failedID, s)
	}

	if err := svc.StopPlayback(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if svc.State().Loading {
		t.Error("stop must lower Loading")
	}
}

func TestRejectedReplacementKeepsTrackMenu(t *testing.T) {
	media, _ := serveClip(t, mustRead(t, fixture))
	_, p := playingDrive(t, func() string { return videoJSON(media.URL+"/origin", media.URL+"/t480") })
	track := playTrack{account: "owner", fileID: "old"}
	if _, err := p.openVideo(track, media.URL+"/t480", nil, QualityState{Current: "480"}, trackLanguages{subtitle: "ja"}, 0, nil, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	waitForTrackLoad(t, p)
	before, err := p.Tracks()
	if err != nil {
		t.Fatal(err)
	}
	p.setLoading(true)
	p.loadMu.Lock()
	_, _, err = p.replaceFile(stream.Handle{}, media.URL+"/next", QualityState{}, trackLanguages{subtitle: "en"}, 5, func() error {
		return mpv.ErrNotRunning
	})
	p.loadMu.Unlock()
	if err != mpv.ErrNotRunning {
		t.Fatalf("replacement returned %v", err)
	}
	// The original lookup may finish after the rejection. It must still
	// attach its tracks and select the old play's language, not the new one.
	p.setExtracted(before.PlayID, []extSub{
		{lang: "en", data: "1\n00:00:00,000 --> 00:00:02,000\nEnglish\n"},
		{lang: "ja", data: "1\n00:00:00,000 --> 00:00:02,000\nJapanese\n"},
	})
	after, err := p.Tracks()
	if err != nil || after.PlayID != before.PlayID || after.LoadID != before.LoadID || selectedID(after.Tracks, "sub") != 2 {
		t.Fatalf("previous menu lost on rejection: %+v, %v", after, err)
	}
	if account, file, _ := p.qualityNow(); account != track.account || file != track.fileID || p.lastPlayed().fileID != file {
		t.Fatal("rejection detached the playing file from its owner or history")
	}
	if err := p.SelectTrack("subtitle", 1, before.PlayID, before.LoadID); err != nil {
		t.Fatalf("cannot use original track menu: %v", err)
	}
}

func TestAcceptedLoadKeepsEarlyDecodeFailure(t *testing.T) {
	p := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	p.state = PlayerState{PlayID: 3, Running: true, Loading: true}
	p.firstLoad, p.loads, p.gen = 1, 2, 3
	p.loadMu.Lock()
	_, _, err := p.replaceFile(stream.Handle{ID: "new"}, "next", QualityState{}, trackLanguages{}, 0, func() error {
		p.onMpvEvent(mpv.Event{Name: mpv.EventEndFile, Reason: mpv.ReasonError})
		return nil
	})
	p.loadMu.Unlock()
	if s := p.State(); err != nil || s.PlayID <= 3 || s.Source != "next" || s.Loading || s.Error == "" || s.LoadID != 0 {
		t.Fatalf("decode failure was mistaken for command rejection: %+v, %v", s, err)
	}
	if err := p.SelectTrack("subtitle", 0, 3, 2); err != errNotPlaying {
		t.Fatalf("reused a replaced track menu: %v", err)
	}
}

// Stopping must revoke the proxy handle, otherwise a direct link keeps working
// after the user closed the file.
func TestStopRevokesProxyHandle(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(clip))
	}))
	defer origin.Close()

	svc := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	localURL, err := svc.Open(origin.URL, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := svc.StopPlayback(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	resp, err := http.Get(localURL)
	if err != nil {
		t.Fatalf("get revoked url: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("revoked handle status = %d, want 404", resp.StatusCode)
	}
}

// Between the seek command and mpv restarting playback, time-pos still
// describes the old place. Reporting that for even one tick made the progress
// bar jump back and then forward; the target has to stand in until mpv lands.
func TestSeekReportsTargetUntilPlaybackRestarts(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(clip))
	}))
	defer origin.Close()

	svc := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	if _, err := svc.Open(origin.URL, nil); err != nil {
		t.Fatalf("open: %v", err)
	}
	waitFor(t, 20*time.Second, "duration to be known", func() bool {
		return svc.State().Duration > 1.5
	})
	if err := svc.SetPaused(true); err != nil {
		t.Fatalf("pause: %v", err)
	}

	if err := svc.SeekTo(1.5); err != nil {
		t.Fatalf("seek: %v", err)
	}
	// Immediately after the command mpv has not moved yet; the reported
	// position must already be the target, never the stale one.
	if pos := svc.State().Position; pos != 1.5 {
		t.Fatalf("position right after SeekTo = %v, want the target 1.5", pos)
	}

	waitFor(t, 10*time.Second, "mpv to report landing", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return !svc.seek.pending
	})
	// The hold was released by playback-restart, not by the time limit.
	svc.mu.Lock()
	held := time.Since(svc.seek.since)
	svc.mu.Unlock()
	if held >= seekHoldLimit {
		t.Errorf("seek hold lasted %v, want release on playback-restart well under %v", held, seekHoldLimit)
	}
	if pos := svc.State().Position; pos < 0.8 || pos > 1.6 {
		t.Errorf("position after landing = %v, want near the 1.5 target", pos)
	}

	// A relative step while paused composes on the landed position.
	if err := svc.Seek(-1); err != nil {
		t.Fatalf("relative seek: %v", err)
	}
	if pos := svc.State().Position; pos < 0 || pos > 0.7 {
		t.Errorf("position right after Seek(-1) = %v, want about 0.5", pos)
	}
}

func TestPausedSeekPersistsFinalPosition(t *testing.T) {
	media, _ := serveClip(t, mustRead(t, fixture))
	d, p := playingDrive(t, func() string { return videoJSON(media.URL+"/origin", media.URL+"/480") })
	owner, err := d.active()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ResumeFileAtSpeed(owner.key, "f1", 1, 0.25, true); err != nil {
		t.Fatal(err)
	}
	waitForTrackLoad(t, p)
	if err := p.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "pause", func() bool { return p.State().Paused && !p.State().Seeking })
	// A paused mpv need not send another time-pos after restart. Keep the
	// cached pre-seek position so the sampler must use the accepted target.
	p.mpv.SetEventHandler(nil)
	log := owner.playLog()
	if err := p.SeekTo(0.25); err != nil {
		t.Fatal(err)
	}
	if err := p.Seek(0.25); err != nil {
		t.Fatal(err)
	}
	p.onMpvEvent(mpv.Event{Name: mpv.EventPlaybackRestart})
	waitFor(t, 3*time.Second, "paused seek saved without a resume or stop", func() bool {
		plays := log.list()
		return len(plays) == 1 && plays[0].Position == 0.5
	})
	if disk := openPlayLog(log.path, quiet()).list(); len(disk) != 1 || disk[0].Position != 0.5 {
		t.Fatalf("provisional seek was not durable: %+v", disk)
	}
}

func TestPausedSeekDebouncesAndCancels(t *testing.T) {
	p := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	p.fileID = "first"
	p.track = playTrack{fileID: "first", record: &playRecord{}, position: 80, valid: true, saved: 30}
	p.state = PlayerState{Paused: true, Duration: 120, Position: 80}
	var saved []float64
	p.onPlayback = func(track playTrack) { saved = append(saved, track.position) }
	p.seekSaveAt = time.Now().Add(time.Hour)
	p.samplePlayback() // Even a jump over playSaveStep is intermediate.
	p.track.position, p.state.Position = 25, 25.25
	p.seekSaveAt = time.Now()
	p.loadMu.Lock()
	p.samplePlayback() // A native command is still using this play.
	p.loadMu.Unlock()
	if len(saved) != 0 {
		t.Fatalf("saved before the final seek settled: %v", saved)
	}
	p.samplePlayback()
	p.samplePlayback()
	if !slices.Equal(saved, []float64{25.25}) {
		t.Fatalf("expected exactly the final paused landing: %v", saved)
	}
	p.track.position = 22
	p.seekSaveAt = time.Now()
	_ = p.StopPlayback() // No running engine, but stop still owns the last save.
	p.fileID = "next"
	p.track = playTrack{fileID: "next", record: &playRecord{}, valid: true}
	p.state = PlayerState{Paused: true, Duration: 120, Position: 4}
	p.samplePlayback()
	if !slices.Equal(saved, []float64{25.25, 22}) {
		t.Fatalf("a deferred seek leaked into another play: %v", saved)
	}
}

// keep-open parks mpv paused on the last frame, and pause is a global
// property: the next file of a playlist used to load and sit there until the
// user pressed play.
func TestNextFileAfterEOFPlaysUnpaused(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(clip))
	}))
	defer origin.Close()

	svc := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	if _, err := svc.Open(origin.URL, nil); err != nil {
		t.Fatalf("open: %v", err)
	}
	waitFor(t, 20*time.Second, "the first file to reach eof", func() bool {
		return svc.State().EOF
	})
	waitFor(t, 5*time.Second, "keep-open to pause on the last frame", func() bool {
		return svc.State().Paused
	})

	if _, err := svc.Open(origin.URL+"/next", nil); err != nil {
		t.Fatalf("open next: %v", err)
	}
	waitFor(t, 20*time.Second, "the next file to be playing", func() bool {
		state := svc.State()
		return !state.EOF && !state.Paused && state.Position > 0.2
	})
}

// Windows and in-flight requests own independent URLs; closing one must not
// break another picture or PDF.
func TestPreviewWindowIsolation(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "png")
	}))
	defer origin.Close()

	svc := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("startup: %v", err)
	}
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	status := func(url string) int {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	svc.registerPreviewWindow(1)
	svc.registerPreviewWindow(2)
	first, err := svc.openPreview(previewOwnerKey{windowID: 1}, origin.URL+"/a.png", nil, "")
	if err != nil {
		t.Fatalf("open first: %v", err)
	}
	if status(first) != http.StatusOK {
		t.Fatal("first preview not served")
	}
	if svc.State().Running {
		t.Fatal("a preview started the playback engine")
	}
	second, err := svc.openPreview(previewOwnerKey{windowID: 2}, origin.URL+"/b.png", nil, "")
	if err != nil {
		t.Fatalf("open second: %v", err)
	}
	third, err := svc.openPreview(previewOwnerKey{windowID: 2}, origin.URL+"/c.pdf", nil, "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	svc.closePreview(previewOwnerKey{windowID: 2}, second)
	if status(second) != http.StatusNotFound || status(third) != http.StatusOK {
		t.Fatal("revoking an old request changed the newer preview")
	}
	svc.closePreview(previewOwnerKey{windowID: 2}, first)
	if status(first) != http.StatusOK {
		t.Error("another window revoked the first preview")
	}
	if status(third) != http.StatusOK {
		t.Error("third preview not served")
	}
	svc.closePreviewWindow(previewOwnerKey{windowID: 1})
	if status(first) != http.StatusNotFound {
		t.Error("closed window still serves its preview")
	}
	if status(third) != http.StatusOK {
		t.Fatal("closing first window revoked the third")
	}
	if _, err := svc.openPreview(previewOwnerKey{windowID: 1}, origin.URL+"/late.png", nil, ""); err == nil {
		t.Error("a closed window published an in-flight preview")
	}
	svc.closePreview(previewOwnerKey{windowID: 2}, "")
	if status(third) != http.StatusNotFound {
		t.Error("preview still served after ClosePreview")
	}
}

func TestPlayerQuotaFollowsPlayingAccountWhileOff(t *testing.T) {
	p := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	quota := AISubtitleQuota{Account: "owner", Known: true, Limit: 3600, Usage: 900, NextResetTime: "2026-11-09T00:00:00Z"}
	p.account = "owner"
	p.state.AISubtitles = AISubtitleState{Quota: quota}
	if got := p.State().AISubtitles; got.On || got.Quota != quota {
		t.Fatalf("quota while off = %+v, want retained owner quota", got)
	}
	for _, account := range []string{"other", ""} {
		p.mu.Lock()
		p.account = account
		p.mu.Unlock()
		if got := p.State().AISubtitles.Quota; got != (AISubtitleQuota{}) {
			t.Fatalf("quota for playing account %q = %+v, want unknown", account, got)
		}
	}
	p.mu.Lock()
	p.account = "owner"
	p.mu.Unlock()
	if got := p.State().AISubtitles.Quota; got != quota {
		t.Fatalf("returning to quota owner = %+v, want retained snapshot %+v", got, quota)
	}
}

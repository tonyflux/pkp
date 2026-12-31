package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

// The last player tick is newer than the local record and mpv has just
// advanced again, not far enough for the next periodic save.
func playingAtQuit(t *testing.T, d *DriveService, owner string) *MenuBarService {
	t.Helper()
	log := d.byKey(owner).playLog()
	if err := log.opened(playRecord{FileID: "film", Name: "film.mp4", Position: 16, Duration: 180, PlayedAt: playStamp(time.Now().Add(-time.Minute).UnixNano())}); err != nil {
		t.Fatal(err)
	}
	d.player = &PlayerService{
		fileID: "film", state: PlayerState{Position: 23, Duration: 180},
		track: playTrack{account: owner, fileID: "film", record: log.active, valid: true, position: 22, saved: 16, duration: 180, sampledAt: time.Now()},
	}
	m := NewMenuBarService(d, d.player, nil)
	d.menu = m
	return m
}

func TestMenuBarQuitFlushesPlayingOwnerAfterInFlightSync(t *testing.T) {
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	var hold atomic.Bool
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cloud-content/") && hold.CompareAndSwap(true, false) {
			close(started)
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		f.serveDrive(w, r)
	})
	d, owner := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(t.Context(), owner, true); err != nil {
		t.Fatal(err)
	}
	visible := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	m := playingAtQuit(t, d, owner)
	m.main = &menuWindowRecorder{}
	if _, err := d.SyncPlaybackHistory(t.Context(), owner); !errors.Is(err, errLicenseIdentity) {
		t.Fatal("native quit permission exposed to an untrusted caller", err)
	}
	hold.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := d.SyncPlaybackHistory(previewTestContext(m.main), owner)
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("first sync finished before its held request", err)
	case <-time.After(3 * time.Second):
		t.Fatal("first sync never read the owner's credential")
	}

	app, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan func(), 1)
	m.dispatch = func(fn func()) { ready <- fn }
	m.flushBeforeQuit(app, cancel)
	select {
	case resume := <-ready:
		resume()
	case <-time.After(3 * time.Second):
		t.Fatal("quit never resumed")
	}
	select {
	case err := <-done:
		if err == nil || app.Err() == nil || !m.ShouldQuit() {
			t.Fatal("quit did not supersede the earlier exchange")
		}
	case <-time.After(time.Second):
		t.Fatal("earlier exchange was left running")
	}
	f.mu.Lock()
	wrongCloud := len(f.files["user-b"]) != 0
	f.mu.Unlock()
	if d.Status().AccountID != visible || wrongCloud {
		t.Fatal("quit switched workspaces or wrote to the visible account")
	}
	other, key := personalDevice(t, f, server, t.TempDir())
	if _, err := other.SetPersonalLogin(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	if _, err := other.SyncPlaybackHistory(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if got := other.byKey(key).playLog().list(); len(got) != 1 || got[0].FileID != "film" || got[0].Position != 23 {
		t.Fatalf("second device did not receive the owner's final position: %+v", got)
	}
}

func TestMenuBarQuitDefersCompactionUntilNormalSync(t *testing.T) {
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	var roots atomic.Int32
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/drive/v1/files" && r.URL.Query().Get("parent_id") == "" {
			roots.Add(1)
		}
		if strings.HasPrefix(r.URL.Path, "/cloud-content/") {
			f.mu.Lock()
			n := len(f.data[strings.TrimPrefix(r.URL.Path, "/cloud-content/")])
			f.mu.Unlock()
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", n-1, n))
			w.WriteHeader(http.StatusPartialContent)
		}
		f.serveDrive(w, r)
	})
	d, key := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	seedRoamingSiblings(t, f, d, key, 1, siblingPlay)
	before := roots.Load()
	playingAtQuit(t, d, key)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	d.flushPlayback(ctx)
	if roots.Load() != before || f.trashCalls != 0 || len(f.files["user-a"]) != 4 {
		t.Fatalf("quit re-walked or retired snapshots: %v", f.writes)
	}
	other, second := personalDevice(t, f, server, t.TempDir())
	if _, err := other.SetPersonalLogin(t.Context(), second, true); err != nil {
		t.Fatal(err)
	}
	if _, err := other.SyncPlaybackHistory(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	got := other.byKey(second).playLog().roamingSnapshot()
	if got.play("film").Position != 23 || got.play("film0").Position != 8 || len(f.files["user-a"]) != 3 {
		t.Fatalf("next device lost last progress or failed to compact: %+v", got)
	}
}

// Keep all clocks, token waits and requests inside the test bubble.
func timedPlaybackDrive(t *testing.T, transport updateTransport) (*DriveService, *accountSession) {
	t.Helper()
	httpClient := &http.Client{Transport: transport}
	tokens := drive.NewTokenManager(drive.TokenManagerConfig{DeviceID: "quit", HTTP: httpClient})
	if err := tokens.Seed(drive.Token{UserID: "user-a", AccessToken: "cached", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	client, err := drive.New(drive.Config{DeviceID: "quit", HTTPClient: httpClient}, tokens)
	if err != nil {
		t.Fatal(err)
	}
	s := &accountSession{key: "owner", tokens: tokens, client: client, rec: accountRecord{
		Key: "owner", UserID: "user-a", PersonalLogin: strings.Repeat("a", 64), Roaming: true,
	}}
	d := &DriveService{configDir: t.TempDir(), log: quiet(), accounts: []*accountSession{s}, current: s}
	s.plays = d.lazyPlays(s.key)
	return d, s
}

func TestPersonalRecoveryAllowsSlowMultiPageRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		page := 0
		d, s := timedPlaybackDrive(t, func(req *http.Request) (*http.Response, error) {
			select {
			case <-time.After(8 * time.Second):
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			page++
			body := `{"files":[]}`
			if page < 6 {
				body = fmt.Sprintf(`{"files":[],"next_page_token":"%d"}`, page)
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		// The empty final page establishes that the identity really is missing,
		// instead of surfacing a transport failure after a single call's budget.
		if _, err := d.RecoverPersonal(t.Context(), s.key, roamingWeb()); !errors.Is(err, errPersonalKey) || page != 6 {
			t.Fatalf("recovery stopped after %d pages: %v", page, err)
		}
	})
}

func TestMenuBarQuitKeepsLocalPositionOnTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var requested, canceled atomic.Bool
		d, s := timedPlaybackDrive(t, func(req *http.Request) (*http.Response, error) {
			requested.Store(true)
			<-req.Context().Done()
			canceled.Store(true)
			return nil, req.Context().Err()
		})
		m := playingAtQuit(t, d, s.key)
		finished := make(chan struct{})
		m.dispatch = func(fn func()) { fn() }
		m.flushBeforeQuit(t.Context(), func() { close(finished) })
		synctest.Wait()
		if !requested.Load() || canceled.Load() {
			t.Fatal("quit blocked the UI or skipped the final exchange")
		}
		if m.BeginRecovery(func() { t.Error("resumed recovery after approval") }) || m.shouldQuit(false) || m.queueQuit(&quitIntent{restart: true}) {
			t.Fatal("a recovery, restart or second quit interrupted the playback flush")
		}
		if got := openPlayLog(s.playLog().path, quiet()).list(); len(got) != 1 || got[0].Position != 23 {
			t.Fatalf("position was not durable before the stalled request: %+v", got)
		}
		select {
		case <-finished:
			if !canceled.Load() || s.personalCancel != nil {
				t.Fatal("quit left an exchange running")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("unreachable drive held quit open")
		}
	})
}

func TestMenuBarQuitRespectsLocalOnlyPlayback(t *testing.T) {
	for _, reason := range []string{"locked", "disabled", "offline", "missing-login", "provisional", "forgotten", "idle"} {
		t.Run(reason, func(t *testing.T) {
			f, d, owner, _ := recoveryDevice(t)
			if reason == "disabled" {
				if _, err := d.SetPersonalRoaming(t.Context(), owner, false); err != nil {
					t.Fatal(err)
				}
			}
			m := playingAtQuit(t, d, owner)
			log := d.byKey(owner).playLog()
			want := 23.0
			switch reason {
			case "locked":
				d.appLock = &AppLockService{locked: true}
			case "offline":
				d.connectivity.Targets = []ConnectivityTarget{{Service: "files", Reachable: false}}
			case "missing-login":
				f.mu.Lock()
				for id, file := range f.files["user-a"] {
					if file.Name == personalLoginFile {
						delete(f.files["user-a"], id)
					}
				}
				f.mu.Unlock()
			case "provisional":
				m.player.track.valid, m.player.track.fallback = false, true
				want = 16
			case "forgotten":
				if err := log.forget("film"); err != nil {
					t.Fatal(err)
				}
			case "idle":
				m.player.track = playTrack{}
				want = 16
			}
			requests, writes := f.cloudRequests(), len(f.writes)
			d.flushPlayback(t.Context())
			if len(f.writes) != writes || reason != "missing-login" && f.cloudRequests() != requests {
				t.Fatal("quit contacted an unrelated account or created a credential")
			}
			got := openPlayLog(log.path, quiet()).list()
			if reason == "forgotten" {
				if len(got) != 0 {
					t.Fatal("quit revived a forgotten play")
				}
			} else if len(got) != 1 || got[0].Position != want {
				t.Fatalf("local progress on quit: %+v, want %v", got, want)
			}
		})
	}
}

package services

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/audiotags"
)

// The music page reads the playing file's own tags and cover, and only the
// playing file's.
func TestAudioDetailsReadsThePlayingFile(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	art, song := filepath.Join(dir, "art.png"), filepath.Join(dir, "song.mp3")
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "color=c=orange:s=32x32", "-frames:v", "1", art},
		{"-f", "lavfi", "-i", "sine=duration=3", "-i", art, "-map", "0:a", "-map", "1:v", "-c:v", "copy",
			"-disposition:v", "attached_pic", "-metadata", "title=海边的晚风", "-metadata", "artist=旅行录音", song},
	} {
		if msg, err := exec.Command("ffmpeg", append([]string{"-v", "error"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v\n%s", err, msg)
		}
	}
	data, err := os.ReadFile(song)
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := serveClip(t, data)
	d, p := playingDrive(t, func() string {
		return `{"kind":"drive#file","id":"f1","name":"song.mp3","phase":"PHASE_TYPE_COMPLETE","mime_type":"audio/mpeg",
			"medias":[{"media_id":"m0","media_name":"Original","is_origin":true,"is_visible":true,"link":{"url":"` + srv.URL + `/song.mp3"}}]}`
	})

	if _, err := p.AudioDetails("f1"); !errors.Is(err, errNotPlaying) {
		t.Fatalf("before playing: %v", err)
	}
	if _, err := d.PlayFile("", "f1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 20*time.Second, "the song to load", func() bool { return p.State().Duration > 1 })

	got, err := p.AudioDetails("f1")
	if err != nil {
		t.Fatal(err)
	}
	png, err := os.ReadFile(art)
	if err != nil {
		t.Fatal(err)
	}
	if got.FileID != "f1" || got.Title != "海边的晚风" || got.Artist != "旅行录音" || got.Cover != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png) {
		t.Errorf("details = %q %q %q, cover %.30q", got.FileID, got.Title, got.Artist, got.Cover)
	}
	if _, err := p.AudioDetails("f2"); !errors.Is(err, errNotPlaying) {
		t.Errorf("another file: %v", err)
	}
	track := playTrack{account: "other-account", fileID: "f1"}
	if _, err := p.openVideo(track, srv.URL+"/song.mp3", nil, QualityState{}, trackLanguages{}, 0, nil, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	other, err := p.audioDetails("f1", func(context.Context, string) (audiotags.Tags, error) {
		return audiotags.Tags{Title: "other"}, nil
	})
	if err != nil || other.Title != "other" || other.Cover != "" {
		t.Fatalf("another account got %q, %v", other.Title, err)
	}
	if err := p.StopPlayback(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AudioDetails("f1"); !errors.Is(err, errNotPlaying) {
		t.Errorf("after stop: %v", err)
	}
}

func TestAudioDetailsShareErrorsAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &PlayerService{started: true, state: PlayerState{Running: true}, fileID: "song"}
		p.current.URL = "original"
		release := make(chan struct{})
		failed := errors.New("header unavailable")
		reads := 0
		read := func(context.Context, string) (audiotags.Tags, error) {
			reads++
			<-release
			return audiotags.Tags{}, failed
		}
		errs := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := p.audioDetails("song", read)
				errs <- err
			}()
			synctest.Wait()
		}
		close(release)
		for range 2 {
			if err := <-errs; err != failed {
				t.Fatalf("header read: %v", err)
			}
		}
		if reads != 1 {
			t.Fatalf("concurrent requests read %d headers", reads)
		}
		cover := make([]byte, 8191)
		for i := range cover {
			cover[i] = byte(i)
		}
		d, err := p.audioDetails("song", func(context.Context, string) (audiotags.Tags, error) {
			return audiotags.Tags{Title: "retry", CoverType: "image/png", Cover: cover}, nil
		})
		if err != nil || d.Title != "retry" || d.Cover != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(cover) {
			t.Fatalf("retry: %q, cover %.30q, %v", d.Title, d.Cover, err)
		}
		p.gen++
		p.current.URL = "transcode"
		if got, err := p.audioDetails("song", read); err != nil || got != d {
			t.Fatalf("after quality switch: %q, cover %.30q, %v", got.Title, got.Cover, err)
		}
	})
}

func TestAudioDetailsRejectLateRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
		p.started, p.state.Running = true, true
		p.fileID, p.account, p.current.URL = "song", "first", "original"
		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, err := p.audioDetails("song", func(ctx context.Context, _ string) (audiotags.Tags, error) {
				<-release
				if ctx.Err() != context.Canceled {
					t.Error("stop did not cancel the read")
				}
				return audiotags.Tags{Title: "old"}, nil
			})
			done <- err
		}()
		synctest.Wait()
		waiter := make(chan error, 1)
		go func() {
			_, err := p.AudioDetails("song")
			waiter <- err
		}()
		synctest.Wait()
		if err := p.StopPlayback(); err != nil {
			t.Fatal(err)
		}
		if err := <-waiter; !errors.Is(err, errNotPlaying) {
			t.Fatalf("waiter after stop: %v", err)
		}
		p.mu.Lock()
		p.fileID, p.account, p.current.URL = "song", "second", "new"
		p.mu.Unlock()
		got, err := p.audioDetails("song", func(context.Context, string) (audiotags.Tags, error) {
			return audiotags.Tags{Title: "new"}, nil
		})
		close(release)
		if err != nil || got.Title != "new" {
			t.Fatalf("second account: %+v, %v", got, err)
		}
		if err := <-done; !errors.Is(err, errNotPlaying) {
			t.Fatalf("old read: %v", err)
		}
		if d, err := p.AudioDetails("song"); err != nil || d != got {
			t.Fatalf("late read displaced current details: %+v, %v", d, err)
		}
		if err := p.ServiceShutdown(); err != nil {
			t.Fatal(err)
		}
		if _, err := p.AudioDetails("song"); !errors.Is(err, errNotPlaying) {
			t.Errorf("after shutdown: %v", err)
		}
	})
}

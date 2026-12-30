package services

import (
	"encoding/json"
	"testing"

	"github.com/tonyflux/pkp/internal/mpv"
	"github.com/tonyflux/pkp/internal/stream"
)

func TestPlayerProgressKeepsMetadataAndTrackBoundaries(t *testing.T) {
	p := NewPlayerService(PlayerOptions{Headless: true, Logger: quiet()})
	property := func(name, value string) {
		p.onMpvEvent(mpv.Event{Name: mpv.EventPropertyChange, Property: name, Data: json.RawMessage(value)})
	}
	var base uint64
	tick := func(full bool) PlayerState {
		t.Helper()
		p.mu.Lock()
		defer p.mu.Unlock()
		state, next := p.nextStateLocked(base)
		if (next == state.Sequence) != full || next < base || !full && next != base {
			t.Fatalf("sequence=%d base=%d -> %d, wanted full=%t", state.Sequence, base, next, full)
		}
		base = next
		return state
	}
	property("time-pos", "1")
	first := tick(true)
	property("time-pos", "4.75")
	property("cache-speed", "4096")
	property("cache-buffering-state", "45")
	property("demuxer-cache-duration", "9.5")
	s := tick(false)
	if got := s.progress(base); got != (PlayerProgress{Sequence: first.Sequence + 1, Base: first.Sequence,
		Position: 4.75, CacheSpeed: 4096, BufferPercent: 45, CacheSeconds: 9.5}) {
		t.Fatalf("sample = %+v", got)
	}
	property("pause", "true")
	property("time-pos", "6")
	if got := tick(true); !got.Paused || got.Position != 6 {
		t.Fatalf("pause lost during progress: %+v", got)
	}
	p.setAI(func(a *AISubtitleState) { a.Status = "live" })
	property("cache-speed", "0")
	if got := tick(true); got.AISubtitles.Status != "live" || got.CacheSpeed != 0 {
		t.Fatalf("subtitle change lost during progress: %+v", got)
	}
	property("time-pos", "null")
	if got := tick(false); got.Position != 0 || got.Sequence != p.State().Sequence {
		t.Fatalf("detached window snapshot mismatch: %+v", got)
	}
	property("eof-reached", "true")
	property("cache-buffering-state", "0")
	if got := tick(true); !got.EOF || got.BufferPercent != 0 {
		t.Fatalf("EOF lost during progress: %+v", got)
	}
	previous := p.State()
	p.loadMu.Lock()
	_, _, err := p.replaceFile(stream.Handle{}, "next", QualityState{}, trackLanguages{}, 0, func() error { return nil })
	p.loadMu.Unlock()
	if got := p.State(); err != nil || got.PlayID <= previous.PlayID || got.Sequence <= previous.Sequence {
		t.Fatalf("replacement tied the outgoing snapshot: %+v -> %+v, %v", previous, got, err)
	}
	property("time-pos", "0")
	if got := tick(true); got.Source != "next" || got.EOF {
		t.Fatalf("new play did not replace old metadata: %+v", got)
	}
	if err := p.StopPlayback(); err != nil {
		t.Fatal(err)
	}
	if got := p.State(); got.Sequence <= base || got.Source != "" {
		t.Fatalf("stop tied the previous event: %+v", got)
	}
	tick(true)
}

func BenchmarkPlayerEventJSON(b *testing.B) {
	s := PlayerState{Sequence: 1234, Running: true, Position: 126.25, Duration: 7200, Speed: 1,
		Source: "https://example.org/movie.mkv", Title: "Movie", Width: 1920, Height: 1080,
		CacheSeconds: 12.5, CacheSpeed: 4194304, BufferPercent: 100, SubtitleStyle: defaultSubtitleStyle,
		Quality: QualityState{Current: OriginKey, Choice: AutoQuality, Options: []Quality{
			{Key: OriginKey, Origin: true, Tier: 2160}, {Key: "1080", Tier: 1080}, {Key: "720", Tier: 720}, {Key: "480", Tier: 480},
		}}}
	for _, tc := range []struct {
		name string
		data any
	}{{"state", s}, {"progress", s.progress(1000)}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var size int
			for b.Loop() {
				data, err := json.Marshal(tc.data)
				if err != nil {
					b.Fatal(err)
				}
				size = len(data)
			}
			b.ReportMetric(float64(size), "bytes/event")
		})
	}
}

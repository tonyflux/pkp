package mpv

import (
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/stream"
)

// Only the front of the movie is available. A client that needs the entire
// original before starting playback will stall and fail the playback deadline.
type moviePrefix struct {
	data []byte
	done <-chan struct{}
}

func (m moviePrefix) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(m.data)) {
		<-m.done
		return 0, io.EOF
	}
	n := copy(p, m.data[off:])
	if n != len(p) {
		<-m.done
		return n, io.EOF
	}
	return n, nil
}

func TestStreamStartsWithoutMaterializingOriginal(t *testing.T) {
	const size int64 = 68 << 30
	clip, err := os.ReadFile(testClip)
	if err != nil {
		t.Fatal(err)
	}
	// Extend the existing MP4 with a single large, skippable free box.
	prefix := make([]byte, 512<<10)
	box := prefix[copy(prefix, clip):]
	binary.BigEndian.PutUint32(box, 1)
	copy(box[4:], "free")
	binary.BigEndian.PutUint64(box[8:], uint64(size)-uint64(len(clip)))
	src := moviePrefix{prefix, t.Context().Done()}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "film.mp4", time.Time{}, io.NewSectionReader(src, 0, size))
	}))
	t.Cleanup(origin.Close)
	proxy := stream.NewServer(quiet())
	if err = proxy.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	h, err := proxy.Publish(stream.Source{URL: origin.URL})
	if err != nil {
		t.Fatal(err)
	}
	c, events := startClient(t)
	if proxy.Stats().Requests != 0 {
		t.Fatal("unexpected request before play")
	}
	if err = c.LoadFile(t.Context(), h.URL, 0); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, func(e Event) bool { return e.Name == EventPlaybackRestart }, 5*time.Second)
	var codec string
	if err = c.GetProperty(t.Context(), "video-format", &codec); err != nil || codec != "h264" {
		t.Fatalf("video format: %q, %v", codec, err)
	}
	t.Logf("logical=%d served at playback=%d", size, proxy.Stats().BytesServed)
}

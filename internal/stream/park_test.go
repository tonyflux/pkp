package stream

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func pacedRangeServer(t *testing.T, data []byte, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		start := 0
		if raw := strings.TrimPrefix(r.Header.Get("Range"), "bytes="); raw != "" && raw != r.Header.Get("Range") {
			startStr, _, _ := strings.Cut(raw, "-")
			if v, err := strconv.Atoi(startStr); err == nil && v >= 0 {
				start = v
			}
		}
		if start >= len(data) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(data)-1, len(data)))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)-start))
		w.WriteHeader(http.StatusPartialContent)
		fl, _ := w.(http.Flusher)
		const chunk = 32 << 10
		for off := start; off < len(data); off += chunk {
			end := min(off+chunk, len(data))
			if _, err := w.Write(data[off:end]); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func readPrefixAndClose(t *testing.T, url, rangeHeader string, n int) (int, http.Header, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do %q: %v", rangeHeader, err)
	}
	defer resp.Body.Close()
	buf := make([]byte, n)
	got, err := io.ReadFull(resp.Body, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		t.Fatalf("read %q: %v", rangeHeader, err)
	}
	return resp.StatusCode, resp.Header, buf[:got]
}

// Simulates FFmpeg's fragmented-MP4 moof scanner issuing hundreds of small
// forward Range jumps: all 10 requests must be served from a single upstream
// HTTP request with exact byte fidelity.
func TestParkedForwardSkipsReuseSingleUpstream(t *testing.T) {
	data := payload(4 << 20)
	var upstreamHits atomic.Int32
	srv := pacedRangeServer(t, data, &upstreamHits)

	p := proxy(t)
	handle, err := p.Publish(Source{URL: srv.URL})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	offset := 0
	for step := 0; step < 10; step++ {
		code, hdr, got := readPrefixAndClose(t, handle.URL, fmt.Sprintf("bytes=%d-", offset), 4096)
		if code != http.StatusPartialContent {
			t.Fatalf("step %d status = %d, want 206", step, code)
		}
		wantRange := fmt.Sprintf("bytes %d-%d/%d", offset, len(data)-1, len(data))
		if gotRange := hdr.Get("Content-Range"); gotRange != wantRange {
			t.Fatalf("step %d Content-Range = %q, want %q", step, gotRange, wantRange)
		}
		if !bytes.Equal(got, data[offset:offset+4096]) {
			t.Fatalf("step %d payload mismatch at offset %d", step, offset)
		}
		offset += 300 << 10
	}

	if hits := upstreamHits.Load(); hits != 1 {
		t.Errorf("upstream hits = %d, want 1", hits)
	}
}

// When the proxy buffers slightly ahead of what the client consumed before
// disconnecting, a subsequent Range inside that tail must hit memory directly
// without reopening upstream.
func TestParkedTailServesSlightlyBehindParkedOffset(t *testing.T) {
	data := payload(512 << 10)
	var upstreamHits atomic.Int32
	srv := pacedRangeServer(t, data, &upstreamHits)

	p := proxy(t)
	handle, _ := p.Publish(Source{URL: srv.URL})

	code, _, got := readPrefixAndClose(t, handle.URL, "bytes=0-", 1024)
	if code != http.StatusPartialContent || !bytes.Equal(got, data[:1024]) {
		t.Fatalf("initial read failed: code=%d len=%d", code, len(got))
	}

	code, hdr, got2 := readPrefixAndClose(t, handle.URL, "bytes=2048-", 4096)
	if code != http.StatusPartialContent || !bytes.Equal(got2, data[2048:6144]) {
		t.Fatalf("tail read failed: code=%d len=%d", code, len(got2))
	}
	if want := fmt.Sprintf("bytes 2048-%d/%d", len(data)-1, len(data)); hdr.Get("Content-Range") != want {
		t.Errorf("Content-Range = %q, want %q", hdr.Get("Content-Range"), want)
	}
	if hits := upstreamHits.Load(); hits != 1 {
		t.Errorf("upstream hits = %d, want 1", hits)
	}
}

// A short read may use the rest of its buffer as scratch. Those bytes
// must not overwrite anything a player can still request after a seek.
type shortMediaReader struct{ *bytes.Reader }

func (r shortMediaReader) Read(p []byte) (int, error) {
	clear(p)
	return r.Reader.Read(p[:min(len(p), 17003)])
}

type disconnectWriter struct{ *httptest.ResponseRecorder }

func (w disconnectWriter) Write(p []byte) (int, error) {
	n, _ := w.ResponseRecorder.Write(p[:min(len(p), 73)])
	return n, io.ErrClosedPipe
}

func TestResumeAcrossWrappedTailAndInterruptedReplay(t *testing.T) {
	data := payload(4*parkTailSize + 437)
	s := NewServer(nil)
	defer s.Close()
	s.sources["movie"] = publishedSource{ctx: s.ctx}
	reader := shortMediaReader{bytes.NewReader(data)}
	s.park("movie", &parkedStream{body: io.NopCloser(reader), total: int64(len(data)), cancel: func() {}, headers: http.Header{"ETag": {"clip"}}})
	request := func(start int, w http.ResponseWriter) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/s/movie", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
		s.handleStream(w, r)
	}
	// Skip past two full wraps, then disconnect mid-block, and again
	// while replaying the oldest available byte. Neither can lose data.
	start := 3*parkTailSize + 11
	first := httptest.NewRecorder()
	request(start, disconnectWriter{first})
	if !bytes.Equal(first.Body.Bytes(), data[start:start+73]) {
		t.Fatalf("wrong forward seek at %d", start)
	}
	oldest := len(data) - reader.Len() - parkTailSize
	second := httptest.NewRecorder()
	request(oldest, disconnectWriter{second})
	if !bytes.Equal(second.Body.Bytes(), data[oldest:oldest+73]) {
		t.Fatalf("wrong oldest bytes at %d", oldest)
	}
	last := httptest.NewRecorder()
	request(oldest, last)
	if last.Code != http.StatusPartialContent || !bytes.Equal(last.Body.Bytes(), data[oldest:]) {
		t.Fatalf("replayed %d bytes from %d: status %d", last.Body.Len(), oldest, last.Code)
	}
	if got := s.Stats().BytesServed; got != int64(146+len(data)-oldest) {
		t.Fatalf("drained or unsent bytes counted: %d", got)
	}
}

// Backward seeks and forward skips larger than maxForwardSkip must close the
// parked stream and start a clean upstream request.
func TestParkedBackwardOrLargeSkipStartsFreshUpstream(t *testing.T) {
	oldSkip := maxForwardSkip
	maxForwardSkip = 64 << 10
	t.Cleanup(func() { maxForwardSkip = oldSkip })

	data := payload(512 << 10)
	var upstreamHits atomic.Int32
	srv := pacedRangeServer(t, data, &upstreamHits)

	p := proxy(t)
	handle, _ := p.Publish(Source{URL: srv.URL})

	// 1. Start at 100 KiB.
	_, _, got := readPrefixAndClose(t, handle.URL, "bytes=102400-", 1024)
	if !bytes.Equal(got, data[102400:103424]) {
		t.Fatal("first read mismatch")
	}

	// 2. Jump forward by 200 KiB (> 64 KiB maxForwardSkip) -> fresh upstream.
	_, _, got2 := readPrefixAndClose(t, handle.URL, "bytes=307200-", 1024)
	if !bytes.Equal(got2, data[307200:308224]) {
		t.Fatal("large jump read mismatch")
	}

	// 3. Seek backward to 10 KiB -> fresh upstream.
	_, _, got3 := readPrefixAndClose(t, handle.URL, "bytes=10240-", 1024)
	if !bytes.Equal(got3, data[10240:11264]) {
		t.Fatal("backward seek read mismatch")
	}

	if hits := upstreamHits.Load(); hits != 3 {
		t.Errorf("upstream hits = %d, want 3", hits)
	}
}

// Idle parked streams are evicted on parkIdleTimeout, and Unpublish closes any
// parked stream immediately.
func TestParkedStreamEvictedOnTimeoutAndUnpublish(t *testing.T) {
	oldIdle := parkIdleTimeout
	parkIdleTimeout = 60 * time.Millisecond
	t.Cleanup(func() { parkIdleTimeout = oldIdle })

	data := payload(256 << 10)
	var mu sync.Mutex
	closedCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			mu.Lock()
			closedCount++
			mu.Unlock()
		}()
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[:64<<10])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	p := proxy(t)
	handle, _ := p.Publish(Source{URL: srv.URL})

	readPrefixAndClose(t, handle.URL, "bytes=0-", 1024)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := closedCount
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	afterIdle := closedCount
	mu.Unlock()
	if afterIdle != 1 {
		t.Fatalf("closedCount after idle = %d, want 1", afterIdle)
	}
	_ = p.Close()
}

func TestUnpublishClosesParkedStream(t *testing.T) {
	oldIdle := parkIdleTimeout
	parkIdleTimeout = 10 * time.Second
	t.Cleanup(func() { parkIdleTimeout = oldIdle })

	data := payload(256 << 10)
	closed := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { closed <- struct{}{} }()
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[:64<<10])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	p := proxy(t)
	handle, _ := p.Publish(Source{URL: srv.URL})
	readPrefixAndClose(t, handle.URL, "bytes=0-", 1024)
	time.Sleep(15 * time.Millisecond)
	p.Unpublish(handle.ID)

	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Unpublish did not close parked upstream stream")
	}
}

// Even when upstream drips data slowly and Request N+1 arrives with 0ms gap
// before Request N finishes winding down and parks, the proxy must preempt
// and hand off the active upstream stream instead of opening a second one.
func TestActiveStreamHandoffUnderZeroDelay(t *testing.T) {
	data := payload(2 << 20)
	var upstreamHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.WriteHeader(http.StatusPartialContent)
		fl, _ := w.(http.Flusher)
		const chunk = 32 << 10
		for off := 0; off < len(data); off += chunk {
			if r.Context().Err() != nil {
				return
			}
			end := off + chunk
			if end > len(data) {
				end = len(data)
			}
			if _, err := w.Write(data[off:end]); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}))
	defer srv.Close()

	p := proxy(t)
	handle, err := p.Publish(Source{URL: srv.URL})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	steps := []int{0, 256 << 10, 512 << 10}
	for i, off := range steps {
		code, hdr, got := readPrefixAndClose(t, handle.URL, fmt.Sprintf("bytes=%d-", off), 4096)
		if code != http.StatusPartialContent {
			t.Fatalf("step %d status = %d, want 206", i, code)
		}
		wantRange := fmt.Sprintf("bytes %d-%d/%d", off, len(data)-1, len(data))
		if gotRange := hdr.Get("Content-Range"); gotRange != wantRange {
			t.Fatalf("step %d Content-Range = %q, want %q", i, gotRange, wantRange)
		}
		if !bytes.Equal(got, data[off:off+4096]) {
			t.Fatalf("step %d payload mismatch at %d", i, off)
		}
	}

	if hits := upstreamHits.Load(); hits != 1 {
		t.Errorf("upstream hits = %d, want 1", hits)
	}
}

func TestOutOfRangeConcurrentRequestDoesNotPreemptActiveStream(t *testing.T) {
	oldSkip := maxForwardSkip
	maxForwardSkip = 64 << 10
	t.Cleanup(func() { maxForwardSkip = oldSkip })

	data := payload(2 << 20)
	var upstreamHits atomic.Int32
	srv := pacedRangeServer(t, data, &upstreamHits)

	p := proxy(t)
	handle, err := p.Publish(Source{URL: srv.URL})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	req1, _ := http.NewRequest(http.MethodGet, handle.URL, nil)
	req1.Header.Set("Range", "bytes=0-")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("req1: %v", err)
	}
	defer resp1.Body.Close()

	head := make([]byte, 32<<10)
	if _, err := io.ReadFull(resp1.Body, head); err != nil {
		t.Fatalf("req1 head: %v", err)
	}
	if !bytes.Equal(head, data[:len(head)]) {
		t.Fatal("req1 head mismatch")
	}

	farOffset := (1 << 20) + (512 << 10)
	code2, _, got2 := readPrefixAndClose(t, handle.URL, fmt.Sprintf("bytes=%d-", farOffset), 4096)
	if code2 != http.StatusPartialContent || !bytes.Equal(got2, data[farOffset:farOffset+4096]) {
		t.Fatalf("req2 mismatch: code=%d len=%d", code2, len(got2))
	}

	// req1 must still stream cleanly to EOF without preemption truncation.
	rest, err := io.ReadAll(resp1.Body)
	if err != nil {
		t.Fatalf("req1 rest: %v", err)
	}
	if !bytes.Equal(rest, data[len(head):]) {
		t.Fatalf("req1 truncated/corrupted: got %d bytes, want %d", len(rest), len(data)-len(head))
	}
	if hits := upstreamHits.Load(); hits != 2 {
		t.Errorf("upstream hits = %d, want 2", hits)
	}
}

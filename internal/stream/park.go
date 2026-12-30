package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Forward-skip stream parking turns fragmented MP4 moof-scanning (hundreds of
// small forward Range steps that abort an open-ended HTTP body and re-request
// a few hundred KiB ahead) into one sequential upstream fetch.
const (
	streamBlockSize = 32 << 10
	parkTailSize    = 256 << 10
	// A Reader may use the entire destination as scratch even on a short
	// read. Keep one spare block beyond the last parkTailSize valid bytes.
	tailCapacity = parkTailSize + streamBlockSize
)

var (
	maxForwardSkip      int64 = 8 << 20 // 8 MiB
	parkIdleTimeout           = 1500 * time.Millisecond
	parkDisconnectGrace       = 150 * time.Millisecond
	parkHandoffTimeout        = 300 * time.Millisecond
)

type activeStream struct {
	preempted atomic.Bool
	pos       atomic.Int64
	total     int64
	mu        sync.Mutex
	abandoned bool
	handoff   chan *parkedStream
	cancel    context.CancelFunc
}

func (a *activeStream) abandon() {
	if a == nil {
		return
	}
	a.preempted.Store(true)
	a.mu.Lock()
	a.abandoned = true
	select {
	case p, ok := <-a.handoff:
		if ok && p != nil {
			p.close()
		}
	default:
	}
	a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

type parkedStream struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	pos     int64
	total   int64
	tail    streamTail
	headers http.Header
	timer   *time.Timer
}

func (p *parkedStream) close() {
	if p == nil {
		return
	}
	if p.timer != nil {
		p.timer.Stop()
	}
	if p.cancel != nil {
		p.cancel()
	}
	if p.body != nil {
		_ = p.body.Close()
	}
}

func parseOpenRange(h string) (int64, bool) {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0, true
	}
	spec, ok := strings.CutPrefix(h, "bytes=")
	if !ok || strings.Contains(spec, ",") {
		return 0, false
	}
	startStr, endStr, hasDash := strings.Cut(strings.TrimSpace(spec), "-")
	if !hasDash || strings.TrimSpace(endStr) != "" || startStr == "" {
		return 0, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
	if err != nil || start < 0 {
		return 0, false
	}
	return start, true
}

func parseTotalSize(resp *http.Response, reqStart int64) (int64, bool) {
	switch resp.StatusCode {
	case http.StatusPartialContent:
		cr := strings.TrimSpace(resp.Header.Get("Content-Range"))
		rangeSpec, ok := strings.CutPrefix(cr, "bytes ")
		if !ok {
			return 0, false
		}
		spanStr, totalStr, ok := strings.Cut(rangeSpec, "/")
		if !ok {
			return 0, false
		}
		startStr, endStr, ok := strings.Cut(spanStr, "-")
		if !ok {
			return 0, false
		}
		start, err1 := strconv.ParseInt(startStr, 10, 64)
		end, err2 := strconv.ParseInt(endStr, 10, 64)
		total, err3 := strconv.ParseInt(totalStr, 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			return 0, false
		}
		if start != reqStart || total <= 0 || end != total-1 {
			return 0, false
		}
		return total, true
	case http.StatusOK:
		if reqStart != 0 || resp.ContentLength <= 0 || !strings.EqualFold(resp.Header.Get("Accept-Ranges"), "bytes") {
			return 0, false
		}
		return resp.ContentLength, true
	default:
		return 0, false
	}
}

// Only the current owner of the upstream body reads or replays its tail.
// Allocate blocks on demand: previews and metadata probes often stop at one.
type streamTail struct {
	blocks [tailCapacity / streamBlockSize]*[streamBlockSize]byte
	end    int // next write, modulo tailCapacity
	size   int // available for replay, never includes the spare block
}

func (t *streamTail) read(r io.Reader, limit int64) ([]byte, error) {
	i, off := t.end/streamBlockSize, t.end%streamBlockSize
	if t.blocks[i] == nil {
		t.blocks[i] = new([streamBlockSize]byte)
	}
	buf := t.blocks[i][off:]
	n, err := r.Read(buf[:min(int64(len(buf)), limit)])
	t.end = (t.end + n) % tailCapacity
	t.size = min(t.size+n, parkTailSize)
	return buf[:n], err
}

// replay returns the first contiguous piece of the last remaining bytes.
// The caller finishes writing all pieces before reading upstream again.
func (t *streamTail) replay(remaining int) []byte {
	start := (t.end + tailCapacity - remaining) % tailCapacity
	buf := t.blocks[start/streamBlockSize][start%streamBlockSize:]
	return buf[:min(len(buf), remaining)]
}

func copyParkHeaders(src http.Header) http.Header {
	dst := make(http.Header)
	for _, h := range []string{"Content-Type", "ETag", "Last-Modified", "Cache-Control"} {
		if v := src.Get(h); v != "" {
			dst.Set(h, v)
		}
	}
	dst.Set("Accept-Ranges", "bytes")
	return dst
}

func matchParked(p *parkedStream, reqStart int64) *parkedStream {
	if reqStart < p.total && reqStart >= p.pos-int64(p.tail.size) && reqStart-p.pos <= maxForwardSkip {
		return p
	}
	p.close()
	return nil
}

func (s *Server) claimParked(ctx context.Context, id string, reqStart int64) *parkedStream {
	s.mu.Lock()
	p := s.parked[id]
	if p != nil {
		delete(s.parked, id)
		s.mu.Unlock()
		if !p.timer.Stop() {
			// An old eviction already in flight must not match a later
			// parking. Change identity but keep the same data blocks.
			resumed := *p
			p = &resumed
		}
		p.timer = nil
		return matchParked(p, reqStart)
	}
	act := s.active[id]
	if act != nil {
		curPos := act.pos.Load()
		inWindow := reqStart < act.total && reqStart >= curPos-parkTailSize && reqStart-curPos <= maxForwardSkip
		if inWindow {
			delete(s.active, id)
			act.preempted.Store(true)
		} else {
			act = nil
		}
	}
	s.mu.Unlock()

	if act == nil {
		return nil
	}

	t := time.NewTimer(parkHandoffTimeout)
	defer t.Stop()
	select {
	case p, ok := <-act.handoff:
		if !ok || p == nil {
			return nil
		}
		return matchParked(p, reqStart)
	case <-t.C:
		act.abandon()
		return nil
	case <-ctx.Done():
		act.abandon()
		return nil
	}
}

func (s *Server) park(id string, p *parkedStream) {
	if p == nil || p.pos >= p.total {
		p.close()
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		p.close()
		return
	}
	if _, ok := s.sources[id]; !ok {
		s.mu.Unlock()
		p.close()
		return
	}
	prev := s.parked[id]
	s.parked[id] = p
	p.timer = time.AfterFunc(parkIdleTimeout, func() { s.evictParked(id, p) })
	s.mu.Unlock()
	if prev != nil {
		prev.close()
	}
}

func (s *Server) evictParked(id string, target *parkedStream) {
	s.mu.Lock()
	var victim *parkedStream
	if s.parked[id] == target {
		victim = target
		delete(s.parked, id)
	}
	s.mu.Unlock()
	if victim != nil {
		victim.close()
	}
}

func drainParked(ctx context.Context, p *parkedStream, skip int64) error {
	if skip <= 0 {
		return nil
	}
	stop := context.AfterFunc(ctx, p.cancel)
	defer stop()

	for skip > 0 {
		chunk, err := p.tail.read(p.body, skip)
		p.pos += int64(len(chunk))
		skip -= int64(len(chunk))
		if err != nil {
			p.close()
			return err
		}
	}
	return nil
}

func writeSynthesizedHeaders(w http.ResponseWriter, r *http.Request, headers http.Header, contentTypeOverride string, reqStart, total int64) {
	dst := w.Header()
	for k, vals := range headers {
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
	if contentTypeOverride != "" {
		dst.Set("Content-Type", contentTypeOverride)
	}
	if r.Header.Get("Range") != "" {
		dst.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", reqStart, total-1, total))
		dst.Set("Content-Length", strconv.FormatInt(total-reqStart, 10))
		w.WriteHeader(http.StatusPartialContent)
		return
	}
	dst.Set("Content-Length", strconv.FormatInt(total, 10))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) streamAndPark(
	w http.ResponseWriter,
	r *http.Request,
	id string,
	p *parkedStream,
	reqStart int64,
) {
	act := &activeStream{
		total:   p.total,
		handoff: make(chan *parkedStream, 1),
		cancel:  p.cancel,
	}
	act.pos.Store(p.pos)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		p.close()
		return
	}
	if _, ok := s.sources[id]; !ok {
		s.mu.Unlock()
		p.close()
		return
	}
	// Preserve an already-active stream when a concurrent out-of-range
	// request skipped preemption in claimParked; otherwise a metadata probe
	// would kill the live playback stream.
	if s.active[id] == nil {
		s.active[id] = act
	}
	s.mu.Unlock()

	var timerMu sync.Mutex
	var done bool
	var timerCanceled bool
	var graceTimer *time.Timer
	stopCancel := context.AfterFunc(r.Context(), func() {
		timerMu.Lock()
		if !done {
			graceTimer = time.AfterFunc(parkDisconnectGrace, func() {
				timerMu.Lock()
				if done {
					timerMu.Unlock()
					return
				}
				timerCanceled = true
				timerMu.Unlock()
				act.cancel()
			})
		}
		timerMu.Unlock()
	})
	disarm := func() bool {
		stopCancel()
		timerMu.Lock()
		done = true
		if graceTimer != nil {
			graceTimer.Stop()
			graceTimer = nil
		}
		alive := !timerCanceled
		timerMu.Unlock()
		return alive
	}
	handedOff := false
	defer func() {
		disarm()
		s.mu.Lock()
		if s.active[id] == act {
			delete(s.active, id)
		}
		s.mu.Unlock()
		if !handedOff {
			close(act.handoff)
		}
	}()

	release := func() {
		alive := disarm()
		s.mu.Lock()
		stillMine := s.active[id] == act
		if stillMine {
			delete(s.active, id)
		}
		s.mu.Unlock()
		if !alive {
			p.close()
			return
		}
		if !stillMine {
			if !act.preempted.Load() {
				p.close()
				return
			}
			act.mu.Lock()
			abandoned := act.abandoned
			if !abandoned {
				select {
				case act.handoff <- p:
					handedOff = true
				default:
					abandoned = true
				}
			}
			act.mu.Unlock()
			if abandoned {
				p.close()
			}
			return
		}
		s.park(id, p)
	}

	flusher, _ := w.(http.Flusher)

	for remaining := int(p.pos - reqStart); remaining > 0; {
		if act.preempted.Load() {
			release()
			return
		}
		prefix := p.tail.replay(remaining)
		nw, werr := w.Write(prefix)
		s.bytesServed.Add(int64(nw))
		if werr != nil || nw != len(prefix) {
			release()
			return
		}
		remaining -= nw
		if remaining == 0 && flusher != nil {
			flusher.Flush()
		}
	}

	for {
		if (act.preempted.Load() || r.Context().Err() != nil) && p.pos < p.total {
			release()
			return
		}
		chunk, rerr := p.tail.read(p.body, streamBlockSize)
		if len(chunk) > 0 {
			p.pos += int64(len(chunk))
			act.pos.Store(p.pos)
			if act.preempted.Load() && rerr == nil && p.pos < p.total {
				release()
				return
			}
			nw, werr := w.Write(chunk)
			s.bytesServed.Add(int64(nw))
			if werr != nil || nw != len(chunk) {
				if rerr == nil && p.pos < p.total {
					release()
				} else {
					p.close()
				}
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			p.close()
			if !errors.Is(rerr, io.EOF) && !errors.Is(rerr, context.Canceled) {
				s.log.Debug("stream: body read ended early", "id", id, "pos", p.pos, "error", rerr)
			}
			return
		}
	}
}

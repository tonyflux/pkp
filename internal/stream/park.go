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
var (
	maxForwardSkip      int64 = 8 << 20 // 8 MiB
	parkTailSize              = 256 << 10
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
	tail    []byte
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

func appendTail(tail, chunk []byte, limit int) []byte {
	if limit <= 0 || len(chunk) == 0 {
		return tail
	}
	if len(chunk) >= limit {
		if cap(tail) >= limit {
			out := tail[:limit]
			copy(out, chunk[len(chunk)-limit:])
			return out
		}
		out := make([]byte, limit)
		copy(out, chunk[len(chunk)-limit:])
		return out
	}
	if len(tail)+len(chunk) <= limit {
		return append(tail, chunk...)
	}
	keep := limit - len(chunk)
	if cap(tail) >= limit {
		out := tail[:limit]
		copy(out, tail[len(tail)-keep:])
		copy(out[keep:], chunk)
		return out
	}
	out := make([]byte, limit)
	copy(out, tail[len(tail)-keep:])
	copy(out[keep:], chunk)
	return out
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

func matchParked(p *parkedStream, reqStart int64) (matched *parkedStream, prefix []byte, skip int64) {
	if p == nil {
		return nil, nil, 0
	}
	if reqStart >= p.total {
		p.close()
		return nil, nil, 0
	}
	tailStart := p.pos - int64(len(p.tail))
	if reqStart >= tailStart && reqStart <= p.pos {
		off := int(reqStart - tailStart)
		prefix = make([]byte, len(p.tail)-off)
		copy(prefix, p.tail[off:])
		return p, prefix, 0
	}
	if reqStart > p.pos && reqStart-p.pos <= maxForwardSkip {
		return p, nil, reqStart - p.pos
	}
	p.close()
	return nil, nil, 0
}

func (s *Server) claimParked(ctx context.Context, id string, reqStart int64) (p *parkedStream, prefix []byte, skip int64) {
	s.mu.Lock()
	p = s.parked[id]
	if p != nil {
		delete(s.parked, id)
		s.mu.Unlock()
		if p.timer != nil {
			p.timer.Stop()
			p.timer = nil
		}
		return matchParked(p, reqStart)
	}
	act := s.active[id]
	if act != nil {
		curPos := act.pos.Load()
		inWindow := reqStart < act.total && reqStart >= curPos-int64(parkTailSize) && reqStart <= curPos+maxForwardSkip
		if inWindow {
			delete(s.active, id)
			act.preempted.Store(true)
		} else {
			act = nil
		}
	}
	s.mu.Unlock()

	if act == nil {
		return nil, nil, 0
	}

	t := time.NewTimer(parkHandoffTimeout)
	defer t.Stop()
	select {
	case p, ok := <-act.handoff:
		if !ok || p == nil {
			return nil, nil, 0
		}
		return matchParked(p, reqStart)
	case <-t.C:
		act.abandon()
		return nil, nil, 0
	case <-ctx.Done():
		act.abandon()
		return nil, nil, 0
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

	var buf [32 << 10]byte
	remaining := skip
	for remaining > 0 {
		chunk := buf[:]
		if remaining < int64(len(chunk)) {
			chunk = chunk[:remaining]
		}
		n, err := p.body.Read(chunk)
		if n > 0 {
			p.tail = appendTail(p.tail, chunk[:n], parkTailSize)
			p.pos += int64(n)
			remaining -= int64(n)
		}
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
	body io.ReadCloser,
	cancel context.CancelFunc,
	prefix []byte,
	pos, total int64,
	tail []byte,
	headers http.Header,
) {
	act := &activeStream{
		total:   total,
		handoff: make(chan *parkedStream, 1),
		cancel:  cancel,
	}
	act.pos.Store(pos)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		_ = body.Close()
		return
	}
	if _, ok := s.sources[id]; !ok {
		s.mu.Unlock()
		cancel()
		_ = body.Close()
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
				cancel()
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

	release := func(p *parkedStream) {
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

	if len(prefix) > 0 {
		if act.preempted.Load() {
			release(&parkedStream{
				body: body, cancel: cancel, pos: pos, total: total, tail: tail, headers: headers,
			})
			return
		}
		nw, werr := w.Write(prefix)
		if nw > 0 {
			s.bytesServed.Add(int64(nw))
		}
		if werr != nil {
			release(&parkedStream{
				body: body, cancel: cancel, pos: pos, total: total, tail: tail, headers: headers,
			})
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}

	var buf [32 << 10]byte
	for {
		if (act.preempted.Load() || r.Context().Err() != nil) && pos < total {
			release(&parkedStream{
				body: body, cancel: cancel, pos: pos, total: total, tail: tail, headers: headers,
			})
			return
		}
		nr, rerr := body.Read(buf[:])
		if nr > 0 {
			tail = appendTail(tail, buf[:nr], parkTailSize)
			pos += int64(nr)
			act.pos.Store(pos)
			if act.preempted.Load() && rerr == nil && pos < total {
				release(&parkedStream{
					body: body, cancel: cancel, pos: pos, total: total, tail: tail, headers: headers,
				})
				return
			}
			nw, werr := w.Write(buf[:nr])
			if nw > 0 {
				s.bytesServed.Add(int64(nw))
			}
			if werr != nil {
				if rerr == nil && pos < total {
					release(&parkedStream{
						body: body, cancel: cancel, pos: pos, total: total, tail: tail, headers: headers,
					})
				} else {
					cancel()
					_ = body.Close()
				}
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			cancel()
			_ = body.Close()
			if !errors.Is(rerr, io.EOF) && !errors.Is(rerr, context.Canceled) {
				s.log.Debug("stream: body read ended early", "id", id, "pos", pos, "error", rerr)
			}
			return
		}
	}
}

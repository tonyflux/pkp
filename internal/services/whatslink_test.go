package services

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestPreviewLinkImageCacheIdleExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache linkPreviewCache
		c := cache.imageCache()
		c.put("old", "old", time.Now())
		c.put("frame", "before", time.Now())
		time.Sleep(time.Minute)
		c.put("frame", "after", time.Now())
		time.Sleep(whatsLinkImageTTL - time.Minute + time.Nanosecond)
		synctest.Wait()
		c.mu.Lock()
		retained := len(c.entries) == 1 && c.bytes == len("after") && c.entries["frame"].value == "after"
		c.mu.Unlock()
		if !retained {
			t.Fatal("old deadline did not release just the stale image")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(c.entries) != 0 || c.bytes != 0 {
			t.Fatal("idle cache retained the replacement past its deadline")
		}
	})
}

func TestPreviewLinkImageCacheReplacementAndExpiry(t *testing.T) {
	var cache linkPreviewCache
	c := cache.imageCache()
	c.maxBytes = 8
	now := time.Now()
	c.put("a", "123456", now)
	c.put("b", "12", now.Add(time.Second))
	c.put("a", "1", now.Add(2*time.Second))
	c.put("c", "12345", now.Add(3*time.Second))
	c.put("oversized", "123456789", now.Add(4*time.Second))
	if len(c.entries) != 3 || c.bytes != 8 {
		t.Fatalf("replacement or oversized insert displaced valid entries: %d entries, %d bytes", len(c.entries), c.bytes)
	}
	if _, ok := c.get("oversized", now.Add(5*time.Second)); ok {
		t.Fatal("cached oversized image")
	}

	// A replacement starts a fresh TTL; B expires first, then A on insert pressure.
	now = now.Add(whatsLinkImageTTL + 2*time.Second)
	if _, ok := c.get("b", now); ok || c.bytes != 6 {
		t.Fatalf("expired lookup left %d bytes, want 6", c.bytes)
	}
	if got, ok := c.get("a", now); !ok || got != "1" {
		t.Fatalf("replacement at TTL boundary = %q, %t", got, ok)
	}
	c.put("d", "123", now.Add(time.Second))
	if _, ok := c.get("c", now.Add(time.Second)); !ok || len(c.entries) != 2 || c.bytes != 8 {
		t.Fatalf("expiry sweep: got %d entries, %d bytes", len(c.entries), c.bytes)
	}
}

func TestPreviewLinkImageCacheEvictsOldest(t *testing.T) {
	var cache linkPreviewCache
	c := cache.imageCache()
	now := time.Now()
	for i := range whatsLinkImageCacheCap {
		c.put(string(rune('A'+i)), "1", now.Add(time.Duration(i)*time.Second))
	}
	now = now.Add(time.Minute)
	c.put("extra", "2", now)
	if _, ok := c.get("A", now); ok || len(c.entries) != whatsLinkImageCacheCap {
		t.Fatal("count limit did not evict the oldest image")
	}

	// A large replacement can require several evictions even below the count cap.
	c.maxBytes = whatsLinkImageCacheCap
	c.put("extra", "1234", now)
	for _, key := range []string{"B", "C", "D"} {
		if _, ok := c.get(key, now); ok {
			t.Fatalf("old image %q survived byte pressure", key)
		}
	}
	if got, ok := c.get("extra", now); !ok || got != "1234" || c.bytes != c.maxBytes {
		t.Fatalf("large replacement = %q, %t; bytes = %d", got, ok, c.bytes)
	}
}

func TestPreviewLinkImageLargeFrames(t *testing.T) {
	var cache linkPreviewCache
	c := cache.imageCache()
	now := time.Now()
	data := strings.Repeat("\xff\x01", whatsLinkImageMaxBytes/2)
	want := "data:image/webp;base64," + base64.StdEncoding.EncodeToString([]byte(data))
	for i, length := range []int64{whatsLinkImageMaxBytes, -1} {
		resp := &http.Response{Body: io.NopCloser(strings.NewReader(data)), ContentLength: length}
		got, err := whatsLinkImageDataURL(resp, "image/webp")
		if err != nil || got != want {
			t.Fatalf("ContentLength %d: incorrect data URL (%d bytes), err = %v", length, len(got), err)
		}
		for _, key := range []string{"abc", "def"}[i] {
			c.put(string(key), got, now)
			now = now.Add(time.Second)
		}
	}
	for _, key := range "abcdef" {
		_, ok := c.get(string(key), now)
		if ok != (key >= 'c') {
			t.Fatalf("cache hit for %c = %t, want only four most recent frames", key, ok)
		}
	}
}

func TestPreviewLinkImageRejectsInvalidBodies(t *testing.T) {
	large := strings.Repeat("x", whatsLinkImageMaxBytes+1)
	for _, tc := range []struct {
		length int64
		body   string
	}{
		{-1, ""},
		{5, "abc"},
		{whatsLinkImageMaxBytes + 1, large},
		{-1, large},
	} {
		resp := &http.Response{Body: io.NopCloser(strings.NewReader(tc.body)), ContentLength: tc.length}
		if got, err := whatsLinkImageDataURL(resp, "image/jpeg"); err == nil || got != "" {
			t.Errorf("accepted %d bytes with ContentLength %d", len(tc.body), tc.length)
		}
	}
}

func TestPreviewLinkHeadersParseAndCache(t *testing.T) {
	var apiHits, imgHits int
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/link":
			apiHits++
			if got := r.Header.Get("Origin"); got != srv.URL {
				t.Errorf("Origin = %q, want %q", got, srv.URL)
			}
			if got := r.Header.Get("Referer"); got != srv.URL+"/" {
				t.Errorf("Referer = %q, want %q", got, srv.URL+"/")
			}
			if got := r.Header.Get("User-Agent"); !strings.Contains(got, "Mozilla/5.0") {
				t.Errorf("User-Agent = %q", got)
			}
			if got := r.Header.Get("Accept"); !strings.Contains(got, "application/json") {
				t.Errorf("Accept = %q", got)
			}
			if raw := r.URL.Query().Get("url"); strings.Contains(raw, "secret") || strings.Contains(raw, "&tr=") || strings.Contains(raw, "&dn=") {
				t.Errorf("tracker/name leaked to WhatsLink: %q", raw)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"error":"","type":"FOLDER","file_type":"folder","name":"Sample Title","size":7135851048,"count":3,"screenshots":[{"time":12,"screenshot":"` + srv.URL + `/image/abc123"},{"time":0,"screenshot":"https://evil.example/image/bad"}]}`))
		case "/image/abc123":
			imgHits++
			if got := r.Header.Get("Referer"); got != srv.URL+"/" {
				t.Errorf("Image Referer = %q, want %q", got, srv.URL+"/")
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0xd9})
		case "/image/svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte("<svg/>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevBase := whatsLinkBaseURL
	prevClient := whatsLinkHTTPClient
	whatsLinkBaseURL = srv.URL
	whatsLinkHTTPClient = srv.Client
	t.Cleanup(func() {
		whatsLinkBaseURL = prevBase
		whatsLinkHTTPClient = prevClient
	})

	d := &DriveService{configDir: t.TempDir()}
	magnet := "magnet:?xt=urn:btih:4798D10745906F3C71E100FC2C49FFC39FDD655B&dn=secret-title&tr=https%3A%2F%2Ftracker.example%2Fsecret-passkey"
	preview, err := d.PreviewLink(magnet)
	if err != nil {
		t.Fatalf("PreviewLink: %v", err)
	}
	if preview.Name != "Sample Title" || preview.FileType != "folder" || preview.Size != 7135851048 || preview.Count != 3 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if len(preview.Screenshots) != 1 || preview.Screenshots[0].Screenshot != srv.URL+"/image/abc123" || preview.Screenshots[0].Time != 12 {
		t.Fatalf("unexpected screenshots: %+v", preview.Screenshots)
	}

	// Second lookup (even lowercase btih) should hit cache without extra HTTP request,
	// and preserve the caller's own magnet URL string.
	secondURL := "magnet:?xt=urn:btih:4798d10745906f3c71e100fc2c49ffc39fdd655b&dn=copy"
	secondPreview, err := d.PreviewLink(secondURL)
	if err != nil {
		t.Fatalf("cached PreviewLink: %v", err)
	}
	if secondPreview.URL != secondURL {
		t.Fatalf("cached PreviewLink.URL = %q, want %q", secondPreview.URL, secondURL)
	}
	if apiHits != 1 {
		t.Fatalf("apiHits = %d, want 1", apiHits)
	}

	dataURL, err := d.PreviewLinkImage(srv.URL + "/image/abc123")
	if err != nil {
		t.Fatalf("PreviewLinkImage: %v", err)
	}
	if dataURL != "data:image/jpeg;base64,/9j/2Q==" {
		t.Fatalf("unexpected dataURL: %q", dataURL)
	}
	if _, err := d.PreviewLinkImage(srv.URL + "/image/abc123"); err != nil {
		t.Fatalf("cached PreviewLinkImage: %v", err)
	}
	if imgHits != 1 {
		t.Fatalf("imgHits = %d, want 1", imgHits)
	}

	// Privacy and SSRF/XSS guards.
	if _, err := d.PreviewLink("https://private.example.com/secret?token=123"); err == nil {
		t.Fatal("expected HTTP URL to be rejected")
	}
	if _, err := d.PreviewLink("magnet:?xt=urn:btmh:"); err == nil {
		t.Fatal("expected malformed btmh magnet to be rejected")
	}
	if _, err := d.PreviewLinkImage("https://evil.example/image/abc123"); err == nil {
		t.Fatal("expected off-host screenshot URL to be rejected")
	}
	if _, err := d.PreviewLinkImage(srv.URL + "/image/abc123?"); err == nil {
		t.Fatal("expected trailing empty query to be rejected")
	}
	if _, err := d.PreviewLinkImage(srv.URL + "/image/abc123?foo=bar"); err == nil {
		t.Fatal("expected query parameter in screenshot URL to be rejected")
	}
	if _, err := d.PreviewLinkImage(srv.URL + "/image/svg"); err == nil {
		t.Fatal("expected SVG content-type to be rejected")
	}
}

func TestPreviewLinkStringScreenshotsFallback(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"FILE","file_type":"video","name":"demo.mp4","size":1024,"count":1,"screenshots":["` + srv.URL + `/image/frame1"]}`))
	}))
	defer srv.Close()

	prevBase := whatsLinkBaseURL
	prevClient := whatsLinkHTTPClient
	whatsLinkBaseURL = srv.URL
	whatsLinkHTTPClient = srv.Client
	t.Cleanup(func() {
		whatsLinkBaseURL = prevBase
		whatsLinkHTTPClient = prevClient
	})

	d := &DriveService{configDir: t.TempDir()}
	preview, err := d.PreviewLink("ed2k://|file|demo.mp4|1024|0123456789ABCDEF0123456789ABCDEF|/")
	if err != nil {
		t.Fatalf("PreviewLink ed2k: %v", err)
	}
	if len(preview.Screenshots) != 1 || preview.Screenshots[0].Screenshot != srv.URL+"/image/frame1" {
		t.Fatalf("unexpected fallback screenshots: %+v", preview.Screenshots)
	}
}

func TestPreviewLinkBlocksSchemeDowngradeAndBadImageRedirect(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/link":
			http.Redirect(w, r, "http://"+r.Host+"/api/v1/link", http.StatusFound)
		case "/image/redir":
			http.Redirect(w, r, "/not-an-image", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSrv.Close()

	prevBase := whatsLinkBaseURL
	prevClient := whatsLinkHTTPClient
	whatsLinkBaseURL = tlsSrv.URL
	whatsLinkHTTPClient = tlsSrv.Client
	t.Cleanup(func() {
		whatsLinkBaseURL = prevBase
		whatsLinkHTTPClient = prevClient
	})

	d := &DriveService{configDir: t.TempDir()}
	if _, err := d.PreviewLink("magnet:?xt=urn:btih:4798D10745906F3C71E100FC2C49FFC39FDD655B"); err == nil {
		t.Fatal("expected HTTPS->HTTP redirect to be blocked")
	}
	if _, err := d.PreviewLinkImage(tlsSrv.URL + "/image/redir"); err == nil {
		t.Fatal("expected non-/image/ redirect to be blocked")
	}
}

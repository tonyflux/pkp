package services

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
	if !strings.HasPrefix(dataURL, "data:image/jpeg;base64,") {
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

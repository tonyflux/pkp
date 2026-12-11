package services

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tonyflux/pkp/internal/netproxy"
	"github.com/tonyflux/pkp/internal/torrent"
)

const (
	whatsLinkDefaultBase   = "https://whatslink.link"
	whatsLinkUserAgent     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	whatsLinkTimeout       = 15 * time.Second
	whatsLinkMetaMaxBytes  = 1 << 20
	whatsLinkImageMaxBytes = 2 << 20
	whatsLinkMaxShots      = 6
	whatsLinkMaxURLLen     = 2048
	whatsLinkMetaCacheCap  = 128
	whatsLinkImageCacheCap = 32
	whatsLinkMetaTTL       = 15 * time.Minute
	whatsLinkImageTTL      = 30 * time.Minute
)

var (
	whatsLinkBaseURL    = whatsLinkDefaultBase
	whatsLinkHTTPClient = func() *http.Client { return netproxy.Client() }
	whatsLinkBTMH       = regexp.MustCompile(`^urn:btmh:1220([0-9a-f]{64})$`)
)

// LinkScreenshot is one preview frame returned by WhatsLink.
type LinkScreenshot struct {
	Time       int64  `json:"time"`
	Screenshot string `json:"screenshot"`
}

// LinkPreview summarizes magnet/ed2k metadata and preview frames from WhatsLink.
type LinkPreview struct {
	URL         string           `json:"url"`
	Type        string           `json:"type"`
	FileType    string           `json:"fileType"`
	Name        string           `json:"name"`
	Size        int64            `json:"size"`
	Count       int              `json:"count"`
	Screenshots []LinkScreenshot `json:"screenshots"`
}

type ttlEntry[V any] struct {
	value     V
	expiresAt time.Time
}

type ttlCache[V any] struct {
	mu      sync.Mutex
	entries map[string]ttlEntry[V]
	cap     int
	ttl     time.Duration
}

func (c *ttlCache[V]) get(key string, now time.Time) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		var zero V
		return zero, false
	}
	entry, ok := c.entries[key]
	if !ok {
		var zero V
		return zero, false
	}
	if now.After(entry.expiresAt) {
		delete(c.entries, key)
		var zero V
		return zero, false
	}
	return entry.value, true
}

func (c *ttlCache[V]) put(key string, val V, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]ttlEntry[V])
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.cap {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
			} else if oldestKey == "" || v.expiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.expiresAt
			}
		}
		if len(c.entries) >= c.cap && oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = ttlEntry[V]{value: val, expiresAt: now.Add(c.ttl)}
}

type linkPreviewCache struct {
	metaOnce   sync.Once
	imagesOnce sync.Once
	meta       ttlCache[LinkPreview]
	images     ttlCache[string]
}

func (c *linkPreviewCache) metaCache() *ttlCache[LinkPreview] {
	c.metaOnce.Do(func() {
		c.meta.cap = whatsLinkMetaCacheCap
		c.meta.ttl = whatsLinkMetaTTL
	})
	return &c.meta
}

func (c *linkPreviewCache) imageCache() *ttlCache[string] {
	c.imagesOnce.Do(func() {
		c.images.cap = whatsLinkImageCacheCap
		c.images.ttl = whatsLinkImageTTL
	})
	return &c.images
}

func whatsLinkParsedBase() (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(whatsLinkBaseURL, "/"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("invalid whatslink base URL")
	}
	return u, nil
}

func whatsLinkClient(base *url.URL, imageOnly bool) *http.Client {
	client := whatsLinkHTTPClient()
	cloned := *client
	cloned.Timeout = whatsLinkTimeout
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || req.URL.Scheme != base.Scheme || req.URL.Host != base.Host {
			return errors.New("whatslink redirect blocked")
		}
		if imageOnly && !validWhatsLinkImageURL(req.URL.String(), base) {
			return errors.New("whatslink image redirect blocked")
		}
		return nil
	}
	return &cloned
}

func applyWhatsLinkHeaders(req *http.Request, baseOrigin, accept string, withOrigin bool) {
	req.Header.Set("User-Agent", whatsLinkUserAgent)
	req.Header.Set("Referer", baseOrigin+"/")
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	if withOrigin {
		req.Header.Set("Origin", baseOrigin)
	}
}

func canonicalPreviewLinkKey(raw string) (cacheKey, queryURL string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > whatsLinkMaxURLLen || strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return "", "", errors.New("invalid link URL")
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "magnet:?") {
		if btih := torrent.BTIH(raw); btih != "" {
			return "btih:" + btih, "magnet:?xt=urn:btih:" + btih, nil
		}
		if q, qErr := url.ParseQuery(raw[len("magnet:?"):]); qErr == nil {
			for _, xt := range q["xt"] {
				if m := whatsLinkBTMH.FindStringSubmatch(strings.ToLower(strings.TrimSpace(xt))); m != nil {
					return "btmh:" + m[1], "magnet:?xt=urn:btmh:1220" + m[1], nil
				}
			}
		}
		return "", "", errors.New("magnet link missing info hash")
	}
	if strings.HasPrefix(lower, "ed2k://") {
		return raw, raw, nil
	}
	return "", "", errors.New("only magnet and ed2k links can be previewed")
}

func validWhatsLinkImageURL(raw string, base *url.URL) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if path.Clean(u.Path) != u.Path || strings.Contains(u.Path, "..") || !strings.HasPrefix(u.Path, "/image/") || len(u.Path) <= len("/image/") {
		return false
	}
	return true
}

// PreviewLink queries WhatsLink for metadata and screenshot previews of a magnet or ed2k link.
func (d *DriveService) PreviewLink(rawURL string) (LinkPreview, error) {
	cacheKey, queryURL, err := canonicalPreviewLinkKey(rawURL)
	if err != nil {
		return LinkPreview{}, err
	}
	rawURL = strings.TrimSpace(rawURL)
	now := time.Now()
	if cached, ok := d.linkPreview.metaCache().get(cacheKey, now); ok {
		cached.URL = rawURL
		return cached, nil
	}
	base, err := whatsLinkParsedBase()
	if err != nil {
		return LinkPreview{}, err
	}
	baseOrigin := base.Scheme + "://" + base.Host
	endpoint := baseOrigin + "/api/v1/link?url=" + url.QueryEscape(queryURL)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return LinkPreview{}, err
	}
	applyWhatsLinkHeaders(req, baseOrigin, "application/json, text/plain, */*", true)

	resp, err := whatsLinkClient(base, false).Do(req)
	if err != nil {
		return LinkPreview{}, fmt.Errorf("whatslink request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return LinkPreview{}, fmt.Errorf("whatslink returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, whatsLinkMetaMaxBytes+1))
	if err != nil || len(body) > whatsLinkMetaMaxBytes {
		return LinkPreview{}, errors.New("whatslink response too large or unreadable")
	}

	var payload struct {
		Error       string          `json:"error"`
		Type        string          `json:"type"`
		FileType    string          `json:"file_type"`
		Name        string          `json:"name"`
		Size        int64           `json:"size"`
		Count       int             `json:"count"`
		Screenshots json.RawMessage `json:"screenshots"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return LinkPreview{}, errors.New("invalid whatslink JSON response")
	}
	if strings.TrimSpace(payload.Error) != "" {
		return LinkPreview{}, errors.New("whatslink: " + strings.TrimSpace(payload.Error))
	}

	shots := make([]LinkScreenshot, 0, whatsLinkMaxShots)
	if len(payload.Screenshots) > 0 && string(payload.Screenshots) != "null" {
		var objShots []LinkScreenshot
		if json.Unmarshal(payload.Screenshots, &objShots) == nil {
			for _, s := range objShots {
				if validWhatsLinkImageURL(s.Screenshot, base) {
					shots = append(shots, s)
					if len(shots) >= whatsLinkMaxShots {
						break
					}
				}
			}
		} else {
			var strShots []string
			if json.Unmarshal(payload.Screenshots, &strShots) == nil {
				for _, s := range strShots {
					if validWhatsLinkImageURL(s, base) {
						shots = append(shots, LinkScreenshot{Time: 0, Screenshot: s})
						if len(shots) >= whatsLinkMaxShots {
							break
						}
					}
				}
			}
		}
	}

	preview := LinkPreview{
		URL:         rawURL,
		Type:        payload.Type,
		FileType:    payload.FileType,
		Name:        strings.TrimSpace(payload.Name),
		Size:        max(0, payload.Size),
		Count:       max(0, payload.Count),
		Screenshots: shots,
	}
	d.linkPreview.metaCache().put(cacheKey, preview, time.Now())
	return preview, nil
}

// PreviewLinkImage proxies a validated WhatsLink screenshot URL into a base64 data URL.
func (d *DriveService) PreviewLinkImage(rawURL string) (string, error) {
	base, err := whatsLinkParsedBase()
	if err != nil {
		return "", err
	}
	if !validWhatsLinkImageURL(rawURL, base) {
		return "", errors.New("invalid screenshot URL")
	}
	now := time.Now()
	if cached, ok := d.linkPreview.imageCache().get(rawURL, now); ok {
		return cached, nil
	}

	baseOrigin := base.Scheme + "://" + base.Host
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	applyWhatsLinkHeaders(req, baseOrigin, "image/avif,image/webp,image/apng,image/*,*/*;q=0.8", false)

	resp, err := whatsLinkClient(base, true).Do(req)
	if err != nil {
		return "", fmt.Errorf("whatslink image request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("whatslink image returned HTTP %d", resp.StatusCode)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch mediaType {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "image/avif":
	default:
		return "", errors.New("unsupported screenshot content type")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, whatsLinkImageMaxBytes+1))
	if err != nil || len(data) == 0 || len(data) > whatsLinkImageMaxBytes {
		return "", errors.New("screenshot image too large or unreadable")
	}

	dataURL := "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
	d.linkPreview.imageCache().put(rawURL, dataURL, time.Now())
	return dataURL, nil
}

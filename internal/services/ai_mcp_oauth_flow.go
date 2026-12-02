package services

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/netproxy"
	"golang.org/x/oauth2"
)

const mcpOAuthCallbackPath = "/oauth/callback"
const mcpOAuthResponseLimit = 256 << 10

var errMCPOAuthURL = errors.New("MCP OAuth requires a public HTTPS URL or the configured literal loopback origin")
var mcpOAuthDNSLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
var mcpOAuthIPv6Global = netip.MustParsePrefix("2000::/3")
var mcpOAuthIPv6Doc = netip.MustParsePrefix("3fff::/20")

// Keep browser and Go URL interpretations identical. In particular, browsers accept
// non-canonical numeric IPv4 forms (including octal/hex) that netip rejects.
func mcpOAuthURL(raw string, resource *url.URL) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || strings.ContainsAny(raw, "\\#?") || u.User != nil || u.Hostname() == "" || u.Opaque != "" {
		return nil, errMCPOAuthURL
	}
	if u.String() != raw {
		return nil, errMCPOAuthURL
	}
	host := u.Hostname()
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || port[0] == '0' {
			return nil, errMCPOAuthURL
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return nil, errMCPOAuthURL
	}
	if strings.HasPrefix(u.Host, "[") != strings.Contains(host, ":") {
		return nil, errMCPOAuthURL
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || ip.Is4In6() {
			return nil, errMCPOAuthURL
		}
		if ip.IsLoopback() && resource != nil && resource.Scheme == u.Scheme && resource.Host == u.Host && (u.Scheme == "https" || u.Scheme == "http") {
			return u, nil
		}
		if !mcpOAuthPublicIP(ip) {
			return nil, errMCPOAuthURL
		}
	} else {
		labels := strings.Split(host, ".")
		tld := strings.ToLower(labels[len(labels)-1])
		if len(host) > 253 || len(labels) < 2 || tld == "" || tld[0] >= '0' && tld[0] <= '9' {
			return nil, errMCPOAuthURL
		}
		switch tld {
		case "localhost", "local", "localdomain", "internal", "intranet", "lan", "home", "corp", "arpa", "onion":
			return nil, errMCPOAuthURL
		}
		for _, label := range labels {
			if !mcpOAuthDNSLabel.MatchString(label) {
				return nil, errMCPOAuthURL
			}
		}
	}
	if u.Scheme != "https" {
		return nil, errMCPOAuthURL
	}
	return u, nil
}

func mcpOAuthPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	// Limit IPv6 to currently allocated global unicast; exclude e.g. mapped/translation prefixes.
	if ip.Is6() && (!mcpOAuthIPv6Global.Contains(ip) || mcpOAuthIPv6Doc.Contains(ip)) {
		return false
	}
	return catalogPublicIP(ip)
}

func mcpOAuthAddresses(ctx context.Context, host string, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !mcpOAuthPublicIP(ip) {
			return nil, errMCPOAuthURL
		}
		return []netip.Addr{ip}, nil
	}
	// A fully qualified query must not be expanded against an internal DNS search domain.
	ips, err := lookup(ctx, "ip", host+".")
	if err != nil || len(ips) == 0 {
		return nil, errMCPOAuthURL
	}
	for _, ip := range ips {
		if !mcpOAuthPublicIP(ip) {
			return nil, errMCPOAuthURL
		}
	}
	return ips, nil
}

// Only an origin derived from mcpOAuthURL may be included in a user-facing approval request.
type mcpOAuthProxyApproval string

func (e mcpOAuthProxyApproval) Error() string {
	return "MCP OAuth proxy approval required: " + string(e)
}

type mcpOAuthBrowserApproval string

func (e mcpOAuthBrowserApproval) Error() string {
	return "MCP OAuth browser approval required: " + string(e)
}

type mcpOAuthCombinedApproval struct {
	ProxyOrigins  []string `json:"proxyOrigins,omitempty"`
	BrowserOrigin string   `json:"browserOrigin,omitempty"`
}

func (e mcpOAuthCombinedApproval) Error() string {
	raw, _ := json.Marshal(e)
	return "MCP OAuth approval required: " + string(raw)
}

func mcpOAuthOrigin(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	}
	if port := u.Port(); port != "" && port != "443" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return u.Scheme + "://" + host
}

type mcpOAuthRoutes struct {
	resource *url.URL
	allowed  map[string]bool
	proxyFor func(*url.URL) (*url.URL, error)
	direct   *http.Transport
	// SDK metadata helpers stringify transport errors. Retain only the sanitized origin on this attempt.
	approval atomic.Pointer[mcpOAuthProxyApproval]
	exact    bool
}

type mcpOAuthProxyKey struct{}

// A separate transport ensures a proxy-selected request cannot fall back to direct DNS/dial.
var mcpOAuthProxied = &http.Transport{
	Proxy: func(r *http.Request) (*url.URL, error) {
		if p, ok := r.Context().Value(mcpOAuthProxyKey{}).(*url.URL); ok && p != nil {
			return p, nil
		}
		return nil, errors.New("MCP OAuth proxy selection was lost")
	},
	DialContext:            (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
	DisableKeepAlives:      true,
	TLSHandshakeTimeout:    10 * time.Second,
	MaxResponseHeaderBytes: 32 << 10,
}

func newMCPOAuthRoutes(endpoint string, proxyOrigins []string) *mcpOAuthRoutes {
	resource, _ := url.Parse(endpoint)
	routes := &mcpOAuthRoutes{resource: resource, allowed: make(map[string]bool), proxyFor: netproxy.For}
	if u, err := mcpOAuthURL(endpoint, nil); err == nil {
		routes.allowed[mcpOAuthOrigin(u)] = true
	}
	for _, raw := range proxyOrigins {
		// A refresh passes the previously authorized token URL, while the UI passes origins.
		if u, err := mcpOAuthURL(raw, nil); err == nil {
			routes.allowed[mcpOAuthOrigin(u)] = true
		}
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	routes.direct = &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, errMCPOAuthURL
			}
			// route already checked the full loopback origin; lower layers receive a literal address.
			if ip, err := netip.ParseAddr(host); err == nil && ip.IsLoopback() && resource != nil && host == resource.Hostname() {
				return dialer.DialContext(ctx, network, address)
			}
			ips, err := mcpOAuthAddresses(ctx, host, net.DefaultResolver.LookupNetIP)
			if err != nil {
				return nil, err
			}
			return catalogDialAddresses(ctx, network, port, ips, dialer.DialContext)
		},
		DisableKeepAlives:      true,
		TLSHandshakeTimeout:    10 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
	}
	return routes
}

func (t *mcpOAuthRoutes) checkRoute(raw string) (*url.URL, *url.URL, error) {
	u, err := mcpOAuthURL(raw, t.resource)
	if err != nil || t.resource == nil || t.exact && raw != t.resource.String() {
		return nil, nil, errMCPOAuthURL
	}
	p, err := t.proxyFor(u)
	if err != nil {
		return nil, nil, errors.New("cannot determine the configured MCP OAuth proxy")
	}
	if p != nil {
		if u.Scheme != "https" || p.Hostname() == "" || (p.Scheme != "http" && p.Scheme != "https" && p.Scheme != "socks5" && p.Scheme != "socks5h") {
			return nil, nil, errors.New("unsupported MCP OAuth proxy route")
		}
		origin := mcpOAuthOrigin(u)
		if !t.allowed[origin] {
			return nil, nil, mcpOAuthProxyApproval(origin)
		}
	}
	return u, p, nil
}

func (t *mcpOAuthRoutes) route(raw string) (*url.URL, *url.URL, error) {
	u, p, err := t.checkRoute(raw)
	if approval, ok := err.(mcpOAuthProxyApproval); ok {
		t.approval.Store(&approval)
	}
	return u, p, err
}

func (t *mcpOAuthRoutes) RoundTrip(r *http.Request) (*http.Response, error) {
	_, p, err := t.route(r.URL.String())
	if err != nil {
		return nil, err
	}
	if p != nil {
		return mcpOAuthProxied.RoundTrip(r.WithContext(context.WithValue(r.Context(), mcpOAuthProxyKey{}, p)))
	}
	return t.direct.RoundTrip(r)
}

func mcpOAuthTransport(endpoint string) http.RoundTripper {
	routes := newMCPOAuthRoutes(endpoint, nil)
	routes.exact = true
	return routes
}

type mcpOAuthBoundedTransport struct{ http.RoundTripper }

func (t mcpOAuthBoundedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err == nil {
		if resp.ContentLength > mcpOAuthResponseLimit {
			resp.Body.Close()
			return nil, errors.New("MCP OAuth response is too large")
		}
		resp.Body = http.MaxBytesReader(nil, resp.Body, mcpOAuthResponseLimit)
	}
	return resp, err
}

func mcpOAuthHTTPClient(endpoint string, proxyOrigins ...string) *http.Client {
	return newMCPOAuthRoutes(endpoint, proxyOrigins).httpClient()
}

func (t *mcpOAuthRoutes) httpClient() *http.Client {
	return &http.Client{
		Transport: mcpOAuthBoundedTransport{t},
		Timeout:   20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("MCP OAuth redirects are not allowed")
		},
	}
}

func mcpOAuthDiscover(ctx context.Context, client *http.Client, resource *url.URL) (*oauthex.ProtectedResourceMetadata, []string, error) {
	// An initialize probe only: no credentials, no SDK session or tool invocation.
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"pkp","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, resource.String(), strings.NewReader(initialize))
	if err != nil {
		return nil, nil, errMCPOAuthURL
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, errors.New("cannot reach MCP OAuth server; check HTTPS, network and proxy settings")
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return nil, nil, errors.New("MCP server did not request OAuth authorization")
	}
	challenges, err := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if err != nil {
		return nil, nil, errors.New("invalid MCP authentication challenge")
	}
	var advertised string
	var scopes []string
	if len(challenges) > 0 {
		i := slices.IndexFunc(challenges, func(c oauthex.Challenge) bool { return c.Scheme == "bearer" })
		if i < 0 {
			return nil, nil, errors.New("MCP server does not advertise Bearer authentication")
		}
		advertised = challenges[i].Params["resource_metadata"]
		scopes = strings.Fields(challenges[i].Params["scope"])
	}
	const path = "/.well-known/oauth-protected-resource"
	origin := resource.Scheme + "://" + resource.Host
	candidates := []string{advertised, origin + path + resource.EscapedPath(), origin + path}
	for _, raw := range slices.Compact(candidates) {
		if raw == "" {
			continue
		}
		u, err := mcpOAuthURL(raw, resource)
		if err != nil {
			return nil, nil, err
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			break
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			resp.Body.Close()
			continue
		}
		// Only a missing document permits fallback; mismatched audiences must fail closed.
		var prm oauthex.ProtectedResourceMetadata
		media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		valid := resp.StatusCode == http.StatusOK && media == "application/json" && json.NewDecoder(resp.Body).Decode(&prm) == nil
		resp.Body.Close()
		if !valid || prm.Resource != resource.String() || len(prm.AuthorizationServers) == 0 ||
			prm.DPOPBoundAccessTokensRequired || prm.TLSClientCertificateBoundAccessTokens ||
			len(prm.BearerMethodsSupported) > 0 && !slices.Contains(prm.BearerMethodsSupported, "header") {
			break
		}
		if len(scopes) == 0 {
			scopes = prm.ScopesSupported
		}
		return &prm, scopes, nil
	}
	return nil, nil, errors.New("invalid or unavailable MCP OAuth protected resource metadata; check the exact server URL")
}

func authorizeMCPOAuth(ctx context.Context, endpoint, clientID string, openURL func(string) error, browserOrigin string, proxyOrigins ...string) (_ *mcpOAuthGrant, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	routes := newMCPOAuthRoutes(endpoint, proxyOrigins)
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = ctx.Err()
		} else if approval := routes.approval.Load(); err != nil && approval != nil {
			err = *approval
		}
	}()
	if openURL == nil {
		return nil, errors.New("MCP OAuth requires a desktop browser")
	}
	resource, _ := url.Parse(endpoint)
	resource, err = mcpOAuthURL(endpoint, resource)
	if err != nil {
		return nil, err
	}
	client := routes.httpClient()
	prm, scopes, err := mcpOAuthDiscover(ctx, client, resource)
	if err != nil {
		return nil, err
	}
	issuer := prm.AuthorizationServers[0]
	if _, _, err := routes.route(issuer); err != nil {
		return nil, err
	}
	meta, err := auth.GetAuthServerMetadata(ctx, issuer, client)
	if err != nil || meta == nil || meta.Issuer != issuer || !slices.Contains(meta.CodeChallengeMethodsSupported, "S256") ||
		!slices.Contains(meta.ResponseTypesSupported, "code") ||
		len(meta.GrantTypesSupported) > 0 && !slices.Contains(meta.GrantTypesSupported, "authorization_code") ||
		len(meta.TokenEndpointAuthMethodsSupported) > 0 && !slices.Contains(meta.TokenEndpointAuthMethodsSupported, "none") {
		return nil, errors.New("MCP authorization server must advertise matching issuer metadata and support public authorization code with PKCE S256")
	}
	authURL, err := mcpOAuthURL(meta.AuthorizationEndpoint, resource)
	if err != nil {
		return nil, err
	}
	var missingProxy []string
	var missingBrowser string
	if ip, _ := netip.ParseAddr(authURL.Hostname()); !ip.IsLoopback() {
		// The browser uses its own route, regardless of PKP's proxy selection.
		if _, err := mcpOAuthAddresses(ctx, authURL.Hostname(), net.DefaultResolver.LookupNetIP); err != nil && browserOrigin != mcpOAuthOrigin(authURL) {
			missingBrowser = mcpOAuthOrigin(authURL)
		}
	}
	if _, _, err := routes.checkRoute(meta.TokenEndpoint); err != nil {
		approval, ok := err.(mcpOAuthProxyApproval)
		if !ok {
			return nil, err
		}
		missingProxy = append(missingProxy, string(approval))
	}
	if clientID == "" {
		if meta.RegistrationEndpoint == "" {
			return nil, errors.New("MCP authorization server requires a pre-registered public client ID")
		}
		if _, _, err := routes.checkRoute(meta.RegistrationEndpoint); err != nil {
			approval, ok := err.(mcpOAuthProxyApproval)
			if !ok {
				return nil, err
			}
			if !slices.Contains(missingProxy, string(approval)) {
				missingProxy = append(missingProxy, string(approval))
			}
		}
	}
	if len(missingProxy) > 0 || missingBrowser != "" {
		if len(missingProxy) == 0 {
			return nil, mcpOAuthBrowserApproval(missingBrowser)
		}
		if missingBrowser == "" && len(missingProxy) == 1 {
			return nil, mcpOAuthProxyApproval(missingProxy[0])
		}
		return nil, mcpOAuthCombinedApproval{ProxyOrigins: missingProxy, BrowserOrigin: missingBrowser}
	}
	if slices.Contains(meta.ScopesSupported, "offline_access") && !slices.Contains(scopes, "offline_access") {
		scopes = append(scopes, "offline_access")
	}
	// Scope tokens are RFC 6749 printable ASCII excluding quote, backslash, and space.
	scope := strings.Join(scopes, " ")
	if len(scopes) > 128 || len(scope) > 4096 || slices.ContainsFunc(scopes, func(s string) bool {
		return s == "" || strings.IndexFunc(s, func(r rune) bool { return r < 0x21 || r > 0x7e || r == '"' || r == '\\' }) >= 0
	}) {
		return nil, errors.New("invalid MCP OAuth scope metadata")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("cannot open local MCP authorization callback")
	}
	defer ln.Close()
	redirect := "http://" + ln.Addr().String() + mcpOAuthCallbackPath
	if clientID == "" {
		grants := []string{"authorization_code"}
		if len(meta.GrantTypesSupported) == 0 || slices.Contains(meta.GrantTypesSupported, "refresh_token") {
			grants = append(grants, "refresh_token")
		}
		reg, err := oauthex.RegisterClient(ctx, meta.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
			ClientName: "PKP", ApplicationType: "native", TokenEndpointAuthMethod: "none", RedirectURIs: []string{redirect},
			GrantTypes: grants, ResponseTypes: []string{"code"}, Scope: scope,
		}, client)
		if err != nil || reg.ClientSecret != "" || reg.TokenEndpointAuthMethod != "" && reg.TokenEndpointAuthMethod != "none" ||
			len(reg.RedirectURIs) > 0 && !slices.Contains(reg.RedirectURIs, redirect) {
			return nil, errors.New("MCP public client registration failed; try a pre-registered public client ID")
		}
		clientID = reg.ClientID
	}
	if len(clientID) == 0 || len(clientID) > 2048 || strings.IndexFunc(clientID, func(r rune) bool { return r < 0x20 || r > 0x7e }) >= 0 {
		return nil, errors.New("invalid MCP OAuth public client ID")
	}
	cfg := oauth2.Config{ClientID: clientID, Endpoint: oauth2.Endpoint{AuthURL: authURL.String(), TokenURL: meta.TokenEndpoint, AuthStyle: oauth2.AuthStyleInParams}, RedirectURL: redirect, Scopes: scopes}
	state, verifier := rand.Text(), oauth2.GenerateVerifier()
	code, err := mcpOAuthBrowserCode(ctx, ln, state, meta, cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("resource", prm.Resource)), openURL)
	if err != nil {
		return nil, err
	}
	tok, err := cfg.Exchange(context.WithValue(ctx, oauth2.HTTPClient, client), code, oauth2.VerifierOption(verifier), oauth2.SetAuthURLParam("resource", prm.Resource))
	if err != nil || !tok.Valid() || tok.Type() != "Bearer" {
		return nil, errors.New("MCP OAuth code exchange failed; check the public client configuration and authorize again")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &mcpOAuthGrant{Resource: prm.Resource, Config: cfg, Token: *tok}, nil
}

func renderMCPOAuthCallbackHTML(kind string) string {
	title := html.EscapeString(i18n.T("PKP 授权结果"))
	footer := html.EscapeString(i18n.T("可安全关闭此标签页"))
	lang := html.EscapeString(string(i18n.Current()))

	heading := i18n.T("已完成浏览器授权")
	body := i18n.T("请返回 PKP 完成连接并查看结果，现在可以关闭此标签页。")
	tone := "ok"
	iconSVG := `<svg viewBox="0 0 24 24" fill="none" aria-hidden="true"><path d="M5.5 12.5l4.2 4.2L18.5 7.8" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>`

	switch kind {
	case "denied":
		heading = i18n.T("授权未完成")
		body = i18n.T("授权被拒绝或回调参数无效。请返回 PKP 查看详情或重试，现在可以关闭此标签页。")
		tone = "err"
		iconSVG = `<svg viewBox="0 0 24 24" fill="none" aria-hidden="true"><path d="M8 8l8 8M16 8l-8 8" stroke="currentColor" stroke-width="2.1" stroke-linecap="round"/></svg>`
	case "invalid":
		heading = i18n.T("授权回调无效")
		body = i18n.T("此授权链接已失效或参数无效。请返回 PKP 重新发起授权，现在可以关闭此标签页。")
		tone = "err"
		iconSVG = `<svg viewBox="0 0 24 24" fill="none" aria-hidden="true"><path d="M12 7.5v5.5M12 16.5h.01" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"/></svg>`
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="%s">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>%s</title>
<style>
:root{
  --bg:#e1e7ec;
  --mist-a:rgba(168,189,207,.72);
  --mist-b:rgba(194,185,204,.58);
  --mist-c:rgba(175,200,197,.55);
  --card:rgba(255,255,255,.86);
  --card-solid:#ffffff;
  --border:rgba(22,39,57,.1);
  --rim:rgba(255,255,255,.75);
  --shadow:0 16px 48px rgba(16,24,40,.16);
  --fg:#162739;
  --fg-dim:#52647a;
  --accent:#275fad;
  --accent-soft:rgba(39,95,173,.12);
  --status:#286d55;
  --status-bg:rgba(40,109,85,.12);
  --status-ring:rgba(40,109,85,.22);
  --line:rgba(22,39,57,.09);
}
[data-tone="err"]{
  --status:#b33d53;
  --status-bg:rgba(179,61,83,.12);
  --status-ring:rgba(179,61,83,.22);
}
@media (prefers-color-scheme:dark){
  :root{
    --bg:#171d28;
    --mist-a:rgba(82,105,135,.88);
    --mist-b:rgba(91,82,109,.7);
    --mist-c:rgba(61,98,106,.65);
    --card:rgba(36,39,46,.84);
    --card-solid:#24272e;
    --border:rgba(205,214,226,.12);
    --rim:rgba(230,235,245,.1);
    --shadow:0 18px 54px rgba(0,0,0,.45);
    --fg:#edf0f4;
    --fg-dim:#b5bdc8;
    --accent:#83c7ff;
    --accent-soft:rgba(131,199,255,.16);
    --status:#95ddc0;
    --status-bg:rgba(149,221,192,.14);
    --status-ring:rgba(149,221,192,.24);
    --line:rgba(205,214,226,.1);
  }
  [data-tone="err"]{
    --status:#ff9bac;
    --status-bg:rgba(255,155,172,.14);
    --status-ring:rgba(255,155,172,.24);
  }
}
*{box-sizing:border-box}
html,body{height:100%%;margin:0}
body{
  display:grid;
  place-items:center;
  padding:24px;
  font-family:-apple-system,BlinkMacSystemFont,"SF Pro Text","Segoe UI Variable","Segoe UI","PingFang SC","Microsoft YaHei UI",sans-serif;
  color:var(--fg);
  background-color:var(--bg);
  background-image:
    radial-gradient(920px 660px at 22%% 27%%,var(--mist-a),transparent 70%%),
    radial-gradient(720px 750px at 78%% 17%%,var(--mist-b),transparent 70%%),
    radial-gradient(860px 560px at 64%% 95%%,var(--mist-c),transparent 70%%);
  -webkit-font-smoothing:antialiased;
}
.card{
  width:100%%;
  max-width:420px;
  padding:28px;
  border-radius:20px;
  background:var(--card);
  border:1px solid var(--border);
  box-shadow:inset 0 1px 0 var(--rim),var(--shadow);
  -webkit-backdrop-filter:blur(24px);
  backdrop-filter:blur(24px);
}
@media (prefers-reduced-transparency:reduce){
  .card{
    background:var(--card-solid);
    -webkit-backdrop-filter:none;
    backdrop-filter:none;
  }
}
.brand{
  display:flex;
  align-items:center;
  justify-content:space-between;
  gap:12px;
  margin-bottom:24px;
}
.brand-name{
  display:inline-flex;
  align-items:center;
  gap:8px;
  font-size:14px;
  font-weight:700;
  letter-spacing:.02em;
}
.brand-dot{
  width:10px;
  height:10px;
  border-radius:999px;
  background:var(--accent);
  box-shadow:0 0 0 3px var(--accent-soft);
}
.badge{
  padding:3px 9px;
  border-radius:999px;
  font-size:11px;
  font-weight:600;
  letter-spacing:.03em;
  color:var(--accent);
  background:var(--accent-soft);
}
.status-icon{
  width:52px;
  height:52px;
  display:grid;
  place-items:center;
  margin-bottom:18px;
  border-radius:999px;
  color:var(--status);
  background:var(--status-bg);
  box-shadow:0 0 0 1px var(--status-ring);
}
.status-icon svg{width:26px;height:26px}
h1{
  margin:0 0 10px;
  font-size:20px;
  line-height:1.3;
  font-weight:650;
  letter-spacing:-.01em;
}
p{
  margin:0;
  font-size:14px;
  line-height:1.6;
  color:var(--fg-dim);
}
.footer{
  margin-top:22px;
  padding-top:16px;
  border-top:1px solid var(--line);
  font-size:12px;
  color:var(--fg-dim);
}
@media (prefers-reduced-motion:no-preference){
  .card{animation:enter .28s cubic-bezier(.32,.72,.24,1) both}
  @keyframes enter{from{opacity:0;transform:translateY(6px)}to{opacity:1;transform:none}}
}
</style>
</head>
<body>
<main class="card" data-tone="%s">
  <div class="brand">
    <span class="brand-name"><span class="brand-dot" aria-hidden="true"></span>PKP</span>
    <span class="badge">MCP OAuth</span>
  </div>
  <div class="status-icon">%s</div>
  <h1>%s</h1>
  <p>%s</p>
  <div class="footer">%s</div>
</main>
</body>
</html>`, lang, title, tone, iconSVG, html.EscapeString(heading), html.EscapeString(body), footer)
}

func mcpOAuthBrowserCode(ctx context.Context, ln net.Listener, state string, meta *oauthex.AuthServerMeta, browserURL string, openURL func(string) error) (string, error) {
	result := make(chan string, 1)
	host := ln.Addr().String()
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
		if r.Host != host || r.URL.EscapedPath() != mcpOAuthCallbackPath || r.Method != http.MethodGet || r.URL.IsAbs() {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, renderMCPOAuthCallbackHTML("invalid"))
			return
		}
		code := q.Get("code")
		if q.Has("error") || len(q["code"]) != 1 || len(q["iss"]) > 1 || (q.Has("iss") || meta.AuthorizationResponseIssParameterSupported) && q.Get("iss") != meta.Issuer {
			code = ""
		}
		kind := "ok"
		if code == "" {
			kind = "denied"
		}
		io.WriteString(w, renderMCPOAuthCallbackHTML(kind))
		http.NewResponseController(w).Flush()
		select {
		case result <- code:
		default:
		}
	})
	srv.SetKeepAlivesEnabled(false)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		srv.Serve(ln)
	}()
	defer func() {
		srv.Close()
		<-stopped
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := openURL(browserURL); err != nil {
		return "", errors.New("could not open the system browser for MCP authorization")
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-stopped:
		return "", errors.New("local MCP authorization callback closed unexpectedly")
	case code := <-result:
		if code == "" {
			return "", errors.New("MCP authorization was denied or the callback was invalid")
		}
		return code, nil
	}
}

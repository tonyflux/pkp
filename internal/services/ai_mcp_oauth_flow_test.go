package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/tonyflux/pkp/internal/netproxy"
	"golang.org/x/oauth2"
)

// The configured loopback origin stands in for both the resource and its issuer;
// the browser is injected and only ever requests the application's actual callback.
func TestMCPOAuthBrowserAuthorization(t *testing.T) {
	for _, dcr := range []bool{true, false} {
		t.Run(fmt.Sprintf("DCR=%v", dcr), func(t *testing.T) {
			var registration, exchanges atomic.Int32
			challenge := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				origin := "http://" + r.Host
				resource, issuer := origin+"/mcp", origin+"/as"
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("unexpected credentials in request headers")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/mcp":
					var msg struct{ Method string }
					if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Method != "initialize" || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
						t.Error("expected an MCP initialize probe")
					}
					if dcr {
						w.Header().Set("WWW-Authenticate", `Basic realm="MCP", Bearer resource_metadata="`+origin+`/prm", scope="files:read"`)
					}
					w.WriteHeader(401)
				case "/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-authorization-server/as":
					w.WriteHeader(404)
				case "/prm", "/.well-known/oauth-protected-resource":
					json.NewEncoder(w).Encode(oauthex.ProtectedResourceMetadata{Resource: resource, AuthorizationServers: []string{issuer}, ScopesSupported: []string{"files:read", "files:manage"}})
				case "/.well-known/openid-configuration/as":
					json.NewEncoder(w).Encode(oauthex.AuthServerMeta{
						Issuer: issuer, AuthorizationEndpoint: origin + "/drive/auth-center", TokenEndpoint: origin + "/token", RegistrationEndpoint: origin + "/register",
						CodeChallengeMethodsSupported: []string{"S256"}, ResponseTypesSupported: []string{"code"}, GrantTypesSupported: []string{"authorization_code", "refresh_token"},
						TokenEndpointAuthMethodsSupported: []string{"none"}, ScopesSupported: []string{"account", "offline_access"}, AuthorizationResponseIssParameterSupported: true,
					})
				case "/register":
					registration.Add(1)
					var reg oauthex.ClientRegistrationMetadata
					if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&reg) != nil || reg.ApplicationType != "native" || reg.TokenEndpointAuthMethod != "none" || strings.Join(reg.GrantTypes, " ") != "authorization_code refresh_token" || len(reg.RedirectURIs) != 1 || !strings.HasSuffix(reg.RedirectURIs[0], mcpOAuthCallbackPath) || reg.Scope != "files:read offline_access" {
						t.Error("registration did not request the expected native public client")
					}
					w.WriteHeader(201)
					io.WriteString(w, `{"client_id":"desktop"}`)
				case "/token":
					exchanges.Add(1)
					if r.Method != http.MethodPost || r.PostFormValue("grant_type") != "authorization_code" || r.PostFormValue("resource") != resource || r.PostFormValue("client_id") != "desktop" || r.PostForm.Has("client_secret") || r.PostFormValue("code") != "test-code" || oauth2.S256ChallengeFromVerifier(r.PostFormValue("code_verifier")) != <-challenge {
						t.Error("incorrect public-client code exchange")
					}
					io.WriteString(w, `{"access_token":"test-access","refresh_token":"test-refresh","token_type":"Bearer","expires_in":7200}`)
				default:
					t.Errorf("unexpected OAuth request path: %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			id, wantScopes := "desktop", "files:read files:manage offline_access"
			if dcr {
				id, wantScopes = "", "files:read offline_access"
			}
			var redirect string
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			grant, err := authorizeMCPOAuth(ctx, srv.URL+"/mcp", id, func(raw string) error {
				u, err := url.Parse(raw)
				if err != nil {
					return err
				}
				q := u.Query()
				if u.Scheme+"://"+u.Host+u.Path != srv.URL+"/drive/auth-center" || q.Get("response_type") != "code" || q.Get("client_id") != "desktop" || q.Get("scope") != wantScopes || q.Get("resource") != srv.URL+"/mcp" || q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || q.Has("code_verifier") {
					t.Error("incorrect browser authorization request")
				}
				challenge <- q.Get("code_challenge")
				redirect = q.Get("redirect_uri")
				cb, err := url.Parse(redirect)
				if err != nil || cb.Scheme != "http" || cb.Hostname() != "127.0.0.1" || cb.Port() == "" || cb.Path != mcpOAuthCallbackPath {
					return errors.New("bad callback URI")
				}
				cb.RawQuery = url.Values{"code": {"test-code"}, "state": {q.Get("state")}, "iss": {srv.URL + "/as"}}.Encode()
				for _, attempt := range []struct{ method, path, host, query string }{
					{"POST", cb.Path, cb.Host, cb.RawQuery}, {"GET", "/other", cb.Host, cb.RawQuery}, {"GET", cb.Path, "other.test", cb.RawQuery}, {"GET", cb.Path, cb.Host, "state=wrong&code=test-code"}, {"GET", cb.Path, cb.Host, cb.RawQuery + "&state=ambiguous"},
					{"GET", cb.Path, cb.Host, cb.RawQuery},
				} {
					req, err := http.NewRequestWithContext(ctx, attempt.method, "http://"+cb.Host+attempt.path+"?"+attempt.query, nil)
					if err != nil {
						return err
					}
					req.Host = attempt.host
					res, err := http.DefaultClient.Do(req)
					if err != nil {
						return err
					}
					res.Body.Close()
					valid := req.Method == "GET" && req.URL.Path == cb.Path && req.Host == cb.Host && req.URL.RawQuery == cb.RawQuery
					if (res.StatusCode == 200) != valid {
						t.Errorf("unexpected callback HTTP status %d", res.StatusCode)
					}
				}
				return nil
			}, "")
			if err != nil {
				t.Fatal(err)
			}
			if grant.Resource != srv.URL+"/mcp" || grant.Config.ClientID != "desktop" || grant.Token.RefreshToken != "test-refresh" || grant.Token.AccessToken != "test-access" || exchanges.Load() != 1 || (registration.Load() == 1) != dcr {
				t.Error("unexpected OAuth grant or exchange count")
			}
			assertMCPOAuthCallbackClosed(t, redirect)
		})
	}
}

func assertMCPOAuthCallbackClosed(t *testing.T, redirect string) {
	t.Helper()
	res, err := (&http.Client{Timeout: time.Second}).Get(redirect)
	if err == nil {
		res.Body.Close()
		t.Error("callback listener still accepting connections")
	}
}

func TestMCPOAuthBrowserRejectsUntrustedEndpoints(t *testing.T) {
	public, _ := url.Parse("https://pikpak.ai/mcp")
	local, _ := url.Parse("http://127.0.0.1:42110/mcp")
	for _, raw := range []string{
		"javascript:alert(1)", "file:///etc/passwd", "http://auth.example.com", "https://user:pass@auth.example.com", "https://auth.example.com/path?redirect_uri=invalid", "https://auth.example.com/#hidden", "https://ok.example\\@127.0.0.1", "https://[fe80::1%25en0]", "https://[::1]", "https://[::ffff:127.0.0.1]", "https://[::127.0.0.1]", "https://10.0.0.1", "https://169.254.169.254", "https://100.64.0.1", "http://127.0.0.1:42110", "https://localhost", "https://127.00.0.01", "https://2130706433", "https://127.0.0.0x1",
	} {
		if _, err := mcpOAuthURL(raw, public); err == nil {
			t.Errorf("accepted unsafe endpoint %q", raw)
		}
	}
	for _, raw := range []string{"http://127.0.0.1:42111/token", "https://127.0.0.1:42110/token", "http://127.0.0.2:42110/token"} {
		if _, err := mcpOAuthURL(raw, local); err == nil {
			t.Error("accepted a different loopback origin")
		}
	}
	for _, raw := range []string{"https://user.mypikpak.com/.well-known/openid-configuration", "https://mypikpak.com/drive/auth-center"} {
		if _, err := mcpOAuthURL(raw, public); err != nil {
			t.Error("rejected a separate public issuer/browser origin")
		}
	}
}

func TestMCPOAuthBrowserRejectsInvalidMetadata(t *testing.T) {
	for _, failure := range []string{"audience", "issuer", "pkce", "registration", "redirect", "body-size", "browser-url"} {
		t.Run(failure, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				origin := "http://" + r.Host
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/mcp":
					w.Header().Set("WWW-Authenticate", "Bearer")
					w.WriteHeader(401)
				case "/.well-known/oauth-protected-resource/mcp":
					switch failure {
					case "redirect":
						http.Redirect(w, r, origin+"/not-followed", 307)
					case "body-size":
						w.Header().Set("Content-Length", fmt.Sprint(mcpOAuthResponseLimit+1))
						io.WriteString(w, strings.Repeat(" ", mcpOAuthResponseLimit+1))
					default:
						resource := origin + "/mcp"
						if failure == "audience" {
							resource = origin
						}
						json.NewEncoder(w).Encode(oauthex.ProtectedResourceMetadata{Resource: resource, AuthorizationServers: []string{origin}})
					}
				case "/.well-known/oauth-authorization-server":
					meta := oauthex.AuthServerMeta{Issuer: origin, CodeChallengeMethodsSupported: []string{"S256"}, ResponseTypesSupported: []string{"code"}, AuthorizationEndpoint: origin + "/authorize", TokenEndpoint: origin + "/token", RegistrationEndpoint: origin + "/register"}
					switch failure {
					case "issuer":
						meta.Issuer += "/wrong"
					case "pkce":
						meta.CodeChallengeMethodsSupported = []string{"plain"}
					case "browser-url":
						meta.AuthorizationEndpoint = "http://127.0.0.1:1/trap"
					}
					json.NewEncoder(w).Encode(meta)
				case "/register":
					w.WriteHeader(400)
					io.WriteString(w, `{"error":"super-secret-do-not-echo"}`)
				default:
					t.Errorf("unexpected follow-up request to %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			_, err := authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "", func(string) error { t.Error("opened browser"); return nil }, "")
			if err == nil || strings.Contains(err.Error(), "super-secret") || strings.Contains(err.Error(), srv.URL) {
				t.Fatal("missing or unsafe OAuth error")
			}
		})
	}
}

func TestMCPOAuthCallbackFailureCleanup(t *testing.T) {
	for _, failure := range []string{"denial", "wrong-issuer", "missing-issuer", "cancel", "timeout", "open"} {
		t.Run(failure, func(t *testing.T) {
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			redirect := "http://" + ln.Addr().String() + mcpOAuthCallbackPath
			timeout := time.Second
			if failure == "timeout" {
				timeout = 100 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			meta := &oauthex.AuthServerMeta{Issuer: "https://issuer.example.com", AuthorizationResponseIssParameterSupported: true}
			code, err := mcpOAuthBrowserCode(ctx, ln, "test-state", meta, "https://issuer.example.com/authorize", func(string) error {
				q := url.Values{"state": {"test-state"}, "code": {"test-code"}, "iss": {meta.Issuer}}
				switch failure {
				case "cancel":
					cancel()
					return nil
				case "timeout":
					return nil
				case "open":
					return errors.New("secret-browser-error")
				case "denial":
					q.Set("error", "secret-provider-error")
				case "wrong-issuer":
					q.Set("iss", "https://other.example.com")
				case "missing-issuer":
					q.Del("iss")
				}
				res, err := http.Get(redirect + "?" + q.Encode())
				if err == nil {
					res.Body.Close()
				}
				return err
			})
			if code != "" || err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "test-code") {
				t.Error("invalid callback accepted or sensitive data leaked")
			}
			if failure == "cancel" && !errors.Is(err, context.Canceled) || failure == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Error("expected context cancellation or timeout")
			}
			assertMCPOAuthCallbackClosed(t, redirect)
		})
	}
}

func TestMCPOAuthHTTPClientConfinement(t *testing.T) {
	var reached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL+"/token", http.StatusTemporaryRedirect)
			return
		}
		// Flush before the body to force chunked encoding without a known Content-Length.
		http.NewResponseController(w).Flush()
		io.WriteString(w, strings.Repeat("x", mcpOAuthResponseLimit+1))
	}))
	defer srv.Close()
	client := mcpOAuthHTTPClient(srv.URL + "/mcp")
	for _, target := range []string{srv.URL + "/redirect", other.URL + "/token"} {
		res, err := client.PostForm(target, url.Values{"refresh_token": {"only-for-the-issuer"}})
		if err == nil {
			res.Body.Close()
			t.Fatal("unsafe refresh request succeeded")
		}
	}
	if reached.Load() {
		t.Fatal("refresh data reached a different loopback origin")
	}
	res, err := client.Get(srv.URL + "/oversized")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	n, err := io.Copy(io.Discard, res.Body)
	if err == nil || n != mcpOAuthResponseLimit {
		t.Fatal("did not enforce response bound on a chunked response")
	}
}

func TestMCPOAuthPublicDNSPinning(t *testing.T) {
	public := netip.MustParseAddr("93.184.216.34")
	answers := []netip.Addr{public}
	queries := 0
	lookup := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		queries++
		if network != "ip" || host != "issuer.example.com." {
			t.Fatal("did not request all address families for the fully qualified issuer name")
		}
		return answers, nil
	}
	ips, err := mcpOAuthAddresses(t.Context(), "issuer.example.com", lookup)
	if err != nil || len(ips) != 1 || ips[0] != public {
		t.Fatal("valid public DNS answer refused")
	}
	// Model a subsequent rebinding. A dial must receive the pinned literal, never the name.
	answers = []netip.Addr{public, netip.MustParseAddr("::ffff:127.0.0.1")}
	dialed := false
	_, err = catalogDialAddresses(t.Context(), "tcp", "443", ips, func(_ context.Context, network, address string) (net.Conn, error) {
		dialed = true
		if network != "tcp" || address != public.String()+":443" {
			t.Fatal("dial target was not the validated public address")
		}
		return nil, nil
	})
	if err != nil || !dialed || queries != 1 {
		t.Fatal("dial unexpectedly resolved the hostname again")
	}
	if _, err = mcpOAuthAddresses(t.Context(), "issuer.example.com", lookup); err == nil || queries != 2 {
		t.Fatal("mixed public and private DNS answers must fail closed on the next connection")
	}
}

func TestMCPOAuthProxyRoutes(t *testing.T) {
	// This proxy records CONNECT then refuses it. It never establishes an upstream connection.
	connected := make(chan string, 4)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Error("proxy received a non-tunneled OAuth request")
		}
		connected <- r.Host
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	const resource = "https://mcp.example.test/mcp"
	const token = "https://ISSUER.example.test:443/private/token"
	routes := newMCPOAuthRoutes(resource, []string{token})
	lookups := 0
	routes.proxyFor = func(*url.URL) (*url.URL, error) {
		lookups++
		return proxyURL, nil
	}
	for _, target := range []string{resource, "https://issuer.example.test/private/token"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, target, nil)
		before := lookups
		if resp, err := routes.RoundTrip(req); err == nil {
			resp.Body.Close()
			t.Fatal("refusing proxy unexpectedly succeeded")
		}
		if lookups != before+1 {
			t.Fatal("proxy selection was not pinned for dispatch")
		}
		select {
		case dst := <-connected:
			if dst != req.URL.Hostname()+":443" {
				t.Fatalf("unexpected CONNECT target: %s", dst)
			}
		default:
			t.Fatal("approved target did not use the configured proxy")
		}
	}
	for _, target := range []string{"https://ISSUER.example.test:8443/private/token", "https://other.example.test/secret"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, target, nil)
		_, err := routes.RoundTrip(req)
		var approval mcpOAuthProxyApproval
		if !errors.As(err, &approval) || err.Error() != "MCP OAuth proxy approval required: https://"+strings.ToLower(req.URL.Host) {
			t.Fatal("expected an approval for the exact sanitized origin")
		}
	}
	for _, target := range []string{"http://issuer.example.test/", "https://127.0.0.1/", "https://198.18.1.1/token", "https://id.internal/token", "https://[issuer.example.test]/", "https://issuer.example.test:65536/"} {
		if _, _, err := routes.route(target); !errors.Is(err, errMCPOAuthURL) {
			t.Fatalf("unsafe target was eligible for approval: %s", target)
		}
	}
	for _, target := range []string{resource + "/other", token} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		if _, err := mcpOAuthTransport(resource).RoundTrip(req); !errors.Is(err, errMCPOAuthURL) {
			t.Fatal("OAuth resource transport allowed a different URL")
		}
	}
	if len(connected) != 0 {
		t.Fatal("unapproved destination reached the proxy")
	}
}

func TestMCPOAuthProxyPreflight(t *testing.T) {
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	p, _ := url.Parse(proxy.URL)
	port, _ := strconv.Atoi(p.Port())
	prev := netproxy.Current()
	defer netproxy.Set(prev)
	if err := netproxy.Set(netproxy.Config{Mode: netproxy.ModeManual, Scheme: netproxy.HTTP, Host: p.Hostname(), Port: port}); err != nil {
		t.Fatal(err)
	}
	const external = "https://ID.example.test:443/secret-path"
	for _, stage := range []string{"resource-metadata", "issuer", "browser", "token", "registration"} {
		t.Run(stage, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				origin := "http://" + r.Host
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/mcp":
					metadata := origin + "/prm"
					if stage == "resource-metadata" {
						metadata = external
					}
					w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+metadata+`"`)
					w.WriteHeader(401)
				case "/prm":
					issuer := origin
					if stage == "issuer" {
						issuer = external
					}
					json.NewEncoder(w).Encode(oauthex.ProtectedResourceMetadata{Resource: origin + "/mcp", AuthorizationServers: []string{issuer}})
				case "/.well-known/oauth-authorization-server":
					meta := oauthex.AuthServerMeta{Issuer: origin, ResponseTypesSupported: []string{"code"}, CodeChallengeMethodsSupported: []string{"S256"}, AuthorizationEndpoint: origin + "/authorize", TokenEndpoint: origin + "/token", RegistrationEndpoint: origin + "/register"}
					switch stage {
					case "browser":
						meta.AuthorizationEndpoint = external
					case "token":
						meta.TokenEndpoint = external
					case "registration":
						meta.RegistrationEndpoint = external
					}
					json.NewEncoder(w).Encode(meta)
				default:
					t.Error("registration or token exchange before origin approval")
					w.WriteHeader(403)
				}
			}))
			defer srv.Close()
			_, err := authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "", func(string) error { t.Error("opened browser before approval"); return nil }, "")
			if stage == "browser" {
				if _, ok := err.(mcpOAuthBrowserApproval); !ok || err.Error() != "MCP OAuth browser approval required: https://id.example.test" {
					t.Fatalf("unexpected browser preflight result: %v", err)
				}
			} else if _, ok := err.(mcpOAuthProxyApproval); !ok || err.Error() != "MCP OAuth proxy approval required: https://id.example.test" {
				t.Fatalf("unexpected proxy preflight result: %v", err)
			}
			if hits.Load() != 0 {
				t.Error("sent unapproved destination to the proxy")
			}
			if stage == "browser" {
				_, err = authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "desktop", func(string) error { t.Error("opened browser with unverified DNS"); return nil }, "")
				if err == nil || err.Error() != "MCP OAuth browser approval required: https://id.example.test" {
					t.Fatalf("browser did not request approval for unverified DNS: %v", err)
				}
				_, err = authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "desktop", func(string) error { t.Error("opened browser for a different approval"); return nil }, "https://other.example.test")
				if err == nil || err.Error() != "MCP OAuth browser approval required: https://id.example.test" {
					t.Fatalf("different browser origin authorized: %v", err)
				}
				opened := false
				_, err = authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "desktop", func(string) error { opened = true; return errors.New("browser canceled") }, "https://id.example.test")
				if !opened || err == nil {
					t.Fatalf("approved browser origin did not open: %v", err)
				}
			}
		})
	}
}

func TestMCPOAuthCombinedApprovalPreflight(t *testing.T) {
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	p, _ := url.Parse(proxy.URL)
	port, _ := strconv.Atoi(p.Port())
	prev := netproxy.Current()
	defer netproxy.Set(prev)
	if err := netproxy.Set(netproxy.Config{Mode: netproxy.ModeManual, Scheme: netproxy.HTTP, Host: p.Hostname(), Port: port}); err != nil {
		t.Fatal(err)
	}

	newMetaServer := func(mutate func(origin string, meta *oauthex.AuthServerMeta)) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := "http://" + r.Host
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/mcp":
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+origin+`/prm"`)
				w.WriteHeader(http.StatusUnauthorized)
			case "/prm":
				json.NewEncoder(w).Encode(oauthex.ProtectedResourceMetadata{Resource: origin + "/mcp", AuthorizationServers: []string{origin}})
			case "/.well-known/oauth-authorization-server":
				meta := oauthex.AuthServerMeta{
					Issuer:                        origin,
					ResponseTypesSupported:        []string{"code"},
					CodeChallengeMethodsSupported: []string{"S256"},
					AuthorizationEndpoint:         origin + "/authorize",
					TokenEndpoint:                 origin + "/token",
					RegistrationEndpoint:          origin + "/register",
				}
				mutate(origin, &meta)
				json.NewEncoder(w).Encode(meta)
			default:
				t.Errorf("unexpected request to %s before approval", r.URL.Path)
				w.WriteHeader(http.StatusForbidden)
			}
		}))
	}

	t.Run("browser-and-distinct-proxy-origins", func(t *testing.T) {
		srv := newMetaServer(func(_ string, meta *oauthex.AuthServerMeta) {
			meta.AuthorizationEndpoint = "https://Login.example.test:443/auth"
			meta.TokenEndpoint = "https://Token.example.test/token"
			meta.RegistrationEndpoint = "https://Reg.example.test:8443/reg"
		})
		defer srv.Close()

		_, err := authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "", func(string) error {
			t.Error("opened browser before combined approval")
			return nil
		}, "")
		combined, ok := err.(mcpOAuthCombinedApproval)
		if !ok {
			t.Fatalf("expected combined approval, got %T: %v", err, err)
		}
		if combined.BrowserOrigin != "https://login.example.test" || !slices.Equal(combined.ProxyOrigins, []string{"https://token.example.test", "https://reg.example.test:8443"}) {
			t.Fatalf("unexpected combined approval: %+v", combined)
		}
		if hits.Load() != 0 {
			t.Fatal("sent unapproved destination to the proxy")
		}

		// Approving all returned origins in one retry advances directly to registration without re-prompting.
		_, err = authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "", func(string) error {
			t.Error("opened browser before registration")
			return nil
		}, combined.BrowserOrigin, combined.ProxyOrigins...)
		if _, isCombined := err.(mcpOAuthCombinedApproval); isCombined {
			t.Fatalf("repeated combined approval after approving all origins: %v", err)
		}
		if _, isProxy := err.(mcpOAuthProxyApproval); isProxy {
			t.Fatalf("repeated proxy approval after approving all origins: %v", err)
		}
		if _, isBrowser := err.(mcpOAuthBrowserApproval); isBrowser {
			t.Fatalf("repeated browser approval after approving all origins: %v", err)
		}
		if hits.Load() == 0 {
			t.Fatal("expected approved retry to attempt client registration via proxy")
		}
		hits.Store(0)
	})

	t.Run("deduplicates-shared-proxy-origin-with-browser", func(t *testing.T) {
		srv := newMetaServer(func(_ string, meta *oauthex.AuthServerMeta) {
			meta.AuthorizationEndpoint = "https://Login.example.test/auth"
			meta.TokenEndpoint = "https://API.example.test:443/token"
			meta.RegistrationEndpoint = "https://api.example.test/register"
		})
		defer srv.Close()

		_, err := authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "", func(string) error { return nil }, "")
		combined, ok := err.(mcpOAuthCombinedApproval)
		if !ok {
			t.Fatalf("expected combined approval, got %T: %v", err, err)
		}
		if combined.BrowserOrigin != "https://login.example.test" || !slices.Equal(combined.ProxyOrigins, []string{"https://api.example.test"}) {
			t.Fatalf("unexpected deduplicated combined approval: %+v", combined)
		}
	})

	t.Run("multiple-proxy-origins-without-browser-approval", func(t *testing.T) {
		srv := newMetaServer(func(_ string, meta *oauthex.AuthServerMeta) {
			meta.TokenEndpoint = "https://token.example.test/token"
			meta.RegistrationEndpoint = "https://reg.example.test/register"
		})
		defer srv.Close()

		_, err := authorizeMCPOAuth(t.Context(), srv.URL+"/mcp", "", func(string) error { return nil }, "")
		combined, ok := err.(mcpOAuthCombinedApproval)
		if !ok {
			t.Fatalf("expected combined approval, got %T: %v", err, err)
		}
		if combined.BrowserOrigin != "" || !slices.Equal(combined.ProxyOrigins, []string{"https://token.example.test", "https://reg.example.test"}) {
			t.Fatalf("unexpected proxy-only combined approval: %+v", combined)
		}
	})

	t.Run("fail-closed-when-registration-invalid-or-missing", func(t *testing.T) {
		srvInvalid := newMetaServer(func(_ string, meta *oauthex.AuthServerMeta) {
			meta.AuthorizationEndpoint = "https://login.example.test/auth"
			meta.TokenEndpoint = "https://token.example.test/token"
			meta.RegistrationEndpoint = "https://bad.internal/reg"
		})
		defer srvInvalid.Close()
		if _, err := authorizeMCPOAuth(t.Context(), srvInvalid.URL+"/mcp", "", func(string) error { return nil }, ""); !errors.Is(err, errMCPOAuthURL) {
			t.Fatalf("expected errMCPOAuthURL, got %v", err)
		}

		srvMissing := newMetaServer(func(_ string, meta *oauthex.AuthServerMeta) {
			meta.AuthorizationEndpoint = "https://login.example.test/auth"
			meta.TokenEndpoint = "https://token.example.test/token"
			meta.RegistrationEndpoint = ""
		})
		defer srvMissing.Close()
		if _, err := authorizeMCPOAuth(t.Context(), srvMissing.URL+"/mcp", "", func(string) error { return nil }, ""); err == nil || !strings.Contains(err.Error(), "requires a pre-registered public client ID") {
			t.Fatalf("expected missing client ID error, got %v", err)
		}
	})
}

func TestMCPOAuthCallbackHTMLResponse(t *testing.T) {
	meta := &oauthex.AuthServerMeta{Issuer: "https://issuer.example.com", AuthorizationResponseIssParameterSupported: true}
	cases := []struct {
		name       string
		query      url.Values
		wantStatus int
		wantText   string
		secrets    []string
		wantCode   string
	}{
		{
			name:       "ok",
			query:      url.Values{"state": {"test-state-secret"}, "code": {"auth-code-secret"}, "iss": {meta.Issuer}},
			wantStatus: http.StatusOK,
			wantText:   "已完成浏览器授权",
			secrets:    []string{"auth-code-secret", "test-state-secret"},
			wantCode:   "auth-code-secret",
		},
		{
			name:       "denied",
			query:      url.Values{"state": {"test-state-secret"}, "error": {"access_denied"}, "error_description": {"secret-leak"}},
			wantStatus: http.StatusOK,
			wantText:   "授权未完成",
			secrets:    []string{"secret-leak", "test-state-secret"},
		},
		{
			name:       "invalid-state",
			query:      url.Values{"state": {"wrong-secret-state"}, "code": {"auth-code-secret"}},
			wantStatus: http.StatusBadRequest,
			wantText:   "授权回调无效",
			secrets:    []string{"wrong-secret-state", "auth-code-secret"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			redirect := "http://" + ln.Addr().String() + mcpOAuthCallbackPath
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var gotBody string
			var gotRes *http.Response
			code, err := mcpOAuthBrowserCode(ctx, ln, "test-state-secret", meta, "https://issuer.example.com/authorize", func(string) error {
				if tc.wantStatus == http.StatusBadRequest {
					bad, err := http.Get(redirect + "?" + tc.query.Encode())
					if err != nil {
						return err
					}
					defer bad.Body.Close()
					raw, _ := io.ReadAll(bad.Body)
					gotRes = bad
					gotBody = string(raw)
					cancel()
					return nil
				}
				res, err := http.Get(redirect + "?" + tc.query.Encode())
				if err != nil {
					return err
				}
				defer res.Body.Close()
				raw, _ := io.ReadAll(res.Body)
				gotRes = res
				gotBody = string(raw)
				return nil
			})
			if tc.wantCode != "" && (err != nil || code != tc.wantCode) {
				t.Fatalf("unexpected callback result: code=%q err=%v", code, err)
			}
			if tc.wantCode == "" && err == nil {
				t.Fatal("expected callback error for non-success state")
			}
			if gotRes == nil || gotRes.StatusCode != tc.wantStatus {
				t.Fatalf("unexpected status: %+v", gotRes)
			}
			if ct := gotRes.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
				t.Fatalf("unexpected content type: %q", ct)
			}
			if gotRes.Header.Get("Cache-Control") != "no-store" ||
				gotRes.Header.Get("Referrer-Policy") != "no-referrer" ||
				gotRes.Header.Get("X-Content-Type-Options") != "nosniff" ||
				gotRes.Header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'" {
				t.Fatalf("unexpected security headers: %+v", gotRes.Header)
			}
			if !strings.Contains(gotBody, tc.wantText) {
				t.Fatalf("body missing %q", tc.wantText)
			}
			for _, secret := range tc.secrets {
				if strings.Contains(gotBody, secret) {
					t.Fatalf("body leaked %q", secret)
				}
			}
		})
	}
}

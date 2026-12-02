package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestMCPOAuthDiscoveryRefreshAndToolApproval(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop OAuth")
	}
	var refreshes, calls, browserOpens atomic.Int32
	var denyTool atomic.Bool
	var challenge atomic.Value
	srv := mcp.NewServer(&mcp.Implementation{Name: "documents", Version: "1"}, nil)
	srv.AddTool(&mcp.Tool{Name: "read", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "public document"}}}, nil
	})
	protocol := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mcp":
			auth := r.Header.Get("Authorization")
			if auth != "Bearer refreshed-access" {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp", scope="files:read"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Method == http.MethodPost {
				body, _ := io.ReadAll(r.Body)
				r.Body.Close()
				r.Body = io.NopCloser(bytes.NewReader(body))
				var msg struct{ Method string }
				_ = json.Unmarshal(body, &msg)
				if msg.Method == "tools/call" {
					calls.Add(1)
					if denyTool.Load() {
						w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
				}
			}
			protocol.ServeHTTP(w, r)
		case "/.well-known/oauth-protected-resource/mcp":
			json.NewEncoder(w).Encode(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "registration_endpoint": base + "/register", "response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"none"}})
		case "/register":
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"client_id":"pkp-public","token_endpoint_auth_method":"none"}`)
		case "/authorize":
			q := r.URL.Query()
			u, err := url.Parse(q.Get("redirect_uri"))
			if err != nil || u.Hostname() != "127.0.0.1" || q.Get("client_id") != "pkp-public" || q.Get("code_challenge_method") != "S256" || q.Get("scope") != "files:read" || q.Get("resource") != base+"/mcp" || q.Get("state") == "" {
				http.Error(w, "bad authorization request", 400)
				return
			}
			challenge.Store(q.Get("code_challenge"))
			u.RawQuery = url.Values{"code": {"one-time-code"}, "state": {q.Get("state")}}.Encode()
			http.Redirect(w, r, u.String(), http.StatusFound)
		case "/token":
			if r.FormValue("grant_type") == "authorization_code" {
				sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
				if challenge.Load() != base64.RawURLEncoding.EncodeToString(sum[:]) || r.FormValue("code") != "one-time-code" || r.FormValue("resource") != base+"/mcp" {
					http.Error(w, "bad exchange", 400)
					return
				}
				io.WriteString(w, `{"access_token":"rejected-access","refresh_token":"first-refresh","token_type":"Bearer","expires_in":3600}`)
			} else if r.FormValue("grant_type") == "refresh_token" && r.FormValue("refresh_token") == "first-refresh" {
				refreshes.Add(1)
				io.WriteString(w, `{"access_token":"refreshed-access","refresh_token":"rotated-refresh","token_type":"Bearer","expires_in":3600}`)
			} else {
				http.Error(w, "bad refresh", 400)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	vault := &memoryVault{}
	d := &DriveService{configDir: t.TempDir(), vault: vault}
	config := MCPServerConfig{Name: "documents", URL: provider.URL + "/mcp", Transport: "http", Enabled: true}
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	d.mcpOAuthOpenURL = func(address string) error {
		browserOpens.Add(1)
		if !strings.HasPrefix(address, provider.URL+"/authorize?") {
			return errors.New("unexpected authorization URL")
		}
		resp, err := http.Get(address)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("browser status %d", resp.StatusCode)
		}
		return nil
	}
	if _, err := d.AIMCPServerTools("test", "documents", true, "http"); !errors.Is(err, errMCPOAuthRequired) || browserOpens.Load() != 0 {
		t.Fatalf("challenge: %v, %d browser opens", err, browserOpens.Load())
	}
	servers, err := d.AIMCPServers()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.AIAuthorizeMCP("authorize", "documents", servers[0].Version, "", nil, ""); err != nil {
		t.Fatal(err)
	}
	after, err := d.AIMCPServers()
	if err != nil || len(after) != 1 || !after[0].HasOAuth || after[0].Version == servers[0].Version || after[0].HasSecret {
		t.Fatalf("authorization state: %+v, %v", after, err)
	}
	// New service instance: reuse the saved grant without another interactive login.
	d = &DriveService{configDir: d.configDir, vault: vault}
	tools, err := d.AIMCPTools("discover")
	if err != nil || len(tools) != 1 {
		t.Fatalf("discovery after restart: %v, %v", tools, err)
	}
	if _, err := d.AICallMCPTool("approved", config.Name, tools[0].Tool, `{}`, tools[0].Revision); err != nil {
		t.Fatal(err)
	}
	if refreshes.Load() != 1 || calls.Load() != 1 || browserOpens.Load() != 1 {
		t.Fatalf("refresh=%d calls=%d browser=%d", refreshes.Load(), calls.Load(), browserOpens.Load())
	}
	denyTool.Store(true)
	if _, err := d.AICallMCPTool("denied", config.Name, tools[0].Tool, `{}`, tools[0].Revision); err == nil || calls.Load() != 2 || refreshes.Load() != 1 {
		t.Fatalf("a rejected tool must not be replayed: %v, calls %d, renewals %d", err, calls.Load(), refreshes.Load())
	}
	if err := d.AISetMCPSecret(config.Name, "manual"); err == nil {
		t.Fatal("silently replaced active OAuth with a manual bearer")
	}
	if err := d.AIClearMCPOAuth(config.Name, after[0].Version); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AICallMCPTool("disconnected", config.Name, tools[0].Tool, `{}`, tools[0].Revision); err == nil || calls.Load() != 2 {
		t.Fatalf("disconnected tool was called: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"rejected-access", "refreshed-access", "first-refresh", "rotated-refresh", "one-time-code"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("credential leaked into configuration")
		}
	}
}

func TestMCPOAuthToolListCancellationDuringRefresh(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	srv := mcp.NewServer(&mcp.Implementation{Name: "documents", Version: "1"}, nil)
	protocol := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_, _ = io.Copy(io.Discard, r.Body)
			close(started)
			select {
			case <-r.Context().Done():
				close(canceled)
			case <-release:
			}
		case "/mcp":
			if r.Method == http.MethodPost {
				body, _ := io.ReadAll(r.Body)
				r.Body.Close()
				r.Body = io.NopCloser(bytes.NewReader(body))
				var msg struct{ Method string }
				_ = json.Unmarshal(body, &msg)
				if msg.Method == "tools/list" {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
			}
			protocol.ServeHTTP(w, r)
		}
	}))
	defer provider.Close()
	d, server, grant := oauthGrantFixture(t, provider.URL)
	seedOAuthGrant(t, d, server, grant)
	handler, err := d.mcpOAuthSession(t.Context(), server)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: server.URL, OAuthHandler: handler,
		HTTPClient: &http.Client{Transport: mcpOAuthTransport(server.URL)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { close(release); session.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := session.ListTools(ctx, nil); done <- err }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh did not start")
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh request remained active after cancellation")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("tool discovery cancellation: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tool discovery did not cancel its refresh")
	}
	if _, err := d.vault.Password(mcpKey("oauth", server.Name, server.URL)); err != nil {
		t.Fatal("canceled refresh removed the grant", err)
	}
}

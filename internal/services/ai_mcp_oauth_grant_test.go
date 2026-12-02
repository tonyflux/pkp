package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/oauth2"
)

func oauthGrantFixture(t *testing.T, base string) (*DriveService, mcpServer, *mcpOAuthGrant) {
	t.Helper()
	d := &DriveService{configDir: t.TempDir(), vault: &memoryVault{}}
	config := MCPServerConfig{Name: "remote", Transport: "http", URL: base + "/mcp"} // Settings also authorizes disabled rows.
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	servers, err := d.readMCP()
	if err != nil || len(servers) != 1 {
		t.Fatal("missing saved server", err)
	}
	grant := &mcpOAuthGrant{
		Resource: config.URL,
		Config: oauth2.Config{
			ClientID: "public-client",
			Endpoint: oauth2.Endpoint{TokenURL: base + "/token", AuthStyle: oauth2.AuthStyleInParams},
		},
		Token: oauth2.Token{AccessToken: "old-access", RefreshToken: "first-refresh", Expiry: time.Now().Add(time.Hour)},
	}
	return d, servers[0], grant
}

func seedOAuthGrant(t *testing.T, d *DriveService, server mcpServer, g *mcpOAuthGrant) {
	t.Helper()
	if err := d.storeMCPOAuthLocked(mcpKey("oauth", server.Name, server.URL), g); err != nil {
		t.Fatal(err)
	}
}

func TestMCPOAuthRefreshAndRotation(t *testing.T) {
	var posts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := posts.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/token" || r.Header.Get("Authorization") != "" || r.FormValue("grant_type") != "refresh_token" || r.FormValue("client_id") != "public-client" || r.FormValue("resource") != "http://"+r.Host+"/mcp" || r.FormValue("code") != "" || r.FormValue("redirect_uri") != "" {
			t.Error("unexpected refresh request")
		}
		wantRefresh := "first-refresh"
		if i == 3 {
			wantRefresh = "rotated-refresh"
		}
		if r.FormValue("refresh_token") != wantRefresh {
			t.Error("refresh token was not preserved or rotated")
		}
		rotation := ""
		if i == 2 {
			rotation = `,"refresh_token":"rotated-refresh"`
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"access-%d","token_type":"Bearer","expires_in":3600%s}`, i, rotation)
	}))
	defer ts.Close()
	d, s, g := oauthGrantFixture(t, ts.URL)
	g.Token.Expiry = time.Now().Add(time.Second)
	seedOAuthGrant(t, d, s, g)
	for _, attempt := range []struct{ rejected, want string }{
		{"", "access-1"}, {"old-access", "access-1"}, {"access-1", "access-2"}, {"access-2", "access-3"}, {"", "access-3"},
	} {
		token, err := d.mcpOAuthAccessToken(t.Context(), s, attempt.rejected)
		if err != nil || token != attempt.want {
			t.Fatalf("incorrect access token or refresh: %v", err)
		}
	}
	if posts.Load() != 3 {
		t.Fatalf("sent %d refreshes, want 3", posts.Load())
	}
	servers, err := d.readMCP()
	if err != nil || servers[0].Version != s.Version {
		t.Fatal("background refresh invalidated the settings or tool revision", err)
	}
	config, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if err != nil || strings.Contains(string(config), "access-") || strings.Contains(string(config), "refresh") || strings.Contains(string(config), "public-client") {
		t.Fatal("grant fields belong only in the vault", err)
	}
}

func TestMCPOAuthRefreshSingleFlight(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	release := sync.OnceFunc(func() { close(finish) })
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
		}
		<-finish
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"access_token":"new-access","expires_in":3600}`)
	}))
	defer ts.Close()
	defer release()
	d, s, g := oauthGrantFixture(t, ts.URL)
	seedOAuthGrant(t, d, s, g)
	const calls = 8
	errs := make(chan error, calls)
	for range calls {
		go func() {
			token, err := d.mcpOAuthAccessToken(t.Context(), s, "old-access")
			if token != "new-access" && err == nil {
				err = errors.New("failed to share the new token")
			}
			errs <- err
		}()
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh never started")
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := d.mcpOAuthAccessToken(ctx, s, "old-access"); !errors.Is(err, context.Canceled) {
		t.Fatal("a canceled caller waited for the active refresh", err)
	}
	release()
	for range calls {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("concurrent 401s triggered %d refreshes", requests.Load())
	}
}

func TestMCPOAuthRefreshErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		reauth bool
	}{
		{"revoked", 400, `{"error":"invalid_grant","error_description":"private-server-detail"}`, true},
		{"no refresh token", 0, "", true},
		{"provider unavailable", 503, "private-server-detail", false},
		{"provider refuses client", 400, `{"error":"invalid_client","error_description":"private-server-detail"}`, false},
		{"not bearer", 200, `{"access_token":"private-server-detail","token_type":"DPoP"}`, false},
		{"invalid access token", 200, `{"access_token":"new\nprivate-server-detail"}`, false},
		{"expired on arrival", 200, `{"access_token":"private-server-detail","expires_in":-1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.status == 0 {
					t.Error("tried to refresh with no refresh token")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer ts.Close()
			d, s, g := oauthGrantFixture(t, ts.URL)
			if tc.status == 0 {
				g.Token.RefreshToken = ""
			}
			seedOAuthGrant(t, d, s, g)
			token, err := d.mcpOAuthAccessToken(t.Context(), s, g.Token.AccessToken)
			if token != "" || err == nil || errors.Is(err, errMCPOAuthRequired) != tc.reauth || strings.Contains(err.Error(), "private-server-detail") || strings.Contains(err.Error(), ts.URL) {
				t.Fatal("incorrect or unsafe refresh error")
			}
			raw, vaultErr := d.vault.Password(mcpKey("oauth", s.Name, s.URL))
			if tc.reauth {
				if !errors.Is(vaultErr, ErrNoSavedPassword) {
					t.Fatal("unusable grant survived; will retry revoked credentials")
				}
			} else if vaultErr != nil || !strings.Contains(raw, g.Token.RefreshToken) || strings.Contains(raw, "private-server-detail") {
				t.Fatal("temporary failure replaced the previous grant")
			}
		})
	}
}

func TestMCPOAuthForgetInFlightRefresh(t *testing.T) {
	if !application.System.IsDesktop() {
		t.Skip("disconnect requires the desktop app")
	}
	started := make(chan struct{})
	finish := make(chan struct{})
	release := sync.OnceFunc(func() { close(finish) })
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-finish
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"access_token":"late-token","refresh_token":"late-refresh"}`)
	}))
	defer ts.Close()
	defer release()
	d, s, g := oauthGrantFixture(t, ts.URL)
	seedOAuthGrant(t, d, s, g)
	done := make(chan error, 1)
	go func() { _, err := d.mcpOAuthAccessToken(t.Context(), s, g.Token.AccessToken); done <- err }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh did not start")
	}
	if err := d.AIClearMCPOAuth(s.Name, s.Version); err != nil {
		t.Fatal(err)
	}
	if err := d.AIClearMCPOAuth(s.Name, s.Version); !errors.Is(err, errMCPOAuthChanged) {
		t.Fatal("clear accepted a stale version", err)
	}
	release()
	if err := <-done; !errors.Is(err, errMCPOAuthChanged) {
		t.Fatal("late response accepted after disconnect", err)
	}
	if _, err := d.vault.Password(mcpKey("oauth", s.Name, s.URL)); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("cleared grant resurrected")
	}
	listed, err := d.AIMCPServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Enabled || listed[0].HasOAuth {
		t.Fatalf("expected server disabled without OAuth after disconnect, got %+v", listed)
	}
}

func TestMCPOAuthGrantIdentity(t *testing.T) {
	d, s, g := oauthGrantFixture(t, "https://example.invalid")
	if token, err := d.mcpOAuthAccessToken(t.Context(), s, ""); err != nil || token != "" {
		t.Fatal("no grant should allow anonymous operation", err)
	}
	seedOAuthGrant(t, d, s, g)
	for _, change := range []func(*mcpServer){
		func(s *mcpServer) { s.URL = "https://example.invalid/other" },
		func(s *mcpServer) { s.URL = "" },
		func(s *mcpServer) { s.Name = "clone" },
		func(s *mcpServer) { s.Version = "stale" },
	} {
		other := s
		change(&other)
		if token, err := d.mcpOAuthAccessToken(t.Context(), other, ""); err == nil || token != "" {
			t.Fatal("grant used for a different name, endpoint or version")
		}
	}
	g.Resource += "/other"
	seedOAuthGrant(t, d, s, g)
	if token, err := d.mcpOAuthAccessToken(t.Context(), s, ""); !errors.Is(err, errMCPOAuthRequired) || token != "" {
		t.Fatal("grant used outside its stored resource", err)
	}
	if err := d.changeMCPOAuth(t.Context(), s.Name, "", "", nil); !errors.Is(err, errMCPOAuthChanged) {
		t.Fatal("missing revision accepted", err)
	}
}

func TestMCPOAuthAuthorizationGuards(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer ts.Close()
	d, s, _ := oauthGrantFixture(t, ts.URL)
	d.mcpOAuthOpenURL = func(string) error { t.Error("opened a browser"); return nil }
	if !application.System.IsDesktop() {
		if err := d.AIAuthorizeMCP("off", s.Name, s.Version, "", nil, ""); err == nil || requests.Load() != 0 {
			t.Fatal("off-desktop authorization reached the provider")
		}
		if err := d.AIClearMCPOAuth(s.Name, s.Version); err == nil {
			t.Fatal("off-desktop client could forget a host grant")
		}
		return
	}
	for _, origin := range []string{"https://127.0.0.1", "https://user@host.example", "https://host.example/path"} {
		if err := d.AIAuthorizeMCP("auth", s.Name, s.Version, "", nil, origin); err == nil {
			t.Fatalf("accepted invalid browser approval %q", origin)
		}
	}
	for _, invalid := range []string{"", "stale"} {
		if err := d.AIAuthorizeMCP("auth", s.Name, invalid, "", nil, ""); !errors.Is(err, errMCPOAuthChanged) {
			t.Fatal("accepted missing or stale version", err)
		}
	}
	if err := d.vault.SetPassword(mcpKey("token", s.Name, s.URL), "manual-private"); err != nil {
		t.Fatal(err)
	}
	if err := d.AIAuthorizeMCP("manual", s.Name, s.Version, "", nil, ""); err == nil || !strings.Contains(err.Error(), "manual") || strings.Contains(err.Error(), "manual-private") {
		t.Fatal("accepted manual token or leaked its value")
	}
	if requests.Load() != 0 {
		t.Fatal("contacted a provider before validating revision and credential mode")
	}
}

func TestMCPOAuthCancelAuthorization(t *testing.T) {
	if !application.System.IsDesktop() {
		t.Skip("interactive authorization is desktop-only")
	}
	for _, mode := range []string{"ui cancel", "edit", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			started := make(chan struct{})
			finish := make(chan struct{})
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				select {
				case <-r.Context().Done():
				case <-finish:
				}
				w.WriteHeader(http.StatusForbidden)
			}))
			defer ts.Close()
			defer close(finish)
			d, s, _ := oauthGrantFixture(t, ts.URL)
			d.mcpOAuthOpenURL = func(string) error { t.Error("canceled authorization opened a browser"); return nil }
			done := make(chan error, 1)
			go func() { done <- d.AIAuthorizeMCP("settings", s.Name, s.Version, "public-client", nil, "") }()
			select {
			case <-started:
			case err := <-done:
				t.Fatal("authorization did not reach the selected disabled row", err)
			case <-time.After(2 * time.Second):
				t.Fatal("authorization did not start")
			}
			switch mode {
			case "ui cancel":
				d.AICancel("settings")
			case "edit":
				s.Enabled = true
				if err := d.AISetMCPServer(s.MCPServerConfig); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				d.closeMCP()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("canceled authorization succeeded")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("authorization was not canceled")
			}
			if _, err := d.vault.Password(mcpKey("oauth", s.Name, s.URL)); !errors.Is(err, ErrNoSavedPassword) {
				t.Fatal("canceled operation persisted a grant")
			}
		})
	}
}

type oauthFailVault struct{ memoryVault }

func (*oauthFailVault) SetPassword(string, string) error { return errors.New("private-vault-detail") }

func TestMCPOAuthVaultFailure(t *testing.T) {
	d, s, g := oauthGrantFixture(t, "https://example.invalid")
	d.vault = &oauthFailVault{}
	if err := d.changeMCPOAuth(t.Context(), s.Name, s.Version, s.URL, g); !errors.Is(err, errMCPOAuthVault) || strings.Contains(err.Error(), "private-vault-detail") {
		t.Fatal("credential storage failure was ignored or leaked")
	}
	config, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if err != nil || !json.Valid(config) || strings.Contains(string(config), "first-refresh") || strings.Contains(string(config), "old-access") {
		t.Fatal("fell back to storing grant on disk", err)
	}
	d.vault = nil
	servers, err := d.readMCP()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.changeMCPOAuth(t.Context(), s.Name, servers[0].Version, "", nil); !errors.Is(err, errMCPOAuthVault) {
		t.Fatal("forget succeeded without a vault", err)
	}
}

func TestMCPOAuthAuthorizeCommit(t *testing.T) {
	d, s, grant := oauthGrantFixture(t, "https://example.invalid")
	key := mcpKey("oauth", s.Name, s.URL)
	canceled, stop := context.WithCancel(t.Context())
	stop()
	if err := d.changeMCPOAuth(canceled, s.Name, s.Version, s.URL, grant); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled authorization committed", err)
	}
	if _, err := d.vault.Password(key); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("canceled authorization stored credentials")
	}
	d.mcpMu.Lock()
	active, done := d.mcpContextLocked(t.Context(), s.Name, time.Minute)
	d.mcpMu.Unlock()
	defer done()
	grant.Config.RedirectURL = "http://127.0.0.1/stale-redirect"
	grant.Config.Scopes = []string{"old-requested-scope"}
	grant.Token = *grant.Token.WithExtra(map[string]any{"id_token": "private-id-token"})
	if err := d.changeMCPOAuth(t.Context(), s.Name, s.Version, s.URL, grant); err != nil {
		t.Fatal(err)
	}
	if active.Err() == nil {
		t.Fatal("authorization did not invalidate an active connection")
	}
	raw, err := d.vault.Password(key)
	if err != nil || strings.Contains(raw, "private-id-token") || strings.Contains(raw, "stale-redirect") || strings.Contains(raw, "old-requested-scope") {
		t.Fatal("vault stored more than the fields needed for refresh", err)
	}
	servers, err := d.readMCP()
	if err != nil || len(servers) != 1 || servers[0].Version == s.Version {
		t.Fatal("authorization did not rotate the server version", err)
	}
	if token, err := d.mcpOAuthAccessToken(t.Context(), servers[0], ""); err != nil || token != grant.Token.AccessToken {
		t.Fatal("new sessions cannot use the committed grant", err)
	}
}

func TestMCPOAuthProxyApprovalOrigins(t *testing.T) {
	if !validMCPOAuthProxyOrigins(nil) || !validMCPOAuthProxyOrigins([]string{"https://login.example.com", "https://token.example.org:8443"}) {
		t.Fatal("did not accept exact public HTTPS origins")
	}
	for _, origin := range []string{"", "http://login.example.com", "https://127.0.0.1", "https://10.0.0.1", "https://name.local", "https://[::1]", "https://user@login.example.com", "https://login.example.com/", "https://login.example.com/path", "https://login.example.com?", "https://login.example.com#", "https://login.example.com:", "https://login.example.com:65536", "https://login.example.com:0", "https://[login.example.com]"} {
		if validMCPOAuthProxyOrigins([]string{origin}) {
			t.Errorf("accepted invalid approval origin %q", origin)
		}
	}
	origins := make([]string, 9)
	for i := range origins {
		origins[i] = fmt.Sprintf("https://host-%d.example.org", i)
	}
	if !validMCPOAuthProxyOrigins(origins[:8]) || validMCPOAuthProxyOrigins(origins) {
		t.Fatal("incorrect limit on proxy approval origins")
	}
}

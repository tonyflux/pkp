package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// Only the vault holds this record; it is never a Wails model or part of ai-mcp.json.
type mcpOAuthGrant struct {
	Resource string
	Config   oauth2.Config
	Token    oauth2.Token
}

// Keep one compact, atomically replaceable vault item. Authorization URLs, scopes,
// redirect URIs and opaque metadata from the issuer are unnecessary after exchange.
type mcpOAuthRecord struct {
	Resource string `json:"resource"`
	ClientID string `json:"client_id"`
	TokenURL string `json:"token_endpoint"`
	oauth2.Token
}

var errMCPOAuthVault = errors.New("MCP vault unavailable")
var errMCPOAuthChanged = errors.New("MCP server changed; reload settings and try again")

// Caller holds mcpMu and has checked mcpClosed. Shutdown waits for done.
func (d *DriveService) mcpContextLocked(parent context.Context, name string, timeout time.Duration) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	active := &mcpActive{name: name, cancel: cancel}
	if d.mcpActive == nil {
		d.mcpActive = make(map[*mcpActive]struct{})
	}
	d.mcpActive[active] = struct{}{}
	d.mcpWG.Add(1)
	return ctx, func() {
		cancel()
		d.mcpMu.Lock()
		delete(d.mcpActive, active)
		d.mcpMu.Unlock()
		d.mcpWG.Done()
	}
}

// An empty endpoint is allowed only for Settings operations, which identify a saved row by version.
func (d *DriveService) mcpOAuthServerLocked(ctx context.Context, name, version, endpoint string) ([]mcpServer, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, -1, err
	}
	if d.mcpClosed {
		return nil, -1, errors.New("MCP service closed")
	}
	servers, err := d.readMCP()
	if err != nil {
		return nil, -1, err
	}
	for i, s := range servers {
		if s.Name == name && s.Version == version && s.Transport == "http" && (endpoint == "" || s.URL == endpoint) {
			return servers, i, nil
		}
	}
	return nil, -1, errMCPOAuthChanged
}

// Caller holds mcpMu and verified the gate is free. No network I/O holds mcpMu.
func (d *DriveService) mcpOAuthGateLocked(name string) func() {
	if d.mcpOAuthGates == nil {
		d.mcpOAuthGates = make(map[string]chan struct{})
	}
	gate := make(chan struct{})
	d.mcpOAuthGates[name] = gate
	return func() {
		d.mcpMu.Lock()
		delete(d.mcpOAuthGates, name)
		close(gate)
		d.mcpMu.Unlock()
	}
}

func (d *DriveService) AIAuthorizeMCP(id, name, version, clientID string, proxyOrigins []string, browserOrigin string) error {
	if !application.System.IsDesktop() {
		return errors.New("MCP browser authorization requires the desktop app")
	}
	if !validMCPOAuthProxyOrigins(proxyOrigins) {
		return errors.New("invalid MCP OAuth proxy approval origins")
	}
	if browserOrigin != "" && !validMCPOAuthProxyOrigins([]string{browserOrigin}) {
		return errors.New("invalid MCP OAuth browser approval origin")
	}
	openURL := d.mcpOAuthOpenURL
	if openURL == nil {
		app := application.Get()
		if app == nil || app.Browser == nil {
			return errors.New("MCP authorization browser unavailable")
		}
		openURL = app.Browser.OpenURL
	}
	parent, finish, err := d.startAICall(id)
	if err != nil {
		return err
	}
	defer finish()
	d.mcpMu.Lock()
	servers, i, err := d.mcpOAuthServerLocked(parent, name, version, "")
	if err == nil {
		switch {
		case d.vault == nil:
			err = errMCPOAuthVault
		case d.mcpOAuthGates[name] != nil:
			err = errors.New("MCP authorization is busy; try again")
		default:
			var manual bool
			manual, err = d.mcpVaultExists(mcpKey("token", name, servers[i].URL))
			if err == nil && manual {
				err = errors.New("clear the manual MCP bearer token before authorizing")
			}
		}
	}
	if err != nil {
		d.mcpMu.Unlock()
		return err
	}
	server := servers[i]
	release := d.mcpOAuthGateLocked(name)
	ctx, done := d.mcpContextLocked(parent, name, 5*time.Minute)
	d.mcpMu.Unlock()
	defer done()
	defer release()

	grant, err := authorizeMCPOAuth(ctx, server.URL, clientID, openURL, browserOrigin, proxyOrigins...)
	if err != nil {
		return err // authorizeMCPOAuth returns only sanitized errors.
	}
	if !grant.usableFor(server.URL) {
		return errors.New("MCP authorization did not return a usable bearer token")
	}
	return d.changeMCPOAuth(ctx, name, version, server.URL, grant)
}

func validMCPOAuthProxyOrigins(origins []string) bool {
	if len(origins) > 8 {
		return false
	}
	for _, raw := range origins {
		u, err := mcpOAuthURL(raw, nil) // No loopback exception for proxy approvals.
		if err != nil || raw != "https://"+u.Host {
			return false
		}
	}
	return true
}

// AIClearMCPOAuth forgets the local grant; it does not claim to revoke it at the issuer.
func (d *DriveService) AIClearMCPOAuth(name, version string) error {
	if !application.System.IsDesktop() {
		return errors.New("MCP OAuth settings require the desktop app")
	}
	return d.changeMCPOAuth(context.Background(), name, version, "", nil)
}

func (d *DriveService) changeMCPOAuth(ctx context.Context, name, version, endpoint string, grant *mcpOAuthGrant) error {
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	servers, i, err := d.mcpOAuthServerLocked(ctx, name, version, endpoint)
	if err != nil {
		return err
	}
	if d.vault == nil {
		return errMCPOAuthVault
	}
	servers[i].Version, err = mcpVersion()
	if err != nil {
		return err
	}
	if grant == nil {
		servers[i].Enabled = false
	}
	// Publish the new revision before changing credentials: old tool approvals must never use new grants.
	if err := d.writeMCP(servers); err != nil {
		return err
	}
	err = ctx.Err() // Cancellation may have arrived during the config write.
	d.invalidateMCP(name)
	if err != nil {
		return err
	}
	return d.storeMCPOAuthLocked(mcpKey("oauth", name, servers[i].URL), grant)
}

func (d *DriveService) storeMCPOAuthLocked(key string, grant *mcpOAuthGrant) error {
	if grant == nil {
		if d.vault.DeletePassword(key) != nil {
			return errMCPOAuthVault
		}
		return nil
	}
	record := mcpOAuthRecord{Resource: grant.Resource, ClientID: grant.Config.ClientID, TokenURL: grant.Config.Endpoint.TokenURL, Token: grant.Token}
	record.ExpiresIn = 0 // The absolute Expiry is the only timestamp meaningful after restart.
	data, err := json.Marshal(&record)
	if err != nil || d.vault.SetPassword(key, string(data)) != nil {
		return fmt.Errorf("%w: could not save the OAuth grant; check vault availability and credential size", errMCPOAuthVault)
	}
	return nil
}

func (g *mcpOAuthGrant) usableFor(endpoint string) bool {
	if g == nil || g.Resource != endpoint || g.Config.ClientID == "" || g.Config.ClientSecret != "" || g.Config.Endpoint.TokenURL == "" || g.Token.Type() != "Bearer" || g.Token.AccessToken == "" {
		return false
	}
	for i := range len(g.Token.AccessToken) {
		if b := g.Token.AccessToken[i]; b < 0x21 || b > 0x7e {
			return false
		}
	}
	return true
}

func (d *DriveService) mcpOAuthAccessToken(ctx context.Context, server mcpServer, rejectedAccess string) (string, error) {
	if server.URL == "" {
		return "", errMCPOAuthChanged
	}
	key := mcpKey("oauth", server.Name, server.URL)
	d.mcpMu.Lock()
	for {
		if _, _, err := d.mcpOAuthServerLocked(ctx, server.Name, server.Version, server.URL); err != nil {
			d.mcpMu.Unlock()
			return "", err
		}
		gate := d.mcpOAuthGates[server.Name]
		if gate == nil {
			break
		}
		d.mcpMu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-gate:
		}
		d.mcpMu.Lock()
	}
	if d.vault == nil { // Existing anonymous HTTP configurations do not require a system vault.
		d.mcpMu.Unlock()
		return "", nil
	}
	raw, err := d.vault.Password(key)
	if errors.Is(err, ErrNoSavedPassword) {
		d.mcpMu.Unlock()
		return "", nil
	}
	if err != nil {
		d.mcpMu.Unlock()
		return "", errMCPOAuthVault
	}
	var record mcpOAuthRecord
	if json.Unmarshal([]byte(raw), &record) != nil {
		d.mcpMu.Unlock()
		return "", errMCPOAuthRequired
	}
	grant := mcpOAuthGrant{
		Resource: record.Resource,
		Config:   oauth2.Config{ClientID: record.ClientID, Endpoint: oauth2.Endpoint{TokenURL: record.TokenURL}},
		Token:    record.Token,
	}
	if !grant.usableFor(server.URL) {
		d.mcpMu.Unlock()
		return "", errMCPOAuthRequired
	}
	// Token.Valid includes the oauth2 library's early expiry margin. Ignore a stale rejection if another call already refreshed it.
	if grant.Token.Valid() && grant.Token.AccessToken != rejectedAccess {
		d.mcpMu.Unlock()
		return grant.Token.AccessToken, nil
	}
	release := d.mcpOAuthGateLocked(server.Name)
	d.mcpMu.Unlock()
	defer release()

	token, err := grant.refresh(ctx)
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	if _, _, check := d.mcpOAuthServerLocked(ctx, server.Name, server.Version, server.URL); check != nil {
		return "", check
	}
	if errors.Is(err, errMCPOAuthRequired) {
		if remove := d.storeMCPOAuthLocked(key, nil); remove != nil {
			return "", remove
		}
	}
	if err != nil {
		return "", err
	}
	grant.Token = *token
	if !grant.usableFor(server.URL) || (!token.Expiry.IsZero() && !token.Expiry.After(time.Now())) {
		return "", errors.New("MCP OAuth refresh returned an unusable bearer token")
	}
	if err := d.storeMCPOAuthLocked(key, &grant); err != nil {
		return "", err
	}
	return token.AccessToken, nil
}

func (g *mcpOAuthGrant) refresh(ctx context.Context) (*oauth2.Token, error) {
	if g.Token.RefreshToken == "" {
		return nil, errMCPOAuthRequired
	}
	client := mcpOAuthHTTPClient(g.Resource, g.Config.Endpoint.TokenURL)
	defer client.CloseIdleConnections()
	// TokenSource does not support RFC 8707 resource indicators. EndpointParams lets the
	// same oauth2 token parser make a refresh grant, without sending an authorization code or redirect URI.
	config := clientcredentials.Config{
		ClientID:  g.Config.ClientID,
		TokenURL:  g.Config.Endpoint.TokenURL,
		AuthStyle: oauth2.AuthStyleInParams,
		EndpointParams: url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {g.Token.RefreshToken},
			"resource":      {g.Resource},
		},
	}
	token, err := config.Token(context.WithValue(ctx, oauth2.HTTPClient, client))
	if err != nil {
		var response *oauth2.RetrieveError
		if errors.As(err, &response) && response.ErrorCode == "invalid_grant" {
			return nil, errMCPOAuthRequired
		}
		return nil, errors.New("MCP OAuth refresh failed; check the connection and try again")
	}
	if token.RefreshToken == "" {
		token.RefreshToken = g.Token.RefreshToken
	}
	return token, nil
}

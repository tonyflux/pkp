package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

var errMCPOAuthNotReplayed = errors.New("MCP request was not replayed after an authentication failure")

// An MCP operation owns a short-lived session. The vault owns the grant across
// sessions; the SDK needs only the access token for this resource.
type mcpSessionOAuth struct {
	d      *DriveService
	server mcpServer
	ctx    context.Context
	token  atomic.Pointer[oauth2.Token]
}

func (d *DriveService) mcpOAuthSession(ctx context.Context, server mcpServer) (*mcpSessionOAuth, error) {
	access, err := d.mcpOAuthAccessToken(ctx, server, "")
	if err != nil {
		return nil, err
	}
	h := &mcpSessionOAuth{d: d, server: server, ctx: ctx}
	if access != "" {
		h.token.Store(&oauth2.Token{AccessToken: access})
	}
	return h, nil
}

func (h *mcpSessionOAuth) authorized() bool { return h.token.Load() != nil }

func (h *mcpSessionOAuth) TokenSource(context.Context) (oauth2.TokenSource, error) {
	if token := h.token.Load(); token != nil {
		return oauth2.StaticTokenSource(token), nil
	}
	return nil, nil
}

// Returning nil tells the SDK to replay the original POST. Only the handshake
// and listing tools are safe to repeat; never silently replay an approved call.
func (h *mcpSessionOAuth) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	resp.Body.Close()
	if err := h.ctx.Err(); err != nil {
		return err
	}
	if req.URL.String() != h.server.URL {
		return errors.New("MCP OAuth resource mismatch")
	}
	headers := resp.Header.Values("WWW-Authenticate")
	if len(headers) > 0 || resp.StatusCode != http.StatusUnauthorized {
		challenges, err := oauthex.ParseWWWAuthenticate(headers)
		if err != nil {
			return errors.New("invalid MCP authentication challenge")
		}
		bearer := false
		for _, c := range challenges {
			if c.Scheme == "bearer" && (resp.StatusCode == http.StatusUnauthorized || (resp.StatusCode == http.StatusForbidden && c.Params["error"] == "insufficient_scope")) {
				bearer = true
				break
			}
		}
		if !bearer {
			return errors.New("MCP server denied access")
		}
	}
	if !h.authorized() || resp.StatusCode == http.StatusForbidden {
		return errMCPOAuthRequired
	}
	if !mcpOAuthReplayable(req) {
		return errMCPOAuthNotReplayed
	}
	rejected, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if !ok || rejected == "" {
		return errMCPOAuthRequired
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(h.ctx, cancel)
	defer func() { stop(); cancel() }()
	access, err := h.d.mcpOAuthAccessToken(ctx, h.server, rejected)
	if err != nil {
		return err
	}
	if access == "" || access == rejected {
		return errMCPOAuthRequired
	}
	h.token.Store(&oauth2.Token{AccessToken: access})
	return nil
}

func mcpOAuthReplayable(req *http.Request) bool {
	if req.GetBody == nil || req.ContentLength <= 0 || req.ContentLength > 8192 {
		return false
	}
	body, err := req.GetBody()
	if err != nil {
		return false
	}
	defer body.Close()
	var msg struct{ Method string }
	if json.NewDecoder(io.LimitReader(body, 8192)).Decode(&msg) != nil {
		return false
	}
	switch msg.Method {
	case "initialize", "server/discover", "tools/list":
		return true
	}
	return false
}

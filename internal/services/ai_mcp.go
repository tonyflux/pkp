package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/jsonschema-go/jsonschema"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/tonyflux/pkp/internal/netproxy"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const mcpFile = "ai-mcp.json"
const mcpLimit = 256
const mcpMaxBytes = 1 << 20

type MCPServerConfig struct {
	Name           string   `json:"name"`
	Transport      string   `json:"transport"`
	Command        string   `json:"command"`
	Args           []string `json:"args"`
	URL            string   `json:"url"`
	Enabled        bool     `json:"enabled"`
	HasSecret      bool     `json:"hasSecret"`
	HasEnvironment bool     `json:"hasEnvironment"`
}

type MCPTool struct {
	Name        string `json:"name"`
	Server      string `json:"server"`
	Tool        string `json:"tool"`
	Description string `json:"description"`
	Schema      string `json:"schema"`
	Revision    string `json:"revision"`
}

type mcpServer struct {
	MCPServerConfig
	Version string `json:"version"`
}

type mcpActive struct {
	name   string
	cancel context.CancelFunc
}

var mcpName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
var mcpEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func mcpKey(kind, name, endpoint string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + name + "\x00" + endpoint))
	return "pkp-mcp-" + hex.EncodeToString(sum[:])
}

func mcpVersion() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (d *DriveService) readMCP() ([]mcpServer, error) {
	if d.configErr != nil {
		return nil, d.configErr
	}
	b, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if errors.Is(err, os.ErrNotExist) {
		return []mcpServer{}, nil
	}
	if err != nil {
		return nil, err
	}
	var servers []mcpServer
	if len(b) > mcpMaxBytes || json.Unmarshal(b, &servers) != nil || len(servers) > mcpLimit {
		return nil, errors.New("invalid MCP configuration")
	}
	seen := map[string]bool{}
	for _, s := range servers {
		if validateMCP(s.MCPServerConfig) != nil || s.Version == "" || seen[s.Name] {
			return nil, errors.New("invalid MCP configuration")
		}
		seen[s.Name] = true
	}
	return servers, nil
}

func (d *DriveService) writeMCP(servers []mcpServer) error {
	if err := os.MkdirAll(d.configDir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(servers)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(d.configDir, ".ai-mcp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(d.configDir, mcpFile))
}

func validateMCP(s MCPServerConfig) error {
	if !mcpName.MatchString(s.Name) || len(s.Args) > 128 {
		return errors.New("invalid MCP server name or arguments")
	}
	for _, arg := range s.Args {
		if len(arg) > 8192 || strings.ContainsRune(arg, 0) {
			return errors.New("invalid MCP argument")
		}
	}
	switch s.Transport {
	case "stdio":
		if strings.TrimSpace(s.Command) == "" || len(s.Command) > 8192 || strings.ContainsRune(s.Command, 0) || s.URL != "" {
			return errors.New("invalid MCP command")
		}
	case "http":
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || s.Command != "" || len(s.Args) != 0 {
			return errors.New("invalid MCP URL")
		}
	default:
		return errors.New("invalid MCP transport")
	}
	return nil
}

func (d *DriveService) mcpVaultExists(key string) (bool, error) {
	if d.vault == nil {
		return false, nil
	}
	_, err := d.vault.Password(key)
	if errors.Is(err, ErrNoSavedPassword) {
		return false, nil
	}
	if err != nil {
		return false, errors.New("MCP vault unavailable")
	}
	return true, nil
}

func (d *DriveService) AIMCPServers() ([]MCPServerConfig, error) {
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	servers, err := d.readMCP()
	if err != nil {
		return nil, err
	}
	out := make([]MCPServerConfig, 0, len(servers))
	for _, s := range servers {
		v := s.MCPServerConfig
		v.HasSecret, err = d.mcpVaultExists(mcpKey("token", s.Name, s.URL))
		if err != nil {
			return nil, err
		}
		v.HasEnvironment, err = d.mcpVaultExists(mcpKey("env", s.Name, ""))
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (d *DriveService) invalidateMCP(name string) {
	for active := range d.mcpActive {
		if name == "" || active.name == name {
			active.cancel()
		}
	}
}

func (d *DriveService) closeMCP() {
	d.mcpMu.Lock()
	d.mcpClosed = true
	d.invalidateMCP("")
	d.mcpMu.Unlock()
	d.mcpWG.Wait()
}

func (d *DriveService) AISetMCPServer(server MCPServerConfig) error {
	if server.Transport == "stdio" && application.System.IsServer() {
		return errors.New("local MCP commands are unavailable in server mode")
	}
	if err := validateMCP(server); err != nil {
		return err
	}
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	if d.mcpClosed {
		return errors.New("MCP service closed")
	}
	servers, err := d.readMCP()
	if err != nil {
		return err
	}
	server.HasSecret, server.HasEnvironment = false, false
	version, err := mcpVersion()
	if err != nil {
		return err
	}
	found := -1
	for i, s := range servers {
		if s.Name == server.Name {
			found = i
			break
		}
	}
	if found < 0 {
		if len(servers) >= mcpLimit {
			return errors.New("too many MCP servers")
		}
		servers = append(servers, mcpServer{server, version})
	} else {
		old := servers[found]
		if old.URL != server.URL && d.vault != nil {
			if err := d.vault.DeletePassword(mcpKey("token", old.Name, old.URL)); err != nil {
				return errors.New("MCP vault unavailable")
			}
		}
		servers[found] = mcpServer{server, version}
	}
	d.invalidateMCP(server.Name)
	return d.writeMCP(servers)
}

func (d *DriveService) AIRemoveMCPServer(name string) error {
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	servers, err := d.readMCP()
	if err != nil {
		return err
	}
	for i, s := range servers {
		if s.Name != name {
			continue
		}
		d.invalidateMCP(name)
		if d.vault != nil {
			if d.vault.DeletePassword(mcpKey("token", name, s.URL)) != nil || d.vault.DeletePassword(mcpKey("env", name, "")) != nil {
				return errors.New("MCP vault unavailable")
			}
		}
		return d.writeMCP(append(servers[:i], servers[i+1:]...))
	}
	return errors.New("MCP server not found")
}

func (d *DriveService) AISetMCPSecret(name, secret string) error {
	if len(secret) > 8192 || strings.ContainsAny(secret, "\r\n") {
		return errors.New("invalid MCP token")
	}
	return d.setMCPCredential(name, "token", secret)
}

func (d *DriveService) AISetMCPEnvironment(name, envJSON string) error {
	if envJSON != "" {
		if len(envJSON) > 65536 {
			return errors.New("invalid MCP environment")
		}
		var env map[string]json.RawMessage
		if json.Unmarshal([]byte(envJSON), &env) != nil || env == nil {
			return errors.New("invalid MCP environment")
		}
		for k, raw := range env {
			var v string
			if !mcpEnvName.MatchString(k) || string(raw) == "null" || json.Unmarshal(raw, &v) != nil || strings.ContainsRune(v, 0) {
				return errors.New("invalid MCP environment")
			}
		}
	}
	return d.setMCPCredential(name, "env", envJSON)
}

func (d *DriveService) setMCPCredential(name, kind, value string) error {
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	if d.mcpClosed {
		return errors.New("MCP service closed")
	}
	servers, err := d.readMCP()
	if err != nil {
		return err
	}
	for i, s := range servers {
		if s.Name != name {
			continue
		}
		if kind == "token" && value != "" && strings.HasPrefix(s.URL, "http://") {
			u, _ := url.Parse(s.URL)
			host := u.Hostname()
			ip := net.ParseIP(host)
			if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
				return errors.New("MCP bearer tokens require HTTPS outside localhost")
			}
		}
		if s.Transport == "stdio" && application.System.IsServer() {
			return errors.New("local MCP commands are unavailable in server mode")
		}
		if (kind == "token" && s.Transport != "http") || (kind == "env" && s.Transport != "stdio") {
			return errors.New("credential does not match MCP transport")
		}
		if d.vault == nil {
			return errors.New("MCP vault unavailable")
		}
		version, err := mcpVersion()
		if err != nil {
			return err
		}
		endpoint := ""
		if kind == "token" {
			endpoint = s.URL
		}
		key := mcpKey(kind, name, endpoint)
		servers[i].Version = version
		d.invalidateMCP(name)
		if err := d.writeMCP(servers); err != nil {
			return err
		}
		if value == "" {
			err = d.vault.DeletePassword(key)
		} else {
			err = d.vault.SetPassword(key, value)
		}
		if err != nil {
			return errors.New("MCP vault unavailable")
		}
		return nil
	}
	return errors.New("MCP server not found")
}

func (d *DriveService) mcpBegin(parent context.Context, name string) (context.Context, mcpServer, string, func(), error) {
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	if d.mcpClosed {
		return nil, mcpServer{}, "", nil, errors.New("MCP service closed")
	}
	servers, err := d.readMCP()
	if err != nil {
		return nil, mcpServer{}, "", nil, err
	}
	for _, s := range servers {
		if s.Name != name || !s.Enabled {
			continue
		}
		kind, endpoint := "env", ""
		if s.Transport == "http" {
			kind, endpoint = "token", s.URL
		}
		credential := ""
		if d.vault != nil {
			credential, err = d.vault.Password(mcpKey(kind, name, endpoint))
			if err != nil && !errors.Is(err, ErrNoSavedPassword) {
				return nil, s, "", nil, errors.New("MCP vault unavailable")
			}
		}
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		active := &mcpActive{name: name, cancel: cancel}
		if d.mcpActive == nil {
			d.mcpActive = make(map[*mcpActive]struct{})
		}
		d.mcpActive[active] = struct{}{}
		d.mcpWG.Add(1)
		done := func() { cancel(); d.mcpMu.Lock(); delete(d.mcpActive, active); d.mcpMu.Unlock(); d.mcpWG.Done() }
		return ctx, s, credential, done, nil
	}
	return nil, mcpServer{}, "", nil, errors.New("MCP server not enabled")
}

type mcpAuthTransport struct {
	token string
	base  http.RoundTripper
}

type mcpLimitedBody struct {
	io.Reader
	io.Closer
}

func (t mcpAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.token != "" && req.URL.Scheme != "https" {
		host := req.URL.Hostname()
		ip := net.ParseIP(host)
		if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
			return nil, errors.New("MCP bearer tokens require HTTPS outside localhost")
		}
	}
	copy := req.Clone(req.Context())
	if t.token != "" {
		copy.Header.Set("Authorization", "Bearer "+t.token)
	}
	resp, err := t.base.RoundTrip(copy)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		resp.Body = mcpLimitedBody{Reader: io.LimitReader(resp.Body, mcpMaxBytes+65536), Closer: resp.Body}
	}
	return resp, nil
}

func connectMCP(ctx context.Context, s mcpServer, credential string) (*mcp.ClientSession, error) {
	var transport mcp.Transport
	if s.Transport == "stdio" {
		if application.System.IsServer() {
			return nil, errors.New("local MCP commands are unavailable in server mode")
		}
		cmd := exec.CommandContext(ctx, s.Command, s.Args...)
		cmd.Env = os.Environ()
		if credential != "" {
			var env map[string]string
			if json.Unmarshal([]byte(credential), &env) != nil || env == nil {
				return nil, errors.New("invalid MCP environment")
			}
			for k, v := range env {
				if !mcpEnvName.MatchString(k) || strings.ContainsRune(v, 0) {
					return nil, errors.New("invalid MCP environment")
				}
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
		transport = &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second}
	} else {
		client := &http.Client{Transport: mcpAuthTransport{credential, netproxy.Client().Transport}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("MCP redirects are not allowed") }}
		transport = &mcp.StreamableClientTransport{Endpoint: s.URL, HTTPClient: client, MaxEventSize: mcpMaxBytes + 65536}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "pkp", Version: "1"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, errors.New("MCP connection failed")
	}
	return session, nil
}

func mcpTools(ctx context.Context, session *mcp.ClientSession, s mcpServer) ([]MCPTool, error) {
	out := []MCPTool{}
	cursor := ""
	seenCursor, seenTool := map[string]bool{}, map[string]bool{}
	for range mcpLimit {
		result, err := session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, errors.New("MCP tool discovery failed")
		}
		for _, tool := range result.Tools {
			if tool == nil || tool.Name == "" || len(tool.Name) > 1024 || seenTool[tool.Name] || len(out) >= mcpLimit {
				return nil, errors.New("invalid MCP tool list")
			}
			seenTool[tool.Name] = true
			schema, err := json.Marshal(tool.InputSchema)
			if err != nil || len(schema) > mcpMaxBytes {
				return nil, errors.New("invalid MCP tool schema")
			}
			var obj map[string]any
			if json.Unmarshal(schema, &obj) != nil || obj == nil {
				return nil, errors.New("invalid MCP tool schema")
			}
			definition, err := json.Marshal(tool)
			if err != nil || len(definition) > mcpMaxBytes {
				return nil, errors.New("invalid MCP tool definition")
			}
			id := sha256.Sum256([]byte(s.Name + "\x00" + tool.Name))
			rev := sha256.Sum256(append([]byte(s.Version+"\x00"), definition...))
			out = append(out, MCPTool{Name: "mcp_" + hex.EncodeToString(id[:30]), Server: s.Name, Tool: tool.Name, Description: tool.Description, Schema: string(schema), Revision: hex.EncodeToString(rev[:])})
		}
		if result.NextCursor == "" {
			return out, nil
		}
		if seenCursor[result.NextCursor] {
			return nil, errors.New("invalid MCP pagination")
		}
		seenCursor[result.NextCursor] = true
		cursor = result.NextCursor
	}
	return nil, errors.New("MCP pagination limit exceeded")
}

func (d *DriveService) AIMCPTools(id string) ([]MCPTool, error) {
	parent, finish, err := d.startAICall(id)
	if err != nil {
		return nil, err
	}
	defer finish()
	servers, err := d.AIMCPServers()
	if err != nil {
		return nil, err
	}
	out := []MCPTool{}
	for _, s := range servers {
		if err := parent.Err(); err != nil {
			return nil, err
		}
		if !s.Enabled || (s.Transport == "stdio" && application.System.IsServer()) {
			continue
		}
		ctx, config, credential, done, err := d.mcpBegin(parent, s.Name)
		if err != nil {
			return nil, fmt.Errorf("MCP server %q: %w", s.Name, err)
		}
		session, err := connectMCP(ctx, config, credential)
		if err != nil {
			done()
			return nil, fmt.Errorf("MCP server %q: %w", s.Name, err)
		}
		tools, err := mcpTools(ctx, session, config)
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		_ = session.Close()
		done()
		if err != nil {
			return nil, fmt.Errorf("MCP server %q: %w", s.Name, err)
		}
		if len(out)+len(tools) > mcpLimit {
			return nil, errors.New("too many MCP tools")
		}
		out = append(out, tools...)
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DriveService) AICallMCPTool(id, server, tool, arguments, revision string) (string, error) {
	if len(arguments) > mcpMaxBytes {
		return "", errors.New("MCP arguments too large")
	}
	var args map[string]any
	if json.Unmarshal([]byte(arguments), &args) != nil || args == nil {
		return "", errors.New("MCP arguments must be a JSON object")
	}
	parent, finish, err := d.startAICall(id)
	if err != nil {
		return "", err
	}
	defer finish()
	ctx, config, credential, done, err := d.mcpBegin(parent, server)
	if err != nil {
		return "", err
	}
	defer done()
	session, err := connectMCP(ctx, config, credential)
	if err != nil {
		return "", err
	}
	defer session.Close()
	tools, err := mcpTools(ctx, session, config)
	if err != nil {
		return "", err
	}
	var schemaText string
	for _, t := range tools {
		if t.Tool == tool && t.Revision == revision {
			schemaText = t.Schema
			break
		}
	}
	found := schemaText != ""
	if !found || ctx.Err() != nil {
		return "", errors.New("MCP tool changed or unavailable")
	}
	var schema jsonschema.Schema
	if json.Unmarshal([]byte(schemaText), &schema) != nil {
		return "", errors.New("invalid MCP tool schema")
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return "", errors.New("unsupported MCP tool schema")
	}
	if err := resolved.Validate(args); err != nil {
		return "", errors.New("MCP arguments do not match tool schema")
	}
	if ctx.Err() != nil {
		return "", errors.New("MCP tool changed or unavailable")
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if ctx.Err() != nil {
		return "", errors.New("MCP tool changed or unavailable")
	}
	if err != nil {
		return "", errors.New("MCP tool call failed")
	}
	b, err := json.Marshal(result)
	if err != nil {
		return "", errors.New("invalid MCP tool result")
	}
	if len(b) > mcpMaxBytes {
		return "", errors.New("MCP tool result too large")
	}
	return string(b), nil
}

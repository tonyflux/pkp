package services

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestMCPDiscoveryCallAndRevocation(t *testing.T) {
	var calls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ServerOptions{PageSize: 1})
	for _, name := range []string{"a-b", "a_b"} {
		server.AddTool(&mcp.Tool{Name: name, Description: "test", InputSchema: map[string]any{"type": "object", "required": []string{"value"}, "properties": map[string]any{"value": map[string]any{"type": "string"}}}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
		})
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	vault := &memoryVault{}
	d, _ := newModelService(t, vault)
	config := MCPServerConfig{Name: "example", Transport: "http", URL: httpServer.URL}
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	tools, err := d.AIMCPTools("")
	if err != nil || len(tools) != 0 {
		t.Fatalf("disabled tools: %v %v", tools, err)
	}
	if err := d.AISetMCPSecret(config.Name, "secret-token"); err != nil {
		t.Fatal(err)
	}
	config.Enabled = true
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	tools, err = d.AIMCPTools("")
	if err != nil || len(tools) != 2 {
		t.Fatalf("discovery: %v %v", tools, err)
	}
	if tools[0].Name == tools[1].Name || !strings.HasPrefix(tools[0].Name, "mcp_") {
		t.Fatalf("tool names: %v", tools)
	}
	target := tools[0]
	if _, err := d.AICallMCPTool("bad", target.Server, target.Tool, `{}`, target.Revision); err == nil {
		t.Fatal("missing required argument accepted")
	}
	if _, err := d.AICallMCPTool("bad", target.Server, target.Tool, `{"value":42}`, target.Revision); err == nil {
		t.Fatal("wrong argument type accepted")
	}
	if _, err := d.AICallMCPTool("ok", target.Server, target.Tool, `{"value":"yes"}`, target.Revision); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
	if err := d.AISetMCPSecret(config.Name, "new-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AICallMCPTool("stale", target.Server, target.Tool, `{"value":"yes"}`, target.Revision); err == nil {
		t.Fatal("old credential revision accepted")
	}
	config.Enabled = false
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AICallMCPTool("disabled", target.Server, target.Tool, `{"value":"yes"}`, target.Revision); err == nil {
		t.Fatal("disabled server called")
	}
	file, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), "new-token") || strings.Contains(string(file), "secret-token") {
		t.Fatal("token persisted in config")
	}
	if err := d.AIRemoveMCPServer(config.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Password(mcpKey("token", config.Name, config.URL)); err == nil {
		t.Fatal("token not removed")
	}
}

func TestMCPSelectedServerDiscovery(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "only", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer httpServer.Close()
	d, _ := newModelService(t, &memoryVault{})
	for _, s := range []MCPServerConfig{{Name: "good", Transport: "http", URL: httpServer.URL, Enabled: true}, {Name: "bad", Transport: "http", URL: "http://127.0.0.1:1", Enabled: true}} {
		if err := d.AISetMCPServer(s); err != nil {
			t.Fatal(err)
		}
	}
	tools, err := d.AIMCPServerTools("selected", "good", false, "http")
	if err != nil || len(tools) != 1 || tools[0].Server != "good" {
		t.Fatalf("selected discovery: %v %v", tools, err)
	}
	if _, err := d.AIMCPServerTools("missing", "missing", true, "http"); err == nil {
		t.Fatal("missing server accepted")
	}
}

func TestMCPSelectedDiscoveryTransportChanged(t *testing.T) {
	d, _ := newModelService(t, &memoryVault{})
	config := MCPServerConfig{Name: "changed", Transport: "http", URL: "http://127.0.0.1:1"}
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "started")
	config.Transport, config.URL, config.Command = "stdio", "", "/bin/sh"
	config.Args = []string{"-c", `touch "$1"`, "sh", marker}
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AIMCPServerTools("changed", "changed", true, "http"); err == nil || !strings.Contains(err.Error(), "transport changed") {
		t.Fatalf("expected transport mismatch, got %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("local process started: %v", err)
	}
	if _, err := d.AIMCPServerTools("invalid-transport", "changed", true, ""); err == nil {
		t.Fatal("missing expected transport accepted")
	}
}

func TestMCPSelectedDiscoveryCancellation(t *testing.T) {
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer httpServer.Close()
	defer close(release)
	d, _ := newModelService(t, &memoryVault{})
	if err := d.AISetMCPServer(MCPServerConfig{Name: "slow", Transport: "http", URL: httpServer.URL, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := d.AIMCPServerTools("cancel-mcp", "slow", false, "http"); done <- err }()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not arrive")
	}
	d.AICancel("cancel-mcp")
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled discovery succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("discovery did not cancel")
	}
}

func TestMCPConnectionInitializationCancellation(t *testing.T) {
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer httpServer.Close()
	defer close(release)
	d, _ := newModelService(t, &memoryVault{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := d.connectMCP(ctx, mcpServer{MCPServerConfig: MCPServerConfig{Transport: "http", URL: httpServer.URL}}, "test-token")
		done <- err
	}()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("initialization did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("initialization cancellation: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("initialization did not cancel")
	}
}

func TestMCPDiscoveryDoesNotWaitForStandaloneSSE(t *testing.T) {
	var gets, subscriptions, calls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "tool", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		calls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			gets.Add(1)
			<-r.Context().Done()
			return
		}
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			if strings.Contains(string(body), `"method":"subscriptions/listen"`) {
				subscriptions.Add(1)
			}
			if strings.Contains(string(body), `"method":"server/discover"`) {
				http.Error(w, "unsupported", http.StatusNotFound)
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()
	d, _ := newModelService(t, &memoryVault{})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	config := MCPServerConfig{Name: "silent-sse", Transport: "http", URL: httpServer.URL, Enabled: true}
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPSecret(config.Name, "test-token"); err != nil {
		t.Fatal(err)
	}
	session, err := d.connectMCP(ctx, mcpServer{MCPServerConfig: config}, "test-token")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	tools, err := d.AIMCPServerTools("silent-discover", config.Name, false, "http")
	if err != nil || len(tools) != 1 || tools[0].Tool != "tool" {
		t.Fatalf("tools: %v, %v", tools, err)
	}
	result, err := d.AICallMCPTool("silent-call", config.Name, tools[0].Tool, `{}`, tools[0].Revision)
	if err != nil || !strings.Contains(result, "ok") || calls.Load() != 1 {
		t.Fatalf("call: %q, %v, calls %d", result, err, calls.Load())
	}
	if gets.Load() != 0 || subscriptions.Load() != 0 {
		t.Fatalf("unexpected standalone GETs: %d, subscriptions: %d", gets.Load(), subscriptions.Load())
	}
}

func TestMCPCancelDiscoveryWithUnresponsiveSessionCleanup(t *testing.T) {
	started := make(chan struct{}, 1)
	deleted := make(chan string, 1)
	release := make(chan struct{})
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted <- r.Header.Get("Authorization")
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			if strings.Contains(string(body), `"method":"tools/list"`) {
				started <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-release:
				}
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()
	defer close(release)
	d, _ := newModelService(t, &memoryVault{})
	if err := d.AISetMCPServer(MCPServerConfig{Name: "slow", Transport: "http", URL: httpServer.URL, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPSecret("slow", "test-token"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := d.AIMCPServerTools("cancel-list", "slow", false, "http"); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("tool discovery did not start")
	}
	d.AICancel("cancel-list")
	select {
	case auth := <-deleted:
		if auth != "Bearer test-token" {
			t.Fatalf("cleanup authorization: %q", auth)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("session cleanup did not start")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled discovery succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unresponsive session cleanup blocked cancellation")
	}
}

func TestMCPCancellationCleansUpStatefulSession(t *testing.T) {
	for _, invalidate := range []bool{false, true} {
		name := "cancel"
		if invalidate {
			name = "invalidate"
		}
		t.Run(name, func(t *testing.T) {
			started := make(chan string, 1)
			deleted := make(chan *http.Request, 4)
			release := make(chan struct{}, 1)
			server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			server.AddTool(&mcp.Tool{Name: "slow", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				started <- req.Session.ID()
				select {
				case <-ctx.Done():
				case <-release:
				}
				return &mcp.CallToolResult{}, nil
			})
			handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					deleted <- r.Clone(context.Background())
				}
				handler.ServeHTTP(w, r)
			}))
			defer httpServer.Close()
			defer close(release)
			d, _ := newModelService(t, &memoryVault{})
			config := MCPServerConfig{Name: "slow", Transport: "http", URL: httpServer.URL, Enabled: true}
			if err := d.AISetMCPServer(config); err != nil {
				t.Fatal(err)
			}
			if err := d.AISetMCPSecret(config.Name, "test-token"); err != nil {
				t.Fatal(err)
			}
			tools, err := d.AIMCPServerTools("discover", config.Name, false, "http")
			if err != nil || len(tools) != 1 {
				t.Fatalf("discovery: %v %v", tools, err)
			}
			// Discard discovery's session termination before observing the tool call.
			select {
			case <-deleted:
			case <-time.After(5 * time.Second):
				t.Fatal("discovery session was not terminated")
			}
			done := make(chan error, 1)
			go func() {
				_, err := d.AICallMCPTool("in-flight", config.Name, tools[0].Tool, `{}`, tools[0].Revision)
				done <- err
			}()
			var sessionID string
			select {
			case sessionID = <-started:
				if sessionID == "" {
					t.Fatal("tool call has no stateful session")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("tool call did not start")
			}
			if invalidate {
				config.Enabled = false
				if err := d.AISetMCPServer(config); err != nil {
					t.Fatal(err)
				}
			} else {
				d.AICancel("in-flight")
			}
			release <- struct{}{}
			select {
			case req := <-deleted:
				if req.Header.Get("Mcp-Session-Id") != sessionID || req.Header.Get("Authorization") != "Bearer test-token" {
					t.Fatalf("wrong cleanup session or credentials: %v", req.Header)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancelled session was not terminated")
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cancelled tool call succeeded")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("tool call did not cancel")
			}
		})
	}
}

type mcpTestRoundTripper func(*http.Request) (*http.Response, error)

func (f mcpTestRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestMCPTransportCancellationBoundaries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var sent int
	transport := mcpAuthTransport{ctx: ctx, base: mcpTestRoundTripper(func(req *http.Request) (*http.Response, error) {
		sent++
		deadline, ok := req.Context().Deadline()
		if !ok || time.Until(deadline) > time.Second {
			t.Error("cleanup request is not bounded")
		}
		return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header), Body: http.NoBody}, nil
	})}
	for _, tc := range []struct {
		method, body string
		cleanup      bool
	}{
		{http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, false},
		{http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"notifications/cancelled"}`, false},
		{http.MethodGet, "", false},
		{http.MethodPost, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`, false},
		{http.MethodDelete, "", true},
	} {
		req, err := http.NewRequest(tc.method, "http://localhost/mcp", strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := transport.RoundTrip(req)
		if tc.cleanup {
			if err != nil {
				t.Fatalf("cleanup %s: %v", tc.method, err)
			}
			resp.Body.Close()
		} else if err != context.Canceled {
			t.Fatalf("ordinary request after cancellation: %v", err)
		}
	}
	if sent != 1 {
		t.Fatalf("sent %d requests, want 1 cleanup request", sent)
	}
}

func TestMCPStdioLifecycle(t *testing.T) {
	if os.Getenv("PKP_MCP_TEST_SERVER") == "1" {
		server := mcp.NewServer(&mcp.Implementation{Name: "stdio-test", Version: "1"}, nil)
		server.AddTool(&mcp.Tool{Name: "echo", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string"}}}}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "stdio-result"}}}, nil
		})
		if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
			os.Exit(1)
		}
		return
	}
	d, _ := newModelService(t, &memoryVault{})
	server := MCPServerConfig{Name: "stdio", Transport: "stdio", Command: os.Args[0], Args: []string{"-test.run=^TestMCPStdioLifecycle$"}, Enabled: true}
	if err := d.AISetMCPServer(server); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPEnvironment("stdio", `{"PKP_MCP_TEST_SERVER":"1"}`); err != nil {
		t.Fatal(err)
	}
	server.Enabled = false
	if err := d.AISetMCPServer(server); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AIMCPServerTools("disabled", "stdio", false, "stdio"); err == nil {
		t.Fatal("disabled server discovered without permission")
	}
	if tools, err := d.AIMCPServerTools("explicit", "stdio", true, "stdio"); err != nil || len(tools) != 1 {
		t.Fatalf("explicit disabled discovery: %v %v", tools, err)
	}
	server.Enabled = true
	if err := d.AISetMCPServer(server); err != nil {
		t.Fatal(err)
	}
	tools, err := d.AIMCPTools("stdio-discovery")
	if err != nil || len(tools) != 1 {
		t.Fatalf("discovery: %v %v", tools, err)
	}
	result, err := d.AICallMCPTool("stdio-call", "stdio", "echo", `{"value":"hi"}`, tools[0].Revision)
	if err != nil || !strings.Contains(result, "stdio-result") {
		t.Fatalf("call: %q %v", result, err)
	}
}
func TestMCPCreateDoesNotOverwriteExistingOrAttachCredentials(t *testing.T) {
	vault := &memoryVault{}
	d, _ := newModelService(t, vault)
	original := MCPServerConfig{Name: "remote", Transport: "http", URL: "https://example.com/mcp"}
	if err := d.AICreateMCPServer(original); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPSecret(original.Name, "secret"); err != nil {
		t.Fatal(err)
	}
	replacement := original
	replacement.URL = "https://other.example/mcp"
	if err := d.AICreateMCPServer(replacement); err == nil {
		t.Fatal("duplicate creation overwrote an existing server")
	}
	servers, err := d.AIMCPServers()
	if err != nil || len(servers) != 1 || servers[0].URL != original.URL || !servers[0].HasSecret {
		t.Fatalf("existing server or credential changed: %+v, %v", servers, err)
	}
	if err := vault.SetPassword(mcpKey("token", "orphan", original.URL), "orphan-secret"); err != nil {
		t.Fatal(err)
	}
	orphan := original
	orphan.Name = "orphan"
	if err := d.AICreateMCPServer(orphan); err == nil {
		t.Fatal("created a server with an orphan credential")
	}
	if value, err := vault.Password(mcpKey("token", "orphan", original.URL)); err != nil || value != "orphan-secret" {
		t.Fatal("orphan credential changed")
	}
}

func TestMCPEnvironmentAndEndpointBinding(t *testing.T) {
	vault := &memoryVault{}
	d, _ := newModelService(t, vault)
	stdio := MCPServerConfig{Name: "local", Transport: "stdio", Command: "server"}
	if err := d.AISetMCPServer(stdio); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{`null`, `[]`, `{"bad=name":"x"}`, `{"OK":1}`} {
		if err := d.AISetMCPEnvironment("local", invalid); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	if err := d.AISetMCPEnvironment("local", `{"TOKEN":"private"}`); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), "private") {
		t.Fatal("environment persisted in config")
	}
	if err := d.AISetMCPEnvironment("local", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Password(mcpKey("env", "local", "")); err == nil {
		t.Fatal("environment not cleared")
	}
	remote := MCPServerConfig{Name: "remote", Transport: "http", URL: "https://example.com/mcp"}
	if err := d.AISetMCPServer(remote); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPSecret("remote", "secret"); err != nil {
		t.Fatal(err)
	}
	oldURL := remote.URL
	remote.URL = "https://other.example/mcp"
	if err := d.AISetMCPServer(remote); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Password(mcpKey("token", "remote", oldURL)); err == nil {
		t.Fatal("old endpoint token not removed")
	}
	servers, err := d.AIMCPServers()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range servers {
		if s.Name == "remote" && s.HasSecret {
			t.Fatal("token transferred to new endpoint")
		}
	}
	remote.URL = "https://user:password@example.com/mcp"
	if err := d.AISetMCPServer(remote); err == nil {
		t.Fatal("URL credentials accepted")
	}
	remote.URL = "http://example.com/mcp"
	if err := d.AISetMCPServer(remote); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPSecret("remote", "secret"); err == nil {
		t.Fatal("token accepted over insecure remote HTTP")
	}
}

func TestMCPTransportSwitchClearsCredentials(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("local MCP servers are unavailable in server mode")
	}
	vault := &memoryVault{}
	d, _ := newModelService(t, vault)
	if err := d.AISetMCPServer(MCPServerConfig{Name: "switch", Transport: "stdio", Command: "server"}); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPEnvironment("switch", `{"API_KEY":"secret"}`); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPServer(MCPServerConfig{Name: "switch", Transport: "http", URL: "https://example.com/mcp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Password(mcpKey("env", "switch", "")); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("stdio environment credential not cleared on transport switch")
	}
	servers, err := d.AIMCPServers()
	if err != nil || len(servers) != 1 || servers[0].HasEnvironment || servers[0].HasSecret {
		t.Fatalf("unexpected server state after transport switch: %+v %v", servers, err)
	}
	if err := d.AISetMCPSecret("switch", "token"); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPServer(MCPServerConfig{Name: "switch", Transport: "stdio", Command: "server"}); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Password(mcpKey("token", "switch", "https://example.com/mcp")); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("http token credential not cleared on transport switch")
	}
}

func TestMCPCredentialEdgeCasesAndClosedRemove(t *testing.T) {
	vault := &memoryVault{}
	d, _ := newModelService(t, vault)
	remote := MCPServerConfig{Name: "upper", Transport: "http", URL: "HTTP://example.com/mcp"}
	if err := d.AISetMCPServer(remote); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPSecret("upper", "secret"); err == nil || !strings.Contains(err.Error(), "HTTPS outside localhost") {
		t.Fatalf("expected HTTPS error for uppercase HTTP scheme, got: %v", err)
	}
	remote.URL = "https://example.com/mcp"
	if err := d.AISetMCPServer(remote); err != nil {
		t.Fatal(err)
	}
	for _, padded := range []string{" secret", "secret ", " "} {
		if err := d.AISetMCPSecret("upper", padded); err == nil {
			t.Fatalf("whitespace-padded token %q accepted", padded)
		}
	}
	if !application.System.IsServer() {
		if err := d.AISetMCPServer(MCPServerConfig{Name: "local", Transport: "stdio", Command: "server"}); err != nil {
			t.Fatal(err)
		}
		if err := d.AISetMCPEnvironment("local", `{"A":"1"}`); err != nil {
			t.Fatal(err)
		}
		if err := d.AISetMCPEnvironment("local", `{}`); err != nil {
			t.Fatal(err)
		}
		servers, err := d.AIMCPServers()
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range servers {
			if s.Name == "local" && s.HasEnvironment {
				t.Fatal("empty object env left HasEnvironment=true")
			}
		}
	}
	d.closeMCP()
	if err := d.AIRemoveMCPServer("upper"); err == nil {
		t.Fatal("remove succeeded after closeMCP")
	}
}

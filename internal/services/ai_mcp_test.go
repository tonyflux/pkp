package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
	tools, err := d.AIMCPTools("stdio-discovery")
	if err != nil || len(tools) != 1 {
		t.Fatalf("discovery: %v %v", tools, err)
	}
	result, err := d.AICallMCPTool("stdio-call", "stdio", "echo", `{"value":"hi"}`, tools[0].Revision)
	if err != nil || !strings.Contains(result, "stdio-result") {
		t.Fatalf("call: %q %v", result, err)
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

//go:build server

package services

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestAIExtensionsServerRejectHostAccess(t *testing.T) {
	d := &DriveService{configDir: t.TempDir()}
	local := MCPServerConfig{Name: "local", Transport: "stdio", Command: "echo", Enabled: true}
	if err := d.AISetMCPServer(local); err == nil {
		t.Fatal("server mode accepted a local MCP command")
	}
	if _, err := connectMCP(context.Background(), mcpServer{MCPServerConfig: local}, ""); err == nil {
		t.Fatal("server mode started a local MCP command")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "private"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "private", "SKILL.md"), []byte("---\nname: private\ndescription: private\n---\nsecret"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetAISkillsPath(root); err == nil {
		t.Fatal("server mode accepted a host skills directory")
	}
	if _, err := d.AIReadSkill("private", ""); err == nil {
		t.Fatal("server mode exposed a host skill")
	}
}

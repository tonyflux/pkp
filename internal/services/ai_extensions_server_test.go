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
	if _, err := d.AIImportMCPServers(`{"mcpServers":{"local":{"command":"echo"}}}`); err == nil {
		t.Fatal("server mode imported a local MCP command")
	}
	if _, err := d.connectMCP(context.Background(), mcpServer{MCPServerConfig: local}, ""); err == nil {
		t.Fatal("server mode started a local MCP command")
	}
	if err := d.AIAuthorizeMCP("auth", "remote", "v1", "", nil, ""); err == nil {
		t.Fatal("server mode allowed desktop OAuth")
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
	if _, err := d.SetAISkillsPath(""); err == nil {
		t.Fatal("server mode accepted an empty skills directory")
	}
	if _, err := d.SetAISkillsDefaultPath(); err == nil {
		t.Fatal("server mode set a default host skills directory")
	}
	if _, err := d.AIReadSkill("private", ""); err == nil {
		t.Fatal("server mode exposed a host skill")
	}
	if _, err := d.AIRunSkillScript("run", "private", "scripts/run.sh", nil); err == nil {
		t.Fatal("server mode ran a host skill script")
	}
	if _, err := d.SetAISkillEnabled("private", true); err == nil {
		t.Fatal("server mode enabled a host skill")
	}
	if _, err := d.AIPrepareSkillRemoval("private", root); err == nil {
		t.Fatal("server mode prepared removal of a host skill")
	}
	if _, err := d.AITrashSkill("token"); err == nil {
		t.Fatal("server mode removed a host skill")
	}
	if _, err := d.AISkillCatalogReadFile("token", "SKILL.md"); err == nil {
		t.Fatal("server mode read a previewed skill")
	}
	if _, err := d.AISkillCatalogSearch("server", "design"); err == nil {
		t.Fatal("server mode accepted a skill catalog search")
	}
	if _, err := d.AISkillCatalogSource("server", "owner/repo"); err == nil {
		t.Fatal("server mode accepted a skill catalog source")
	}
	if _, err := d.AISkillCatalogPreview("server", "owner/repo", "skill", "github"); err == nil {
		t.Fatal("server mode accepted a skill catalog preview")
	}
	if _, err := d.AISkillCatalogInstall("token"); err == nil {
		t.Fatal("server mode accepted a skill catalog installation")
	}
}

package services

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestMCPServerInfoVersionChanges(t *testing.T) {
	d := &DriveService{configDir: t.TempDir(), vault: &memoryVault{}}
	config := MCPServerConfig{Name: "remote", Transport: "http", URL: "https://example.com"}
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	readVersion := func() string {
		t.Helper()
		servers, err := d.AIMCPServers()
		if err != nil || len(servers) != 1 || servers[0].Version == "" {
			t.Fatalf("servers: %+v %v", servers, err)
		}
		return servers[0].Version
	}
	first := readVersion()
	if err := d.AISetMCPSecret("remote", "token"); err != nil {
		t.Fatal(err)
	}
	second := readVersion()
	if second == first {
		t.Fatal("credential change kept version")
	}
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	third := readVersion()
	if third == second {
		t.Fatal("configuration save kept version")
	}
	if err := d.AIRemoveMCPServer("remote"); err != nil {
		t.Fatal(err)
	}
	if err := d.AISetMCPServer(config); err != nil {
		t.Fatal(err)
	}
	if readVersion() == third {
		t.Fatal("recreated server kept version")
	}
}
func TestMCPImportPreviewIsSafeAndReadOnly(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("local MCP servers are unavailable in server mode")
	}
	d := &DriveService{configDir: t.TempDir(), vault: &memoryVault{}}
	raw := `{"mcpServers":{"local":{"command":"/private/bin/server","args":["--key","private-arg"],"env":{"KEY":"•"}},"remote":{"url":"https://example.com/private-path","headers":{"Authorization":"Bearer private-token"}}}}`
	got, err := d.AIPreviewMCPServers(raw)
	want := []MCPImportPreview{
		{Name: "local", Transport: "stdio", Executable: "server", ArgumentCount: 2, HasCredential: true},
		{Name: "remote", Transport: "http", Origin: "https://example.com", HasCredential: true},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("preview: %+v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(d.configDir, mcpFile)); !os.IsNotExist(err) {
		t.Fatal("preview wrote configuration")
	}
	if _, err := d.vault.Password(mcpKey("token", "remote", "https://example.com/private-path")); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("preview wrote credentials")
	}
	if _, err := d.AIPreviewMCPServers(`{"remote":{"url":"https://example.com","headers":{"Authorization":"Bearer secret"},"unsupported":"private"}}`); err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe or missing validation error: %v", err)
	}
}

func TestMCPImportMixedDisabledAndPrivate(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("local MCP servers are unavailable in server mode")
	}
	vault := &memoryVault{}
	d, _ := newModelService(t, vault)
	marker := filepath.Join(t.TempDir(), "executed")
	raw := `{"mcpServers":{"local":{"command":"sh","args":["-c","touch ` + marker + `"],"env":{"KEY":"private-env"}},"remote":{"type":"streamable-http","url":"https://example.com/mcp","headers":{"Authorization":"Bearer private-token"}}}}`
	names, err := d.AIImportMCPServers(raw)
	if err != nil || !reflect.DeepEqual(names, []string{"local", "remote"}) {
		t.Fatalf("import: %v %v", names, err)
	}
	servers, err := d.AIMCPServers()
	if err != nil || len(servers) != 2 {
		t.Fatalf("servers: %v %v", servers, err)
	}
	for _, server := range servers {
		if server.Enabled || (server.Name == "local" && !server.HasEnvironment) || (server.Name == "remote" && !server.HasSecret) {
			t.Fatalf("unexpected server: %+v", server)
		}
	}
	if value, _ := vault.Password(mcpKey("env", "local", "")); value != `{"KEY":"private-env"}` {
		t.Fatal("environment not stored")
	}
	if value, _ := vault.Password(mcpKey("token", "remote", "https://example.com/mcp")); value != "private-token" {
		t.Fatal("token not stored")
	}
	data, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private-env") || strings.Contains(string(data), "private-token") {
		t.Fatal("credentials in config")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("import executed command")
	}
}

func TestMCPImportEmptyEnvironmentAndMissingVault(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("local MCP servers are unavailable in server mode")
	}
	d := &DriveService{configDir: t.TempDir(), vault: &memoryVault{}}
	if _, err := d.AIImportMCPServers(`{"empty":{"command":"server","env":{}}}`); err != nil {
		t.Fatal(err)
	}
	servers, err := d.AIMCPServers()
	if err != nil || len(servers) != 1 || servers[0].HasEnvironment {
		t.Fatalf("empty environment: %+v %v", servers, err)
	}
	withoutVault := &DriveService{configDir: t.TempDir()}
	if _, err := withoutVault.AIImportMCPServers(`{"remote":{"url":"https://example.com/mcp"}}`); err == nil {
		t.Fatal("import accepted without a vault to detect existing credentials")
	}
	if _, err := os.Stat(filepath.Join(withoutVault.configDir, mcpFile)); !os.IsNotExist(err) {
		t.Fatal("configuration persisted without a vault")
	}
}

func TestMCPImportConflictsAreAtomic(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("local MCP servers are unavailable in server mode")
	}
	vault := &memoryVault{}
	d, _ := newModelService(t, vault)
	if err := d.AISetMCPServer(MCPServerConfig{Name: "old", Transport: "http", URL: "https://old.example"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.AIImportMCPServers(`{"new":{"url":"https://new.example","headers":{"Authorization":"Bearer secret"}},"old":{"url":"https://other.example"}}`); err == nil {
		t.Fatal("existing name accepted")
	}
	after, err := os.ReadFile(filepath.Join(d.configDir, mcpFile))
	if err != nil || string(after) != string(before) {
		t.Fatal("configuration changed on conflict")
	}
	if _, err := vault.Password(mcpKey("token", "new", "https://new.example")); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("credential written on conflict")
	}
	key := mcpKey("env", "orphan", "")
	if err := vault.SetPassword(key, "preserve"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AIImportMCPServers(`{"orphan":{"command":"server","env":{"A":"replacement"}}}`); err == nil {
		t.Fatal("orphan credential replaced")
	}
	if value, _ := vault.Password(key); value != "preserve" {
		t.Fatal("orphan credential changed")
	}
}

func TestMCPImportRejectsInvalid(t *testing.T) {
	cases := []string{
		`null`, `{}`, `{"mcpServers":null}`, `{"mcpServers":{},"extra":{}}`,
		`{"x":{"command":"a"},"x":{"command":"b"}}`, `{"x":{"command":"a","command":"b"}}`,
		`{"x":{"command":"a","env":{"A":"1","A":"2"}}}`, `{"x":{"command":"a","args":[null]}}`,
		`{"x":{"command":"a","enabled":true}}`, `{"x":{"command":"a","extra":"private-value"}}`,
		`{"x":{"type":"sse","url":"https://example.com"}}`, `{"x":{"type":"stdio","url":"https://example.com","command":"a"}}`,
		`{"x":{"url":"https://example.com","args":[]}}`, `{"x":{"command":"a","env":{"BAD-NAME":"secret"}}}`,
		`{"x":{"url":"https://example.com","headers":{"X-Secret":"private-value"}}}`,
		`{"x":{"url":"https://example.com","headers":{"Authorization":"Bearer x","authorization":"Bearer y"}}}`,
		`{"x":{"url":"http://example.com","headers":{"Authorization":"Bearer private-value"}}}`,
		`{"x":{"url":"https://example.com?key=private-value"}}`, `{"x":{"command":"a"}} trailing`,
		"{\"x\":{\"command\":\"a\",\"env\":{\"KEY\":\"" + string([]byte{0xff}) + "\"}}}",
		strings.Repeat("[", 9) + "0" + strings.Repeat("]", 9),
		strings.Repeat(" ", mcpMaxBytes+1),
	}
	for i, raw := range cases {
		if application.System.IsServer() && strings.Contains(raw, `"command"`) {
			continue
		}
		t.Run(string(rune('A'+i)), func(t *testing.T) {
			d, _ := newModelService(t, &memoryVault{})
			_, err := d.AIImportMCPServers(raw)
			if err == nil {
				t.Fatal("invalid import accepted")
			}
			if strings.Contains(err.Error(), "private-value") {
				t.Fatal("error exposed input")
			}
			servers, err := d.AIMCPServers()
			if err != nil || len(servers) != 0 {
				t.Fatal("invalid import mutated configuration")
			}
		})
	}
}

type mcpImportFailVault struct {
	memoryVault
	failSet    bool
	failDelete bool
}

func (v *mcpImportFailVault) SetPassword(key, value string) error {
	if err := v.memoryVault.SetPassword(key, value); err != nil {
		return err
	}
	if v.failSet {
		return errors.New("write failure")
	}
	return nil
}

func (v *mcpImportFailVault) DeletePassword(key string) error {
	if v.failDelete {
		return errors.New("delete failure")
	}
	return v.memoryVault.DeletePassword(key)
}

type mcpImportConfigFailVault struct {
	memoryVault
	configPath string
}

func (v *mcpImportConfigFailVault) SetPassword(key, value string) error {
	if err := v.memoryVault.SetPassword(key, value); err != nil {
		return err
	}
	return os.Mkdir(v.configPath, 0700)
}

func TestMCPImportVaultFailures(t *testing.T) {
	for _, failDelete := range []bool{false, true} {
		vault := &mcpImportFailVault{failSet: true, failDelete: failDelete}
		d, _ := newModelService(t, vault)
		_, err := d.AIImportMCPServers(`{"remote":{"url":"https://example.com","headers":{"Authorization":"Bearer secret"}}}`)
		if err == nil || strings.Contains(err.Error(), "secret") || (failDelete && !strings.Contains(err.Error(), "cleanup failed")) {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, err := os.Stat(filepath.Join(d.configDir, mcpFile)); !os.IsNotExist(err) {
			t.Fatal("configuration persisted on vault failure")
		}
		_, err = vault.Password(mcpKey("token", "remote", "https://example.com"))
		if !failDelete && !errors.Is(err, ErrNoSavedPassword) {
			t.Fatal("failed write not cleaned up")
		}
	}
}

func TestMCPImportConfigFailureCleansCredentials(t *testing.T) {
	vault := &mcpImportConfigFailVault{}
	d, _ := newModelService(t, vault)
	vault.configPath = filepath.Join(d.configDir, mcpFile)
	if _, err := d.AIImportMCPServers(`{"remote":{"url":"https://example.com","headers":{"Authorization":"Bearer secret"}}}`); err == nil {
		t.Fatal("config write failure accepted")
	}
	if _, err := vault.Password(mcpKey("token", "remote", "https://example.com")); !errors.Is(err, ErrNoSavedPassword) {
		t.Fatal("credential not cleaned up")
	}
}

func TestMCPImportEmptyHeadersAndCamelCaseStreamableHttp(t *testing.T) {
	d := &DriveService{configDir: t.TempDir(), vault: &memoryVault{}}
	raw := `{"mcpServers":{"remote":{"type":"streamableHttp","url":"https://example.com/mcp","headers":{}}}}`
	preview, err := d.AIPreviewMCPServers(raw)
	want := []MCPImportPreview{{Name: "remote", Transport: "http", Origin: "https://example.com", HasCredential: false}}
	if err != nil || !reflect.DeepEqual(preview, want) {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	names, err := d.AIImportMCPServers(raw)
	if err != nil || !reflect.DeepEqual(names, []string{"remote"}) {
		t.Fatalf("import: %v %v", names, err)
	}
}

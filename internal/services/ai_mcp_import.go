package services

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type mcpImportEntry struct {
	server      MCPServerConfig
	environment string
	token       string
}

// An import only needs its object, server, and credential fields.
const mcpImportDepthLimit = 8

// checkMCPImportJSON rejects duplicate keys at every level before unmarshalling maps.
func checkMCPImportJSON(dec *json.Decoder, depth int) error {
	if depth > mcpImportDepthLimit {
		return errors.New("invalid MCP import JSON")
	}
	token, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return errors.New("duplicate MCP import key")
			}
			seen[name] = true
			if err := checkMCPImportJSON(dec, depth+1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	case '[':
		for dec.More() {
			if err := checkMCPImportJSON(dec, depth+1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	default:
		return errors.New("invalid MCP import JSON")
	}
}

func mcpImportObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var result map[string]json.RawMessage
	if json.Unmarshal(raw, &result) != nil || result == nil {
		return nil, errors.New("invalid MCP import object")
	}
	return result, nil
}

func mcpImportString(raw json.RawMessage) (string, error) {
	var value string
	if string(raw) == "null" || json.Unmarshal(raw, &value) != nil {
		return "", errors.New("invalid MCP import field")
	}
	return value, nil
}

func parseMCPImport(raw string) ([]mcpImportEntry, error) {
	if len(raw) > mcpMaxBytes || len(raw) == 0 || !utf8.ValidString(raw) {
		return nil, errors.New("invalid MCP import size")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	if checkMCPImportJSON(dec, 0) != nil {
		return nil, errors.New("invalid MCP import JSON")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("invalid MCP import JSON")
	}
	root, err := mcpImportObject(json.RawMessage(raw))
	if err != nil {
		return nil, err
	}
	if wrapped, ok := root["mcpServers"]; ok {
		if len(root) != 1 {
			return nil, errors.New("unsupported MCP import format")
		}
		root, err = mcpImportObject(wrapped)
		if err != nil {
			return nil, err
		}
	}
	if len(root) == 0 || len(root) > mcpLimit {
		return nil, errors.New("invalid MCP import server count")
	}
	names := make([]string, 0, len(root))
	for name := range root {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]mcpImportEntry, 0, len(names))
	for _, name := range names {
		fields, err := mcpImportObject(root[name])
		if err != nil {
			return nil, err
		}
		entry := mcpImportEntry{server: MCPServerConfig{Name: name}}
		var transport string
		for field, value := range fields {
			switch field {
			case "type":
				transport, err = mcpImportString(value)
			case "command":
				entry.server.Command, err = mcpImportString(value)
			case "url":
				entry.server.URL, err = mcpImportString(value)
			case "args":
				var args []json.RawMessage
				if string(value) == "null" || json.Unmarshal(value, &args) != nil {
					err = errors.New("invalid MCP arguments")
				} else {
					entry.server.Args = make([]string, 0, len(args))
					for _, arg := range args {
						var parsed string
						parsed, err = mcpImportString(arg)
						if err != nil {
							break
						}
						entry.server.Args = append(entry.server.Args, parsed)
					}
				}
			case "enabled":
				var enabled bool
				if string(value) == "null" || json.Unmarshal(value, &enabled) != nil || enabled {
					err = errors.New("imported MCP servers must be disabled")
				}
			case "env":
				var env map[string]json.RawMessage
				env, err = mcpImportObject(value)
				if err == nil && len(value) > 65536 {
					err = errors.New("invalid MCP environment")
				}
				for key, item := range env {
					v, e := mcpImportString(item)
					if e != nil || !mcpEnvName.MatchString(key) || strings.ContainsRune(v, 0) {
						err = errors.New("invalid MCP environment")
						break
					}
				}
				if err == nil && len(env) > 0 {
					entry.environment = string(value)
				}
			case "headers":
				var headers map[string]json.RawMessage
				headers, err = mcpImportObject(value)
				if err == nil {
					if len(headers) > 1 {
						err = errors.New("unsupported MCP headers")
					} else if len(headers) == 1 {
						for key, item := range headers {
							var auth string
							auth, err = mcpImportString(item)
							if err != nil || !strings.EqualFold(key, "Authorization") || len(auth) <= 7 || !strings.EqualFold(auth[:7], "Bearer ") {
								err = errors.New("unsupported MCP headers")
								break
							}
							entry.token = auth[7:]
							if strings.TrimSpace(entry.token) != entry.token || len(entry.token) > 8192 || strings.ContainsAny(entry.token, "\r\n") {
								err = errors.New("invalid MCP bearer token")
							}
						}
					}
				}
			default:
				err = errors.New("unsupported MCP import field")
			}
			if err != nil {
				return nil, err
			}
		}
		_, command := fields["command"]
		_, args := fields["args"]
		_, env := fields["env"]
		_, endpoint := fields["url"]
		_, headers := fields["headers"]
		switch transport {
		case "":
			if _, explicit := fields["type"]; explicit {
				return nil, errors.New("unsupported MCP transport")
			}
			if endpoint {
				transport = "http"
			} else {
				transport = "stdio"
			}
		case "stdio":
		case "http", "streamable-http", "streamableHttp":
			transport = "http"
		default:
			return nil, errors.New("unsupported MCP transport")
		}
		if (transport == "stdio" && (endpoint || headers)) || (transport == "http" && (command || args || env)) {
			return nil, errors.New("conflicting MCP transport fields")
		}
		entry.server.Transport = transport
		if err := validateMCP(entry.server); err != nil {
			return nil, err
		}
		if transport == "stdio" && application.System.IsServer() {
			return nil, errors.New("local MCP commands are unavailable in server mode")
		}
		if entry.token != "" && !mcpAllowsBearerURL(entry.server.URL) {
			return nil, errors.New("MCP bearer tokens require HTTPS outside localhost")
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

type MCPImportPreview struct {
	Name          string `json:"name"`
	Transport     string `json:"transport"`
	Executable    string `json:"executable"`
	Origin        string `json:"origin"`
	ArgumentCount int    `json:"argumentCount"`
	HasCredential bool   `json:"hasCredential"`
}

func (d *DriveService) AIPreviewMCPServers(raw string) ([]MCPImportPreview, error) {
	entries, err := parseMCPImport(raw)
	if err != nil {
		return nil, err
	}
	preview := make([]MCPImportPreview, 0, len(entries))
	for _, entry := range entries {
		server := entry.server
		item := MCPImportPreview{Name: server.Name, Transport: server.Transport, ArgumentCount: len(server.Args), HasCredential: entry.environment != "" || entry.token != ""}
		if server.Transport == "stdio" {
			item.Executable = path.Base(strings.ReplaceAll(server.Command, `\`, "/"))
		} else {
			u, _ := url.Parse(server.URL)
			item.Origin = u.Scheme + "://" + u.Host
		}
		preview = append(preview, item)
	}
	return preview, nil
}

func (d *DriveService) AIImportMCPServers(raw string) ([]string, error) {
	entries, err := parseMCPImport(raw)
	if err != nil {
		return nil, err
	}
	d.mcpMu.Lock()
	defer d.mcpMu.Unlock()
	if d.mcpClosed {
		return nil, errors.New("MCP service closed")
	}
	servers, err := d.readMCP()
	if err != nil {
		return nil, err
	}
	if len(servers)+len(entries) > mcpLimit {
		return nil, errors.New("too many MCP servers")
	}
	existing := make(map[string]bool, len(servers))
	for _, server := range servers {
		existing[server.Name] = true
	}
	if d.vault == nil {
		return nil, errors.New("MCP vault unavailable")
	}
	names := make([]string, 0, len(entries))
	type credential struct{ key, value string }
	credentials := make([]credential, 0, len(entries))
	for _, entry := range entries {
		if existing[entry.server.Name] {
			return nil, errors.New("MCP server name already exists: " + entry.server.Name)
		}
		// An orphan credential would otherwise become attached to the imported server.
		for _, key := range []string{mcpKey("env", entry.server.Name, ""), mcpKey("token", entry.server.Name, entry.server.URL), mcpKey("oauth", entry.server.Name, entry.server.URL)} {
			found, err := d.mcpVaultExists(key)
			if err != nil {
				return nil, err
			}
			if found {
				return nil, errors.New("MCP credential already exists for " + entry.server.Name)
			}
		}
		version, err := mcpVersion()
		if err != nil {
			return nil, err
		}
		servers = append(servers, mcpServer{entry.server, version})
		names = append(names, entry.server.Name)
		if entry.environment != "" {
			credentials = append(credentials, credential{mcpKey("env", entry.server.Name, ""), entry.environment})
		}
		if entry.token != "" {
			credentials = append(credentials, credential{mcpKey("token", entry.server.Name, entry.server.URL), entry.token})
		}
	}
	data, err := json.Marshal(servers)
	if err != nil || len(data) > mcpMaxBytes {
		return nil, errors.New("MCP configuration too large")
	}
	stored := make([]string, 0, len(credentials))
	cleanup := func() bool {
		failed := false
		for _, key := range stored {
			if d.vault.DeletePassword(key) != nil {
				failed = true
			}
		}
		return failed
	}
	for _, c := range credentials {
		stored = append(stored, c.key)
		if d.vault.SetPassword(c.key, c.value) != nil {
			if cleanup() {
				return nil, errors.New("MCP vault write failed; credential cleanup failed")
			}
			return nil, errors.New("MCP vault unavailable")
		}
	}
	if err := d.writeMCP(servers); err != nil {
		if cleanup() {
			return nil, errors.New("MCP configuration write failed; credential cleanup failed")
		}
		return nil, errors.New("MCP configuration write failed")
	}
	return names, nil
}

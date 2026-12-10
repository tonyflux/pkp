package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tonyflux/pkp/internal/netproxy"
	"github.com/wailsapp/wails/v3/pkg/application"
)

var aiSkillExecTimeout = 60 * time.Second

const (
	aiSkillExecOutputLimit = 64 * 1024
	aiSkillExecMaxArgs     = 64
	aiSkillExecMaxArgLen   = 8192
)

type aiSkillExecResult struct {
	ExitCode  int    `json:"exitCode"`
	Stdout    string `json:"stdout,omitempty"`
	Stderr    string `json:"stderr,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type skillOutputBudget struct {
	mu        sync.Mutex
	remaining int
	truncated bool
}

type skillOutputWriter struct {
	budget *skillOutputBudget
	buf    bytes.Buffer
}

func (w *skillOutputWriter) Write(p []byte) (int, error) {
	w.budget.mu.Lock()
	if w.budget.remaining > 0 {
		take := min(len(p), w.budget.remaining)
		w.buf.Write(p[:take])
		w.budget.remaining -= take
		if take < len(p) {
			w.budget.truncated = true
		}
	} else if len(p) > 0 {
		w.budget.truncated = true
	}
	w.budget.mu.Unlock()
	return len(p), nil
}

var skillSafeEnvKeys = map[string]bool{
	"PATH":               true,
	"HOME":               true,
	"USER":               true,
	"LOGNAME":            true,
	"LANG":               true,
	"LC_ALL":             true,
	"LC_CTYPE":           true,
	"TMPDIR":             true,
	"TEMP":               true,
	"TMP":                true,
	"TERM":               true,
	"SSL_CERT_FILE":      true,
	"SSL_CERT_DIR":       true,
	"REQUESTS_CA_BUNDLE": true,
	"CURL_CA_BUNDLE":     true,
	"NODE_EXTRA_CA_CERTS": true,
	"PYTHONIOENCODING":   true,
	"XDG_CACHE_HOME":     true,
	"XDG_CONFIG_HOME":    true,
	"XDG_DATA_HOME":      true,
}

var skillWindowsEnvKeys = map[string]bool{
	"SYSTEMROOT":   true,
	"COMSPEC":      true,
	"PATHEXT":      true,
	"USERPROFILE":  true,
	"APPDATA":      true,
	"LOCALAPPDATA": true,
	"WINDIR":       true,
}

func skillExecEnv() ([]string, string) {
	envMap := map[string]string{}
	for _, entry := range os.Environ() {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if runtime.GOOS == "windows" {
			if skillSafeEnvKeys[upper] || skillWindowsEnvKeys[upper] {
				envMap[upper] = v
			}
		} else if skillSafeEnvKeys[k] {
			envMap[k] = v
		}
	}

	pathVal := envMap["PATH"]
	if runtime.GOOS == "darwin" {
		parts := filepath.SplitList(pathVal)
		seen := make(map[string]bool, len(parts))
		for _, p := range parts {
			seen[filepath.Clean(p)] = true
		}
		for _, extra := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			if !seen[extra] {
				if info, err := os.Stat(extra); err == nil && info.IsDir() {
					parts = append(parts, extra)
					seen[extra] = true
				}
			}
		}
		pathVal = strings.Join(parts, string(os.PathListSeparator))
		envMap["PATH"] = pathVal
	}

	envMap["PYTHONUNBUFFERED"] = "1"
	if _, ok := envMap["PYTHONIOENCODING"]; !ok {
		envMap["PYTHONIOENCODING"] = "utf-8"
	}

	cfg := netproxy.Current()
	setProxyPair := func(upper, lower, val string) {
		if val == "" {
			return
		}
		envMap[upper] = val
		envMap[lower] = val
	}
	switch cfg.Mode {
	case netproxy.ModeDirect:
		// Direct mode sets no proxy environment variables.
	case netproxy.ModeManual:
		if u := cfg.Endpoint(); u != nil && u.User == nil {
			s := u.String()
			setProxyPair("HTTP_PROXY", "http_proxy", s)
			setProxyPair("HTTPS_PROXY", "https_proxy", s)
			setProxyPair("ALL_PROXY", "all_proxy", s)
		}
		if len(cfg.Bypass) > 0 {
			setProxyPair("NO_PROXY", "no_proxy", strings.Join(cfg.Bypass, ","))
		}
	default:
		httpsProxy, _ := netproxy.For(&url.URL{Scheme: "https", Host: "example.com"})
		httpProxy, _ := netproxy.For(&url.URL{Scheme: "http", Host: "example.com"})
		if httpsProxy != nil && httpsProxy.User == nil {
			setProxyPair("HTTPS_PROXY", "https_proxy", httpsProxy.String())
		}
		if httpProxy != nil && httpProxy.User == nil {
			setProxyPair("HTTP_PROXY", "http_proxy", httpProxy.String())
		}
		if httpsProxy != nil && httpsProxy.User == nil && (httpsProxy.Scheme == netproxy.SOCKS5 || (httpProxy != nil && httpProxy.User == nil && httpProxy.String() == httpsProxy.String())) {
			setProxyPair("ALL_PROXY", "all_proxy", httpsProxy.String())
		} else if httpProxy != nil && httpProxy.User == nil && httpProxy.Scheme == netproxy.SOCKS5 {
			setProxyPair("ALL_PROXY", "all_proxy", httpProxy.String())
		}
		var noProxy []string
		if raw := strings.TrimSpace(cmpOrEnv("NO_PROXY", "no_proxy")); raw != "" {
			noProxy = append(noProxy, raw)
		}
		if len(cfg.Bypass) > 0 {
			noProxy = append(noProxy, strings.Join(cfg.Bypass, ","))
		}
		if len(noProxy) > 0 {
			setProxyPair("NO_PROXY", "no_proxy", strings.Join(noProxy, ","))
		}
	}

	env := make([]string, 0, len(envMap))
	for k, v := range envMap {
		env = append(env, k+"="+v)
	}
	return env, pathVal
}

func cmpOrEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func lookPathInEnv(names []string, pathEnv string) (string, error) {
	dirs := filepath.SplitList(pathEnv)
	var exts []string
	if runtime.GOOS == "windows" {
		// Restrict Windows lookups to native executables (.exe/.com); exclude .bat/.cmd
		// shims because CreateProcessW invokes cmd.exe /c without shell escaping.
		if raw := os.Getenv("PATHEXT"); raw != "" {
			for _, ext := range strings.Split(raw, ";") {
				lower := strings.ToLower(strings.TrimSpace(ext))
				if lower == ".exe" || lower == ".com" {
					exts = append(exts, lower)
				}
			}
		}
		if len(exts) == 0 {
			exts = []string{".com", ".exe"}
		}
	}
	for _, name := range names {
		for _, dir := range dirs {
			if dir == "" || !filepath.IsAbs(dir) {
				continue
			}
			candidate := filepath.Join(dir, name)
			if runtime.GOOS != "windows" || filepath.Ext(name) != "" {
				if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
					if runtime.GOOS == "windows" {
						ext := strings.ToLower(filepath.Ext(candidate))
						if ext == ".exe" || ext == ".com" {
							return candidate, nil
						}
					} else if isSkillExecutable(info) {
						return candidate, nil
					}
				}
			}
			if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
				for _, ext := range exts {
					c := candidate + ext
					if info, err := os.Stat(c); err == nil && info.Mode().IsRegular() {
						return c, nil
					}
				}
			}
		}
		if found, err := exec.LookPath(name); err == nil && filepath.IsAbs(found) {
			if runtime.GOOS != "windows" {
				return found, nil
			}
			ext := strings.ToLower(filepath.Ext(found))
			if ext == ".exe" || ext == ".com" {
				return found, nil
			}
		}
	}
	return "", fmt.Errorf("required runtime %s not found in PATH", strings.Join(names, "/"))
}

func resolveSkillCommand(canonScript string, info os.FileInfo, args []string, pathEnv string) (string, []string, error) {
	ext := strings.ToLower(filepath.Ext(canonScript))
	prependScript := func(bin string) (string, []string, error) {
		outArgs := make([]string, 0, 1+len(args))
		outArgs = append(outArgs, canonScript)
		outArgs = append(outArgs, args...)
		return bin, outArgs, nil
	}
	switch ext {
	case ".py":
		bin, err := lookPathInEnv([]string{"python3", "python"}, pathEnv)
		if err != nil {
			return "", nil, err
		}
		return prependScript(bin)
	case ".js", ".mjs", ".cjs":
		bin, err := lookPathInEnv([]string{"node"}, pathEnv)
		if err != nil {
			return "", nil, err
		}
		return prependScript(bin)
	case ".sh":
		bin, err := lookPathInEnv([]string{"bash", "sh"}, pathEnv)
		if err != nil {
			return "", nil, err
		}
		return prependScript(bin)
	case ".rb":
		bin, err := lookPathInEnv([]string{"ruby"}, pathEnv)
		if err != nil {
			return "", nil, err
		}
		return prependScript(bin)
	case ".ts":
		bin, err := lookPathInEnv([]string{"tsx", "bun", "node"}, pathEnv)
		if err != nil {
			return "", nil, err
		}
		return prependScript(bin)
	case ".ps1":
		if runtime.GOOS == "windows" {
			bin, err := lookPathInEnv([]string{"pwsh", "powershell"}, pathEnv)
			if err != nil {
				return "", nil, err
			}
			outArgs := make([]string, 0, 5+len(args))
			outArgs = append(outArgs, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", canonScript)
			outArgs = append(outArgs, args...)
			return bin, outArgs, nil
		}
	}
	if runtime.GOOS == "windows" && ext != ".exe" && ext != ".com" {
		return "", nil, errors.New("script is not executable and has an unsupported file type")
	}
	if isSkillExecutable(info) {
		outArgs := make([]string, len(args))
		copy(outArgs, args)
		return canonScript, outArgs, nil
	}
	return "", nil, errors.New("script is not executable and has an unsupported file type")
}

// AIRunSkillScript executes a script or executable strictly inside an enabled
// skill's directory without invoking a shell, returning JSON output.
func (d *DriveService) AIRunSkillScript(id, name, scriptPath string, args []string) (string, error) {
	if application.System.IsServer() {
		return "", errors.New("local skills are unavailable in server mode")
	}
	if !validAISkillName(name) {
		return "", errors.New("invalid skill name")
	}
	if scriptPath == "" || strings.ContainsRune(scriptPath, 0) || strings.Contains(scriptPath, "\\") || !filepath.IsLocal(scriptPath) {
		return "", errors.New("invalid skill script path")
	}
	slashPath := filepath.ToSlash(scriptPath)
	for _, part := range strings.Split(slashPath, "/") {
		if part == ".." {
			return "", errors.New("invalid skill script path")
		}
	}
	if filepath.Clean(slashPath) == "SKILL.md" {
		return "", errors.New("SKILL.md cannot be executed as a script")
	}
	if len(args) > aiSkillExecMaxArgs {
		return "", errors.New("too many script arguments")
	}
	for _, arg := range args {
		if len(arg) > aiSkillExecMaxArgLen || strings.ContainsRune(arg, 0) {
			return "", errors.New("invalid script argument")
		}
	}

	d.settingsMu.Lock()
	settings, err := d.skillsSettingsLocked()
	if err == nil {
		settings, err = d.initDefaultSkillsLocked(settings)
	}
	d.settingsMu.Unlock()
	if err != nil {
		return "", err
	}
	if settings.Path == "" {
		return "", errors.New("skills directory is not configured")
	}
	for _, disabledName := range settings.DisabledByRoot[filepath.Clean(settings.Path)] {
		if disabledName == name {
			return "", errors.New("skill is disabled")
		}
	}

	root, err := catalogOpenRoot(settings.Path)
	if err != nil {
		return "", errors.New("cannot open skills directory")
	}
	defer root.Close()
	skillRoot, err := openAISkillRoot(root, name)
	if err != nil {
		return "", errors.New("skill is unavailable")
	}
	defer skillRoot.Close()
	metadata, err := readAISkillFile(skillRoot, "SKILL.md")
	if err != nil {
		return "", err
	}
	if _, err := parseAISkill(metadata, name); err != nil {
		return "", errors.New("invalid skill metadata")
	}

	f, err := catalogOpenSkillFile(skillRoot, scriptPath)
	if err != nil {
		return "", errors.New("skill script does not exist or is unreadable")
	}
	info, statErr := f.Stat()
	f.Close()
	if statErr != nil || !info.Mode().IsRegular() {
		return "", errors.New("skill script is not a regular file")
	}

	canonSkillDir, err := filepath.EvalSymlinks(filepath.Join(settings.Path, name))
	if err != nil {
		return "", errors.New("cannot resolve skill directory")
	}
	canonScript, err := filepath.EvalSymlinks(filepath.Join(canonSkillDir, filepath.FromSlash(scriptPath)))
	if err != nil {
		return "", errors.New("cannot resolve skill script path")
	}
	rel, err := filepath.Rel(canonSkillDir, canonScript)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("skill script escapes skill directory")
	}
	if strings.EqualFold(filepath.ToSlash(rel), "SKILL.md") {
		return "", errors.New("SKILL.md cannot be executed as a script")
	}
	canonInfo, err := os.Stat(canonScript)
	if err != nil || !canonInfo.Mode().IsRegular() || !os.SameFile(info, canonInfo) {
		return "", errors.New("skill script changed or is not a regular file")
	}

	env, pathEnv := skillExecEnv()
	bin, cmdArgs, err := resolveSkillCommand(canonScript, canonInfo, args, pathEnv)
	if err != nil {
		return "", err
	}

	parent, finish, err := d.startAICall(id)
	if err != nil {
		return "", err
	}
	defer finish()

	ctx, cancel := context.WithTimeout(parent, aiSkillExecTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, cmdArgs...)
	cmd.Dir = canonSkillDir
	cmd.Env = env
	configureSkillExecCmd(cmd)

	budget := &skillOutputBudget{remaining: aiSkillExecOutputLimit}
	stdout := &skillOutputWriter{budget: budget}
	stderr := &skillOutputWriter{budget: budget}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	runErr := runSkillExecCmd(ctx, cmd)
	if parent.Err() != nil {
		return "", errors.New("skill script execution cancelled")
	}
	if runErr != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", errors.New("skill script timed out")
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return "", fmt.Errorf("failed to run skill script: %w", runErr)
		}
	}

	budget.mu.Lock()
	truncated := budget.truncated
	budget.mu.Unlock()

	res := aiSkillExecResult{
		ExitCode:  exitCode,
		Stdout:    strings.ToValidUTF8(stdout.buf.String(), "\uFFFD"),
		Stderr:    strings.ToValidUTF8(stderr.buf.String(), "\uFFFD"),
		Truncated: truncated,
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", errors.New("failed to encode skill script output")
	}
	return string(encoded), nil
}

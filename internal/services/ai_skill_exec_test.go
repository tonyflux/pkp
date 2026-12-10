package services

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/netproxy"
)

func setupSkillExecService(t *testing.T, name string) (*DriveService, string) {
	t.Helper()
	service := &DriveService{configDir: t.TempDir()}
	skillsRoot := t.TempDir()
	writeSkillTestFile(t, skillsRoot, name+"/SKILL.md", "---\nname: "+name+"\ndescription: exec test skill\n---\nInstructions")
	if _, err := service.SetAISkillsPath(skillsRoot); err != nil {
		t.Fatalf("SetAISkillsPath: %v", err)
	}
	return service, skillsRoot
}

func TestAIRunSkillScriptExecutesAndPassesArgvSafely(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test targets unix")
	}
	service, skillsRoot := setupSkillExecService(t, "runner")
	writeSkillTestFile(t, skillsRoot, "runner/scripts/echo.sh", "#!/bin/sh\nprintf 'arg1=%s|cwd=%s' \"$1\" \"$(basename \"$PWD\")\"\n")
	writeSkillTestFile(t, skillsRoot, "runner/scripts/err.sh", "#!/bin/sh\necho 'out-line'\necho 'err-line' >&2\nexit 7\n")

	// Arg with shell metacharacters must be passed verbatim as argv[1], never via sh -c.
	injected := "hello; touch pwned.txt; echo pwned"
	raw, err := service.AIRunSkillScript("run-1", "runner", "scripts/echo.sh", []string{injected})
	if err != nil {
		t.Fatalf("AIRunSkillScript echo.sh: %v", err)
	}
	var res aiSkillExecResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal result: %v (%q)", err, raw)
	}
	if res.ExitCode != 0 || res.Stdout != "arg1="+injected+"|cwd=runner" || res.Truncated {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(skillsRoot, "runner", "pwned.txt")); !os.IsNotExist(err) {
		t.Fatalf("shell injection created unexpected file: %v", err)
	}

	// Non-zero exit returns structured JSON instead of failing the RPC.
	raw, err = service.AIRunSkillScript("run-2", "runner", "scripts/err.sh", nil)
	if err != nil {
		t.Fatalf("AIRunSkillScript err.sh: %v", err)
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal err result: %v", err)
	}
	if res.ExitCode != 7 || strings.TrimSpace(res.Stdout) != "out-line" || strings.TrimSpace(res.Stderr) != "err-line" {
		t.Fatalf("unexpected err result: %+v", res)
	}

	// Extensionless executable binary/script runs directly when +x is set.
	binPath := filepath.Join(skillsRoot, "runner", "bin", "tool")
	writeSkillTestFile(t, skillsRoot, "runner/bin/tool", "#!/bin/sh\nprintf 'direct:%s' \"$1\"\n")
	if err := os.Chmod(binPath, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err = service.AIRunSkillScript("run-3", "runner", "bin/tool", []string{"ok"})
	if err != nil {
		t.Fatalf("AIRunSkillScript bin/tool: %v", err)
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || res.ExitCode != 0 || res.Stdout != "direct:ok" {
		t.Fatalf("unexpected direct binary result: %+v, err=%v", res, err)
	}
}

func TestAIRunSkillScriptPythonWhenAvailable(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	service, skillsRoot := setupSkillExecService(t, "pytool")
	writeSkillTestFile(t, skillsRoot, "pytool/scripts/tool.py", "import json, sys\nprint(json.dumps({'args': sys.argv[1:]}))\n")

	raw, err := service.AIRunSkillScript("py-1", "pytool", "scripts/tool.py", []string{"alpha", "beta"})
	if err != nil {
		t.Fatalf("AIRunSkillScript python: %v", err)
	}
	var res aiSkillExecResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, `"alpha"`) || !strings.Contains(res.Stdout, `"beta"`) {
		t.Fatalf("unexpected python output: %+v", res)
	}
}

func TestAIRunSkillScriptSecurityGuards(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission and symlink test")
	}
	service, skillsRoot := setupSkillExecService(t, "guarded")
	writeSkillTestFile(t, skillsRoot, "guarded/scripts/ok.sh", "#!/bin/sh\necho ok\n")
	writeSkillTestFile(t, skillsRoot, "guarded/notes.txt", "not executable")

	outsideDir := t.TempDir()
	outsideScript := filepath.Join(outsideDir, "outside.sh")
	if err := os.WriteFile(outsideScript, []byte("#!/bin/sh\necho escaped\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideScript, filepath.Join(skillsRoot, "guarded", "escape.sh")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	// Non-executable unsupported extension must fail.
	if _, err := service.AIRunSkillScript("s0", "guarded", "notes.txt", nil); err == nil {
		t.Fatal("ran non-executable text file")
	}

	// Disabled skill must be rejected.
	if _, err := service.SetAISkillEnabled("guarded", false); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AIRunSkillScript("s1", "guarded", "scripts/ok.sh", nil); err == nil {
		t.Fatal("ran script inside disabled skill")
	}
	if _, err := service.SetAISkillEnabled("guarded", true); err != nil {
		t.Fatal(err)
	}

	// Traversal, SKILL.md (including case variants and internal symlinks), symlink escape, invalid args.
	if err := os.Symlink(filepath.Join(skillsRoot, "guarded", "SKILL.md"), filepath.Join(skillsRoot, "guarded", "alias.sh")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	badPaths := []string{
		"",
		"SKILL.md",
		"skill.md",
		"alias.sh",
		"../guarded/scripts/ok.sh",
		`scripts\ok.sh`,
		"/bin/sh",
		"escape.sh",
		"scripts/missing.sh",
	}
	for _, p := range badPaths {
		if _, err := service.AIRunSkillScript("bad-path", "guarded", p, nil); err == nil {
			t.Fatalf("accepted forbidden path %q", p)
		}
	}
	if _, err := service.AIRunSkillScript("bad-arg", "guarded", "scripts/ok.sh", []string{"bad\x00arg"}); err == nil {
		t.Fatal("accepted NUL byte in arg")
	}
	tooMany := make([]string, aiSkillExecMaxArgs+1)
	if _, err := service.AIRunSkillScript("too-many", "guarded", "scripts/ok.sh", tooMany); err == nil {
		t.Fatal("accepted too many args")
	}
}

func TestAIRunSkillScriptEnvSanitizationAndProxy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test targets unix")
	}
	t.Setenv("PKP_SECRET_TOKEN_TEST", "top-secret-do-not-leak")
	prevProxy := netproxy.Current()
	t.Cleanup(func() { _ = netproxy.Set(prevProxy) })
	if err := netproxy.Set(netproxy.Config{
		Mode:   netproxy.ModeManual,
		Scheme: netproxy.HTTP,
		Host:   "127.0.0.1",
		Port:   7890,
		Bypass: []string{"localhost", "127.0.0.1"},
	}); err != nil {
		t.Fatal(err)
	}

	service, skillsRoot := setupSkillExecService(t, "envtest")
	writeSkillTestFile(t, skillsRoot, "envtest/scripts/env.sh", "#!/bin/sh\nprintf 'SEC=%s|HTTPS=%s|NO=%s' \"$PKP_SECRET_TOKEN_TEST\" \"$HTTPS_PROXY\" \"$NO_PROXY\"\n")
	raw, err := service.AIRunSkillScript("env-1", "envtest", "scripts/env.sh", nil)
	if err != nil {
		t.Fatalf("AIRunSkillScript env.sh: %v", err)
	}
	var res aiSkillExecResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatal(err)
	}
	want := "SEC=|HTTPS=http://127.0.0.1:7890|NO=localhost,127.0.0.1"
	if res.Stdout != want {
		t.Fatalf("got %q, want %q", res.Stdout, want)
	}

	// Authenticated manual proxy credentials must never be leaked into child env.
	if err := netproxy.Set(netproxy.Config{
		Mode:     netproxy.ModeManual,
		Scheme:   netproxy.HTTP,
		Host:     "127.0.0.1",
		Port:     7890,
		Username: "alice",
		Password: "top-secret-password",
		Bypass:   []string{"localhost"},
	}); err != nil {
		t.Fatal(err)
	}
	raw, err = service.AIRunSkillScript("env-auth", "envtest", "scripts/env.sh", nil)
	if err != nil {
		t.Fatalf("AIRunSkillScript env-auth: %v", err)
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Stdout, "alice") || strings.Contains(res.Stdout, "top-secret-password") || res.Stdout != "SEC=|HTTPS=|NO=localhost" {
		t.Fatalf("proxy credentials leaked or unexpected env: %q", res.Stdout)
	}
}

func TestLookPathInEnvIgnoresRelativeEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix executable permission test")
	}
	tmp := t.TempDir()
	relBin := filepath.Join(tmp, "bin", "myruntime")
	if err := os.MkdirAll(filepath.Dir(relBin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(relBin, []byte("#!/bin/sh\necho hijacked\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	prevWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prevWD) })

	if got, err := lookPathInEnv([]string{"myruntime"}, "bin"+string(os.PathListSeparator)+"."); err == nil {
		t.Fatalf("expected relative PATH entries to be skipped, got %q", got)
	}
}

func TestAIRunSkillScriptTruncationCancelAndTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test targets unix")
	}
	service, skillsRoot := setupSkillExecService(t, "limits")
	writeSkillTestFile(t, skillsRoot, "limits/scripts/big.sh", "#!/bin/sh\ni=0\nwhile [ $i -lt 2000 ]; do\n  printf '0123456789abcdef0123456789abcdef0123456789abcdef'\n  i=$((i+1))\ndone\n")
	writeSkillTestFile(t, skillsRoot, "limits/scripts/sleep.sh", "#!/bin/sh\nsleep 10\n")

	// Output cap at 64 KB.
	raw, err := service.AIRunSkillScript("big-1", "limits", "scripts/big.sh", nil)
	if err != nil {
		t.Fatalf("big.sh: %v", err)
	}
	var res aiSkillExecResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || len(res.Stdout)+len(res.Stderr) > aiSkillExecOutputLimit {
		t.Fatalf("expected truncated output <= %d, got truncated=%v len=%d", aiSkillExecOutputLimit, res.Truncated, len(res.Stdout)+len(res.Stderr))
	}

	// Cancellation via AICancel(id).
	errCh := make(chan error, 1)
	go func() {
		_, callErr := service.AIRunSkillScript("cancel-me", "limits", "scripts/sleep.sh", nil)
		errCh <- callErr
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		service.aiCallsMu.Lock()
		_, active := service.aiCalls["cancel-me"]
		service.aiCallsMu.Unlock()
		if active {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	service.AICancel("cancel-me")
	select {
	case callErr := <-errCh:
		if callErr == nil || !strings.Contains(callErr.Error(), "cancelled") {
			t.Fatalf("expected cancelled error, got %v", callErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("AICancel did not terminate skill script in time")
	}

	// Timeout enforcement.
	prevTimeout := aiSkillExecTimeout
	aiSkillExecTimeout = 150 * time.Millisecond
	defer func() { aiSkillExecTimeout = prevTimeout }()
	_, err = service.AIRunSkillScript("timeout-1", "limits", "scripts/sleep.sh", nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

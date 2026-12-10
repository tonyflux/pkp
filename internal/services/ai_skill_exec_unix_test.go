//go:build unix

package services

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAIRunSkillScriptCleansUpBackgroundGrandchild(t *testing.T) {
	service, skillsRoot := setupSkillExecService(t, "bgkill")
	writeSkillTestFile(t, skillsRoot, "bgkill/scripts/bg.sh", "#!/bin/sh\nsleep 30 >/dev/null 2>&1 &\necho $! > child.pid\necho done\n")
	raw, err := service.AIRunSkillScript("bg-1", "bgkill", "scripts/bg.sh", nil)
	if err != nil {
		t.Fatalf("bg.sh: %v", err)
	}
	if !strings.Contains(raw, "done") {
		t.Fatalf("unexpected output: %q", raw)
	}
	pidBytes, err := os.ReadFile(filepath.Join(skillsRoot, "bgkill", "child.pid"))
	if err != nil {
		t.Fatalf("read child.pid: %v", err)
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil || childPid <= 0 {
		t.Fatalf("invalid child.pid %q: %v", pidBytes, err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		err := syscall.Kill(childPid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(childPid, syscall.SIGKILL)
			t.Fatalf("background grandchild %d survived script exit (kill err=%v)", childPid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

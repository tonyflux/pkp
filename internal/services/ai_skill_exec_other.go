//go:build !unix && !windows

package services

import (
	"context"
	"os"
	"os/exec"
	"time"
)

func configureSkillExecCmd(cmd *exec.Cmd) {
	cmd.WaitDelay = 2 * time.Second
}

func runSkillExecCmd(_ context.Context, cmd *exec.Cmd) error {
	return cmd.Run()
}

func isSkillExecutable(_ os.FileInfo) bool {
	return true
}

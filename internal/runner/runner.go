// Package runner gives planning and verification the same command environment.
package runner

import (
	"context"
	"os/exec"
	"time"
)

func New(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	// An empty string falls back to go env -w settings. One space supplies
	// zero flags, preventing inherited -run or -skip from hiding failures.
	if name == "go" || name == "golangci-lint" {
		cmd.Env = append(cmd.Environ(), "GOFLAGS= ")
	}
	prepare(cmd)
	return cmd
}

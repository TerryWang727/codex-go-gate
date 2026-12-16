//go:build !unix

package runner

import "os/exec"

func prepare(*exec.Cmd) {}

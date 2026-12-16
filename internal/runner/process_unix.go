//go:build unix

package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// Cancel go test and its test binaries together on timeout or interrupt.
func prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

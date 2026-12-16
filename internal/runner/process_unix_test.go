//go:build unix

package runner

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestCancelChildProcessGroup(t *testing.T) {
	if os.Getenv("GATE_WAIT_FOR_CANCEL") == "1" {
		time.Sleep(time.Minute)
		return
	}
	t.Setenv("GATE_WAIT_FOR_CANCEL", "1")
	cmd := New(context.Background(), t.TempDir(), os.Args[0], "-test.run=^TestCancelChildProcessGroup$")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Cancel(); err != nil {
		t.Errorf("cancel: %v", err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("child unexpectedly succeeded")
	}
	// Cancellation may race with a subprocess that has already exited.
	if err := cmd.Cancel(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("reaped child: %v", err)
	}
}

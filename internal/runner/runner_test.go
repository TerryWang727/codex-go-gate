package runner

import (
	"context"
	"strings"
	"testing"
)

func TestIgnoreAmbientFlags(t *testing.T) {
	t.Setenv("GOFLAGS", "-run=^$")
	output, err := New(context.Background(), t.TempDir(), "go", "env", "GOFLAGS").CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != "" {
		t.Fatalf("got %q: %v", output, err)
	}
}

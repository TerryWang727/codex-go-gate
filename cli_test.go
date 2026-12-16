package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Exercise the installed-command interface from an unrelated module. Running
// check against this repository itself would recursively invoke this test.
func TestCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "codex-go-gate")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}

	run := func(t *testing.T, dir string, wantExit int, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=-run=^$")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit {
			t.Fatalf("%v: expected exit %d, got %v\nstdout: %s\nstderr: %s", args, wantExit, err, stdout.String(), stderr.String())
		}
		return stdout.Bytes()
	}

	const implementation = "package calc\n\nfunc Double(n int) int { return n * 2 }\n"
	const test = `package calc

import "testing"

func TestDouble(t *testing.T) {
	if Double(2) != 4 {
		t.Fatal("unexpected result")
	}
}
`
	module := func(t *testing.T, source string) string {
		t.Helper()
		dir := t.TempDir()
		for name, data := range map[string]string{
			"go.mod":       "module example.org/calc\n\ngo 1.23\n",
			"calc.go":      source,
			"calc_test.go": test,
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	for _, tc := range []struct {
		name, source, failed string
	}{
		{"pass", implementation, ""},
		{"unformatted", "package calc\nfunc Double(n int)int{return n*2}\n", "gofmt"},
		{"vet", "package calc\n\nimport \"fmt\"\n\nfunc Double(n int) int {\n\tfmt.Printf(\"%s\", n)\n\treturn n * 2\n}\n", "vet"},
		{"broken", "package calc\n\nfunc Double(n int) int { return n * 3 }\n", "test"},
		{"uncovered", implementation + "\nfunc Triple(n int) int { return n * 3 }\n", "coverage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := module(t, tc.source)
			wantExit, wantStatus := 0, "pass"
			if tc.failed != "" {
				wantExit, wantStatus = 1, "fail"
			}
			out := run(t, dir, wantExit, "check", "--json", "--min-cover", "80")
			var report struct {
				Status string
				Checks []struct{ Name, Status string }
			}
			if err := json.Unmarshal(out, &report); err != nil {
				t.Fatalf("invalid JSON: %v\n%s", err, out)
			}
			if report.Status != wantStatus {
				t.Fatalf("expected %q report: %s", wantStatus, out)
			}
			checks := make(map[string]string)
			for _, check := range report.Checks {
				checks[check.Name] = check.Status
			}
			for _, name := range []string{"gofmt", "vet", "test", "coverage"} {
				if tc.failed == name || tc.failed == "" {
					if checks[name] != wantStatus {
						t.Errorf("expected %s to %s: %s", name, wantStatus, out)
					}
				}
			}
			got, err := os.ReadFile(filepath.Join(dir, "calc.go"))
			if err != nil || string(got) != tc.source {
				t.Fatalf("check must preserve source: read error %v, contents %q", err, got)
			}
		})
	}

	t.Run("usage", func(t *testing.T) {
		dir := module(t, implementation)
		run(t, dir, 2, "check", "--unknown")
		run(t, dir, 2, "check", "--min-cover", "101")
		run(t, dir, 2, "unknown")
		run(t, dir, 0, "doctor")
		run(t, dir, 0, "init", "--dry-run", "--ci")
	})
}

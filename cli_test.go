package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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

	t.Run("memory across processes and default threshold", func(t *testing.T) {
		dir := module(t, implementation)
		t.Setenv("GIT_DIR", filepath.Join(dir, ".git"))
		t.Setenv("GIT_WORK_TREE", dir)
		t.Setenv("GIT_INDEX_FILE", filepath.Join(dir, ".git", "index"))
		git := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + t.TempDir()}, args...)...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		git("init", "-q", "-b", "main")
		git("add", ".")
		git("commit", "-qm", "fixture")
		// 100 statements in 100 functions. Change only the test file between runs.
		var src bytes.Buffer
		src.WriteString(implementation)
		for i := 1; i <= 99; i++ {
			fmt.Fprintf(&src, "\nfunc Value%d() int { return %d }\n", i, i)
		}
		if err := os.WriteFile(filepath.Join(dir, "calc.go"), src.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		check := func(covered, exit int, transition string) {
			t.Helper()
			var tests bytes.Buffer
			tests.WriteString(test + "\nfunc TestValues(t *testing.T) {\n")
			for i := 1; i < covered; i++ {
				fmt.Fprintf(&tests, "\tValue%d()\n", i)
			}
			tests.WriteString("}\n")
			if err := os.WriteFile(filepath.Join(dir, "calc_test.go"), tests.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			out := run(t, dir, exit, "check", "--json", "--changed", "--memory")
			var report struct {
				Memory struct{ Transition string }
				Checks []struct{ Name, Output string }
			}
			if err := json.Unmarshal(out, &report); err != nil || report.Memory.Transition != transition || len(report.Checks) != 4 ||
				report.Checks[3].Name != "coverage" || !strings.Contains(report.Checks[3].Output, fmt.Sprintf("(%d/100 statements), minimum 100%%", covered)) {
				t.Fatalf("unexpected check: %v %s", err, out)
			}
		}
		check(99, 1, "first")
		check(100, 0, "recovered")
		check(99, 1, "regressed")
		history := run(t, dir, 0, "memory", "--json")
		var entries []struct {
			Status     string `json:"status"`
			FailedStep string `json:"failed_step"`
		}
		if err := json.Unmarshal(history, &entries); err != nil || len(entries) != 3 || entries[0].FailedStep != "coverage" || entries[1].Status != "pass" ||
			bytes.Contains(history, []byte("Value99")) || bytes.Contains(history, []byte("output")) || bytes.Contains(history, []byte(dir)) {
			t.Fatalf("unexpected stored data: %v %s", err, history)
		}
	})
	t.Run("usage", func(t *testing.T) {
		dir := module(t, implementation)
		run(t, dir, 2, "check", "--unknown")
		run(t, dir, 2, "check", "--min-cover", "101")
		run(t, dir, 2, "unknown")
		run(t, dir, 0, "doctor")
		run(t, dir, 0, "init", "--dry-run", "--ci")
	})
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/TerryWang727/codex-go-gate/internal/gate"
)

func TestEntrypoint(t *testing.T) {
	originalArgs, originalExit := os.Args, exitProcess
	defer func() { os.Args, exitProcess = originalArgs, originalExit }()
	os.Args = []string{"codex-go-gate", "version"}
	code := -1
	exitProcess = func(c int) { code = c }
	main()
	if code != 0 {
		t.Fatalf("version exit = %d", code)
	}
}

func TestArguments(t *testing.T) {
	for _, tc := range []struct {
		args string
		code int
		text string
	}{
		{"version", 0, version}, {"--help", 0, "--changed"}, {"check --help", 0, "min-cover"},
		{"", 2, "doctor"}, {"missing", 2, "doctor"}, {"doctor extra", 2, "unexpected"},
		{"init --dry-run", 0, ".agents/skills/go-gate/SKILL.md"}, {"doctor", 0, "module"},
		{"check --base HEAD", 2, "requires"}, {"check --min-cover NaN", 2, "between"},
		{"check --timeout 0", 2, "positive"}, {"check --extra", 2, "flag"},
		{"check --json --min-cover -1", 2, "between"},
		{"check --json --min-cover bad", 2, "invalid"},
		{"check --json --changed --base=", 2, "empty"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), strings.Fields(tc.args), os.Getwd, &stdout, &stderr)
			if code != tc.code || !strings.Contains(stdout.String()+stderr.String(), tc.text) {
				t.Fatalf("exit %d: %s %s", code, stdout.String(), stderr.String())
			}
			if strings.Contains(tc.args, "--json") && (!json.Valid(stdout.Bytes()) || stderr.Len() != 0) {
				t.Fatalf("expected JSON only, got stdout %q stderr %q", stdout.String(), stderr.String())
			}
			if tc.args == "check --extra" && strings.Count(stderr.String(), "-extra") != 1 {
				t.Fatalf("expected one flag error, got %q", stderr.String())
			}
		})
	}
}

func TestModuleCommands(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := t.TempDir()
	getwd := func() (string, error) { return dir, nil }
	assertRun := func(command string, want int, text string) {
		t.Helper()
		var output bytes.Buffer
		got := run(context.Background(), strings.Fields(command), getwd, &output, &output)
		if got != want || !strings.Contains(output.String(), text) {
			t.Fatalf("%s: exit %d, output %q, expected %d containing %q", command, got, output.String(), want, text)
		}
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	assertRun("check", 2, "go.mod")
	write("go.mod", "invalid module directive\n")
	assertRun("doctor", 2, "go list -m")
	write("go.mod", "module example.org/probe\n\ngo 1.23\n")
	write(".agents", "unrelated file")
	assertRun("init", 2, ".agents")
	assertRun("check", 2, "no Go sources")
	write("probe.go", "package probe\nfunc Answer()int{return 42}\n")
	assertRun("check", 1, "[fail] gofmt")

	// Base checks can run without the optional tools.
	t.Setenv("PATH", filepath.Join(runtime.GOROOT(), "bin"))
	assertRun("doctor", 0, "git missing")
	assertRun("doctor", 0, "golangci-lint missing")
	write("probe.go", "package probe\n\nfunc Answer() int { return 42 }\n")
	assertRun("check --lint --json", 1, "golangci-lint")
	t.Setenv("PATH", t.TempDir())
	assertRun("doctor", 2, "go")

	getwd = func() (string, error) { return "", os.ErrNotExist }
	assertRun("check", 2, os.ErrNotExist.Error())
}

func TestRenderWriteFailure(t *testing.T) {
	r, w := io.Pipe()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	}()
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--help"}, os.Getwd, w, &stderr); code != 2 || !strings.Contains(stderr.String(), io.ErrClosedPipe.Error()) {
		t.Fatalf("expected failed help output, got %d %s", code, &stderr)
	}
	stderr.Reset()
	if code := render(&printer{Writer: w}, &printer{Writer: &stderr}, gate.Report{Status: "pass"}, true); code != 2 || !strings.Contains(stderr.String(), io.ErrClosedPipe.Error()) {
		t.Fatalf("expected closed output to fail, got %d %s", code, &stderr)
	}
}

func TestRender(t *testing.T) {
	for status, want := range map[string]int{"pass": 0, "skipped": 0, "fail": 1, "error": 2} {
		var out bytes.Buffer
		r := gate.Report{Status: status, Checks: []gate.Check{{Name: "test", Status: status, Output: "details"}}}
		r.Scope.Reason = "full module"
		if got := render(&printer{Writer: &out}, &printer{Writer: &out}, r, false); got != want || !strings.Contains(out.String(), "result: "+status) || !strings.Contains(out.String(), "details") {
			t.Fatalf("exit %d: %s", got, out.String())
		}
	}
}

func TestMemoryCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(dir, ".git"))
	t.Setenv("GIT_WORK_TREE", dir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(dir, ".git", "index"))
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	assert := func(args string, want int, contains string) {
		t.Helper()
		var output bytes.Buffer
		code := run(context.Background(), strings.Fields(args), func() (string, error) { return dir, nil }, &output, &output)
		if code != want || !strings.Contains(output.String(), contains) {
			t.Fatalf("%s: got %d %s", args, code, output.String())
		}
	}
	write("go.mod", "module example.org/demo\n\ngo 1.23\n")
	assert("memory", 2, "locate Git")
	assert("check --memory", 2, "requires --changed")
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	assert("memory", 0, "no recorded checks")
	assert("memory --json", 0, "[]")
	write("calc.go", "package calc\nfunc Double(n int)int{return n*2}\n")
	assert("check --changed", 1, "[fail] gofmt")
	assert("memory --json", 0, "[]")
	assert("check --changed --memory", 1, "memory: first")
	assert("check --changed --memory", 1, "previous:")
	assert("memory", 0, `step="gofmt"`)
	assert("memory --json", 0, `"min_cover":100`)
	write(".git/codex-go-gate-memory-v1.json", "broken")
	assert("memory --json", 2, "read memory")
}

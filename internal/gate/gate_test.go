package gate

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestCoverage(t *testing.T) {
	const data = "mode: atomic\nfile with spaces.go:1.1,1.2 2 4\nother.go:1.1,1.2 1 0\n"
	for _, tt := range []struct {
		data string
		min  float64
		ok   bool
	}{
		{data, 66.666, true},
		{data, 66.667, false},
		{"mode: set\na.go:1.1,1.2 99 1\na.go:2.1,2.2 1 0\n", 99, true},
		{"mode: set\na.go:1.1,1.2 98 1\na.go:2.1,2.2 1 0\n", 99, false},
		{"mode: set\n", 1, false},
		{"", 1, false},
		{"no header", 1, false},
		{"mode: unknown\nfile 1 1", 100, false},
		{"mode: set\njunk", 1, false},
		{"mode: set\n1 0", 1, false},
		{"mode: atomic\nC:\\file name.go:1.2,3.4 123 18446744073709551615\r\n", 100, true},
		{"mode: count\nfile 4294967296 1", 100, false},
		{"mode: count\nfile 1 18446744073709551616", 100, false},
		{"mode: set\nfoo N 0", 1, false},
		{"mode: set\nfoo 1 N", 1, false},
	} {
		got, err := coverage(strings.NewReader(tt.data), tt.min)
		if (err == nil) != tt.ok || (tt.data == data && !strings.Contains(got, "2/3 statements")) {
			t.Errorf("coverage(%q,%g) = %s, %v", tt.data, tt.min, got, err)
		}
	}
}

func TestLogLimit(t *testing.T) {
	var log tail
	var all string
	for _, data := range []string{"", "hello", strings.Repeat("x", outputLimit-5), "failure",
		strings.Repeat("y", outputLimit-2), "end", strings.Repeat("z", 2*outputLimit), "tail"} {
		if n, err := log.Write([]byte(data)); err != nil || n != len(data) {
			t.Fatalf("write %d: %v", n, err)
		}
		all += data
		want := all
		if len(all) > outputLimit {
			want = "[last 64 KiB]\n" + all[len(all)-outputLimit:]
		}
		if got := log.String(); got != want {
			t.Fatalf("incorrect tail after %d bytes, got %d bytes", len(all), len(got))
		}
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	write("go.mod", "module example.com/fixture\n\ngo 1.23\n")
	run := func(want string, threshold float64) {
		t.Helper()
		report := Run(context.Background(), dir, Options{MinCover: threshold})
		if report.Status != want {
			t.Fatalf("expected %s, got %+v", want, report)
		}
	}
	run("error", 0)
	write("f.go", "package f\nfunc One()int{return 1}\n")
	run("fail", 0)
	write("f.go", "package f\n\nfunc One() int { return 1 }\n")
	write("f_test.go", `package f

import "testing"

func TestOne(t *testing.T) {
	if One() != 1 {
		t.Fatal("wrong number")
	}
}
`)
	run("pass", 100)
}

func TestCommandTimeout(t *testing.T) {
	if os.Getenv("GATE_TEST_SLEEP") == "1" {
		time.Sleep(time.Minute)
		return
	}
	t.Setenv("GATE_TEST_SLEEP", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := command(ctx, t.TempDir(), os.Args[0], "-test.run=^TestCommandTimeout$")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
}

func TestEmptySelection(t *testing.T) {
	var r Report
	if r.ready(false) || r.Status != "error" {
		t.Fatalf("full check without packages: %+v", r)
	}
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	r = Run(context.Background(), dir, Options{Changed: true})
	if r.Status != "skipped" || len(r.Checks) != 0 {
		t.Fatalf("empty change set: %+v", r)
	}
	r = Run(context.Background(), dir, Options{Changed: true, Base: "no-such-ref"})
	if r.Status != "error" || r.Error == "" {
		t.Fatalf("unknown ref: %+v", r)
	}
}

func TestProfileErrors(t *testing.T) {
	if _, err := checkProfile(filepath.Join(t.TempDir(), "missing"), 99); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing profile: %v", err)
	}
	short := io.MultiReader(strings.NewReader("mode: set\np.go:1.1,2.2 1 1\n"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if _, err := coverage(short, 99); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("incomplete profile: %v", err)
	}
}

func TestFailureStopsLaterChecks(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/gates\n\ngo 1.23\n")
	wantFailure := func(opt Options, step string, count int) string {
		t.Helper()
		r := Run(context.Background(), dir, opt)
		if r.Status != "fail" || len(r.Checks) != count || r.Checks[count-1].Name != step || r.Checks[count-1].Status != "fail" {
			t.Fatalf("expected to stop at %s: %+v", step, r)
		}
		return r.Checks[count-1].Output
	}

	write("f.go", "package (\n")
	wantFailure(Options{}, "gofmt", 1)
	write("f.go", "package f\n\nvar Value = missing\n")
	wantFailure(Options{}, "vet", 2)
	write("f.go", "package f\n\nfunc Twice(n int) int { return n * 2 }\n")
	write("f_test.go", `package f

import (
	"strings"
	"testing"
)

func TestFailure(t *testing.T) { t.Fatal(strings.Repeat("x", 70000), "useful tail") }
`)
	out := wantFailure(Options{MinCover: 99}, "test", 3)
	if !strings.HasPrefix(out, "[last 64 KiB]") || !strings.Contains(out, "useful tail") {
		t.Fatalf("missing diagnostic in %d bytes", len(out))
	}
	write("f_test.go", "package f\n")
	out = wantFailure(Options{MinCover: 99}, "coverage", 4)
	if !strings.Contains(out, "below threshold") {
		t.Fatalf("expected a coverage diagnostic, got %q", out)
	}
	// A file included only by the race build must affect the result.
	write("race_test.go", `//go:build race

package f

import "testing"

func TestRaceBuild(t *testing.T) { t.Fatal("race build selected") }
`)
	out = wantFailure(Options{Race: true}, "test", 3)
	if !strings.Contains(out, "race build selected") && !strings.Contains(out, "-race") {
		t.Fatalf("expected race-only test or unsupported toolchain, got %q", out)
	}
	t.Run("invalid temporary directory", func(t *testing.T) {
		t.Setenv("GOTMPDIR", t.TempDir())
		for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
			t.Setenv(key, filepath.Join(dir, "f.go"))
		}
		r := Run(context.Background(), dir, Options{MinCover: 99})
		if r.Status != "error" || !strings.Contains(r.Error, "create coverage directory") {
			t.Fatalf("expected profile setup error: %+v", r)
		}
	})
}

// A stand-in keeps go test independent of a locally installed linter.
func installTestLinter(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	bin := filepath.Join(dir, "golangci-lint")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	const program = `package main

import ("fmt"; "os"; "strings")

func main() {
 fmt.Println(strings.Join(os.Args[1:], " "))
 if os.Getenv("GOFLAGS") != " " {
  os.Exit(2)
 }
 if os.Getenv("LINT_TEST_FAIL") == "1" {
  fmt.Println("unchecked error")
  os.Exit(1)
 }
}
`
	if err := os.WriteFile(src, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("build test linter: %v %s", err, out)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOFLAGS", "-run=^$")
}

func TestRememberChanges(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	t.Setenv("GIT_DIR", filepath.Join(dir, ".git"))
	t.Setenv("GIT_WORK_TREE", dir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(dir, ".git", "index"))
	var report Report
	if err := report.remember(ctx, dir, Options{}); err == nil {
		t.Fatal("accepted missing repository")
	}
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opt := Options{Changed: true, Memory: true, MinCover: 100}
	if r := Run(ctx, dir, opt); r.Status != "skipped" || r.Memory != nil {
		t.Fatalf("empty diff: %+v", r)
	}
	write("go.mod", "module example.org/mem\n\ngo 1.23\n")
	write("x.go", "package x\nfunc X()int{return 1}\n")
	write("x_test.go", "package x\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) { X() }\n")
	r := Run(ctx, dir, opt)
	if r.Status != "fail" || r.Memory == nil || r.Memory.Transition != "first" || r.Memory.Current.FailedStep != "gofmt" || len(r.Memory.Current.Files) != 3 || len(r.Scope.Files) != 2 {
		t.Fatalf("expected original Git paths after full fallback: %+v", r)
	}
	write("x.go", "package x\n\nfunc X() int { return 1 }\n")
	r = Run(ctx, dir, opt)
	if r.Status != "pass" || r.Memory == nil || r.Memory.Transition != "recovered" || r.Memory.Previous.FailedStep != "gofmt" {
		t.Fatalf("missing recovery: %+v", r)
	}
	t.Run("lint", func(t *testing.T) {
		installTestLinter(t)
		lint := opt
		lint.Lint = true
		t.Setenv("LINT_TEST_FAIL", "1")
		failed := Run(ctx, dir, lint)
		if failed.Status != "fail" || len(failed.Checks) != 3 || failed.Checks[2].Name != "lint" ||
			!strings.Contains(failed.Checks[2].Output, "unchecked error") || failed.Memory == nil ||
			failed.Memory.Transition != "first" || !failed.Memory.Current.Lint || failed.Memory.Current.FailedStep != "lint" {
			t.Fatalf("expected separate lint failure before tests: %+v", failed)
		}
		race := lint
		race.Race = true
		tagged := Run(ctx, dir, race)
		if tagged.Status != "fail" || len(tagged.Checks) != 3 || !strings.Contains(tagged.Checks[2].Output, "--build-tags=race ./...") ||
			tagged.Memory == nil || tagged.Memory.Transition != "first" {
			t.Fatalf("expected race-tagged lint and separate history: %+v", tagged)
		}
		t.Setenv("LINT_TEST_FAIL", "0")
		fixed := Run(ctx, dir, lint)
		if fixed.Status != "pass" || len(fixed.Checks) != 5 || fixed.Checks[2].Output != "run --modules-download-mode=readonly --issues-exit-code=1 --fix=false ./..." ||
			fixed.Checks[4].Name != "coverage" || fixed.Memory == nil || fixed.Memory.Transition != "recovered" || fixed.Memory.Previous.FailedStep != "lint" {
			t.Fatalf("expected lint recovery and coverage: %+v", fixed)
		}
	})
	write(".git/codex-go-gate-memory-v1.json", "[")
	r = Run(ctx, dir, opt)
	if r.Status != "error" || !strings.Contains(r.Error, "record memory") || r.Memory != nil {
		t.Fatalf("history failure after pass: %+v", r)
	}
	write("x.go", "package x\nfunc X()int{return 1}\n")
	r = Run(ctx, dir, opt)
	if r.Status != "fail" || !strings.Contains(r.Error, "record memory") || r.Checks[0].Status != "fail" {
		t.Fatalf("lost check failure: %+v", r)
	}
}

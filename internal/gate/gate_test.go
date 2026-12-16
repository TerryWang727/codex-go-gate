package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		{"mode: set\n", 1, false},
		{"no header", 1, false},
		{"mode: set\njunk", 1, false},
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
	for _, data := range []string{strings.Repeat("x", 2*outputLimit), "failure"} {
		if n, err := log.Write([]byte(data)); n != len(data) || err != nil {
			t.Fatalf("write %d: %v", n, err)
		}
	}
	if len(log) != outputLimit || !strings.HasSuffix(string(log), "failure") {
		t.Fatal("lost tail")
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

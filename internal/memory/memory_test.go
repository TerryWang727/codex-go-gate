package memory

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func sample() Entry {
	return Entry{At: time.Now().UTC(), Files: []string{"a file.go"}, Packages: []string{"./pkg"}, MinCover: 100, Status: "pass"}
}

func TestTransitions(t *testing.T) {
	pass := sample()
	fail := pass
	fail.Status = "fail"
	fail.FailedStep = "test"
	store := Store(filepath.Join(t.TempDir(), "history"))
	for _, tc := range []struct {
		entry                Entry
		transition, previous string
	}{
		{pass, "first", ""}, {pass, "still_passing", "pass"}, {fail, "regressed", "pass"},
		{fail, "still_failing", "fail"}, {pass, "recovered", "fail"},
	} {
		got, err := store.Record(tc.entry)
		if err != nil || got.Transition != tc.transition || (tc.previous == "") != (got.Previous == nil) ||
			got.Previous != nil && got.Previous.Status != tc.previous {
			t.Fatalf("%s: %+v %v", tc.transition, got, err)
		}
	}
	if !strings.Contains(fail.String(), `step="test"`) {
		t.Fatal("failure step missing")
	}
	info, err := os.Stat(string(store))
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("private snapshot: %v %v", info, err)
	}
}

func TestCompareMatchesOnlyEquivalentScope(t *testing.T) {
	prev := sample()
	prev.Status, prev.FailedStep = "fail", "coverage"
	for _, change := range []func(*Entry){
		func(e *Entry) { e.Files = []string{"another.go"} },
		func(e *Entry) { e.Packages = []string{"./..."} },
		func(e *Entry) { e.Base = "main" },
		func(e *Entry) { e.Race = true },
		func(e *Entry) { e.Lint = true },
		func(e *Entry) { e.MinCover = 99 },
	} {
		other := sample()
		change(&other)
		got := compare(sample(), []Entry{other, prev, sample()})
		if got.Transition != "recovered" || got.Previous.FailedStep != "coverage" {
			t.Fatalf("matched different scope: %+v", got)
		}
	}
}

func TestRetention(t *testing.T) {
	store := Store(filepath.Join(t.TempDir(), "history"))
	e := sample()
	start := e.At
	for i := 0; i <= limit; i++ {
		e.At = start.Add(time.Duration(i) * time.Second)
		if _, err := store.Record(e); err != nil {
			t.Fatal(err)
		}
	}
	h, err := store.List()
	if err != nil || len(h) != limit || !h[0].At.Equal(e.At) || !h[limit-1].At.Equal(start.Add(time.Second)) {
		t.Fatalf("bad retention: %d %v", len(h), err)
	}
}

func TestStorageErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot")
	s := Store(path)
	if _, err := s.Record(Entry{}); err == nil {
		t.Fatal("accepted empty check")
	}
	if _, err := readHistory(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file disappeared: %v", err)
	}
	if _, err := Store(path + "\x00").List(); err == nil {
		t.Fatal("invalid path accepted")
	}
	if _, err := Store(filepath.Dir(path)).List(); err == nil {
		t.Fatal("directory accepted")
	}
	for _, bad := range []string{"[", "null", "[{}]"} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Record(sample()); err == nil || got != nil {
			t.Fatal("accepted corrupt memory")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != bad {
			t.Fatal("overwrote corrupt memory")
		}
		if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left lock: %v", err)
		}
	}
	if err := os.WriteFile(path+".lock", []byte("other writer"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Record(sample()); !errors.Is(err, os.ErrExist) {
		t.Fatalf("did not respect lock: %v", err)
	}
	f, err := os.CreateTemp(t.TempDir(), "lock")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := publish(f, path, []Entry{sample()}); err == nil {
		t.Fatal("published failed write")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "[{}]" {
		t.Fatal("lost snapshot")
	}
}

func TestWorktreePath(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(dir, "git metadata"))
	t.Setenv("GIT_WORK_TREE", dir)
	if _, err := Open(ctx, dir); err == nil {
		t.Fatal("non-repository accepted")
	}
	if _, err := inGitDir("relative"); err == nil {
		t.Fatal("non-absolute Git path")
	}
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	store, err := Open(ctx, dir)
	want, errPath := filepath.EvalSymlinks(os.Getenv("GIT_DIR"))
	if err != nil || errPath != nil || filepath.Dir(string(store)) != want {
		t.Fatalf("wrong store: %s %v %v", store, err, errPath)
	}
}

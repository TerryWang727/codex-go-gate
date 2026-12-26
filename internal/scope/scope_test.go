package scope

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, root, file, contents string) {
	t.Helper()
	path := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
}

func repository(t *testing.T) (string, func(...string)) {
	t.Helper()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	// Keep inherited Git hook variables away from the disposable repository.
	for _, key := range []string{"GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"} {
		if _, ok := os.LookupEnv(key); ok {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	root := filepath.Join(t.TempDir(), "space in path")
	write(t, root, "go.mod", "module example.org/check\n\ngo 1.23\n")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.org"}, args...)...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	return root, git
}

func expect(t *testing.T, root string, changed bool, base string, files, packages []string) {
	t.Helper()
	got, err := Resolve(context.Background(), root, Options{Changed: changed, Base: base})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Files, files) || !slices.Equal(got.Packages, packages) || got.Reason == "" {
		t.Fatalf("got %+v; want files %q, packages %q", got, files, packages)
	}
}

func TestFull(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"main.go", "sub/sub_test.go", "vendor/v.go", "testdata/f.go",
		"nested/go.mod", "nested/foo.go", ".git/config.go", "_ignored/i.go", ".hidden.go", "docs.md"} {
		write(t, root, path, "")
	}
	if err := os.Symlink(filepath.Join(root, "main.go"), filepath.Join(root, "link.go")); err != nil {
		t.Logf("symlink unavailable: %v", err)
	}
	expect(t, root, false, "", []string{"main.go", "sub/sub_test.go"}, []string{"./..."})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Resolve(ctx, root, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context: %v", err)
	}
}

func TestImportersAndMergeBase(t *testing.T) {
	root, git := repository(t)
	write(t, root, "lib/lib.go", "package lib\n")
	write(t, root, "mid/mid.go", "package mid\nimport _ \"example.org/check/lib\"\n")
	write(t, root, "app.go", "package app\nimport _ \"example.org/check/mid\"\n")
	write(t, root, "other/other.go", "package other\n")
	write(t, root, "test/test.go", "package test\n")
	write(t, root, "test/ext_test.go", "package test_test\nimport _ \"example.org/check/lib\"\n")
	write(t, root, "local/local_test.go", "package local\nimport _ \"example.org/check/lib\"\n")
	write(t, root, "embedded/data/data.go", "package data\n")
	write(t, root, "embedded/embedded.go", "package embedded\nimport _ \"embed\"\n//go:embed data/*.go\nvar src string\n")
	git("add", ".")
	git("commit", "-qm", "initial")
	expect(t, root, true, "", nil, nil)
	git("branch", "feature")
	write(t, root, "other/other.go", "package other\nconst Main = 1\n")
	git("commit", "-qam", "main only")
	git("checkout", "-q", "feature")
	write(t, root, "lib/lib.go", "package lib\nconst Feature = 1\n")
	git("commit", "-qam", "feature only")
	expect(t, root, true, "main", []string{"lib/lib.go"}, []string{".", "./lib", "./local", "./mid", "./test"})

	write(t, root, "mid/mid.go", "package mid\n")
	git("add", "mid")
	write(t, root, "test/test.go", "package test\nconst Test = 1\n")
	write(t, root, "other/new file.go", "package other\n")
	expect(t, root, true, "", []string{"mid/mid.go", "other/new file.go", "test/test.go"},
		[]string{".", "./mid", "./other", "./test"})
	git("add", ".")
	git("commit", "-qm", "mixed changes")
	write(t, root, "embedded/data/data.go", "package data\nconst Foo = true\n")
	expect(t, root, true, "", []string{"embedded/data/data.go"}, []string{"./embedded", "./embedded/data"})
}

func TestFullFallbacks(t *testing.T) {
	root, git := repository(t)
	write(t, root, "lib.go", "package lib\n")
	files := []string{"lib.go"}
	all := []string{"./..."}
	expect(t, root, true, "", files, all)
	git("add", ".")
	git("commit", "-qm", "initial")
	write(t, root, "asset with spaces.txt", "source for go:embed\n")
	expect(t, root, true, "", files, all)
	git("add", ".")
	git("commit", "-qm", "asset")
	write(t, root, "testdata/input.go", "not a package")
	expect(t, root, true, "", files, all)
	git("add", ".")
	git("commit", "-qm", "fixture")
	git("mv", "lib.go", "new.go")
	expect(t, root, true, "", []string{"new.go"}, all)
	git("rm", "-f", "new.go")
	expect(t, root, true, "", nil, all)
}

func TestBadInput(t *testing.T) {
	root, git := repository(t)
	write(t, root, "nested/go.mod", "module example.org/inner\n")
	git("add", ".")
	git("commit", "-qm", "initial")
	for _, base := range []string{"missing-ref", "--help"} {
		if _, err := Resolve(context.Background(), root, Options{Changed: true, Base: base}); err == nil {
			t.Errorf("expected invalid base %q to fail", base)
		}
	}
	if _, err := Resolve(context.Background(), filepath.Join(root, "nested"), Options{Changed: true}); err == nil {
		t.Error("nested module should require full mode")
	}
	write(t, root, "bad.go", "package !!!")
	if _, err := Resolve(context.Background(), root, Options{Changed: true}); err == nil || !strings.Contains(err.Error(), "go list") {
		t.Fatalf("invalid package: %v", err)
	}
}

func TestMissingRoot(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	ctx := context.Background()
	if _, err := Resolve(ctx, missing, Options{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("resolving missing module: %v", err)
	}
	// A checkout may also disappear after the initial path resolution.
	if _, err := full(ctx, missing, "full module"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("walking missing module: %v", err)
	}
}

func TestDirectoryReplaced(t *testing.T) {
	root, git := repository(t)
	write(t, root, "sub/lib.go", "package sub\n")
	git("add", ".")
	// Ignore the replacement file so Git only reports the tracked deletion.
	write(t, root, ".gitignore", "/sub\n")
	git("add", ".gitignore")
	git("commit", "-qm", "initial")
	sub := filepath.Join(root, "sub")
	if err := os.Rename(sub, filepath.Join(t.TempDir(), "saved")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "sub", "not a directory")
	var pathErr *os.PathError
	if err := descend(sub); !errors.As(err, &pathErr) || filepath.Base(pathErr.Path) != "go.mod" {
		t.Fatalf("must propagate a failed module boundary check: %v", err)
	}
	_, err := Resolve(context.Background(), root, Options{Changed: true})
	if !errors.As(err, &pathErr) || filepath.Base(pathErr.Path) != "lib.go" {
		t.Fatalf("must report the inaccessible path returned by Git: %v", err)
	}
}

func TestGitCancellation(t *testing.T) {
	root, git := repository(t)
	git("add", ".")
	git("commit", "-qm", "initial")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Resolve(ctx, root, Options{Changed: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before resolving repository: %v", err)
	}
	for _, stop := range []string{"rev-parse", "diff", "ls-files"} {
		t.Run(stop, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			run := func(args ...string) ([]byte, error) {
				if ctx.Err() != nil {
					t.Fatalf("attempted git %s after cancellation", args[0])
				}
				if args[0] == stop {
					cancel()
				}
				return output(ctx, root, "git", args...)
			}
			// In particular, an interrupted HEAD lookup must not be mistaken
			// for a repository with no commits.
			if _, err := changedFiles(run, ""); !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation at git %s: %v", stop, err)
			}
		})
	}
}

func TestDisjointHistory(t *testing.T) {
	root, git := repository(t)
	git("add", ".")
	git("commit", "-qm", "initial")
	git("checkout", "--orphan", "unrelated")
	git("commit", "-qm", "other history")
	_, err := Resolve(context.Background(), root, Options{Changed: true, Base: "main"})
	if err == nil || !strings.Contains(err.Error(), "git merge-base") {
		t.Fatalf("expected missing merge base: %v", err)
	}
}

func TestUnusablePackageGraph(t *testing.T) {
	root := t.TempDir()
	dirs := map[string]bool{root: true}
	if _, err := selectPackages([]byte(`{"ImportPath":`), root, dirs); err == nil {
		t.Fatal("truncated go list output must fail")
	}
	// An outside match must trigger a full fallback even when every changed
	// local package has already been matched.
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	for _, dir := range []string{root, t.TempDir()} {
		if err := enc.Encode(map[string]any{"Dir": dir, "ImportPath": filepath.Base(dir), "Match": []string{"./..."}}); err != nil {
			t.Fatal(err)
		}
	}
	if targets, err := selectPackages(raw.Bytes(), root, dirs); err != nil || len(targets) != 0 {
		t.Fatalf("expected full fallback, got %q, %v", targets, err)
	}
}

func TestRaceImporters(t *testing.T) {
	root, git := repository(t)
	write(t, root, "lib/lib.go", "package lib\n")
	write(t, root, "caller/caller.go", "package caller\n")
	write(t, root, "caller/race_test.go", "//go:build race\n\npackage caller_test\nimport _ \"example.org/check/lib\"\n")
	write(t, root, "other/other.go", "package other\n")
	git("add", ".")
	git("commit", "-qm", "initial")
	write(t, root, "lib/lib.go", "package lib\nconst N = 1\n")
	expect(t, root, true, "", []string{"lib/lib.go"}, []string{"./lib"})
	plan, err := Resolve(context.Background(), root, Options{Changed: true, Race: true})
	if err != nil || !slices.Equal(plan.Packages, []string{"./caller", "./lib"}) {
		t.Fatalf("race-only importer missing: %+v, %v", plan, err)
	}
}

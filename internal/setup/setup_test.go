package setup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

const (
	skillPath = ".agents/skills/go-gate/SKILL.md"
	ciPath    = ".github/workflows/go-gate.yml"
)

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "AGENTS.md", []byte("local instructions"))
	run := func(dryRun, ci bool, want ...string) {
		t.Helper()
		got, err := Install(dir, dryRun, ci)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("Install(%t, %t) = %q, %v, want %q", dryRun, ci, got, err, want)
		}
	}
	run(true, true, "would create "+skillPath, "would create "+ciPath)
	absent(t, dir, ".agents")
	absent(t, dir, ".github")
	run(false, false, "created "+skillPath)
	absent(t, dir, ".github")
	run(false, true, "unchanged "+skillPath, "created "+ciPath)
	run(false, true, "unchanged "+skillPath, "unchanged "+ciPath)
	for name, want := range map[string][]byte{
		"AGENTS.md": []byte("local instructions"),
		skillPath:   skill,
		ciPath:      workflow,
	} {
		checkContents(t, dir, name, want)
	}
}

func TestConflictBlocksAllWrites(t *testing.T) {
	for _, name := range []string{skillPath, ciPath, ".github/workflows"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			data := bytes.Repeat([]byte{'x'}, len(workflow))
			write(t, dir, name, data)
			for _, dryRun := range []bool{true, false} {
				if _, err := Install(dir, dryRun, true); err == nil {
					t.Fatalf("accepted a conflicting file (dryRun=%t)", dryRun)
				}
				checkContents(t, dir, name, data)
				if name == skillPath {
					absent(t, dir, ".github")
				} else {
					absent(t, dir, ".agents")
				}
			}
		})
	}
}

func TestRejectSymlinks(t *testing.T) {
	for _, name := range []string{".agents", ".agents/skills/go-gate", skillPath, ".github/workflows", ciPath} {
		t.Run(name, func(t *testing.T) {
			dir, outside := t.TempDir(), t.TempDir()
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			dest := outside
			if name == skillPath || name == ciPath {
				dest = filepath.Join(outside, "missing")
			}
			if err := os.Symlink(dest, path); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("cannot create symlink: %v", err)
				}
				t.Fatal(err)
			}
			if _, err := Install(dir, false, true); err == nil {
				t.Fatal("accepted symlink")
			}
			entries, err := os.ReadDir(outside)
			if err != nil || len(entries) != 0 {
				t.Fatalf("outside directory: %v, %v", entries, err)
			}
		})
	}
}

func TestExclusiveCreate(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, skillPath, []byte("new file"))
	if err := (target{skillPath, skill}).create(dir); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected existing file error, got %v", err)
	}
	checkContents(t, dir, skillPath, []byte("new file"))
}

func write(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func absent(t *testing.T, dir, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s absent, got error %v", name, err)
	}
}

func checkContents(t *testing.T, dir, name string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("unexpected contents for %s, error %v", name, err)
	}
}

// Package setup installs the repository skill and optional GitHub Actions job.
package setup

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed templates/SKILL.md
var skill []byte

//go:embed templates/go-gate.yml
var workflow []byte

type target struct {
	path    string
	data    []byte
	present bool
}

// Install checks all destinations before writing. A matching file is left intact.
// The caller supplies the root of a trusted module with a stable directory tree.
func Install(dir string, dryRun, ci bool) ([]string, error) {
	files := []target{{path: ".agents/skills/go-gate/SKILL.md", data: skill}}
	if ci {
		files = append(files, target{path: ".github/workflows/go-gate.yml", data: workflow})
	}

	for i, file := range files {
		ok, err := file.inspect(dir)
		if err != nil {
			return nil, err
		}
		files[i].present = ok
	}
	return apply(dir, dryRun, files)
}

func apply(dir string, dryRun bool, files []target) ([]string, error) {
	var lines []string
	for _, file := range files {
		switch {
		case file.present:
			lines = append(lines, "unchanged "+file.path)
		case dryRun:
			lines = append(lines, "would create "+file.path)
		default:
			if err := file.create(dir); err != nil {
				return lines, err
			}
			lines = append(lines, "created "+file.path)
		}
	}
	return lines, nil
}

func (t target) inspect(dir string) (bool, error) {
	path := filepath.Clean(dir)
	parts := strings.Split(t.path, "/")
	for i := 0; ; i++ {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if i == len(parts) {
			return t.compare(path, info)
		}
		if !info.IsDir() {
			return false, fmt.Errorf("expected a directory, refusing file or symlink: %s", path)
		}
		path = filepath.Join(path, parts[i])
	}
}

func (t target) compare(path string, info os.FileInfo) (bool, error) {
	if !info.Mode().IsRegular() || info.Size() != int64(len(t.data)) {
		return false, fmt.Errorf("refusing to overwrite %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(data, t.data) {
		return false, fmt.Errorf("refusing to overwrite %s", path)
	}
	return true, nil
}

func (t target) create(dir string) error {
	path := filepath.Join(dir, t.path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(t.data)
	return errors.Join(err, f.Close())
}

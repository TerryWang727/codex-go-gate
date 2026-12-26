// Package scope selects source files and package arguments for a Go module.
package scope

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TerryWang727/codex-go-gate/internal/runner"
)

// Plan uses slash-separated, module-relative files and Go package patterns.
type Plan struct {
	// Changes preserves the original diff when Files expands to the full module.
	Changes  []string `json:"-"`
	Files    []string `json:"files"`
	Packages []string `json:"packages"`
	Reason   string   `json:"reason"`
}

type Options struct {
	Changed bool
	Base    string
	Race    bool
}

// Resolve plans checks against the working tree, including untracked files.
// In changed mode base defaults to HEAD; explicit refs use their merge base.
func Resolve(ctx context.Context, dir string, opt Options) (Plan, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Plan{}, err
	}
	if !opt.Changed {
		return full(ctx, root, "full module")
	}
	files, err := changes(ctx, root, opt.Base)
	if err != nil {
		return Plan{}, err
	}
	if len(files) == 0 {
		return Plan{Files: []string{}, Packages: []string{}, Reason: "no changes"}, nil
	}
	plan, err := planChanges(ctx, root, files, opt.Race)
	plan.Changes = files
	return plan, err
}

func planChanges(ctx context.Context, root string, files []string, race bool) (Plan, error) {
	dirs := make(map[string]bool)
	for _, file := range files {
		if !strings.HasSuffix(file, ".go") || hidden(filepath.Base(file)) {
			return full(ctx, root, "change outside Go sources may affect the entire module")
		}
		path := filepath.Join(root, file)
		info, err := os.Lstat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Plan{}, err
		}
		if err != nil || !info.Mode().IsRegular() {
			return full(ctx, root, "deleted, renamed or non-regular Go file")
		}
		dirs[filepath.Dir(path)] = true
	}
	packages, err := affected(ctx, root, dirs, race)
	if err != nil {
		return Plan{}, err
	}
	if len(packages) == 0 {
		return full(ctx, root, "a changed directory is outside the package graph")
	}
	return Plan{Files: files, Packages: packages, Reason: "changed packages and their importers (including tests)"}, nil
}

func hidden(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// descend skips directories outside the current module or ignored by Go.
func descend(path string) error {
	name := filepath.Base(path)
	if hidden(name) || name == "testdata" || name == "vendor" {
		return fs.SkipDir
	}
	_, err := os.Lstat(filepath.Join(path, "go.mod"))
	if err == nil {
		return fs.SkipDir
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func full(ctx context.Context, root, reason string) (Plan, error) {
	plan := Plan{Files: []string{}, Packages: []string{"./..."}, Reason: reason}
	err := fs.WalkDir(os.DirFS(root), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil || path == "." {
			return ctx.Err()
		}
		if d.IsDir() {
			return descend(filepath.Join(root, path))
		}
		name := d.Name()
		if d.Type().IsRegular() && !hidden(name) && strings.HasSuffix(name, ".go") {
			plan.Files = append(plan.Files, path)
		}
		return nil
	})
	return plan, err
}

func output(ctx context.Context, dir, tool string, args ...string) ([]byte, error) {
	cmd := runner.New(ctx, dir, tool, args...)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
		}
		return nil, fmt.Errorf("%s %s: %w", tool, args[0], err)
	}
	return out, nil
}

func changes(ctx context.Context, root, base string) ([]string, error) {
	git := func(args ...string) ([]byte, error) {
		return output(ctx, root, "git", args...)
	}
	prefix, err := git("rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimRight(prefix, "\r\n")) != 0 {
		return nil, errors.New("changed mode requires the module root to be the Git root")
	}
	return changedFiles(git, base)
}

func changedFiles(git func(...string) ([]byte, error), base string) ([]string, error) {
	ref := "HEAD"
	if base != "" {
		if strings.HasPrefix(base, "-") {
			return nil, errors.New("base cannot start with '-'")
		}
		commit, err := git("rev-parse", "--verify", "--end-of-options", base+"^{commit}")
		if err != nil {
			return nil, err
		}
		ancestor, err := git("merge-base", "HEAD", strings.TrimSpace(string(commit)))
		if err != nil {
			return nil, err
		}
		ref = strings.TrimSpace(string(ancestor))
	} else if _, err := git("rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, err
		}
		// On an unborn branch, compare all tracked and untracked files.
		all, err := git("ls-files", "--cached", "--others", "--exclude-standard", "-z")
		return paths(all), err
	}
	// Disabling rename detection exposes the removed path for a full fallback.
	diff, err := git("diff", "--name-only", "--no-renames", "-z", ref, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := git("ls-files", "--others", "--exclude-standard", "-z")
	return paths(append(diff, untracked...)), err
}

func paths(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	names := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	slices.Sort(names)
	return slices.Compact(names)
}

// affected follows the reverse import graph, including intermediate dependencies
// outside the module. Only packages matched by ./... become check targets.
func affected(ctx context.Context, root string, dirs map[string]bool, race bool) ([]string, error) {
	args := []string{"list", "-mod=readonly", "-deps", "-test",
		"-json=Dir,ImportPath,Match,ForTest,Imports,EmbedFiles,TestEmbedFiles,XTestEmbedFiles"}
	if race {
		args = append(args, "-tags=race")
	}
	raw, err := output(ctx, root, "go", append(args, "./...")...)
	if err != nil {
		return nil, err
	}
	return selectPackages(raw, root, dirs)
}

func selectPackages(raw []byte, root string, dirs map[string]bool) ([]string, error) {
	importers := make(map[string][]string)
	targets := make(map[string]string)
	missing := maps.Clone(dirs)
	var queue []string
	dec := json.NewDecoder(bytes.NewReader(raw))
	for dec.More() {
		var p struct {
			Dir, ImportPath, ForTest                    string
			Imports, Match                              []string
			EmbedFiles, TestEmbedFiles, XTestEmbedFiles []string
		}
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		for _, dep := range p.Imports {
			importers[dep] = append(importers[dep], p.ImportPath)
		}
		// An embed pattern can include .go sources from another package.
		for _, file := range append(append(p.EmbedFiles, p.TestEmbedFiles...), p.XTestEmbedFiles...) {
			if dirs[filepath.Dir(filepath.Join(p.Dir, file))] {
				queue = append(queue, p.ImportPath)
				break
			}
		}
		if dirs[p.Dir] {
			queue = append(queue, p.ImportPath)
		}
		if p.ForTest != "" {
			// A test variant may import dependencies absent from production.
			importers[p.ImportPath] = append(importers[p.ImportPath], p.ForTest)
		} else if len(p.Match) > 0 {
			rel, err := filepath.Rel(root, p.Dir)
			if err != nil || !filepath.IsLocal(rel) {
				return nil, nil
			}
			if rel != "." {
				rel = "./" + filepath.ToSlash(rel)
			}
			targets[p.ImportPath] = rel
			delete(missing, p.Dir)
		}
	}
	if len(missing) != 0 {
		return nil, nil
	}
	seen := make(map[string]bool)
	var packages []string
	for len(queue) != 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		queue = append(queue, importers[name]...)
		if rel, ok := targets[name]; ok {
			packages = append(packages, rel)
		}
	}
	slices.Sort(packages)
	return packages, nil
}

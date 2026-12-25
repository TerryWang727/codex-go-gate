// Package memory remembers completed checks in the current Git worktree.
// A match describes a comparable scope, never a reusable test result.
package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/TerryWang727/codex-go-gate/internal/runner"
)

const limit = 50

// Entry contains only gate metadata. Files are the original sorted Git paths,
// including deleted paths even when scope selection expanded to the full module.
type Entry struct {
	At         time.Time `json:"at"`
	Files      []string  `json:"files"`
	Packages   []string  `json:"packages"`
	Base       string    `json:"base,omitempty"`
	Lint       bool      `json:"lint"`
	Race       bool      `json:"race"`
	MinCover   float64   `json:"min_cover"`
	Status     string    `json:"status"`
	FailedStep string    `json:"failed_step,omitempty"`
}

type Recall struct {
	Current    Entry  `json:"current"`
	Previous   *Entry `json:"previous,omitempty"`
	Transition string `json:"transition"`
}

func compare(current Entry, history []Entry) *Recall {
	result := &Recall{Current: current, Transition: "first"}
	for _, prev := range history {
		if prev.Base != current.Base || prev.Lint != current.Lint || prev.Race != current.Race || prev.MinCover != current.MinCover ||
			!slices.Equal(prev.Files, current.Files) || !slices.Equal(prev.Packages, current.Packages) {
			continue
		}
		result.Previous = &prev
		switch {
		case prev.Status == current.Status && current.Status == "pass":
			result.Transition = "still_passing"
		case prev.Status == current.Status:
			result.Transition = "still_failing"
		case current.Status == "pass":
			result.Transition = "recovered"
		default:
			result.Transition = "regressed"
		}
		break
	}
	return result
}

func (e Entry) String() string {
	return fmt.Sprintf("%s %s step=%q files=%q packages=%q base=%q lint=%t race=%t min-cover=%g",
		e.At.UTC().Format(time.RFC3339), e.Status, e.FailedStep, e.Files, e.Packages, e.Base, e.Lint, e.Race, e.MinCover)
}

type Store string

func Open(ctx context.Context, dir string) (Store, error) {
	// Linked worktrees have a .git file, with metadata in a separate directory.
	out, err := runner.New(ctx, dir, "git", "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return "", fmt.Errorf("locate Git worktree memory: %w", err)
	}
	return inGitDir(strings.TrimSuffix(string(out), "\n"))
}

func inGitDir(root string) (Store, error) {
	if !filepath.IsAbs(root) {
		return "", errors.New("expected an absolute Git directory")
	}
	return Store(filepath.Join(root, "codex-go-gate-memory-v1.json")), nil
}

func (s Store) List() ([]Entry, error) {
	info, err := os.Lstat(string(s))
	if errors.Is(err, os.ErrNotExist) {
		return []Entry{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular memory file at %s", s)
	}
	return readHistory(string(s))
}

func readHistory(path string) ([]Entry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var history []Entry
	if err := json.Unmarshal(data, &history); err != nil {
		return nil, fmt.Errorf("read memory: %w", err)
	}
	if history == nil || len(history) > limit {
		return nil, errors.New("invalid memory history")
	}
	for _, e := range history {
		if !e.valid() {
			return nil, errors.New("invalid memory entry")
		}
	}
	return history, nil
}

func (e Entry) valid() bool {
	failed := slices.Contains([]string{"gofmt", "vet", "test", "coverage"}, e.FailedStep) || (e.Lint && e.FailedStep == "lint")
	return !e.At.IsZero() && len(e.Files) > 0 && len(e.Packages) > 0 && e.MinCover >= 0 && e.MinCover <= 100 &&
		((e.Status == "pass" && e.FailedStep == "") || (e.Status == "fail" && failed))
}

// Record holds an exclusive lock only during read-modify-publish. Readers
// always see a complete snapshot. A stale lock fails explicitly.
func (s Store) Record(current Entry) (result *Recall, err error) {
	if !current.valid() {
		return nil, errors.New("cannot record an incomplete check")
	}
	lock := string(s) + ".lock"
	f, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			result = nil
			err = errors.Join(err, os.Remove(lock))
		}
	}()
	history, err := s.List()
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	result = compare(current, history)
	next := append([]Entry{current}, history[:min(len(history), limit-1)]...)
	return result, publish(f, string(s), next)
}

func publish(f *os.File, path string, next []Entry) error {
	writeErr := json.NewEncoder(f).Encode(next)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

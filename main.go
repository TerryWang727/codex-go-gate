// Command codex-go-gate checks a single Go module from its root.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/TerryWang727/codex-go-gate/internal/gate"
	"github.com/TerryWang727/codex-go-gate/internal/memory"
	"github.com/TerryWang727/codex-go-gate/internal/runner"
	"github.com/TerryWang727/codex-go-gate/internal/setup"
)

const version = "v0.2.0"
const usage = `codex-go-gate — quality checks for a single Go module

  codex-go-gate doctor
  codex-go-gate init [--dry-run] [--ci]
  codex-go-gate check [--changed [--base REF] [--memory]] [--json] [--race] [--min-cover 100] [--timeout 10m]
  codex-go-gate memory [--json]
  codex-go-gate version

Run at the directory containing go.mod. Use check --help for flags.
Exit codes: 0 passed or skipped, 1 check failed, 2 usage or setup error.`

var exitProcess = os.Exit

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Getwd, os.Stdout, os.Stderr)
	stop()
	exitProcess(code)
}

func run(ctx context.Context, args []string, getwd func() (string, error), out, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	// Report parse errors once, through the same renderer as validation errors.
	fs.SetOutput(io.Discard)
	var opt gate.Options
	var dry, ci, asJSON bool
	var timeout time.Duration
	switch cmd {
	case "help", "--help", "-h":
		fmt.Fprintln(out, usage)
		return 0
	case "version", "--version", "-v", "doctor":
	case "init":
		fs.BoolVar(&dry, "dry-run", false, "show planned changes without writing files")
		fs.BoolVar(&ci, "ci", false, "also create a GitHub Actions workflow")
	case "memory":
		fs.BoolVar(&asJSON, "json", false, "print recent checks as JSON")
	case "check":
		fs.BoolVar(&opt.Memory, "memory", false, "remember and compare completed --changed runs in this Git worktree")
		fs.BoolVar(&asJSON, "json", false, "write a machine-readable report to stdout")
		fs.BoolVar(&opt.Changed, "changed", false, "select changed packages and local dependents using Git")
		fs.StringVar(&opt.Base, "base", "", "compare changes with the merge base of REF and HEAD (requires --changed)")
		fs.BoolVar(&opt.Race, "race", false, "run tests with Go's race detector")
		fs.Float64Var(&opt.MinCover, "min-cover", 100, "minimum statement coverage percent across selected packages (0 disables)")
		fs.DurationVar(&timeout, "timeout", 10*time.Minute, "overall deadline for planning and checks")
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fail := func(err error) int {
		if asJSON {
			return render(out, stderr, gate.Report{Status: "error", Checks: []gate.Check{}, Error: err.Error()}, true)
		}
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(out)
			fs.Usage()
			return 0
		}
		return fail(err)
	}
	if fs.NArg() != 0 {
		return fail(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if cmd == "version" || cmd == "--version" || cmd == "-v" {
		fmt.Fprintln(out, "codex-go-gate", version)
		return 0
	}
	dir, err := getwd()
	if err != nil {
		return fail(err)
	}
	if info, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil || !info.Mode().IsRegular() {
		return fail(errors.New("run from the Go module root containing go.mod"))
	}
	switch cmd {
	case "init":
		lines, err := setup.Install(dir, dry, ci)
		for _, line := range lines {
			fmt.Fprintln(out, line)
		}
		if err != nil {
			return fail(err)
		}
		return 0
	case "memory":
		if err := showMemory(ctx, dir, out, asJSON); err != nil {
			return fail(err)
		}
		return 0
	case "doctor":
		if err := doctor(ctx, dir, out); err != nil {
			return fail(err)
		}
		return 0
	}
	if opt.Memory && !opt.Changed {
		return fail(errors.New("--memory requires --changed"))
	}
	var baseSet bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "base" {
			baseSet = true
		}
	})
	if baseSet && strings.TrimSpace(opt.Base) == "" {
		return fail(errors.New("--base cannot be empty"))
	}
	if opt.Base != "" && !opt.Changed {
		return fail(errors.New("--base requires --changed"))
	}
	if math.IsNaN(opt.MinCover) || opt.MinCover < 0 || opt.MinCover > 100 {
		return fail(errors.New("--min-cover must be between 0 and 100"))
	}
	if timeout <= 0 {
		return fail(errors.New("--timeout must be positive"))
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return render(out, stderr, gate.Run(ctx, dir, opt), asJSON)
}

func showMemory(ctx context.Context, dir string, out io.Writer, asJSON bool) error {
	store, err := memory.Open(ctx, dir)
	if err != nil {
		return err
	}
	entries, err := store.List()
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(entries)
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, "no recorded checks")
	}
	for _, entry := range entries {
		fmt.Fprintln(out, entry)
	}
	return nil
}

func doctor(ctx context.Context, dir string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, tool := range []string{"go", "gofmt", "git"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			if tool == "git" {
				fmt.Fprintln(out, "git missing (--changed unavailable)")
				continue
			}
			return err
		}
		fmt.Fprintln(out, tool, path)
	}
	data, err := runner.New(ctx, dir, "go", "list", "-mod=readonly", "-m").CombinedOutput()
	if err != nil {
		return fmt.Errorf("go list -m: %w\n%s", err, data)
	}
	fmt.Fprintln(out, "module", strings.TrimSpace(string(data)))
	return nil
}

func render(out, stderr io.Writer, r gate.Report, asJSON bool) int {
	if asJSON {
		if err := json.NewEncoder(out).Encode(r); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	} else {
		if r.Scope.Reason != "" {
			fmt.Fprintf(out, "scope: %s (%d files) %s\n", r.Scope.Reason, len(r.Scope.Files), strings.Join(r.Scope.Packages, " "))
		}
		for _, c := range r.Checks {
			fmt.Fprintf(out, "[%s] %s (%d ms)\n", c.Status, c.Name, c.DurationMS)
			if c.Output != "" {
				fmt.Fprintln(out, c.Output)
			}
		}
		if m := r.Memory; m != nil {
			fmt.Fprintln(out, "memory:", m.Transition)
			if m.Previous != nil {
				fmt.Fprintln(out, "previous:", m.Previous)
			}
		}
		if r.Error != "" {
			fmt.Fprintln(stderr, "error:", r.Error)
		}
		fmt.Fprintln(out, "result:", r.Status)
	}
	switch r.Status {
	case "pass", "skipped":
		return 0
	case "fail":
		return 1
	default:
		return 2
	}
}

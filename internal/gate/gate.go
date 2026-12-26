// Package gate runs an ordered, fail-fast set of Go checks.
package gate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TerryWang727/codex-go-gate/internal/memory"
	"github.com/TerryWang727/codex-go-gate/internal/runner"
	"github.com/TerryWang727/codex-go-gate/internal/scope"
)

type Options struct {
	Memory   bool
	Changed  bool
	Base     string
	Race     bool
	Lint     bool
	MinCover float64
}

type Check struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	Output     string `json:"output,omitempty"`
}

type Report struct {
	Memory *memory.Recall `json:"memory,omitempty"`
	Status string         `json:"status"`
	Scope  scope.Plan     `json:"scope"`
	Checks []Check        `json:"checks"`
	Error  string         `json:"error,omitempty"`
}

func (r *Report) problem(err error) {
	r.Status = "error"
	r.Error = err.Error()
}

func (r *Report) step(name string, run func() (string, error)) bool {
	start := time.Now()
	output, err := run()
	c := Check{Name: name, Status: "pass", DurationMS: time.Since(start).Milliseconds(), Output: strings.TrimSpace(output)}
	if err != nil {
		c.Status, r.Status = "fail", "fail"
		c.Output = strings.TrimSpace(c.Output + "\n" + err.Error())
	}
	r.Checks = append(r.Checks, c)
	return err == nil
}

// Run expects a Go module root. Skip only when change detection found no work.
func Run(ctx context.Context, dir string, opt Options) (r Report) {
	r.Checks = []Check{}
	plan, err := scope.Resolve(ctx, dir, scope.Options{Changed: opt.Changed, Base: opt.Base, Race: opt.Race})
	if err != nil {
		r.problem(err)
		return
	}
	r.Scope = plan
	if !r.ready(opt.Changed) {
		return
	}
	if err := r.verify(ctx, dir, opt); err != nil {
		r.problem(err)
		return
	}
	// History is advisory: only compare after verification and never
	// remember a canceled run, a planning error or an empty diff.
	if opt.Memory && len(plan.Changes) > 0 && ctx.Err() == nil {
		if err := r.remember(ctx, dir, opt); err != nil {
			r.Error = fmt.Sprintf("record memory: %v", err)
			if r.Status == "pass" {
				r.Status = "error"
			}
		}
	}
	return
}

func (r *Report) remember(ctx context.Context, dir string, opt Options) error {
	store, err := memory.Open(ctx, dir)
	if err != nil {
		return err
	}
	entry := memory.Entry{At: time.Now().UTC(), Files: r.Scope.Changes, Packages: r.Scope.Packages,
		Base: opt.Base, Lint: opt.Lint, Race: opt.Race, MinCover: opt.MinCover, Status: r.Status}
	if r.Status == "fail" {
		entry.FailedStep = r.Checks[len(r.Checks)-1].Name
	}
	r.Memory, err = store.Record(entry)
	return err
}

// An empty scope is a valid skip only for an empty change set.
func (r *Report) ready(changed bool) bool {
	plan := r.Scope
	if len(plan.Packages) == 0 {
		if changed && len(plan.Files) == 0 {
			r.Status = "skipped"
		} else {
			r.problem(errors.New("no packages selected"))
		}
		return false
	}
	if len(plan.Files) == 0 {
		r.problem(errors.New("no Go sources found in this module"))
		return false
	}
	return true
}

func (r *Report) verify(ctx context.Context, dir string, opt Options) (err error) {
	plan := r.Scope
	if !r.step("gofmt", func() (string, error) {
		// Batch file names so large modules do not exceed OS argument limits.
		for files := plan.Files; len(files) > 0; {
			args := []string{"-l"}
			for size := 0; len(files) > 0 && size < 12000; {
				size += len(files[0]) + 3
				args = append(args, "./"+files[0])
				files = files[1:]
			}
			out, err := command(ctx, dir, "gofmt", args...)
			if err != nil {
				return out, err
			}
			if out != "" {
				return out, errors.New("run gofmt -w on the listed files")
			}
		}
		return "", nil
	}) {
		return nil
	}
	if !r.step("vet", func() (string, error) {
		args := []string{"vet", "-mod=readonly"}
		if opt.Race {
			args = append(args, "-tags=race")
		}
		return command(ctx, dir, "go", append(args, plan.Packages...)...)
	}) {
		return nil
	}

	if opt.Lint && !r.step("lint", func() (string, error) {
		args := []string{"run", "--modules-download-mode=readonly", "--issues-exit-code=1", "--fix=false"}
		if opt.Race {
			args = append(args, "--build-tags=race")
		}
		return command(ctx, dir, "golangci-lint", append(args, plan.Packages...)...)
	}) {
		return nil
	}

	args := []string{"test", "-mod=readonly", "-count=1"}
	if opt.Race {
		args = append(args, "-race")
	}
	var profile string
	if opt.MinCover > 0 {
		tmp, err := os.MkdirTemp("", "go-gate-")
		if err != nil {
			return fmt.Errorf("create coverage directory: %w", err)
		}
		defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
		profile = filepath.Join(tmp, "coverage.out")
		args = append(args, "-coverprofile="+profile)
	}
	if !r.step("test", func() (string, error) {
		return command(ctx, dir, "go", append(args, plan.Packages...)...)
	}) {
		return nil
	}
	if profile != "" && !r.step("coverage", func() (string, error) {
		return checkProfile(profile, opt.MinCover)
	}) {
		return nil
	}
	r.Status = "pass"
	return nil
}

func checkProfile(path string, minCover float64) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	summary, err := coverage(file, minCover)
	return summary, errors.Join(err, file.Close())
}

// Compare exact statement counts instead of rounded per-package percentages.
// The location can contain spaces and drive letters, so read from the right.
func coverage(reader io.Reader, minCover float64) (string, error) {
	lines := bufio.NewScanner(reader)
	if !lines.Scan() {
		return "", errors.New("missing Go coverage header")
	}
	switch lines.Text() {
	case "mode: set", "mode: count", "mode: atomic":
	default:
		return "", errors.New("invalid Go coverage mode")
	}
	var hit, total uint64
	for lines.Scan() {
		// Go writes two space-delimited decimal fields at the end. Parse
		// directly from the scanner buffer without splitting the source path.
		line := lines.Bytes()
		last := bytes.LastIndexByte(line, ' ')
		if last < 1 {
			return "", errors.New("malformed coverage record")
		}
		prev := bytes.LastIndexByte(line[:last], ' ')
		if prev < 1 {
			return "", errors.New("malformed coverage record")
		}
		statements, err := strconv.ParseUint(string(line[prev+1:last]), 10, 32)
		if err != nil {
			return "", err
		}
		count, err := strconv.ParseUint(string(line[last+1:]), 10, 64)
		if err != nil {
			return "", err
		}
		total += statements
		if count > 0 {
			hit += statements
		}
	}
	if err := lines.Err(); err != nil {
		return "", err
	}
	if total == 0 {
		return "", errors.New("no statements measured")
	}
	percent := 100 * float64(hit) / float64(total)
	summary := fmt.Sprintf("%.3f%% (%d/%d statements), minimum %g%%", percent, hit, total, minCover)
	if percent < minCover {
		return summary, errors.New("coverage below threshold")
	}
	return summary, nil
}

// Keep the end of large test logs without buffering an entire build.
const outputLimit = 64 << 10

// Grow small logs on demand. After the buffer fills, next points to
// the oldest byte. Reassemble in chronological order once at the end.
type tail struct {
	data      []byte
	next      int
	truncated bool
}

func (b *tail) Write(p []byte) (int, error) {
	n := len(p)
	if cap(b.data) < outputLimit && len(b.data)+n > 4096 {
		data := make([]byte, len(b.data), outputLimit)
		copy(data, b.data)
		b.data = data
	}
	if n >= outputLimit {
		b.truncated = len(b.data) > 0 || n > outputLimit
		b.data = append(b.data[:0], p[n-outputLimit:]...)
		b.next = 0
		return n, nil
	}
	take := min(n, outputLimit-len(b.data))
	b.data = append(b.data, p[:take]...)
	p = p[take:]
	if len(p) > 0 {
		b.truncated = true
		copied := copy(b.data[b.next:], p)
		copy(b.data, p[copied:])
		b.next = (b.next + len(p)) % outputLimit
	}
	return n, nil
}

func (b *tail) String() string {
	if !b.truncated {
		return string(b.data)
	}
	return "[last 64 KiB]\n" + string(b.data[b.next:]) + string(b.data[:b.next])
}

func command(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := runner.New(ctx, dir, name, args...)
	var output tail
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()
	out := output.String()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	return out, err
}

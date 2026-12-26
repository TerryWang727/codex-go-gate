# codex-go-gate

[![CI](https://github.com/TerryWang727/codex-go-gate/actions/workflows/ci.yml/badge.svg)](https://github.com/TerryWang727/codex-go-gate/actions/workflows/ci.yml)
[中文说明](README.zh-CN.md) · [Releases](https://github.com/TerryWang727/codex-go-gate/releases) · [MITNC-1.1](LICENSE)

Run the same Go checks from your terminal, Codex, and GitHub Actions.
During development, test the packages touched by a change and the packages
that import them. Before merging, check the whole module.

For example, a change in `lib/tax` might break a caller in `checkout` or a
test in `invoice`. The gate follows those imports, including test-only edges.
An unrelated `search` package can wait for the full run.

## Quick start

Requires Go 1.23+ with `gofmt` on PATH. Install Git for change detection.
The CLI uses only the Go standard library. Codex and an API key are optional.

Download the [v0.3.0 source ZIP](https://github.com/TerryWang727/codex-go-gate/archive/refs/tags/v0.3.0.zip) and extract it.

```sh
# From the extracted module root
go install .
# With the default Go installation directory
export PATH="$(go env GOPATH)/bin:$PATH"

# From the directory containing your project's go.mod
codex-go-gate doctor
codex-go-gate check
```

If you set `GOBIN`, add that directory to PATH instead. Only run checks in
trusted projects. Go tests execute project code, and Go may fetch dependencies.

For `--lint`, install [golangci-lint v2.16.0](https://github.com/golangci/golangci-lint/releases/tag/v2.16.0)
on PATH. Run `codex-go-gate doctor` to check discovery. Standalone checks
opt in with `--lint`. The Codex skill and generated CI workflow enable it.

## Choose the scope

| Command | Scope |
| --- | --- |
| `codex-go-gate check --changed` | Net working tree changes against HEAD, including staged, unstaged and non-ignored untracked files |
| `codex-go-gate check --changed --base origin/main` | Changes since the merge base with a locally available Git ref, including working tree edits |
| `codex-go-gate check --lint --race --min-cover 100` | Full module, lint, race detector, at least 100% statement coverage |
| `codex-go-gate check --json --timeout 5m` | Full module, structured report, five-minute overall deadline |

The gate stops on the first failing step.

1. `gofmt -l` lists files that need formatting. It leaves source files untouched.
2. `go vet -mod=readonly` checks the selected packages.
3. `--lint` runs `golangci-lint run` on the same packages using the project's lint configuration, read-only module mode and no automatic fixes. Findings or a missing executable fail the `lint` step with exit code 1.
4. `go test -mod=readonly -count=1` runs tests without reusing cached test results.
5. The coverage check divides covered statements by all measured statements across the selected packages. An empty profile fails a positive threshold. The default is 100%. Pass `--min-cover 0` to disable the threshold.

Use `--race` on a platform supporting Go's race detector with a C toolchain.
In this checkout, `--race` also selects the `race` build tag for dependency
discovery, vet and lint. A test that imports a changed package only under
`//go:build race` is included in `check --changed --race`. Run without
`--race` as well to check files guarded by `//go:build !race`.

The overall deadline defaults to 10 minutes. Go's own test timeouts still apply.
The gate clears inherited `GOFLAGS` for Go commands and the linter so an ambient test filter
cannot silently skip failures. It uses the current platform, workspace and
selected build tags. Run separate checks for other build configurations.

### How change detection works

The module root must also be the Git root in changed mode. The gate compares
the tree on disk, so an unstaged edit can supersede a staged edit. It uses
`go list -deps -test` to follow reverse imports transitively and account for
embedded Go sources. It formats only changed sources in a targeted run.

Deleted paths, renames, non-Go changes (including documentation and assets)
and unmapped directories trigger a full check. A clean diff returns
`skipped`. An invalid ref, incomplete Git history preventing a merge-base
calculation, or a broken package graph returns an error.

Full checks use `./...` in one module. Formatting excludes nested modules,
vendor, testdata, symlinks and names beginning with a dot or underscore.
Run the CLI separately in each module. Changes to external services or
runtime file reads can fall outside the import graph. Use a full check before
merging. Projects that require vendored builds or custom tags need their
own additional checks.

## Remember a change across runs

```sh
codex-go-gate check --changed --lint --memory
# Edit the files, then run a fresh check
codex-go-gate check --json --changed --lint --memory
codex-go-gate memory --json
```

Memory is opt-in. Use `--memory` with `--changed`. When a run finishes, the
gate compares it with the most recent check in the same Git worktree that
used the same changed paths, package targets, base argument, lint and race settings
and coverage threshold. The original Git paths still identify a change
when selection falls back to the full module.

Entries from v0.2.0 count as lint disabled. For example, a failing test followed by a passing check on the same paths
returns `memory.transition = "recovered"` and
`memory.previous.failed_step = "test"`. Other transitions are `first`,
`still_passing`, `still_failing` and `regressed`. Matching is by scope.
It can span commits and branches in one worktree. It does not establish
that two edits have the same content or that a particular edit fixed a bug.
Every run executes the checks again.

`memory` lists up to 50 completed runs, newest first. Each entry includes
the UTC time, matching fields, outcome and failed step. Source, command
output and test logs stay out of history. Skipped, canceled and planning
error runs add no entry. A normal check without `--memory` leaves history
untouched.

The snapshot is local to the worktree's Git metadata directory
(`git rev-parse --absolute-git-dir`), in `codex-go-gate-memory-v1.json`.
To forget all entries, remove only that file when no checks are running.
A writer takes an exclusive `.lock` file and replaces the snapshot atomically.
If the file is corrupt or locked, the gate reports the error and preserves
the snapshot. A failed check still exits 1. An otherwise passing check
exits 2 if recording failed.

## Use with Codex and GitHub Actions

```sh
codex-go-gate init --dry-run --ci
codex-go-gate init --ci
```

- `init` installs [the skill](internal/setup/templates/SKILL.md) at
  `.agents/skills/go-gate/SKILL.md`. In Codex CLI, ask
  **$go-gate verify my changes before handoff**. A skill guides the agent.
  It does not enforce branch protection.
- `--ci` also creates [a workflow](internal/setup/templates/go-gate.yml)
  for a module at the repository root. Commit it to check pushes and pull
  requests with read-only repository permissions, checksum-verified golangci-lint and a 100% statement coverage
  threshold. Set the check as required in your repository rules if you want
  it to block merges.
- Identical files are left intact. Conflicts and symlinks stop installation.
  Existing `AGENTS.md` files stay untouched. When upgrading, compare the linked
  templates with your local copies and merge changes explicitly. In a sandbox,
  use a writable temporary `GOCACHE` and make the installed binary available
  on PATH.

## Automate decisions

A successful validation exits **0**. A clean diff also exits **0** and is
reported as `skipped`. A failed step exits **1**. Usage, module, installation
and planning errors exit **2**. For machine consumers, put `--json` first
after `check` and inspect `status` as well as the exit code.

```json
{
  "status": "skipped",
  "scope": {"files": [], "packages": [], "reason": "no changes"},
  "checks": []
}
```

Each executed check contains `name`, `status`, `duration_ms` and optional
`output` with up to the last 64 KiB of command logs. Treat logs as project
data. Review them before sharing.

## Contributing

Build the current checkout with `go build .`. Run
`go run . check --lint --race --min-cover 100` before sending a pull request.
Include a minimal reproduction for bug reports and a regression test for fixes.
When updating the skill, keep the checked-in copy and the template identical.

## License

This source tree uses the [MIT + No Capture License (MITNC-1.1)](LICENSE).
It is source-available. Section 2 defines exclusions based on conduct.

Git tags v0.1.0, v0.1.1, v0.2.0 and v0.3.0 now use MITNC-1.1.
Only the license and the two READMEs changed in each tagged release.
Copies previously distributed under MIT retain their original terms.
Go proxies can still serve those copies. A versioned Go download may fail
[checksum verification](https://go.dev/doc/modules/publishing).
Use the GitHub source archive and `go install .` for the updated edition.

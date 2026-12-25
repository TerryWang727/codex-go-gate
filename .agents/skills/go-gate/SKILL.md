---
name: go-gate
description: Verify Go changes during development or before handoff. Run affected packages first, then the full module, and report scope and failures.
---

# Verify Go changes

Run commands at the module root in a trusted checkout. Tests execute project code.

1. Read the module path in `go.mod`. For `github.com/TerryWang727/codex-go-gate` itself, use `go run . check` with the same flags to test the working tree.
2. In another module, use the installed `codex-go-gate` binary. Install or upgrade with `go install github.com/TerryWang727/codex-go-gate@v0.3.0` and put the Go binary directory on PATH. Use `doctor` to locate `golangci-lint`. Install [v2.16.0](https://github.com/golangci/golangci-lint/releases/tag/v2.16.0) on PATH if missing.
3. During iteration, run `codex-go-gate check --changed --lint`. If the user wants change memory, add `--memory` and inspect `codex-go-gate memory --json` for prior failures. History is advisory. Always run fresh checks. For a branch comparison, add `--base REF` using the actual target ref. If Git history is unavailable, run a full check.
4. Before handoff, run `codex-go-gate check --lint --min-cover 100` to match the generated CI workflow. A skipped or partial run cannot verify the full module. Respect any stricter project checks. Use `--json` for structured output. Options include `--race`, `--min-cover 100` and `--timeout 10m`.
5. Report the command, actual exit code, package scope, skipped checks and first actionable error. Preserve diagnostics on failure. Fix the cause within the requested scope, then repeat the failed command and full check. Keep tests and thresholds intact.

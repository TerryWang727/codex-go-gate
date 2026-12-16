package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/TerryWang727/codex-go-gate/internal/gate"
)

func TestArguments(t *testing.T) {
	for _, tc := range []struct {
		args string
		code int
		text string
	}{
		{"version", 0, version}, {"--help", 0, "--changed"}, {"check --help", 0, "min-cover"},
		{"", 2, "doctor"}, {"missing", 2, "doctor"}, {"doctor extra", 2, "unexpected"},
		{"init --dry-run", 0, ".agents/skills/go-gate/SKILL.md"}, {"doctor", 0, "module"},
		{"check --base HEAD", 2, "requires"}, {"check --min-cover NaN", 2, "between"},
		{"check --timeout 0", 2, "positive"}, {"check --extra", 2, "flag"},
		{"check --json --min-cover -1", 2, "between"},
		{"check --json --min-cover bad", 2, "invalid"},
		{"check --json --changed --base=", 2, "empty"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), strings.Fields(tc.args), &stdout, &stderr)
			if code != tc.code || !strings.Contains(stdout.String()+stderr.String(), tc.text) {
				t.Fatalf("exit %d: %s %s", code, stdout.String(), stderr.String())
			}
			if strings.Contains(tc.args, "--json") && !json.Valid(stdout.Bytes()) {
				t.Fatalf("invalid JSON %q", stdout.String())
			}
		})
	}
}

func TestRender(t *testing.T) {
	for status, want := range map[string]int{"pass": 0, "skipped": 0, "fail": 1, "error": 2} {
		var out bytes.Buffer
		r := gate.Report{Status: status, Checks: []gate.Check{{Name: "test", Status: status, Output: "details"}}}
		r.Scope.Reason = "full module"
		if got := render(&out, &out, r, false); got != want || !strings.Contains(out.String(), "result: "+status) || !strings.Contains(out.String(), "details") {
			t.Fatalf("exit %d: %s", got, out.String())
		}
	}
}

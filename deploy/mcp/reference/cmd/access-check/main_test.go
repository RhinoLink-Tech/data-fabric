package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/accesscheck"
)

const sample = "../../../../../examples/agent-access-check/orders.json"

func TestAccessCommand(t *testing.T) {
	raw, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := accesscheck.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name string
		code int
	}{
		{"pass", 0}, {"shared defect", 1}, {"additional row", 1}, {"peer lost", 1}, {"old cursor", 1}, {"missing", 2}, {"network", 2}, {"invalid ID", 2},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			count := 0
			path := filepath.Join(t.TempDir(), "result.json")
			args := []string{"-baseline", "test:before", "-candidate", "test:after", "-direct-container-networking", "-report", path, "-manifest", sample}
			var log bytes.Buffer
			code := run(t.Context(), args, &log, func(_ context.Context, image string, direct bool, probes []accesscheck.Probe) (string, map[accesscheck.Probe]accesscheck.Observation, error) {
				count++
				if !direct || len(probes) != 108 {
					t.Fatal("missing probe")
				}
				current := image == "test:after"
				id := "sha256:" + strings.Repeat("a", 64)
				if current {
					id = "sha256:" + strings.Repeat("b", 64)
				}
				results := map[accesscheck.Probe]accesscheck.Observation{}
				for _, check := range plan {
					results[check.Probe] = check.Baseline
				}
				if current || scenario.name == "shared defect" {
					p := accesscheck.Probe{Source: "mysql", Protocol: "rest", Subject: "app-a", Mode: "pagination", Phase: "revoked", Operation: "continue"}
					switch scenario.name {
					case "old cursor", "shared defect":
						results[p] = accesscheck.Observation{Outcome: accesscheck.Allowed, Columns: []string{"id"}, IDs: []int{3}}
					case "additional row":
						p.Phase, p.Operation = "active", "ids"
						results[p] = accesscheck.Observation{Outcome: accesscheck.Allowed, Columns: []string{"id"}, IDs: []int{1, 2, 3}}
					case "peer lost":
						p.Subject, p.Operation = "app-b", "ids"
						results[p] = accesscheck.Observation{Outcome: accesscheck.Denied}
					case "missing":
						delete(results, p)
					case "network":
						return id, results, errors.New("sensitive-error")
					case "invalid ID":
						return "sensitive-image", results, nil
					}
				}
				return id, results, nil
			})
			if count != 2 || code != scenario.code {
				t.Fatalf("calls=%d exit=%d: %s", count, code, log.String())
			}
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var report accesscheck.Report
			if err := json.Unmarshal(body, &report); err != nil || report.ExitCode != scenario.code || len(report.Results) != 108 || len(report.ManifestSHA256) != 64 {
				t.Fatal("invalid report")
			}
			if scenario.name == "additional row" && (!strings.Contains(log.String(), "candidate=+1") || !strings.Contains(string(body), `"candidate_row_delta": 1`)) {
				t.Fatal("expected an extra-row diagnostic")
			}
			if strings.Contains(log.String()+string(body), "sensitive-") {
				t.Fatal("raw runtime data exposed")
			}
		})
	}
}

func TestAccessCommandRejectsBadInputBeforeStarting(t *testing.T) {
	for _, args := range [][]string{
		{"-baseline", "invalid ref", "-candidate", "test:ok"},
		{"-baseline", "test:before", "-candidate", "test:after", "-manifest", sample, "-report", sample},
		{"-baseline", "test:before", "-candidate", "test:after", "-manifest", filepath.Join(t.TempDir(), "missing")},
		{"-candidate", "test:missing-baseline"},
	} {
		if code := run(t.Context(), args, new(bytes.Buffer), nil); code != 2 {
			t.Errorf("exit %d", code)
		}
	}
}

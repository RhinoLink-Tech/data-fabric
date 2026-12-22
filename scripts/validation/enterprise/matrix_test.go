// Package enterprise validates the #958 acceptance assets, not production policy.
package enterprise

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const assetDir = "../../../docs/validation/enterprise/v1"

type subject struct {
	ID, Tenant, Source, Role, Region string
	Read, Metadata, IDs              []string
}

type scenario struct {
	ID, Actor, Input, Decision, Audit, Cleanup string
	EvidenceStatus                             string `json:"evidence_status"`
	Entry, IDs, Columns                        []string
	Count                                      *int
	ExpectedScalar                             *int `json:"expected_scalar"`
	Gate                                       int
}

type matrix struct {
	Version  int
	Baseline struct {
		Commit, Database, PostgresImage, RegistryImage, Driver, Table string
		Tables                                                        *bool `json:"table_authorization"`
		Override                                                      *bool `json:"admin_override"`
		Shared                                                        *bool `json:"shared_read_only"`
		Audit                                                         *bool `json:"audit"`
	}
	Subjects       []subject
	Cases          []scenario
	Audit, Cleanup map[string]string
}

func load(t *testing.T) matrix {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(assetDir, "matrix.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m matrix
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The frozen answers were derived independently from the four source rows.
// No application-provided tenant/region predicate is an access control.
func TestEnterpriseMatrix(t *testing.T) {
	m := load(t)
	b := m.Baseline
	if m.Version != 1 || len(b.Commit) != 40 || !strings.HasPrefix(b.PostgresImage, "postgres@sha256:") ||
		!strings.HasPrefix(b.RegistryImage, "postgres:17-alpine@sha256:") ||
		b.Table != "public.orders" || b.Database != "PostgreSQL 17.11" || b.Driver != "github.com/lib/pq v1.12.0" ||
		b.Tables == nil || !*b.Tables || b.Override == nil || *b.Override || b.Shared == nil || *b.Shared || b.Audit == nil || !*b.Audit {
		t.Fatal("incomplete or inconsistent v1 baseline")
	}
	// Explicit independent answers keep the fixture and generated tests from
	// silently gaining identical extra privileges when the policy changes.
	expected := map[string]string{
		"a-east":       "A east E01,E02 order_id,status order_id,status",
		"a-south":      "A south S01 order_id,status order_id,status",
		"b-east":       "B east B01 order_id,status order_id,status",
		"a-app":        "A east E01,E02 order_id order_id",
		"a-review":     "A all E01,E02,S01 order_id,status,amount order_id,status,amount",
		"a-reader":     "A east E01,E02 order_id,status ",
		"a-catalog":    "A none   order_id",
		"a-approver":   "A none   ",
		"a-auditor":    "A none   ",
		"a-unassigned": "A none   ",
	}
	subjects := map[string]subject{}
	for _, s := range m.Subjects {
		key := strings.Join([]string{s.Tenant, s.Region, strings.Join(s.IDs, ","), strings.Join(s.Read, ","), strings.Join(s.Metadata, ",")}, " ")
		if s.Role == "" || s.Source != "orders-"+strings.ToLower(s.Tenant) || expected[s.ID] != key || subjects[s.ID].ID != "" ||
			s.IDs == nil || s.Read == nil || s.Metadata == nil {
			t.Fatalf("unexpected scope for %q", s.ID)
		}
		subjects[s.ID] = s
	}
	if len(subjects) != len(expected) {
		t.Fatal("missing v1 subject")
	}
	seen := map[string]bool{}
	pairs := 0
	for _, c := range m.Cases {
		s, ok := subjects[c.Actor]
		if !ok || c.ID == "" || seen[c.ID] || c.Input == "" || c.IDs == nil || c.Columns == nil || len(c.Entry) == 0 || c.EvidenceStatus != "not_run" ||
			m.Audit[c.Audit] == "" || m.Cleanup[c.Cleanup] == "" || c.Gate < 959 || c.Gate > 967 {
			t.Fatalf("invalid case/reference %q", c.ID)
		}
		seen[c.ID] = true
		for i, entry := range c.Entry {
			if !slices.Contains([]string{"rest", "remote-mcp", "workbuddy", "management"}, entry) || slices.Contains(c.Entry[:i], entry) {
				t.Errorf("invalid entry %s: %s", c.ID, entry)
			}
			pairs++
		}
		switch c.Decision {
		case "deny":
			if c.Count != nil || len(c.IDs)+len(c.Columns) != 0 {
				t.Errorf("%s: denial must expose no count, rows or fields", c.ID)
			}
		case "allow":
			if len(c.Columns) == 0 {
				t.Errorf("%s: allowed output has no contract", c.ID)
			}
		default:
			t.Errorf("unknown decision %q", c.Decision)
		}
		if c.ID == "bounded-count" {
			if c.ExpectedScalar == nil || *c.ExpectedScalar != 2 {
				t.Errorf("%s: expected aggregate value must be 2", c.ID)
			}
		} else if c.ExpectedScalar != nil {
			t.Errorf("%s: unexpected scalar expectation", c.ID)
		}
		if strings.HasPrefix(c.ID, "read-") {
			if c.ID != "read-"+c.Actor || !slices.Equal(c.IDs, s.IDs) || !slices.Equal(c.Columns, s.Read) ||
				(len(s.Read) > 0) != (c.Decision == "allow") || (len(s.Read) > 0 && (c.Count == nil || *c.Count != len(s.IDs))) {
				t.Errorf("%s: read result differs from reviewed scope", c.ID)
			}
		}
		if strings.HasPrefix(c.ID, "describe-") && (!slices.Equal(c.Columns, s.Metadata) || (len(s.Metadata) > 0) != (c.Decision == "allow")) {
			t.Errorf("%s: description differs from metadata grant", c.ID)
		}
	}
	for id := range subjects {
		if !seen["read-"+id] {
			t.Errorf("missing read for %s", id)
		}
	}
	for _, name := range []string{"describe-a-reader", "describe-a-catalog", "bounded-count", "first-page", "next-page", "foreign-page-a-app", "foreign-page-b-east", "revoke-next", "own-history", "expired", "disabled", "stale", "audit-foreign", "export-foreign", "empty-match"} {
		if !seen[name] {
			t.Errorf("missing %s", name)
		}
	}
	t.Logf("%d subjects, %d scenarios, %d entry combinations (specification only)", len(subjects), len(seen), pairs)
}

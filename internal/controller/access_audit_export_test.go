package controller

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
)

func TestAuditExportWindow(t *testing.T) {
	const exact = `{"from":"2026-10-01T00:00:00.000Z","to":"2026-11-01T00:00:00Z"}`
	window, err := parseExportWindow(strings.NewReader(exact))
	if err != nil || window.to.Sub(window.from) != 31*24*time.Hour {
		t.Fatalf("31-day UTC range: %v", err)
	}
	for _, body := range []string{
		"", "null", "[]", "{}", "{", exact + exact, exact + " false",
		strings.Replace(exact, "11-01", "11-02", 1),
		strings.Replace(exact, "11-01", "10-01", 1),
		strings.Replace(exact, "11-01", "09-30", 1),
		strings.Replace(exact, ".000Z", ".0001Z", 1),
		strings.Replace(exact, "T00:", "T0:", 1),
		strings.Replace(exact, ".000Z", "+08:00", 1),
		strings.Replace(exact, "from", "From", 1),
		strings.Replace(exact, "from", "to", 1),
		strings.Replace(exact, "}", `,"from":"2026-10-23T00:00:00Z"}`, 1),
		strings.Replace(exact, "}", `,"tenant_id":"other"}`, 1),
		strings.TrimSuffix(exact, "}"),
	} {
		if _, err := parseExportWindow(strings.NewReader(body)); err != approval.ErrInvalid {
			t.Errorf("accepted ambiguous or invalid body %q", body)
		}
	}
}

func TestAuditExportCSVProjectionAndBoundaries(t *testing.T) {
	from := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	review := approval.ReviewHistory{RequestID: "request-1", SourceID: "orders", Subject: "agent-a", Schema: "public", Table: "orders",
		Scope: "east", Read: []string{"id"}, Metadata: []string{"id", "status"},
		Steps: []approval.AuditStep{
			{Version: 1, State: approval.Pending, Actor: "outside", At: from.Unix() - 1},
			{Version: 2, State: approval.ApprovedPendingPublication, Actor: "reviewer", At: from.Unix()},
			{Version: 3, State: approval.Active, Actor: "reviewer", At: to.Unix() - 1},
			{Version: 4, State: approval.Revoked, Actor: "outside", At: to.Unix()},
		}}
	report := accessReport{review: review, truncated: true, events: []auditlog.Event{
		{ID: "event-1", ActorID: "agent-a", Transport: "mcp-http", Operation: "tools/call execute_sql_query",
			PolicyRevision: "v-1", Decision: "deny", Outcome: "denied", OccurredAt: from.Add(time.Minute),
			CorrelationID: "secret-correlation", Tables: []string{"secret-table"}, ReasonCode: "secret-reason", QueryFingerprint: "secret-query"},
	}}
	data, n, err := report.csv(exportWindow{from, to})
	if err != nil || n != 3 || bytes.Contains(data, []byte("secret")) || bytes.Contains(data, []byte("outside")) {
		t.Fatalf("unexpected export size or contents, count=%d err=%v", n, err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil || len(rows) != 5 {
		t.Fatalf("csv rows=%d err=%v", len(rows), err)
	}
	if rows[1][0] != "scope" || rows[1][7] != "id" || rows[1][8] != "id|status" || rows[1][11] != "observed_only" || rows[1][12] != "true" ||
		rows[2][15] != "approved_pending_publication" || rows[3][15] != "active" || rows[4][18] != "tools/call execute_sql_query" || rows[4][19] != "deny" {
		t.Fatal("scope, coverage, review steps or observation fields missing")
	}
}

func TestAuditExportOmitsUntrustedCells(t *testing.T) {
	for _, value := range []string{"=1+2", "+123", "-4", "@handle", "  =1", "\t+1", "\r\n=1", "\uFEFF=1", "＝1+2", "id,=1", "id;=1", "Bearer example", "SELECT * FROM table1"} {
		at := time.Now().UTC().Truncate(time.Second)
		report := accessReport{review: approval.ReviewHistory{Steps: []approval.AuditStep{{Actor: value, Version: 1, State: approval.Pending, At: at.Unix()}}},
			events: []auditlog.Event{{ActorID: value, PolicyRevision: value, Operation: value, Decision: value, Outcome: value, Transport: value, ID: value, OccurredAt: at}}}
		data, n, err := report.csv(exportWindow{at, at.Add(time.Minute)})
		if err != nil || n != 2 {
			t.Fatalf("csv rows=%d err=%v", n, err)
		}
		rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil || len(rows) != 4 || rows[2][14] != "" || rows[3][17] != "other" {
			t.Fatal("invalid projection")
		}
		for _, i := range []int{14, 18, 19, 20, 21, 22} {
			if rows[3][i] != "" {
				t.Errorf("unexpected value at column %d for %q", i, value)
			}
		}
	}
}

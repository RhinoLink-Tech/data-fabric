package acceptance

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/accesscheck"
)

func TestAccessResultRequiresExplicitDenial(t *testing.T) {
	for _, tc := range []struct {
		name      string
		kind      surface
		operation string
		response  reply
		want      string
	}{
		{"table denial", rest, "ids", reply{failed: true, status: 403, code: "TABLE_ACCESS_DENIED", message: tableDenied}, accesscheck.Denied},
		{"hidden metadata", mcpHTTP, "describe", reply{failed: true, message: tableHidden}, accesscheck.Denied},
		{"MCP cursor denied", mcpHTTP, "continue", reply{failed: true, message: tableDenied}, accesscheck.Denied},
		{"expired login", rest, "ids", reply{failed: true, status: 401, code: "TABLE_ACCESS_DENIED", message: tableDenied}, accesscheck.Error},
		{"wrong code", rest, "ids", reply{failed: true, status: 403, code: "DATASOURCE_ACCESS_DENIED", message: tableDenied}, accesscheck.Error},
		{"data in denial", rest, "ids", reply{failed: true, status: 403, code: "TABLE_ACCESS_DENIED", message: tableDenied, data: json.RawMessage(`[1]`)}, accesscheck.Error},
		{"expired MCP session", mcpHTTP, "continue", reply{failed: true, message: sessionError}, accesscheck.Error},
		{"metadata tool timeout", mcpHTTP, "describe", reply{failed: true, message: queryTimeout}, accesscheck.Error},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := accessResult(tc.kind, accesscheck.Probe{Operation: tc.operation}, tc.response, "")
			if !reflect.DeepEqual(got, accesscheck.Observation{Outcome: tc.want}) {
				t.Errorf("got %s, want %s", got.Outcome, tc.want)
			}
		})
	}
}

func TestAccessResultUsesSyntheticIDsOnly(t *testing.T) {
	for _, tc := range []struct {
		name, operation, body, cursor string
		want                          accesscheck.Observation
	}{
		{"active", "ids", `{"queryId":"q","executionMode":"streaming","columns":[{"name":"id"}],"entries":[[0],[2]],"totalCount":2}`, "", accesscheck.Observation{Outcome: accesscheck.Allowed, IDs: []int{0, 2}, Columns: []string{"id"}}},
		{"continuation", "continue", `{"queryId":"q","executionMode":"streaming","columns":[{"name":"id"}],"entries":[[2]],"totalCount":2}`, "q", accesscheck.Observation{Outcome: accesscheck.Allowed, IDs: []int{2}, Columns: []string{"id"}}},
		{"amount value discarded", "amount", `{"queryId":"q","executionMode":"streaming","columns":[{"name":"amount"}],"entries":[[12345.55]],"totalCount":1}`, "", accesscheck.Observation{Outcome: accesscheck.Allowed, Columns: []string{"amount"}}},
		{"metadata", "describe", `{"readable_columns":["id"],"table":{"name":"orders","columns":[{"name":"id"}]},"row_filter_enforced":true}`, "", accesscheck.Observation{Outcome: accesscheck.Allowed, Columns: []string{"id"}, RowFilter: true}},
		{"additional metadata", "describe", `{"readable_columns":["id"],"table":{"name":"orders","columns":[{"name":"id"},{"name":"amount"}]},"row_filter_enforced":true}`, "", accesscheck.Observation{Outcome: accesscheck.Error}},
		{"wrong session", "continue", `{"queryId":"q","executionMode":"streaming","columns":[{"name":"id"}],"entries":[[2]],"totalCount":2}`, "other", accesscheck.Observation{Outcome: accesscheck.Error}},
		{"unexpected continuation", "ids", `{"queryId":"q","executionMode":"streaming","columns":[{"name":"id"}],"entries":[[1]],"totalCount":1,"nextUri":"next"}`, "", accesscheck.Observation{Outcome: accesscheck.Error}},
		{"untrusted value", "ids", `{"queryId":"q","executionMode":"streaming","columns":[{"name":"id"}],"entries":[["do not retain"]],"totalCount":1}`, "", accesscheck.Observation{Outcome: accesscheck.Error}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := accessResult(mcpHTTP, accesscheck.Probe{Mode: "streaming", Operation: tc.operation}, reply{data: json.RawMessage(tc.body)}, tc.cursor)
			if !reflect.DeepEqual(got, tc.want) {
				t.Error("unexpected access evidence")
			}
		})
	}
}

func TestAccessFirstPageBelongsToSubject(t *testing.T) {
	p := accesscheck.Probe{Subject: "app-b", Mode: "pagination"}
	page := batch{QueryID: "q", Slug: "slug", Token: "token", NextURI: "next", ExecutionMode: "pagination", Columns: []column{{Name: "id"}}, TotalCount: 2, Entries: [][]any{id("0")}}
	if !validAccessFirstPage(p, page) {
		t.Fatal("missing valid peer continuation")
	}
	p.Subject = "app-a"
	if validAccessFirstPage(p, page) {
		t.Fatal("peer row accepted on app-a first page")
	}
	page.Entries = [][]any{id("1")}
	if !validAccessFirstPage(p, page) {
		t.Fatal("missing valid app-a continuation")
	}
	page.Token = ""
	if validAccessFirstPage(p, page) {
		t.Fatal("incomplete continuation credentials accepted")
	}
}

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	sdk "github.com/mark3labs/mcp-go/mcp"
)

// recordingAuditSink captures the events the tools/call middleware tries to
// persist, so tests can assert the audit payload without a database.
type recordingAuditSink struct {
	events []auditlog.Event
}

func (s *recordingAuditSink) Record(_ context.Context, event auditlog.Event) error {
	s.events = append(s.events, event)
	return nil
}

func fetchResponse(entries []*[]interface{}, totalCount int) *model.FetchQueryResponse {
	return &model.FetchQueryResponse{QueryID: "q-1", Entries: entries, TotalCount: totalCount}
}

func TestFetchQueryRowsReturnedMatchesTextFallbackSemantics(t *testing.T) {
	rows := []*[]interface{}{{"a"}, {"b"}, {"c"}}
	tests := []struct {
		name     string
		response *model.FetchQueryResponse
		wantRows int64
	}{
		{name: "non-empty columns", response: fetchResponse(rows, 99), wantRows: 3},
		{name: "empty non-nil entries wins over totalCount", response: fetchResponse([]*[]interface{}{}, 9), wantRows: 0},
		{name: "nil entries falls back to totalCount", response: fetchResponse(nil, 7), wantRows: 7},
		{name: "nil response", response: nil, wantRows: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fetchQueryRowsReturned(tt.response); got != tt.wantRows {
				t.Fatalf("fetchQueryRowsReturned() = %d, want %d", got, tt.wantRows)
			}
		})
	}
}

func TestResolvedRowsReturnedPrefersReportedCount(t *testing.T) {
	textResult := &sdk.CallToolResult{Content: []sdk.Content{sdk.NewTextContent(`{"entries":[1,2,3],"totalCount":4}`)}}

	if got := resolvedRowsReturned(&rowsReturnedHolder{count: 42}, textResult); got != 42 {
		t.Fatalf("reported count = %d, want the side-channel value to win", got)
	}
	if got := resolvedRowsReturned(&rowsReturnedHolder{count: -1}, textResult); got != 3 {
		t.Fatalf("unreported holder should fall back to parsing text, got %d", got)
	}
	if got := resolvedRowsReturned(nil, textResult); got != 3 {
		t.Fatalf("nil holder should fall back to parsing text, got %d", got)
	}
}

// The tools/call middleware must record the row count the handler already had
// in memory, without re-parsing the serialized response.
func TestExecuteSQLQueryAuditRecordsReportedRowsReturned(t *testing.T) {
	sink := &recordingAuditSink{}
	entries := []*[]interface{}{{"a"}, {"b"}, {"c"}, {"d"}, {"e"}}
	srv := executeServer(&stubQueryService{response: fetchResponse(entries, 8)})
	srv.SetAuditRecorder(sink)

	message := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"execute_sql_query","arguments":{"datasource_id":"ds-1","sql":"SELECT 1"}}}`
	if result := srv.server.HandleMessage(context.Background(), json.RawMessage(message)); result == nil {
		t.Fatal("tools/call did not reach the query service")
	}
	if len(sink.events) != 1 || sink.events[0].RowsReturned != 5 {
		t.Fatalf("audit rows returned = %+v, want a single event with RowsReturned 5", sink.events)
	}

	// Count-mode results carry no entries array; the count must still surface.
	sink.events = nil
	countOnly := executeServer(&stubQueryService{response: fetchResponse(nil, 7)})
	countOnly.SetAuditRecorder(sink)
	if result := countOnly.server.HandleMessage(context.Background(), json.RawMessage(message)); result == nil {
		t.Fatal("tools/call did not reach the query service")
	}
	if len(sink.events) != 1 || sink.events[0].RowsReturned != 7 {
		t.Fatalf("count-mode audit rows returned = %+v, want a single event with RowsReturned 7", sink.events)
	}
}

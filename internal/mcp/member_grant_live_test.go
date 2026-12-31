//go:build permissionview_live

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// The manager uses business aliases. Readers never submit a row predicate or
// a scope ID in their SQL. Every query uses the same read-only DB credential.
func TestMemberGrantLive(t *testing.T) {
	source, schema := viewLiveSource(t)
	srv, manager, extractor := viewLiveServer(t, source, viewLivePolicy(source.ID, schema, "b"))
	manager.SetColumnProbe(func(ctx context.Context, id, ns, table string) (map[string]string, error) {
		info, err := extractor.ExtractTableSchemaInSchema(ctx, id, ns, table)
		if err != nil || info == nil || info.Name != table || info.Schema != ns || len(info.Columns) == 0 {
			return nil, security.ErrScopeMismatch
		}
		cols := make(map[string]string, len(info.Columns))
		for _, c := range info.Columns {
			if _, dup := cols[c.Name]; dup || c.Name == "" || c.Type == "" {
				return nil, security.ErrScopeMismatch
			}
			cols[c.Name] = c.Type
		}
		return cols, nil
	})
	directory, err := security.ParseGrantDirectory(fmt.Appendf(nil, `{"bindings":[{
        "tenant_id":"viewcheck","manager":"operator","members":{"小王":"reader-a"},
        "tables":{"订单":{"source":%q,"schema":%q,"table":"orders",
        "columns":{"编号":"order_id","金额":"amount"},
        "rows":{"本区":[{"column":"scope_id","from":"fixed","value":"A"}],
                "本区已备货":[{"column":"scope_id","from":"fixed","value":"A"},
                             {"column":"order_status","from":"fixed","value":"ready"}]}}}
    }]}`, source.ID, schema))
	if err != nil || srv.EnableMemberGrants(directory) != nil {
		t.Fatal("configure member access")
	}
	verifier := viewLiveIdentities{}
	upstream := StrictTenantHTTPHandler(srv.StreamableHTTPHandler(verifier))
	h := relayRequest(permissionRelay(upstream, verifier, demoTestClaims().Issuer, nil, true))
	const operator, member, peer = "operator", "reader-a", "reader-b"
	sessions := map[string]string{}
	for _, actor := range []string{operator, member, peer} {
		sessions[actor] = initializeTestOwner(t, h, actor)
	}
	type args = map[string]any
	call := func(actor, tool string, params args, allowed bool) []byte {
		t.Helper()
		body, err := json.Marshal(args{"jsonrpc": "2.0", "id": "a", "method": "tools/call", "params": args{"name": tool, "arguments": params}})
		if err != nil {
			t.Fatal("encode member request")
		}
		response := ownerHTTPCall(h, http.MethodPost, actor, string(body), sessions[actor])
		captured := demoCapture{header: response.Header(), status: response.Code, buf: *response.Body}
		result, _, ok := captured.rpcResult(json.RawMessage(`"a"`))
		var content []struct{ Type, Text string }
		if !ok || json.Unmarshal(result["content"], &content) != nil || len(content) != 1 || content[0].Type != "text" {
			t.Fatalf("%s: invalid MCP response", tool)
		}
		if (string(result["isError"]) == "true") == allowed {
			t.Fatalf("%s / %s: expected allow=%t", actor, tool, allowed)
		}
		text := content[0].Text
		for _, secret := range []string{source.Config.Password, "HIDDEN", "PRIVATE", "@example.invalid"} {
			if strings.Contains(text, secret) {
				t.Fatal("unexpected private field or credential")
			}
		}
		if !allowed && (strings.Contains(text, "entries") || strings.Contains(text, "rows") || strings.Contains(text, "preview_id")) {
			t.Fatal("denied request exposed a capability or rows")
		}
		return []byte(text)
	}
	preview := func(row string, columns []string, revision string, replaces bool) string {
		t.Helper()
		p := demoObjectOf(call(operator, "preview_member_access", args{"member": "小王", "table": "订单", "columns": columns, "row": row}, true))
		if p.str("preview_id") == "" || p.str("expected_revision") != revision || string(p["published"]) != "false" ||
			string(p["replaces_existing"]) != fmt.Sprint(replaces) || manager.Status().Revision != revision {
			t.Fatal("incorrect grant preview or early publication")
		}
		return p.str("preview_id")
	}
	publish := func(id, revision string) {
		t.Helper()
		confirm := args{"preview_id": id}
		call(member, "publish_member_access", confirm, false)
		r := demoObjectOf(call(operator, "publish_member_access", confirm, true))
		if r.str("revision") != revision || r.str("outcome") != "activated" || string(r["auditRecorded"]) != "true" {
			t.Fatal("member rule not activated with an audit record")
		}
		call(operator, "publish_member_access", confirm, false)
	}
	// All identifiers are fixture constants. No WHERE or LIMIT is supplied by
	// the caller, and the page can hold the entire table, including other users.
	query := func(actor, projection string, allowed bool) model.FetchQueryResponse {
		t.Helper()
		raw := call(actor, "execute_sql_query", args{"datasource_id": source.ID, "sql": "SELECT " + projection + " FROM " + schema + ".orders", "execution_mode": "pagination", "batch_size": 24}, allowed)
		var result model.FetchQueryResponse
		if allowed && (json.Unmarshal(raw, &result) != nil || result.NextURI != "" || result.TotalCount != len(result.Entries)) {
			t.Fatalf("%s: incomplete query result", actor)
		}
		return result
	}
	check := func(actor string, withAmount bool, want ...string) {
		t.Helper()
		projection := "order_id"
		if withAmount {
			projection += ", amount"
		}
		result := query(actor, projection, true)
		cols := strings.Split(projection, ", ")
		if len(result.Columns) != len(cols) {
			t.Fatal("unexpected result shape")
		}
		for i, name := range cols {
			if result.Columns[i].Name != name {
				t.Fatal("unexpected result column")
			}
		}
		var ids []string
		for _, row := range result.Entries {
			if row == nil || len(*row) != len(cols) || (withAmount && (*row)[1] == nil) {
				t.Fatal("invalid projected row")
			}
			ids = append(ids, fmt.Sprint((*row)[0]))
		}
		slices.Sort(ids)
		if !slices.Equal(ids, want) {
			t.Fatalf("%s: unexpected authorized rows", actor)
		}
	}
	checkPeer := func() {
		t.Helper()
		check(peer, false, "B0", "B1", "B2")
		query(peer, "amount", false)
	}
	checkPeer()
	query(member, "order_id", false)
	grant := preview("本区", []string{"编号", "金额"}, "1", false)
	query(member, "order_id", false)
	publish(grant, "2")
	all := []string{"A0", "A1", "A2", "A3", "A4", "A5", "A6", "A7"}
	check(member, true, all...)
	checkPeer()

	// Both a view and an operator draft predate the narrowing. Neither may be
	// used afterwards to read or restore the now-hidden amount.
	oldView := demoObjectOf(call(member, "permission_view", args{"action": "preview", "datasource_id": source.ID, "schema": schema, "table_name": "orders",
		"columns": []string{"order_id", "amount"}, "filter_column": "order_id", "filter_value": "A1"}, true))
	if oldView.str("preview_id") == "" || oldView["rows"] != nil {
		t.Fatal("expected pending personal view")
	}
	prior := preview("本区已备货", []string{"编号", "金额"}, "2", true)
	narrow := preview("本区已备货", []string{"编号"}, "2", true)
	check(member, true, all...)
	publish(narrow, "3")
	call(operator, "publish_member_access", args{"preview_id": prior}, false)
	call(member, "permission_view", args{"action": "confirm", "preview_id": oldView.str("preview_id")}, false)
	table := demoObjectOf(call(member, "describe_table", args{"datasource_id": source.ID, "schema": schema, "table_name": "orders"}, true))
	if string(table["readable_columns"]) != `["order_id"]` || string(table["row_filter_enforced"]) != "true" || strings.Contains(string(table["table"]), "amount") {
		t.Fatal("metadata did not narrow to the newly authorized field")
	}
	query(member, "order_id, amount", false)
	check(member, false, all[1:]...)
	checkPeer()
	events, err := manager.Publications(t.Context(), 10)
	if err != nil || len(events) != 3 || events[0].Revision != 3 || events[1].Revision != 2 || events[0].PublishedBy != operator || events[1].PublishedBy != operator {
		t.Fatal("unexpected policy publication history")
	}
}

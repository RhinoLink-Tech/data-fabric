package mcp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const viewRelayPreview = `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"permission_view","arguments":{"action":"preview","datasource_id":"source","table_name":"orders","columns":["id","customer"],"hide_columns":["customer"]}}}`

func TestViewRelaySession(t *testing.T) {
	claims := demoTestClaims()
	session := "first"
	var probes, reads int
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Mcp-Session-Id") != session || r.Header.Get("Authorization") != "Bearer trusted-access-token" ||
			strings.Contains(string(body), "permission_view") || strings.Contains(string(body), "preview_id") {
			t.Fatal("lost current session or forwarded a view request")
		}
		obj := demoObjectOf(body)
		w.Header().Set("Content-Type", "application/json")
		if obj.str("method") == "tools/list" {
			probes++
			if len(obj) != 3 {
				t.Fatal("unexpected catalogue fields")
			}
			_, _ = io.WriteString(w, fullViewCatalog)
			return
		}
		params := demoObjectOf(obj["params"])
		if obj.str("method") != "tools/call" || obj.str("id") == "" || obj.str("id") == "a" {
			t.Fatal("invalid subrequest")
		}
		var data string
		switch params.str("name") {
		case "list_data_sources":
			data = `{"data_sources":[{"id":"source","name":"共享订单","type":"postgresql","shared_read_only":true,"updated_at":"2026-01-01T00:00:00Z"}]}`
		case "describe_table":
			data = `{"datasource_id":"source","table":{"schema":"public","name":"orders","columns":[{"name":"id"},{"name":"customer"}]},"readable_columns":["id","customer"]}`
		case "validate_sql_query":
			data = `{"valid":true}`
		case "execute_sql_query":
			reads++
			args := demoObjectOf(params["arguments"])
			if strings.Contains(args.str("sql"), "customer") || !strings.Contains(args.str("sql"), "id") || args.str("datasource_id") != "source" {
				t.Fatal("unexpected projection")
			}
			data = `{"queryId":"private-id","slug":"private-slug","token":"private-token","entries":[[1001]],"columns":[{"name":"id","type":"integer"}],"totalCount":1,"hasMore":false}`
		default:
			t.Fatalf("unexpected subrequest %s", params.str("name"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":%q}]}}\n\n", obj["id"], data)
	})
	h := relayRequest(contractServer(false).registerDemo(demoFakeDB{}).relay(backend, staticMCPTokenValidator{claims: claims}, claims.Issuer))
	send := func(body string) string {
		t.Helper()
		w := ownerHTTPCall(h, "POST", "trusted-access-token", body, session)
		if w.Code != 200 || strings.Contains(w.Body.String(), "private-") {
			t.Fatalf("unexpected response %d", w.Code)
		}
		return w.Body.String()
	}
	list := send(demoRelayList)
	if !strings.Contains(list, `"name":"permission_view"`) || !strings.Contains(list, "仅在明确要模拟数据时使用") {
		t.Fatal("tool catalogue")
	}
	preview := send(viewRelayPreview)
	var result struct {
		Result struct{ Content []struct{ Text string } }
	}
	if json.Unmarshal([]byte(preview), &result) != nil || len(result.Result.Content) != 1 || reads != 0 {
		t.Fatal("preview should only check metadata")
	}
	id := demoObjectOf([]byte(result.Result.Content[0].Text)).str("preview_id")
	if id == "" {
		t.Fatalf("preview failed: %s", preview)
	}
	confirm := fmt.Sprintf(`{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"permission_view","arguments":{"action":"confirm","preview_id":%q}}}`, id)
	session = "reconnected"
	claims.TenantID = "other"
	if !strings.Contains(send(confirm), `"isError":true`) || reads != 0 {
		t.Fatal("cross-tenant confirmation")
	}
	claims.TenantID = ""
	claims.UserID, claims.Subject = "other", "other"
	if !strings.Contains(send(confirm), `"isError":true`) || reads != 0 {
		t.Fatal("cross-user confirmation")
	}
	claims.UserID, claims.Subject = "personal", "personal"
	if text := send(confirm); !strings.Contains(text, "1001") || reads != 1 {
		t.Fatalf("reconnected request failed: %s", text)
	}
	if !strings.Contains(send(confirm), `"isError":true`) || reads != 1 || probes != 6 {
		t.Fatal("replayed or unverified read")
	}
}

func TestViewRelayFailsClosed(t *testing.T) {
	const private = "sensitive upstream detail"
	claims := demoTestClaims()
	d := contractServer(false).registerDemo(demoFakeDB{})
	for _, tc := range []struct {
		status int
		body   string
	}{
		{401, private}, {403, private}, {200, `{"jsonrpc":"2.0","id":"a","result":{"tools":[]}}`},
		{200, `{"jsonrpc":"2.0","id":"a","error":{"message":"sensitive upstream detail"}}`},
	} {
		h := d.relay(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}), staticMCPTokenValidator{claims: claims}, claims.Issuer)
		if w := demoSend(h, "trusted-access-token", viewRelayPreview); w.Code < 400 || strings.Contains(w.Body.String(), private) {
			t.Fatal("probe error leaked")
		}
	}
	r := httptest.NewRequest("POST", "/mcp", nil)
	count := 0
	call := viewUpstream(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		body, _ := io.ReadAll(r.Body)
		id := demoObjectOf(body)["id"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"isError":true,"content":[{"type":"text","text":"sensitive upstream detail"}]}}`, id)
	}), r)
	if _, err := call("publish_table_policy", nil); err == nil || count != 0 {
		t.Fatal("unexpected tool reached gateway")
	}
	for range 13 {
		if _, err := call("list_tables", nil); err == nil || strings.Contains(err.Error(), private) {
			t.Fatal("tool error leaked")
		}
	}
	if count != 12 {
		t.Fatal("unbounded subrequests")
	}
}

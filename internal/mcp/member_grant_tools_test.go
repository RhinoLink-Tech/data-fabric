package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/database/metadata"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestMemberGrantOverStreamableHTTP(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "members.db")), &gorm.Config{})
	must(err)
	conn, err := db.DB()
	must(err)
	t.Cleanup(func() { conn.Close() })
	ds := &model.DataSource{ID: "pilot", Type: model.DatabaseTypePostgreSQL, TenantID: "team", OwnerID: "owner", Status: model.DataSourceStatusActive, UpdatedAt: time.Now().UTC()}
	scope := []security.TableScope{{Schema: "sales", Table: "orders", Columns: []string{"id", "amount"}}}
	prior := security.TableAccessRule{TenantID: "team", UserID: "wang-id", Read: scope, Metadata: scope, Filters: []security.RowFilter{{Column: "status", From: "fixed", Value: "new"}}}
	peer := prior
	peer.UserID = "peer-id"
	seed := security.TableAuthorizationConfig{Enabled: true, DataSources: map[string]security.DataSourceTablePolicy{
		"pilot": {RowRules: []security.TableAccessRule{prior, peer}},
	}}
	authorizer := security.NewTableAuthorizerWithRowSources(seed, func(context.Context, string) (*model.DataSource, error) { return ds, nil })
	manager, err := security.NewTablePolicyManager(db, authorizer, seed, "test")
	must(err)
	manager.SetColumnProbe(func(_ context.Context, id, schema, table string) (map[string]string, error) {
		if id != "pilot" || schema != "sales" || table != "orders" {
			return nil, security.ErrScopeMismatch
		}
		return map[string]string{"id": "bigint", "amount": "numeric", "status": "text"}, nil
	})
	dir, err := security.ParseGrantDirectory([]byte(`{"bindings":[{"tenant_id":"team","manager":"operator","members":{"小王":"wang-id"},
 "tables":{"订单":{"source":"pilot","schema":"sales","table":"orders","columns":{"编号":"id","金额":"amount"},
 "rows":{"已发货":[{"column":"status","from":"fixed","value":"shipped"}]}}}}]}`))
	must(err)
	meta := &stubTableDescriber{table: &metadata.TableSchema{Name: "orders", Schema: "sales", Columns: []metadata.ColumnSchema{{Name: "id"}, {Name: "amount"}, {Name: "status"}}}}
	srv := NewMCPServerWithTableAuthorizer(nil, describeTableRepo{source: ds}, meta, authorizer)
	srv.SetTablePolicyManager(manager)
	const preview, publish = "preview_member_access", "publish_member_access"
	if _, ok := srv.server.ListTools()[preview]; ok {
		t.Fatal("member grants enabled by default")
	}
	must(srv.EnableMemberGrants(dir))
	type args = map[string]any
	connect := func(user, tenant, scope, role string) func(string, args, bool) args {
		v := staticMCPTokenValidator{claims: &security.Claims{UserID: user, TenantID: tenant, Scope: scope, Roles: []string{role}}}
		h := StrictTenantHTTPHandler(srv.StreamableHTTPHandler(v))
		c, e := client.NewStreamableHttpClient(mcpTestURL, transport.WithHTTPBasicClient(&http.Client{Transport: mcpHandlerTransport{h}}),
			transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer trusted-access-token"}))
		must(e)
		t.Cleanup(func() { c.Close() })
		must(c.Start(ctx))
		_, e = c.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION, ClientInfo: mcp.Implementation{Name: "member-test", Version: "1"}}})
		must(e)
		return func(name string, p args, deny bool) args {
			t.Helper()
			result, e := c.CallTool(ctx, callToolRequest(name, p))
			must(e)
			text := resultText(t, result)
			if result.IsError != deny || strings.Contains(text, "peer-id") || strings.Contains(text, "wang-id") || strings.Contains(text, "shipped") {
				t.Fatalf("%s %s %s: %s", tenant, user, name, text)
			}
			if deny {
				return nil
			}
			var out args
			must(json.Unmarshal([]byte(text), &out))
			return out
		}
	}
	const managed = "data-fabric.query " + accessManagementScope
	operator := connect("operator", "team", managed, "access_manager")
	operator("get_table_policy", args{}, true)
	input := args{"member": "小王", "table": "订单", "columns": []string{"编号"}, "row": "已发货"}
	input["user_id"] = "peer-id"
	operator(preview, input, true)
	delete(input, "user_id")
	draft := operator(preview, input, false)
	id, ok := draft["preview_id"].(string)
	if !ok || id == "" || draft["published"] != false || draft["expected_revision"] != "1" || draft["replaces_existing"] != true {
		t.Fatal(draft)
	}
	confirm := args{"preview_id": id}
	for _, actor := range [][4]string{
		{"operator", "other", managed, "access_manager"}, {"other", "team", managed, "access_manager"},
		{"operator", "team", "data-fabric.query", "access_manager"}, {"operator", "team", managed, "admin"},
	} {
		denied := connect(actor[0], actor[1], actor[2], actor[3])
		denied(preview, input, true)
		denied(publish, confirm, true)
	}
	operator(publish, args{"preview_id": id, "user_id": "peer-id"}, true)
	input["columns"] = []string{"金额"}
	stale := operator(preview, input, false)
	staleID, ok := stale["preview_id"].(string)
	if !ok || staleID == "" || staleID == id || stale["expected_revision"] != "1" {
		t.Fatal(stale)
	}
	events, err := manager.Publications(ctx, 10)
	must(err)
	if len(events) != 1 || manager.Status().Revision != "1" || !reflect.DeepEqual(seed, manager.CurrentSnapshot().Config) {
		t.Fatal("preview changed the policy")
	}
	result := operator(publish, confirm, false)
	if result["revision"] != "2" || result["outcome"] != "activated" || result["auditRecorded"] != true {
		t.Fatal(result)
	}
	operator(publish, confirm, true)
	operator(publish, args{"preview_id": staleID}, true)
	input["columns"] = []string{"编号"}
	if same := operator(preview, input, false); same["unchanged"] != true || same["preview_id"] != nil {
		t.Fatal(same)
	}
	events, err = manager.Publications(ctx, 10)
	must(err)
	if len(events) != 2 || events[0].PublishedBy != "operator" || events[0].Revision != 2 || events[0].Outcome != "activated" {
		t.Fatal(events)
	}
	rules := manager.CurrentSnapshot().Config.DataSources["pilot"].RowRules
	want, err := dir.Resolve("team", "operator", "小王", "订单", []string{"编号"}, "已发货")
	must(err)
	if !reflect.DeepEqual(rules, []security.TableAccessRule{want.Rule, peer}) {
		t.Fatal(rules)
	}
	wang := connect("wang-id", "team", "data-fabric.query", "member")
	got := wang("describe_table", args{"datasource_id": "pilot", "schema": "sales", "table_name": "orders"}, false)
	if !reflect.DeepEqual(got["readable_columns"], []any{"id"}) || got["row_filter_enforced"] != true {
		t.Fatal(got)
	}
}

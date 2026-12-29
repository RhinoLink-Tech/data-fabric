package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/database/metadata"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestExpertAccessOverStreamableHTTP(t *testing.T) {
	ctx := context.Background()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "permissions.db")), &gorm.Config{})
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(err)
	conn, err := db.DB()
	must(err)
	defer conn.Close()
	must(db.AutoMigrate(&model.DataSource{}))
	ds := &model.DataSource{ID: "pilot", Name: "pilot", Type: model.DatabaseTypeMySQL, Status: model.DataSourceStatusActive, TenantID: "team", OwnerID: "alice"}
	must(db.Create(ds).Error)
	seed := security.TableAuthorizationConfig{Enabled: true}
	a := security.NewTableAuthorizerWithRowSources(seed, func(context.Context, string) (*model.DataSource, error) { return ds, nil })
	manager, err := security.NewTablePolicyManager(db, a, seed, "test")
	must(err)
	disabled := NewMCPServerWithTableAuthorizer(nil, nil, nil, a)
	disabled.SetTablePolicyManager(manager)
	if _, ok := disabled.server.ListTools()["list_access_requests"]; ok {
		t.Fatal("approval tools enabled by default")
	}
	must(manager.EnableAccessApprovals())
	scope := []security.TableScope{{Schema: "sales", Table: "orders", Columns: []string{"id", "amount"}}}
	b := security.ApprovalBinding{Name: "shipped", Kind: "member", Reviewer: "bob", MaxSeconds: 600, SubjectVersion: 1, Rule: security.TableAccessRule{UserID: "alice", TenantID: "team", Read: scope, Metadata: scope, Filters: []security.RowFilter{{Column: "status", From: "fixed", Value: "private-filter"}}}}
	seed.DataSources = map[string]security.DataSourceTablePolicy{"pilot": {Approval: &security.ApprovalPolicy{Bindings: []security.ApprovalBinding{b}}}}
	_, err = manager.Publish(ctx, 1, "admin", seed)
	must(err)
	meta := &stubTableDescriber{table: &metadata.TableSchema{Name: "orders", Schema: "sales", Columns: []metadata.ColumnSchema{{Name: "id"}, {Name: "amount"}, {Name: "status"}}}}
	srv := NewMCPServerWithTableAuthorizer(nil, describeTableRepo{source: ds}, meta, a)
	srv.SetTablePolicyManager(manager)
	type args = map[string]any
	connect := func(user, tenant, scope string, roles ...string) func(string, args, bool) args {
		v := staticMCPTokenValidator{claims: &security.Claims{UserID: user, TenantID: tenant, Scope: scope, Roles: roles}}
		h := StrictTenantHTTPHandler(srv.StreamableHTTPHandler(v))
		c, e := client.NewStreamableHttpClient(mcpTestURL, transport.WithHTTPBasicClient(&http.Client{Transport: mcpHandlerTransport{h}}), transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer trusted-access-token"}))
		must(e)
		t.Cleanup(func() { c.Close() })
		must(c.Start(ctx))
		_, e = c.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION, ClientInfo: mcp.Implementation{Name: "expert-test", Version: "1"}}})
		must(e)
		return func(name string, p args, deny bool) args {
			t.Helper()
			r, e := c.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, Arguments: p}})
			must(e)
			text := r.Content[0].(mcp.TextContent).Text
			if r.IsError != deny || strings.Contains(text, "private-filter") {
				t.Fatalf("%s %s: %s", user, name, text)
			}
			if deny {
				return nil
			}
			var result args
			must(json.Unmarshal([]byte(text), &result))
			return result
		}
	}
	alice := connect("alice", "team", accessManagementScope, "access_requester", "access_reviewer")
	bob := connect("bob", "team", accessManagementScope, "access_reviewer")
	other := connect("bob", "other", accessManagementScope, "access_reviewer")
	connect("alice", "team", "data-fabric.query", "access_requester")("list_access_requests", args{}, true)
	connect("admin", "team", accessManagementScope, "admin")("list_access_requests", args{}, true)
	if len(other("list_access_requests", args{}, false)["bindings"].([]any)) != 0 {
		t.Fatal("cross-tenant catalogue")
	}
	catalog := alice("list_access_requests", args{}, false)["bindings"].([]any)[0].(args)
	if catalog["can_request"] != true || catalog["can_review"] != false {
		t.Fatal(catalog)
	}
	describe := args{"datasource_id": "pilot", "schema": "sales", "table_name": "orders"}
	alice("describe_table", describe, true)
	proposal := args{"source_id": "pilot", "kind": "member", "subject": "alice", "schema": "sales", "table": "orders", "row_scope": "shipped", "read": []string{"id"}, "metadata": []string{"id"}, "purpose": "delivery check", "duration_seconds": 601, "expected_generation": catalog["generation"]}
	alice("request_data_access", proposal, true)
	proposal["duration_seconds"] = 600
	proposal["tenant_id"] = "other"
	alice("request_data_access", proposal, true)
	delete(proposal, "tenant_id")
	proposal["read"] = []string{"status"}
	alice("request_data_access", proposal, true)
	proposal["read"] = []string{"id"}
	proposal["expected_generation"] = 1
	alice("request_data_access", proposal, true)
	proposal["expected_generation"] = catalog["generation"]
	r := alice("request_data_access", proposal, false)
	id := r["id"]
	other("get_access_request", args{"request_id": id}, true)
	review := args{"request_id": id, "expected_version": r["version"], "decision": "approve"}
	alice("review_access_request", review, true)
	other("review_access_request", review, true)
	bob("get_access_request", args{"request_id": id}, false)
	approved := bob("review_access_request", review, false)
	if approved["state"] != "approved_pending_publication" {
		t.Fatal(approved)
	}
	alice("describe_table", describe, true)
	bob("activate_access_grant", args{"request_id": id, "expected_version": 1}, true)
	activate := args{"request_id": id, "expected_version": approved["version"]}
	alice("activate_access_grant", activate, true)
	active := bob("activate_access_grant", activate, false)
	got := alice("describe_table", describe, false)
	cols := got["readable_columns"].([]any)
	if len(cols) != 1 || cols[0] != "id" || got["row_filter_enforced"] != true {
		t.Fatal(got)
	}
	alice("revoke_data_access", args{"request_id": id, "expected_version": active["version"]}, false)
	alice("describe_table", describe, true)
	if alice("get_access_request", args{"request_id": id}, false)["state"] != "revoked" {
		t.Fatal("not revoked")
	}
	r = alice("request_data_access", proposal, false)
	alice("withdraw_access_request", args{"request_id": r["id"], "expected_version": r["version"]}, false)
	r = alice("request_data_access", proposal, false)
	bob("review_access_request", args{"request_id": r["id"], "expected_version": r["version"], "decision": "reject"}, false)
}

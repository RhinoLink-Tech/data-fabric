package mcp

import (
	"context"
	"encoding/json"
	"github.com/RhinoLink-Tech/data-fabric/internal/permissiondemo"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type demoFakeDB struct{}

func (demoFakeDB) Read(ctx context.Context, tenant, actor string, p permissiondemo.Policy, cols []string) ([]map[string]any, error) {
	for _, name := range cols {
		if !slices.Contains(p.Columns, name) {
			return nil, security.ErrTableAccessDenied
		}
	}
	return []map[string]any{{"id": 1001}}, nil
}
func TestPermissionDemoIsolation(t *testing.T) {
	srv := contractServer(false)
	if _, ok := srv.server.ListTools()["permission_demo"]; ok {
		t.Fatal("opt-in required")
	}
	d := srv.registerDemo(demoFakeDB{})
	clock := time.Unix(1, 0)
	d.now = func() time.Time { return clock }
	type args = map[string]any
	call := func(tenant, user, scope string, p args, deny bool) args {
		t.Helper()
		ctx := context.WithValue(t.Context(), callerContextKey{}, &security.Caller{TenantID: tenant, UserID: user, StrictTenantIsolation: true, Scopes: []string{scope}})
		ctx = context.WithValue(ctx, verifiedIdentityContextKey{}, verifiedOnboardingIdentity{Issuer: "test", Tenant: tenant, Subject: user})
		res, e := d.run(ctx, callToolRequest("permission_demo", p))
		if e != nil || res.IsError != deny {
			t.Fatalf("%v: %v %v", p, e, res)
		}
		if deny {
			return nil
		}
		var out args
		if json.Unmarshal([]byte(resultText(t, res)), &out) != nil {
			t.Fatal("bad payload")
		}
		return out
	}
	const s = "data-fabric.query"
	a := func(p args, deny bool) args { t.Helper(); return call("team", "alice", s, p, deny) }
	pre := args{"action": "preview"}
	call("team", "alice", "", pre, true)
	call("", "alice", s, pre, true)
	call("team", security.SystemUserID, s, pre, true)
	for _, p := range []args{{"action": "query"}, {"action": "preview", "sql": "SELECT 1"}, {"action": "preview", "columns": []string{"id", "id"}}, {"action": "preview", "dataset": "x"}, {"action": "preview", "columns": []string{"id", "a"}}, {"action": "preview", "region": "*"}, {"action": "preview", "columns": []any{1}}, {"action": "preview", "user_id": "bob"}, {"action": "end", "fields": []string{"a"}}, {"action": "confirm"}} {
		a(p, true)
	}
	confirm := func(p args) args { return args{"action": "confirm", "preview_id": p["preview_id"]} }
	old := confirm(a(pre, false))
	fresh := confirm(a(pre, false))
	a(old, true)
	call("team", "bob", s, fresh, true)
	call("org", "alice", s, fresh, true)
	a(fresh, false)
	a(fresh, true)
	call("team", "bob", s, args{"action": "query"}, true)
	a(args{"action": "query", "columns": []string{"customer"}}, true)
	a(args{"action": "query"}, false)
	mod := confirm(a(args{"action": "preview", "region": "华南"}, false))
	if a(args{"action": "query"}, false)["region"] != "华东" {
		t.Fatal("preview changed access")
	}
	a(mod, false)
	clock = clock.Add(demoTTL)
	a(args{"action": "query"}, true)
	e := confirm(a(pre, false))
	a(args{"action": "end"}, false)
	a(e, true)
}
func TestPermissionDemoRealHTTP(t *testing.T) {
	dsn := os.Getenv("DF_PERMISSION_DEMO_TEST_DSN")
	if dsn == "" {
		t.Skip("postgres demo integration disabled")
	}
	ctx := t.Context()
	db, err := permissiondemo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := contractServer(false)
	if err = srv.EnablePermissionDemo(db); err != nil {
		t.Fatal(err)
	}
	claims := &security.Claims{UserID: "personal", TenantID: "isolated", Scope: "data-fabric.query"}
	claims.Subject = "personal"
	claims.Issuer = "https://test.invalid"
	h := StrictTenantHTTPHandler(srv.StreamableHTTPHandler(staticMCPTokenValidator{claims: claims}))
	c, e := client.NewStreamableHttpClient(mcpTestURL, transport.WithHTTPBasicClient(&http.Client{Transport: mcpHandlerTransport{h}}), transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer trusted-access-token"}))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if e = c.Start(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = c.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION, ClientInfo: mcp.Implementation{Name: "demo-test", Version: "1"}}}); e != nil {
		t.Fatal(e)
	}
	type args = map[string]any
	request := func(a args, deny bool) args {
		t.Helper()
		r, err := c.CallTool(ctx, callToolRequest("permission_demo", a))
		if err != nil || r.IsError != deny {
			t.Fatalf("unexpected result for %v: %v %v", a, r, err)
		}
		if deny {
			return nil
		}
		var out args
		if err = json.Unmarshal([]byte(resultText(t, r)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, tc := range []struct {
		pre    args
		hidden string
		count  float64
	}{
		{args{"action": "preview"}, "customer", 2},
		{args{"action": "preview", "dataset": "员工", "fields": []string{"工号", "部门", "薪资"}, "filter_field": "部门", "columns": []string{"工号", "部门"}}, "薪资", 2},
		{args{"action": "preview", "dataset": "库存", "fields": []string{"SKU", "区域", "库存", "成本"}, "filter_field": "区域", "region": "B组", "columns": []string{"SKU", "库存"}}, "成本", 1},
	} {
		p := request(tc.pre, false)
		if p["row_count"] != float64(3) {
			t.Fatal("invalid preview")
		}
		r := request(args{"action": "confirm", "preview_id": p["preview_id"]}, false)
		if r["row_count"] != tc.count || r["denied_probe"] == nil {
			t.Fatal("confirmation missing real enforcement", r)
		}
		for _, row := range request(args{"action": "query"}, false)["rows"].([]any) {
			for k := range row.(map[string]any) {
				if strings.EqualFold(k, tc.hidden) {
					t.Fatal("hidden field leaked")
				}
			}
		}
		request(args{"action": "query", "columns": []string{tc.hidden}}, true)
		request(args{"action": "end"}, false)
		request(args{"action": "query"}, true)
	}
}

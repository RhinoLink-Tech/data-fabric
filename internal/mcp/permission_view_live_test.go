//go:build permissionview_live

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/database"
	"github.com/RhinoLink-Tech/data-fabric/internal/database/metadata"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/service"
	unified "github.com/RhinoLink-Tech/data-fabric/internal/unified_service"
	"github.com/RhinoLink-Tech/data-fabric/internal/utils/sql_translator"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Only the identity provider and the one-entry catalogue are fixtures.
// The permission_view relay and upstream MCP requests both see the same caller.
type viewLiveIdentities struct{}

func (viewLiveIdentities) ValidateMCPToken(_ context.Context, token string) (*security.Claims, error) {
	switch token {
	case "reader-a", "reader-b", "reader-none", "operator":
		c := demoTestClaims()
		c.TenantID = "viewcheck"
		c.Subject = token
		c.UserID = token
		if token == "operator" {
			c.Scope += " " + accessManagementScope
			c.Roles = []string{"access_manager"}
		}
		return c, nil
	default:
		return nil, security.ErrDataSourceAccessDenied
	}
}

type viewLiveRepo struct{ describeTableRepo }

func (r viewLiveRepo) GetAll(_ context.Context, scope *repository.AccessScope, _ model.DataSourceStatus, _, offset int) ([]*model.DataSource, int64, error) {
	if scope == nil || scope.TenantID != r.source.TenantID || !scope.StrictTenantIsolation || offset != 0 {
		return nil, 0, security.ErrDataSourceAccessDenied
	}
	return []*model.DataSource{r.source}, 1, nil
}

func viewLiveSource(t *testing.T) (*model.DataSource, string) {
	t.Helper()
	dialect := os.Getenv("DF_PERMISSION_VIEW_DIALECT")
	if dialect == "" {
		t.Skip("run examples/permission-view-check/verify.py for disposable sources")
	}
	kind, schema := model.DatabaseTypePostgreSQL, "public"
	if dialect == "mysql" {
		kind, schema = model.DatabaseTypeMySQL, "viewcheck"
	} else if dialect != "postgresql" {
		t.Fatal("invalid fixture dialect")
	}
	port, err := strconv.Atoi(os.Getenv("DF_PERMISSION_VIEW_PORT"))
	if err != nil || port < 20000 || port >= 32000 {
		t.Fatal("invalid private loopback port")
	}
	password, err := io.ReadAll(io.LimitReader(os.Stdin, 49))
	if err != nil || !regexp.MustCompile("^[a-f0-9]{48}$").Match(password) {
		t.Fatal("invalid temporary database credential")
	}
	return &model.DataSource{
		ID: uuid.NewString(), Name: "fixture", Type: kind, Status: model.DataSourceStatusActive,
		TenantID: "viewcheck", OwnerID: "db-owner", UpdatedAt: time.Now().UTC(),
		Config: model.DataSourceConfig{Host: "127.0.0.1", Port: port, Database: "viewcheck", Username: "df_view_reader", Password: string(password), SSLMode: "disable"},
	}, schema
}

func viewLivePolicy(id, schema string, groups ...string) security.TableAuthorizationConfig {
	var rules []security.TableAccessRule
	for _, group := range groups {
		read := security.TableScope{Schema: schema, Table: "orders", Columns: []string{"order_id", "order_status", "phone"}}
		visible := read
		visible.Columns = append(visible.Columns, "contact_email")
		rules = append(rules, security.TableAccessRule{
			TenantID: "viewcheck", UserID: "reader-" + group,
			Read: []security.TableScope{read}, Metadata: []security.TableScope{visible},
			Filters: []security.RowFilter{{Column: "scope_id", From: "fixed", Value: strings.ToUpper(group)}},
		})
	}
	return security.TableAuthorizationConfig{Enabled: true, DataSources: map[string]security.DataSourceTablePolicy{id: {RowRules: rules}}}
}

func viewLiveServer(t *testing.T, source *model.DataSource, policy security.TableAuthorizationConfig) (*MCPServer, *security.TablePolicyManager, *metadata.MetadataExtractor) {
	t.Helper()
	repo := viewLiveRepo{describeTableRepo{source: source}}

	auth := security.NewTableAuthorizerWithRowSources(policy, repo.GetForRevalidation)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "policy.db")), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal("open test policy database")
	}
	sqldb, err := db.DB()
	if err != nil {
		t.Fatal("connect to test policy store")
	}
	t.Cleanup(func() { _ = sqldb.Close() })
	manager, err := security.NewTablePolicyManager(db, auth, policy, "viewcheck")
	if err != nil {
		t.Fatal("initialize test policy")
	}
	manager.Start(t.Context())
	t.Cleanup(manager.Stop)
	script, err := filepath.Abs("../../scripts/sql_translate.py")
	if err != nil {
		t.Fatal("resolve SQL analyzer")
	}
	tr := sql_translator.NewRuntimeSQLTranslationManager(sql_translator.RuntimeOptions{
		Enabled: true, ScriptPath: script, PythonModulePath: os.Getenv("DF_SQLGLOT_TEST_DIR"),
	})
	pool := database.NewConnectionPool(database.NewDriverRegistry(), nil, nil, true)
	t.Cleanup(func() { pool.CloseAll() })
	paging := service.NewQueryServiceWithTableAuthorizer(repo, pool, false, auth, tr)
	t.Cleanup(func() { paging.Shutdown() })
	streaming := service.NewStreamingServiceWithTableAuthorizer(repo, pool, auth, tr)
	t.Cleanup(func() { streaming.Shutdown() })
	qs := unified.NewUnifiedQueryService(paging, streaming, &config.Config{Query: config.QueryConfig{ExecutionMode: "streaming"}})
	extractor := metadata.NewMetadataExtractor(pool, repo)
	srv := NewMCPServerWithTableAuthorizer(qs, repo, extractor, auth, tr)
	srv.SetTablePolicyManager(manager)
	return srv, manager, extractor
}

func viewLiveGateway(t *testing.T, source *model.DataSource, schema string) (http.Handler, *security.TablePolicyManager, *atomic.Int32) {
	t.Helper()
	srv, manager, _ := viewLiveServer(t, source, viewLivePolicy(source.ID, schema, "a", "b"))
	verifier := viewLiveIdentities{}
	upstream := StrictTenantHTTPHandler(srv.StreamableHTTPHandler(verifier))
	var reads atomic.Int32
	// Observe dispatch without returning canned responses or storing SQL.
	observed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal("read in-process MCP request")
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		req := demoObjectOf(body)
		if req.str("method") == "tools/call" {
			params := demoObjectOf(req["params"])
			switch params.str("name") {
			case "list_data_sources", "describe_table", "list_tables":
			case "execute_sql_query":
				reads.Add(1)
				args := demoObjectOf(params["arguments"])
				sql := args.str("sql")
				if string(args["batch_size"]) != "5" || strings.Contains(sql, "phone") || strings.Contains(sql, "ready") || !strings.Contains(sql, "order_id") {
					t.Fatal("unexpected upstream projection, binding or page size")
				}
			default:
				t.Fatal("unexpected fallback or continuation")
			}
		}
		upstream.ServeHTTP(w, r)
	})
	relay := permissionRelay(observed, verifier, demoTestClaims().Issuer, nil, true)
	return relayRequest(relay), manager, &reads
}

// Run with examples/permission-view-check/verify.py. A and B use exactly the
// same read-only credentials and base table, with no DB views or native RLS.
func TestPermissionViewLive(t *testing.T) {
	source, schema := viewLiveSource(t)
	h, manager, reads := viewLiveGateway(t, source, schema)
	sessions := map[string]string{}
	for _, who := range []string{"reader-a", "reader-b", "reader-none"} {
		sessions[who] = initializeTestOwner(t, h, who)
	}
	discovery := ownerHTTPCall(h, http.MethodPost, "reader-a", demoRelayList, sessions["reader-a"])
	catalog := demoCapture{header: discovery.Header(), status: discovery.Code, buf: *discovery.Body}
	info, _, ok := catalog.rpcResult(json.RawMessage(`"a"`))
	var tools []struct{ Name string }
	if !ok || json.Unmarshal(info["tools"], &tools) != nil {
		t.Fatal("invalid permission tools catalogue")
	}
	var views int
	for _, tool := range tools {
		switch tool.Name {
		case "permission_demo":
			t.Fatal("unexpected demo tool on real-only gateway")
		case "permission_view":
			views++
		}
	}
	if views != 1 || reads.Load() != 0 {
		t.Fatal("expected permission_view on discovery without a data query")
	}
	call := func(who string, args map[string]any, allow bool, expectedReads int32) demoObject {
		t.Helper()
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "a", "method": "tools/call", "params": map[string]any{"name": "permission_view", "arguments": args}})
		if err != nil {
			t.Fatal("encode fixture call")
		}
		before := reads.Load()
		w := ownerHTTPCall(h, http.MethodPost, who, string(body), sessions[who])
		c := demoCapture{header: w.Header(), status: w.Code, buf: *w.Body}
		result, _, ok := c.rpcResult(json.RawMessage(`"a"`))
		if !ok {
			t.Fatalf("%s: invalid permission_view HTTP response (%d)", args["action"], w.Code)
		}
		if reads.Load()-before != expectedReads {
			t.Fatalf("%s: unexpected number of gateway reads", args["action"])
		}
		var blocks []struct{ Type, Text string }
		if json.Unmarshal(result["content"], &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "text" {
			t.Fatal("invalid tool result")
		}
		text := blocks[0].Text
		for _, forbidden := range []string{"HIDDEN", "PRIVATE", "@example.invalid", "queryId", "nextUri", "token", "slug", "scope_id", "private_note", "contact_email", source.Config.Password} {
			if strings.Contains(text, forbidden) {
				t.Fatal("returned a private field, fixture value or cursor")
			}
		}
		if (string(result["isError"]) == "true") == allow {
			t.Fatalf("%s / %s: expected allow=%v", who, args["action"], allow)
		}
		if !allow {
			if strings.Contains(text, "rows") || strings.Contains(text, "preview_id") {
				t.Fatal("failed call returned rows or a capability")
			}
			return nil
		}
		return demoObjectOf([]byte(text))
	}
	preview := func(who, extra string, allow bool) string {
		t.Helper()
		columns := []string{"order_id", "order_status", "phone"}
		if extra != "" {
			columns = append(columns, extra)
		}
		p := call(who, map[string]any{"action": "preview", "datasource_id": source.ID, "schema": schema, "table_name": "orders",
			"columns": columns, "hide_columns": []string{"phone"}, "filter_column": "order_status", "filter_value": "ready"}, allow, 0)
		if !allow {
			return ""
		}
		if p.str("state") != "preview" || p.str("preview_id") == "" || p["rows"] != nil || string(p["max_rows"]) != "5" || p.str("filter_column") != "order_status" || p.str("filter_value") != "ready" ||
			string(p["before_columns"]) != `["order_id","order_status","phone"]` || string(p["after_columns"]) != `["order_id","order_status"]` {
			t.Fatal("incorrect preview")
		}
		return p.str("preview_id")
	}
	decide := func(who, action, id string, allow bool, expectedReads int32) demoObject {
		t.Helper()
		return call(who, map[string]any{"action": action, "preview_id": id}, allow, expectedReads)
	}
	check := func(who string, want int, pattern string) {
		t.Helper()
		id := preview(who, "", true)
		if who == "reader-a" {
			call(who, map[string]any{"action": "confirm", "preview_id": id, "filter_value": "waiting"}, false, 0)
			decide("reader-b", "confirm", id, false, 0)
		}
		out := decide(who, "confirm", id, true, 1)
		var rows []map[string]string
		if out.str("state") != "completed" || string(out["real_data"]) != "true" || string(out["columns"]) != `["order_id","order_status"]` || json.Unmarshal(out["rows"], &rows) != nil || len(rows) != want {
			t.Fatalf("%s: incorrect projection or row count", who)
		}
		allowed := regexp.MustCompile(pattern)
		seen := map[string]bool{}
		for _, row := range rows {
			key := row["order_id"]
			if !allowed.MatchString(key) || seen[key] || !reflect.DeepEqual(row, map[string]string{"order_id": key, "order_status": "ready"}) {
				t.Fatal("out-of-scope, duplicate or unfiltered order")
			}
			seen[key] = true
		}
		decide(who, "confirm", id, false, 0)
	}
	preview("reader-none", "", false)
	preview("reader-a", "contact_email", false)
	preview("reader-a", "private_note", false)
	cancelled := preview("reader-a", "", true)
	if decide("reader-a", "end", cancelled, true, 0).str("state") != "ended" {
		t.Fatal("cancel did not end preview")
	}
	decide("reader-a", "confirm", cancelled, false, 0)
	check("reader-a", 5, "^A[1-7]$")
	check("reader-b", 2, "^B[12]$")
	stale := preview("reader-a", "", true)
	if _, err := manager.Publish(t.Context(), 1, "db-owner", viewLivePolicy(source.ID, schema, "b")); err != nil {
		t.Fatal("publish A revocation")
	}
	decide("reader-a", "confirm", stale, false, 0)
	preview("reader-a", "", false)
	check("reader-b", 2, "^B[12]$")
}

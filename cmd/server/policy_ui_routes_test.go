package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/controller"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// This exercises the same controller, authorization middleware, and embedded
// assets that the browser uses. No listener or external database is needed.
func TestPolicyUIRoutesAndVersionedPublication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:policy-ui-"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()

	initial := security.TableAuthorizationConfig{
		Enabled: true,
		DataSources: map[string]security.DataSourceTablePolicy{
			"source-a": {
				AdminOverride: true,
				Rules: []security.TableAccessRule{{
					UserID: "alice", TenantID: "sales",
					Read: []security.TableScope{{Schema: "public", Table: "orders", Columns: []string{"order_id"}}},
				}},
			},
		},
	}
	authorizer := security.NewTableAuthorizer(initial)
	policies, err := security.NewTablePolicyManager(db, authorizer, initial, "policy-ui-test")
	if err != nil {
		t.Fatal(err)
	}
	if policies == nil {
		t.Fatal("policy manager was not initialized")
	}
	defer policies.Stop()

	tokens := security.NewJWTManager(testJWTSecret, time.Hour)
	admin, err := tokens.GenerateToken("policy-admin", "sales", "admin", []string{security.AdminRole})
	if err != nil {
		t.Fatal(err)
	}
	user, err := tokens.GenerateToken("member", "sales", "user", []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	router := newRouter(routerDeps{
		cfg:                      &config.Config{Server: config.ServerConfig{Mode: "debug"}, Security: config.SecurityConfig{EnableAuth: false}},
		authMiddleware:           security.NewAuthMiddleware(tokens),
		healthController:         controller.NewHealthController(nil),
		datasourceController:     controller.NewDataSourceController(stubDataSourceService{}),
		queryController:          controller.NewQueryController(stubUnifiedQueryService{}),
		databaseController:       controller.NewDatabaseController(nil, nil),
		sqlTranslationController: controller.NewSQLTranslationController(),
		tablePolicyController:    controller.NewTablePolicyController(policies),
	})
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)
		return result
	}
	for _, asset := range []string{"/ui/", "/ui/policy.js", "/ui/styles.css"} {
		res := request(http.MethodGet, asset, "", "")
		if res.Code != http.StatusOK || !strings.Contains(res.Header().Get("Content-Security-Policy"), "script-src 'self'") ||
			res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("asset %s: status=%d csp=%q cache=%q", asset, res.Code, res.Header().Get("Content-Security-Policy"), res.Header().Get("Cache-Control"))
		}
		if asset == "/ui/" && !strings.Contains(res.Body.String(), "/ui/policy.js") {
			t.Fatal("policy UI script is not included in the embedded page")
		}
	}
	for _, tc := range []struct {
		name, token string
		expected    int
	}{
		{"anonymous", "", http.StatusUnauthorized},
		{"member", user, http.StatusForbidden},
		{"administrator", admin, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := request(http.MethodGet, "/internal/table-policy", tc.token, "")
			if res.Code != tc.expected {
				t.Fatalf("status=%d want=%d", res.Code, tc.expected)
			}
		})
	}
	get := request(http.MethodGet, "/internal/table-policy", admin, "")
	var snapshot struct {
		Status struct {
			Revision string `json:"revision"`
			Fresh    bool   `json:"fresh"`
		} `json:"status"`
		Policy security.TableAuthorizationConfig `json:"policy"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if !snapshot.Status.Fresh || snapshot.Status.Revision != "1" || !snapshot.Policy.DataSources["source-a"].AdminOverride {
		t.Fatalf("unexpected snapshot: %+v", snapshot.Status)
	}
	// Mirrors a browser draft that retains an existing rule and adds a separate
	// read and metadata scope for an explicitly identified user.
	next := snapshot.Policy
	source := next.DataSources["source-a"]
	source.Rules = append(source.Rules, security.TableAccessRule{
		UserID: "bob", TenantID: "sales",
		Read:     []security.TableScope{{Schema: "public", Table: "orders", Columns: []string{"order_id", "status"}}},
		Metadata: []security.TableScope{{Schema: "public", Table: "orders", Columns: []string{"order_id"}}},
	})
	next.DataSources["source-a"] = source
	validateBody, err := json.Marshal(map[string]any{"policy": next})
	if err != nil {
		t.Fatal(err)
	}
	if res := request(http.MethodPost, "/internal/table-policy/validate", user, string(validateBody)); res.Code != http.StatusForbidden {
		t.Fatalf("non-admin preflight: %d", res.Code)
	}
	valid := request(http.MethodPost, "/internal/table-policy/validate", admin, string(validateBody))
	if valid.Code != http.StatusOK || !strings.Contains(valid.Body.String(), `"valid":true`) || !strings.Contains(valid.Body.String(), `"expectedRevision":"1"`) {
		t.Fatalf("preflight: %d %s", valid.Code, valid.Body.String())
	}
	publishBody, err := json.Marshal(map[string]any{"expectedRevision": 1, "policy": next})
	if err != nil {
		t.Fatal(err)
	}
	if res := request(http.MethodPost, "/internal/table-policy/publish", user, string(publishBody)); res.Code != http.StatusForbidden {
		t.Fatalf("non-admin publish: %d", res.Code)
	}
	published := request(http.MethodPost, "/internal/table-policy/publish", admin, string(publishBody))
	if published.Code != http.StatusOK || !strings.Contains(published.Body.String(), `"revision":"2"`) ||
		!strings.Contains(published.Body.String(), `"auditRecorded":true`) {
		t.Fatalf("publish: %d %s", published.Code, published.Body.String())
	}
	conflict := request(http.MethodPost, "/internal/table-policy/publish", admin, string(publishBody))
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "TABLE_POLICY_REVISION_CONFLICT") {
		t.Fatalf("stale publish: %d %s", conflict.Code, conflict.Body.String())
	}
	if policies.Status().Revision != "2" {
		t.Fatal("conflict changed the active revision")
	}
	active := policies.CurrentSnapshot().Config.DataSources["source-a"]
	if !active.AdminOverride || len(active.Rules) != 2 || len(active.Rules[1].Read[0].Columns) != 2 ||
		len(active.Rules[1].Metadata[0].Columns) != 1 {
		t.Fatalf("active policy did not retain distinct scopes: %+v", active)
	}
	history := request(http.MethodGet, "/internal/table-policy/publications?limit=20", admin, "")
	if history.Code != http.StatusOK || !strings.Contains(history.Body.String(), `"policy-admin"`) ||
		!strings.Contains(history.Body.String(), `"conflict"`) {
		t.Fatalf("history: %d %s", history.Code, history.Body.String())
	}
}

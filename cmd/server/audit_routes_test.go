package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/controller"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newAuditTestRouter(t *testing.T, enableAuth bool) (*gin.Engine, *gorm.DB, testTokens) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:audit-routes-"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := auditlog.Migrate(db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		if sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	store, err := auditlog.NewStore(db, testJWTSecret, 30)
	if err != nil {
		t.Fatal(err)
	}
	manager := security.NewJWTManager(testJWTSecret, time.Hour)
	admin, err := manager.GenerateToken("admin-1", "team-a", "admin", []string{"admin"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := manager.GenerateToken("user-1", "team-a", "user", []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	router := newRouter(routerDeps{
		cfg:                      &config.Config{Server: config.ServerConfig{Mode: "debug"}, Security: config.SecurityConfig{EnableAuth: enableAuth}, Audit: config.AuditConfig{Enabled: true}},
		authMiddleware:           security.NewAuthMiddleware(manager),
		healthController:         controller.NewHealthController(nil),
		datasourceController:     controller.NewDataSourceController(stubDataSourceService{}),
		queryController:          controller.NewQueryController(stubUnifiedQueryService{}),
		databaseController:       controller.NewDatabaseController(nil, nil),
		sqlTranslationController: controller.NewSQLTranslationController(),
		auditController:          controller.NewAuditController(store),
		auditRecorder:            store,
	})
	return router, db, testTokens{admin: admin, user: user}
}

func TestAuditEventsRequireAdminEvenWhenManagementAuthIsDisabled(t *testing.T) {
	router, _, tokens := newAuditTestRouter(t, false)
	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{name: "anonymous", want: http.StatusUnauthorized},
		{name: "regular user", token: tokens.user, want: http.StatusForbidden},
		{name: "admin", token: tokens.admin, want: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/v1/audit/events", nil)
			if tc.token != "" {
				request.Header.Set("Authorization", "Bearer "+tc.token)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, tc.want, response.Body.String())
			}
		})
	}
}

func getAuditGaps(t *testing.T, router http.Handler, token, query string, want int) []byte {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/audit/gaps"+query, nil)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("audit gap status = %d, want %d", response.Code, want)
	}
	if want != http.StatusNotFound && response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("audit gaps response may be cached")
	}
	return response.Body.Bytes()
}

func TestAuditGapsRequireAdmin(t *testing.T) {
	jwt := security.NewJWTManager(testJWTSecret, time.Hour)
	roleToken := func(role string) string {
		t.Helper()
		token, err := jwt.GenerateToken("operator", "team-a", "operator", []string{role})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	manager := roleToken("access_manager")
	auditor := roleToken("access_auditor")
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("managementAuth=%t", enabled), func(t *testing.T) {
			router, _, tokens := newAuditTestRouter(t, enabled)
			getAuditGaps(t, router, "", "", http.StatusUnauthorized)
			getAuditGaps(t, router, "invalid", "", http.StatusUnauthorized)
			getAuditGaps(t, router, tokens.user, "", http.StatusForbidden)
			getAuditGaps(t, router, manager, "", http.StatusForbidden)
			getAuditGaps(t, router, auditor, "", http.StatusForbidden)
			getAuditGaps(t, router, auditor, "?tenant_id=team-a", http.StatusForbidden)
			body := getAuditGaps(t, router, tokens.admin, "", http.StatusOK)
			if !strings.Contains(string(body), `"gaps":[]`) {
				t.Fatal("expected empty array")
			}
			for _, q := range []string{"?limit=1", "?tenant_id=", "?unknown", "?bad=%zz"} {
				getAuditGaps(t, router, tokens.admin, q, http.StatusBadRequest)
			}
		})
	}
	router, admin := newTestRouter(t, true)
	getAuditGaps(t, router, admin, "", http.StatusNotFound)
}

func TestAuditGapsResponse(t *testing.T) {
	router, db, tokens := newAuditTestRouter(t, false)
	at := time.Now().In(time.FixedZone("fixture", 8*3600)).Truncate(time.Second).Add(-time.Minute)
	recovered := at.Add(time.Second)
	gaps := []auditlog.WriteGap{
		{ID: uuid.NewString(), Transport: "mcp-http", FailedWrites: 3, FirstFailureAt: at.Add(-time.Minute), LastFailureAt: at, RecoveredAt: &recovered},
		{ID: uuid.NewString(), Transport: "private-label", FailedWrites: 1, FirstFailureAt: at.Add(-time.Hour), LastFailureAt: at.Add(-time.Hour)},
	}
	if err := db.Create(&gaps).Error; err != nil {
		t.Fatal(err)
	}
	body := getAuditGaps(t, router, tokens.admin, "", http.StatusOK)
	var response struct {
		Success       bool
		CorrelationID string
		Data          struct {
			Gaps          []map[string]any
			Truncated     bool
			RetentionDays int
		}
	}
	if json.Unmarshal(body, &response) != nil || !response.Success || response.CorrelationID == "" || response.Data.Truncated ||
		response.Data.RetentionDays != 30 || len(response.Data.Gaps) != 2 {
		t.Fatal("unexpected audit gap response envelope")
	}
	// Check the complete public shape. Internal IDs and raw transport labels
	// must never appear, and a pending gap must include an explicit null.
	want := []map[string]any{
		{"transport": "mcp-http", "failedWrites": float64(3), "recoveredAt": recovered.UTC().Format(time.RFC3339),
			"firstFailureAt": at.Add(-time.Minute).UTC().Format(time.RFC3339), "lastFailureAt": at.UTC().Format(time.RFC3339)},
		{"transport": "other", "failedWrites": float64(1), "recoveredAt": nil,
			"firstFailureAt": at.Add(-time.Hour).UTC().Format(time.RFC3339), "lastFailureAt": at.Add(-time.Hour).UTC().Format(time.RFC3339)},
	}
	if !reflect.DeepEqual(response.Data.Gaps, want) {
		t.Fatal("unexpected public fields, time zone or gap ordering")
	}
}

func TestAuditGapsPageLimit(t *testing.T) {
	router, db, tokens := newAuditTestRouter(t, true)
	gaps := make([]auditlog.WriteGap, 51)
	now := time.Now().UTC()
	for i := range gaps {
		at := now.Add(-time.Duration(i) * time.Minute)
		gaps[i] = auditlog.WriteGap{ID: uuid.NewString(), Transport: "rest", FailedWrites: int64(i + 1), FirstFailureAt: at, LastFailureAt: at}
	}
	if err := db.Create(&gaps).Error; err != nil {
		t.Fatal(err)
	}
	var result struct{ Data auditlog.GapPage }
	body := getAuditGaps(t, router, tokens.admin, "", http.StatusOK)
	if json.Unmarshal(body, &result) != nil || !result.Data.Truncated || len(result.Data.Gaps) != 50 || result.Data.Gaps[49].FailedWrites != 50 {
		t.Fatal("expected only the 50 most recent gaps with truncation indicated")
	}
}

func TestAuditGapsUnavailable(t *testing.T) {
	router, db, tokens := newAuditTestRouter(t, true)
	if err := db.Migrator().DropTable(&auditlog.WriteGap{}); err != nil {
		t.Fatal(err)
	}
	body := getAuditGaps(t, router, tokens.admin, "", http.StatusServiceUnavailable)
	var result struct {
		Success bool
		Data    json.RawMessage
		Error   map[string]string
	}
	if json.Unmarshal(body, &result) != nil || result.Success || result.Data != nil || len(result.Error) != 2 ||
		result.Error["code"] != "AUDIT_GAPS_UNAVAILABLE" || result.Error["message"] != "Unable to read audit gaps" ||
		strings.Contains(string(body), "audit_write_gaps") {
		t.Fatal("expected a generic error without storage details or empty results")
	}
}

package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/controller"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type auditExportFixture struct {
	router  http.Handler
	db      *gorm.DB
	store   *auditlog.Store
	history approval.ReviewHistory
	jwt     *security.JWTManager
}

func newAuditExportFixture(t *testing.T) auditExportFixture {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "export.db")), &gorm.Config{Logger: logger.Discard})
	must(err)
	conn, err := db.DB()
	must(err)
	t.Cleanup(func() { _ = conn.Close() })
	must(auditlog.Migrate(db))
	store, err := auditlog.NewStore(db, testJWTSecret, 30)
	must(err)
	must(db.AutoMigrate(&model.DataSource{}))
	ds := &model.DataSource{ID: "orders", Name: "orders", Type: model.DatabaseTypeMySQL, Status: model.DataSourceStatusActive, TenantID: "team-a", OwnerID: "alice"}
	must(db.Create(ds).Error)
	seed := security.TableAuthorizationConfig{Enabled: true}
	auth := security.NewTableAuthorizerWithRowSources(seed, func(context.Context, string) (*model.DataSource, error) { return ds, nil })
	policies, err := security.NewTablePolicyManager(db, auth, seed, "test")
	must(err)
	t.Cleanup(policies.Stop)
	must(policies.EnableAccessApprovals())
	scope := []security.TableScope{{Schema: "sales", Table: "orders", Columns: []string{"id"}}}
	binding := security.ApprovalBinding{Name: "shipped", Kind: "member", Reviewer: "bob", MaxSeconds: 600, SubjectVersion: 1,
		Rule: security.TableAccessRule{UserID: "alice", TenantID: ds.TenantID, Read: scope, Metadata: scope,
			Filters: []security.RowFilter{{Column: "status", From: "fixed", Value: "private-filter"}}}}
	seed.DataSources = map[string]security.DataSourceTablePolicy{ds.ID: {Approval: &security.ApprovalPolicy{Bindings: []security.ApprovalBinding{binding}}}}
	_, err = policies.Publish(t.Context(), 1, "admin", seed)
	must(err)
	actor := func(user, role string) context.Context {
		return security.WithApprovalActor(t.Context(), &security.Caller{UserID: user, TenantID: ds.TenantID, Roles: []string{role}})
	}
	requests := policies.AccessRequests()
	now := time.Now().Unix()
	req, err := requests.Submit(actor("alice", "access_requester"), approval.Proposal{
		Target: binding.Target(ds.ID), ValidFrom: now - 5, ExpiresAt: now + 300, Purpose: "private-purpose",
		Columns: approval.Columns{Read: []string{"id"}, Metadata: []string{"id"}},
	})
	must(err)
	reviewer := actor("bob", "access_reviewer")
	_, err = requests.Review(reviewer, req.ID, 1, true)
	must(err)
	_, err = requests.Activate(reviewer, req.ID, 2)
	must(err)
	history, err := requests.History(t.Context(), ds.TenantID, req.ID)
	must(err)
	jwt := security.NewJWTManager(testJWTSecret, time.Hour)
	router := newRouter(routerDeps{
		cfg:                      &config.Config{Server: config.ServerConfig{Mode: "debug"}, Security: config.SecurityConfig{EnableAuth: false}, Audit: config.AuditConfig{Enabled: true}},
		authMiddleware:           security.NewAuthMiddleware(jwt),
		healthController:         controller.NewHealthController(nil),
		datasourceController:     controller.NewDataSourceController(stubDataSourceService{}),
		queryController:          controller.NewQueryController(stubUnifiedQueryService{}),
		databaseController:       controller.NewDatabaseController(nil, nil),
		sqlTranslationController: controller.NewSQLTranslationController(),
		auditController:          controller.NewAuditController(store),
		auditRecorder:            store,
		tablePolicyController:    controller.NewTablePolicyController(policies),
	})
	return auditExportFixture{router, db, store, history, jwt}
}

func (f auditExportFixture) post(t *testing.T, tenant string, roles []string, query, contentType, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/access-requests/"+f.history.RequestID+"/audit/export"+query, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if roles != nil {
		token, err := f.jwt.GenerateToken("auditor", tenant, "auditor", roles)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, want %d with no-store; body %s", w.Code, want, w.Body)
	}
	if want != http.StatusOK && (w.Header().Get("Content-Disposition") != "" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || strings.Contains(w.Body.String(), f.history.RequestID)) {
		t.Fatal("rejected export disclosed a file or request")
	}
	return w
}

func (f auditExportFixture) receipts(t *testing.T, want int) []auditlog.Event {
	t.Helper()
	var rows []auditlog.Event
	if err := f.db.Where("operation = ?", "access.audit.export").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != want {
		t.Fatalf("got %d export receipts, want %d", len(rows), want)
	}
	return rows
}

func TestAccessAuditExportDenials(t *testing.T) {
	f := newAuditExportFixture(t)
	const body = `{"from":"2026-01-01T00:00:00Z","to":"2026-01-02T00:00:00Z"}`
	const jsonType = "application/json"
	both := []string{"access_auditor", "access_audit_exporter"}
	for _, tc := range []struct {
		name, tenant             string
		roles                    []string
		query, contentType, body string
		want                     int
	}{
		{"anonymous", "", nil, "", jsonType, body, 401},
		{"auditor", "team-a", both[:1], "", jsonType, body, 404},
		{"exporter", "team-a", both[1:], "", jsonType, body, 404},
		{"admin", "team-a", []string{"admin"}, "", jsonType, body, 404},
		{"admin auditor", "team-a", []string{"admin", "access_auditor"}, "", jsonType, body, 404},
		{"admin exporter", "team-a", []string{"admin", "access_audit_exporter"}, "", jsonType, body, 404},
		{"other tenant", "team-b", both, "", jsonType, body, 404},
		{"tenant case mismatch", "Team-a", both, "", jsonType, body, 404},
		{"query", "team-a", both, "?limit=2", jsonType, body, 404},
		{"not JSON", "team-a", both, "", "text/plain", body, 400},
		{"missing body", "team-a", both, "", jsonType, "", 400},
		{"unknown field", "team-a", both, "", jsonType, strings.Replace(body, "}", `,"limit":1}`, 1), 400},
		{"malformed date", "team-a", both, "", jsonType, strings.Replace(body, "01-01", "02-31", 1), 400},
		{"non UTC", "team-a", both, "", jsonType, strings.Replace(body, "Z", "+01:00", 1), 400},
		{"empty range", "team-a", both, "", jsonType, strings.Replace(body, "01-02", "01-01", 1), 400},
		{"over 31 days", "team-a", both, "", jsonType, strings.Replace(body, "01-02", "02-02", 1), 400},
	} {
		t.Run(tc.name, func(t *testing.T) { f.post(t, tc.tenant, tc.roles, tc.query, tc.contentType, tc.body, tc.want) })
	}
	f.receipts(t, 0)
}

func TestAccessAuditExportRequiresDurableReceipt(t *testing.T) {
	f := newAuditExportFixture(t)
	// Keep reads and ordinary REST audit writes healthy. Fail only the export receipt.
	if err := f.db.Exec(`CREATE TRIGGER block_export BEFORE INSERT ON audit_events
        WHEN NEW.operation = 'access.audit.export'
        BEGIN SELECT RAISE(ABORT, 'private-db-error'); END`).Error; err != nil {
		t.Fatal(err)
	}
	roles := []string{"access_auditor", "access_audit_exporter"}
	const body = `{"from":"2026-01-01T00:00:00Z","to":"2026-01-02T00:00:00Z"}`
	w := f.post(t, "team-a", roles, "", "application/json", body, http.StatusServiceUnavailable)
	if strings.TrimSpace(w.Body.String()) != `{"code":"ACCESS_REVIEW_UNAVAILABLE"}` {
		t.Fatalf("unexpected error: %s", w.Body)
	}
	f.receipts(t, 0)
	if err := f.db.Exec("DROP TRIGGER block_export").Error; err != nil {
		t.Fatal(err)
	}
	f.post(t, "team-a", roles, "", "application/json", body, http.StatusOK)
	f.receipts(t, 1)
}

func TestAccessAuditExportScopeAndLimit(t *testing.T) {
	for _, n := range []int{2, 100, 101} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			f := newAuditExportFixture(t)
			h := f.history
			// Put the first review exactly at the inclusive or exclusive boundary.
			from := time.Unix(h.Steps[0].At, 0).UTC()
			to := from.Add(31 * 24 * time.Hour)
			steps := h.Steps
			if n > 2 {
				to = from
				from = to.Add(-time.Hour)
				steps = nil
			}
			record := func(tenant, source, id string, at time.Time) string {
				t.Helper()
				event := auditlog.Event{ID: uuid.NewString(), TenantID: tenant, DataSourceID: source, AccessRequestID: id, OccurredAt: at,
					ActorID: "alice", Transport: "rest", Operation: "POST /api/v1/query", Decision: auditlog.DecisionAllow, Outcome: "success"}
				if err := f.store.Record(t.Context(), event); err != nil {
					t.Fatal(err)
				}
				return event.ID
			}
			record("team-b", h.SourceID, h.RequestID, from)
			record("team-a", "different", h.RequestID, from)
			record("team-a", h.SourceID, uuid.NewString(), from)
			record("team-a", h.SourceID, h.RequestID, from.Add(-time.Millisecond))
			record("team-a", h.SourceID, h.RequestID, to)
			var ids []string
			for i := 0; i < n; i++ {
				ids = append(ids, record("team-a", h.SourceID, h.RequestID, from.Add(time.Duration(i)*time.Second)))
			}
			body := fmt.Sprintf(`{"from":%q,"to":%q}`, from.Format(time.RFC3339), to.Format(time.RFC3339))
			w := f.post(t, "team-a", []string{"access_auditor", "access_audit_exporter"}, "", "application/json", body, 200)
			truncated := strconv.FormatBool(n > 100)
			if w.Header().Get("Content-Disposition") != `attachment; filename="access-audit.csv"` ||
				!strings.HasPrefix(w.Header().Get("Content-Type"), "text/csv") ||
				w.Header().Get("X-Audit-Coverage") != "observed_only" || w.Header().Get("X-Audit-Truncated") != truncated {
				t.Fatalf("invalid export headers: %v", w.Header())
			}
			if strings.Contains(w.Body.String(), "private-") {
				t.Fatal("private purpose or filter in export")
			}
			rows, err := csv.NewReader(w.Body).ReadAll()
			if err != nil {
				t.Fatal(err)
			}
			count := len(steps) + min(n, 100)
			if len(rows) != count+2 || len(rows[0]) != 23 || rows[0][0] != "kind" || rows[0][22] != "event_id" ||
				strings.Join(rows[1][:9], ",") != "scope,"+h.RequestID+","+h.SourceID+",alice,sales,orders,shipped,id,id" {
				t.Fatalf("invalid CSV scope or record count: %v", rows[:min(len(rows), 2)])
			}
			for _, row := range rows[1:] {
				if row[1] != h.RequestID || row[2] != h.SourceID || row[9] != from.Format(time.RFC3339) || row[10] != to.Format(time.RFC3339) || row[11] != "observed_only" || row[12] != truncated {
					t.Fatalf("incorrect scope or coverage in %s record", row[0])
				}
			}
			for i, step := range steps {
				row := rows[2+i]
				if row[0] != "review" || row[14] != step.Actor || row[15] != string(step.State) || row[16] != strconv.FormatInt(step.Version, 10) {
					t.Fatalf("invalid review: %v", row)
				}
			}
			for i, row := range rows[2+len(steps):] {
				if row[0] != "observation" || row[22] != ids[n-i-1] {
					t.Fatalf("unexpected observation: %v", row)
				}
			}
			e := f.receipts(t, 1)[0]
			reason := "export_prepared"
			if n > 100 {
				reason = "export_truncated"
			}
			if e.Transport != "rest" || e.Decision != auditlog.DecisionAllow || e.Outcome != "success" ||
				e.ActorID != "auditor" || e.TenantID != "team-a" || e.AccessRequestID != h.RequestID || e.DataSourceID != h.SourceID ||
				e.RowsReturned != int64(count) || e.ReasonCode != reason || e.ExportFrom == nil || !e.ExportFrom.Equal(from) || e.ExportTo == nil || !e.ExportTo.Equal(to) {
				t.Fatalf("incorrect receipt: %+v", e)
			}
			// A later report of the same window also observes the previous preparation.
			if n == 2 {
				repeat := f.post(t, "team-a", []string{"access_auditor", "access_audit_exporter"}, "", "application/json", body, http.StatusOK)
				if !strings.Contains(repeat.Body.String(), "access.audit.export") || !strings.Contains(repeat.Body.String(), e.ID) {
					t.Fatal("prior export receipt missing from repeated export")
				}
				f.receipts(t, 2)
			}
		})
	}
}

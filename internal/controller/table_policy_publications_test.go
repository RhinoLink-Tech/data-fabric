package controller

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newTestTablePolicyManager(t *testing.T, initial security.TableAuthorizationConfig) *security.TablePolicyManager {
	t.Helper()
	manager, _ := newTestTablePolicyStore(t, initial)
	return manager
}

func newTestTablePolicyStore(t *testing.T, initial security.TableAuthorizationConfig) (*security.TablePolicyManager, *sql.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:table-policy-controller-"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	authorizer := security.NewTableAuthorizer(initial)
	manager, err := security.NewTablePolicyManager(db, authorizer, initial, "")
	if err != nil {
		t.Fatal(err)
	}
	return manager, sqlDB
}

func TestTablePolicyPublicationLimit(t *testing.T) {
	policy := security.TableAuthorizationConfig{Enabled: true}
	manager := newTestTablePolicyManager(t, policy)
	for revision := int64(1); revision <= 101; revision++ {
		if _, err := manager.Publish(t.Context(), revision, "admin", policy); err != nil {
			t.Fatal(err)
		}
	}
	router := gin.New()
	router.GET("/publications", NewTablePolicyController(manager).Publications)

	for _, tc := range []struct {
		query string
		count int
	}{{"", 50}, {"?limit=1", 1}, {"?limit=100", 100}} {
		t.Run("valid"+tc.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/publications"+tc.query, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body)
			}
			var body struct {
				Publications []security.TablePolicyPublicationRecord
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if got := len(body.Publications); got != tc.count {
				t.Errorf("got %d publications, want %d", got, tc.count)
			}
		})
	}

	for _, value := range []string{"", "abc", "-1", "0", "101", "999999999999999999999999"} {
		t.Run("invalid_limit="+value, func(t *testing.T) {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/publications?limit="+value, nil))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", w.Code)
			}
			var body struct{ Code string }
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Code != "INVALID_PUBLICATION_LIMIT" {
				t.Errorf("unexpected error code %q", body.Code)
			}
		})
	}
}

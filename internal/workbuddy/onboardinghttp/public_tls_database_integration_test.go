package onboardinghttp

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/RhinoLink-Tech/data-fabric/internal/database"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/onboarding"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The synthetic server runs in an isolated Docker network at a globally
// routable test address, exercising the public policy without external data.
func TestPublicTLSOnboardingRealDatabase(t *testing.T) {
	host, password, ca := os.Getenv("DF_PUBLIC_TLS_TEST_IP"), os.Getenv("DF_PUBLIC_TLS_TEST_PASSWORD"), os.Getenv("DF_PUBLIC_TLS_TEST_CA")
	if host == "" || password == "" || ca == "" {
		t.Skip("isolated public TLS fixture is not configured")
	}
	policy, err := database.NewFixedIPEgressPolicyWithCA([]string{"10.254.81.10/32"}, []int{5432}, ca)
	if err != nil {
		t.Fatal(err)
	}
	policy.EnablePublicDatabaseEndpoints()
	allowed, err := NewAllowedProbe([]string{"10.254.81.10/32"}, []int{5432}, 2)
	if err != nil {
		t.Fatal(err)
	}
	allowed.SetPublicPolicy(policy)
	allowed.resolver = fixedPublicResolver{netip.MustParseAddr(host)}
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "state.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(`CREATE TABLE data_sources (id text primary key, name text, type text, config json not null, status text, owner_id text not null default '', tenant_id text not null default '', shared_read_only boolean not null default false, created_at datetime, updated_at datetime, UNIQUE (tenant_id, name))`).Error; err != nil {
		t.Fatal(err)
	}
	if err = onboarding.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if err = onboarding.MigrateCompletions(db); err != nil {
		t.Fatal(err)
	}
	flow, err := onboarding.New(db, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	principal := onboarding.Principal{Issuer: "issuer", Subject: "subject", Tenant: "tenant"}
	id, err := flow.Begin(context.Background(), principal)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := security.NewCredentialVaultWithKeyring("test", map[string][]byte{"test": []byte(strings.Repeat("a", 32))})
	if err != nil {
		t.Fatal(err)
	}
	auth := &testAuth{actor: Actor{Issuer: principal.Issuer, Subject: principal.Subject, Tenant: principal.Tenant, UserID: "user", CSRF: "csrf"}, allow: true, csrf: true}
	h, err := New(db, vault, tlsValid{}, auth, testStore{flow, id, principal}, actualTLSProbe{allowed, policy}, &testAudit{}, []model.DatabaseType{model.DatabaseTypePostgreSQL})
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"name": "synthetic-own-database", "type": "postgresql", "config": map[string]any{"host": "public-db.example.test", "port": 5432, "database": "synthetic", "username": "postgres", "password": password, "ssl": true, "tlsCA": "custom"}}
	invoke := func(action string) *httptest.ResponseRecorder {
		data, _ := json.Marshal(input)
		w := httptest.NewRecorder()
		h.ServeFlow(w, httptest.NewRequest("POST", "https://example.test/onboarding", bytes.NewReader(data)), id, action)
		return w
	}
	config := input["config"].(map[string]any)
	config["host"] = "wrong.example.test"
	if w := invoke("test"); w.Code == 200 {
		t.Fatal("wrong TLS hostname accepted")
	}
	config["host"] = "public-db.example.test"
	config["ssl"] = false
	config["tlsCA"] = ""
	if w := invoke("test"); w.Code == 200 {
		t.Fatal("public plaintext connection accepted")
	}
	config["ssl"] = true
	config["tlsCA"] = "custom"
	if w := invoke("test"); w.Code != 200 || !strings.Contains(w.Body.String(), `"connected":true`) || strings.Contains(w.Body.String(), password) {
		t.Fatalf("onboarding test failed: %d %s", w.Code, w.Body.String())
	}
	w := invoke("sources")
	if w.Code != 200 || strings.Contains(w.Body.String(), password) {
		t.Fatalf("create failed: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		ID string `json:"id"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ID == "" {
		t.Fatal("missing source ID")
	}
	repo, err := repository.NewDataSourceRepository(db, vault)
	if err != nil {
		t.Fatal(err)
	}
	source, err := repo.GetByID(context.Background(), result.ID)
	if err != nil {
		t.Fatal(err)
	}
	if source.OwnerID != "user" || source.TenantID != "tenant" || source.Config.Host != host || source.Config.TLSServerName != "public-db.example.test" {
		t.Fatal("source identity or pinned endpoint was not preserved")
	}
	pool, err := database.NewRestrictedConnectionPool(nil, nil, nil, true, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseAll()
	conn, err := pool.GetConnection(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = conn.QueryRow("SELECT COUNT(*) FROM customer_orders").Scan(&count); err != nil || count != 2 {
		t.Fatalf("query returned %d: %v", count, err)
	}
	if _, err = conn.Exec("INSERT INTO customer_orders VALUES (3)"); err == nil {
		t.Fatal("read-only query connection accepted a write")
	}
}

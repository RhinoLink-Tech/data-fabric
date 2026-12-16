package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/onboarding"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestExplicitSelfServiceTenantReconcilesExistingSharedSources(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec("CREATE TABLE data_sources (id text primary key, name text, type text, config json not null, status text, owner_id text not null default '', tenant_id text not null default '', shared_read_only boolean not null default false, created_at datetime, updated_at datetime, UNIQUE(tenant_id,name))").Error; err != nil {
		t.Fatal(err)
	}
	if err = onboarding.MigrateGrants(db); err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&sharedTestSourceRecord{}); err != nil {
		t.Fatal(err)
	}
	if err = auditlog.Migrate(db); err != nil {
		t.Fatal(err)
	}
	vault, err := security.NewCredentialVault([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	repo, err := repository.NewDataSourceRepository(db, vault)
	if err != nil {
		t.Fatal(err)
	}
	issuer, auditKey := "https://issuer.example", strings.Repeat("a", 32)
	catalog := []sharedTestEntry{{Key: "orders", Name: "Orders", Type: model.DatabaseTypeMySQL, ReadOnly: true, Config: model.DataSourceConfig{Host: "10.1.2.3", Port: 3306, Database: "sample", Username: "reader", Password: "synthetic"}}}
	ctx := context.Background()
	type user struct {
		claims    *security.Claims
		validator *selfServiceValidator
		tenant    string
		id        string
	}
	users := make([]user, 0, 2)
	for _, name := range []string{"alice", "bob"} {
		claims := &security.Claims{UserID: name, EmailVerified: true, RegisteredClaims: jwt.RegisteredClaims{Issuer: issuer, Subject: name}}
		v := &selfServiceValidator{next: selfServiceTestValidator{claims: claims}, issuer: issuer}
		v.provision = func(ctx context.Context, subject, tenant string) error {
			return provisionSelfServiceGrant(ctx, db, issuer, subject, tenant, auditKey, nil, func(ctx context.Context, tx *gorm.DB) error {
				return provisionSharedTestSources(ctx, tx, vault, issuer, subject, tenant, auditKey, catalog)
			})
		}
		v.reconcile = func(ctx context.Context, subject, tenant string) error {
			return reconcileExistingSharedSources(ctx, db, issuer, subject, tenant, auditKey, "synthetic.json", func(ctx context.Context, tx *gorm.DB) error {
				return provisionSharedTestSources(ctx, tx, vault, issuer, subject, tenant, auditKey, catalog)
			})
		}
		derived, err := v.ValidateMCPToken(ctx, "token")
		if err != nil {
			t.Fatal(err)
		}
		var id string
		if err := db.Table("data_sources").Where("owner_id = ? AND tenant_id = ?", name, derived.TenantID).Select("id").Scan(&id).Error; err != nil || id == "" {
			t.Fatalf("initial source: %v", err)
		}
		claims.TenantID = derived.TenantID
		users = append(users, user{claims, v, derived.TenantID, id})
	}
	// Preserve key and name while changing the connection to a synthetic TLS endpoint.
	catalog[0].Config.SSL = true
	catalog[0].Config.TLSServerName = "sample.example"
	if _, err = users[0].validator.ValidateMCPToken(ctx, "token"); err != nil {
		t.Fatal(err)
	}
	alice, err := repo.GetByID(ctx, users[0].id)
	if err != nil || !alice.Config.SSL || alice.OwnerID != "alice" || alice.TenantID != users[0].tenant {
		t.Fatalf("alice migration: %v", err)
	}
	bob, err := repo.GetByID(ctx, users[1].id)
	if err != nil || bob.Config.SSL || bob.OwnerID != "bob" || bob.TenantID != users[1].tenant {
		t.Fatalf("bob changed unexpectedly: %v", err)
	}
	if _, err = users[1].validator.ValidateMCPToken(ctx, "token"); err != nil {
		t.Fatal(err)
	}
	bob, err = repo.GetByID(ctx, users[1].id)
	if err != nil || !bob.Config.SSL || bob.ID != users[1].id || alice.ID != users[0].id {
		t.Fatalf("stable IDs or bob migration: %v", err)
	}
	called := false
	err = reconcileExistingSharedSources(ctx, db, issuer, "alice", users[0].tenant, auditKey, "", func(ctx context.Context, tx *gorm.DB) error {
		called = true
		return provisionSharedTestSources(ctx, tx, vault, issuer, "alice", users[0].tenant, auditKey, nil)
	})
	if err == nil || called {
		t.Fatal("missing catalog triggered reconciliation")
	}
	alice, err = repo.GetByID(ctx, users[0].id)
	if err != nil || alice.Status != model.DataSourceStatusActive || !alice.Config.SSL {
		t.Fatal("missing catalog changed an existing source")
	}
	var auditBefore int64
	if err = db.Table("audit_events").Count(&auditBefore).Error; err != nil {
		t.Fatal(err)
	}
	foreign := *users[0].claims
	foreign.TenantID = "enterprise-tenant"
	users[0].validator.next = selfServiceTestValidator{claims: &foreign}
	if _, err = users[0].validator.ValidateMCPToken(ctx, "token"); err != nil {
		t.Fatalf("unrelated tenant was rejected: %v", err)
	}
	var auditAfter int64
	if err = db.Table("audit_events").Count(&auditAfter).Error; err != nil || auditAfter != auditBefore {
		t.Fatal("unrelated tenant triggered reconciliation or audit writes")
	}
	digest := sha256.Sum256([]byte(issuer + "\x00charlie"))
	unknown := &security.Claims{UserID: "charlie", TenantID: "t-" + hex.EncodeToString(digest[:16]), EmailVerified: true, RegisteredClaims: jwt.RegisteredClaims{Issuer: issuer, Subject: "charlie"}}
	users[0].validator.next = selfServiceTestValidator{claims: unknown}
	if _, err = users[0].validator.ValidateMCPToken(ctx, "token"); err == nil {
		t.Fatal("unprovisioned explicit tenant accepted")
	}
	var count int64
	if err = db.Table("df_onboarding_identity_grants").Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("unexpected grant creation: %v", err)
	}
	if err = db.Table("data_sources").Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("unexpected source creation: %v", err)
	}
	users[0].validator.next = selfServiceTestValidator{claims: users[0].claims}
	store, err := onboarding.NewGrantStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Revoke(ctx, issuer, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err = users[0].validator.ValidateMCPToken(ctx, "token"); err == nil {
		t.Fatal("revoked grant was restored")
	}
	users[0].claims.EmailVerified = false
	if _, err = users[0].validator.ValidateMCPToken(ctx, "token"); err == nil {
		t.Fatal("unverified token bypassed revoked self-service grant")
	}
	if _, _, enabled, err := store.Resolve(ctx, issuer, "alice"); err == nil || enabled {
		t.Fatal("revoked grant became enabled")
	}
}

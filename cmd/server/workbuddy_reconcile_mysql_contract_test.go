package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/onboarding"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// This requires a disposable empty MySQL database; never use production.
func TestExistingTenantReconcileMySQLRevocationOrder(t *testing.T) {
	dsn := os.Getenv("DF_SHARED_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("isolated MySQL required")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal("isolated MySQL unavailable")
	}
	if err = db.Exec("CREATE TABLE data_sources (id varchar(36) primary key, owner_id varchar(255) not null, tenant_id varchar(255) not null) ENGINE=InnoDB").Error; err != nil {
		t.Fatal(err)
	}
	if err = onboarding.MigrateGrants(db); err != nil {
		t.Fatal(err)
	}
	if err = auditlog.Migrate(db); err != nil {
		t.Fatal(err)
	}
	ctx, issuer, subject, tenant := context.Background(), "https://issuer.example", "synthetic-alice", "t-synthetic"
	store, err := onboarding.NewGrantStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Provision(ctx, issuer, subject, subject, tenant); err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if err = onboarding.LockAndVerifyGrant(ctx, tx, issuer, subject, subject, tenant); err != nil {
		t.Fatal(err)
	}
	started, result := make(chan struct{}), make(chan error, 1)
	go func() { close(started); result <- store.Revoke(ctx, issuer, subject) }()
	<-started
	select {
	case err := <-result:
		t.Fatalf("revocation did not wait for reconciliation lock: %v", err)
	case <-time.After(250 * time.Millisecond):
	}
	if err = tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("revocation did not complete after lock release")
	}
	called := false
	err = reconcileExistingSharedSources(ctx, db, issuer, subject, tenant, strings.Repeat("a", 32), "synthetic.json", func(context.Context, *gorm.DB) error { called = true; return nil })
	if err == nil || called {
		t.Fatal("revoked grant allowed later reconciliation")
	}
}

package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/onboarding"
	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// Requires a disposable empty MySQL database, never production.
func TestSharedMigrationPlanMySQLReadOnly(t *testing.T) {
	dsn := os.Getenv("DF_SHARED_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("isolated MySQL required")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal("isolated MySQL unavailable")
	}
	if err = db.Exec("CREATE TABLE data_sources (id varchar(36) primary key, name varchar(255) not null, type varchar(50) not null, config json not null, status varchar(32), owner_id varchar(255) not null, tenant_id varchar(255) not null, shared_read_only tinyint(1) not null default 0, created_at datetime(3), updated_at datetime(3)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4").Error; err != nil {
		t.Fatal(err)
	}
	if err = onboarding.MigrateGrants(db); err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&sharedTestSourceRecord{}); err != nil {
		t.Fatal(err)
	}
	vault, err := security.NewCredentialVault([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	id := addMigrationFixture(t, db, vault, "alice", "tenant-alice", "sample")
	store, err := onboarding.NewGrantStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Provision(context.Background(), "https://issuer.example", "alice", "alice", "tenant-alice"); err != nil {
		t.Fatal(err)
	}
	catalog := []sharedTestEntry{{Key: "sample", Name: "Sample", Type: model.DatabaseTypeMySQL, ReadOnly: true, Config: model.DataSourceConfig{Host: "10.2.0.1", Port: 3306, Database: "sample", Username: "reader", Password: "synthetic", SSL: true, TLSServerName: "sample.example"}}}
	var before, after string
	if err = db.Table("data_sources").Select("config").Where("id = ?", id).Scan(&before).Error; err != nil {
		t.Fatal(err)
	}
	plan, err := planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, []string{"sample"}, 1)
	if err != nil || plan.Scanned != 1 || plan.WouldUpdate != 1 || plan.Blocked {
		t.Fatalf("unexpected plan: %+v, %v", plan, err)
	}
	if err = db.Table("data_sources").Select("config").Where("id = ?", id).Scan(&after).Error; err != nil || before != after {
		t.Fatal("dry run changed source")
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		return tx.Exec("UPDATE data_sources SET name = 'changed' WHERE id = ?", id).Error
	}, &sql.TxOptions{ReadOnly: true})
	if err == nil {
		t.Fatal("MySQL did not enforce read-only transaction")
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		var first, second string
		if err := tx.Table("data_sources").Select("name").Where("id = ?", id).Scan(&first).Error; err != nil {
			return err
		}
		if err := db.Exec("UPDATE data_sources SET name = 'synthetic-new' WHERE id = ?", id).Error; err != nil {
			return err
		}
		if err := tx.Table("data_sources").Select("name").Where("id = ?", id).Scan(&second).Error; err != nil {
			return err
		}
		if first != "synthetic" || second != first {
			return errors.New("read-only snapshot changed across concurrent update")
		}
		return nil
	}, sharedPlanTransactionOptions(db))
	if err != nil {
		t.Fatal(err)
	}
	// MySQL JSON NOT NULL permits JSON null; it must never become a plan.
	if err = db.Exec("UPDATE data_sources SET config = CAST('null' AS JSON) WHERE id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, []string{"sample"}, 1); err == nil {
		t.Fatal("JSON null source was accepted")
	}
	if err = db.Exec("UPDATE data_sources SET config = CAST(? AS JSON) WHERE id = ?", before, id).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec("UPDATE data_sources SET config = JSON_SET(config, '$.ssl', CAST('null' AS JSON)) WHERE id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, []string{"sample"}, 1); err == nil {
		t.Fatal("null essential field accepted")
	}
	if err = db.Exec("UPDATE data_sources SET config = CAST(? AS JSON) WHERE id = ?", before, id).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec("UPDATE data_sources SET config = JSON_REMOVE(config, '$.host') WHERE id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, []string{"sample"}, 1); err == nil {
		t.Fatal("missing essential field accepted")
	}
	if err = db.Exec("UPDATE data_sources SET config = CAST(? AS JSON) WHERE id = ?", before, id).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec("UPDATE data_sources SET config = JSON_SET(config, '$.host', ?) WHERE id = ?", strings.Repeat("x", maxSharedPlanConfigBytes), id).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, []string{"sample"}, 1); err == nil {
		t.Fatal("oversized source config accepted")
	}
	if err = db.Exec("UPDATE data_sources SET config = CAST(? AS JSON) WHERE id = ?", before, id).Error; err != nil {
		t.Fatal(err)
	}
	// A case-insensitive database collation must not hide duplicate registry keys.
	if err = db.Exec("ALTER TABLE df_shared_test_sources MODIFY catalog_key varchar(64) COLLATE utf8mb4_general_ci NOT NULL").Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Create(&sharedTestSourceRecord{SourceID: uuid.NewString(), OwnerID: "alice", TenantID: "tenant-alice", CatalogKey: "SAMPLE"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, []string{"sample"}, 1); err == nil {
		t.Fatal("case-folded duplicate was accepted")
	}
	if err = db.Exec("ALTER TABLE df_shared_test_sources MODIFY catalog_key varchar(64) COLLATE utf8mb4_bin NOT NULL").Error; err != nil {
		t.Fatal(err)
	}
	if _, err = planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, []string{"sample"}, 1); err == nil {
		t.Fatal("binary-collation case ambiguity was accepted")
	}
}

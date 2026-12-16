package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/onboarding"
	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func migrationPlanFixture(t *testing.T) (*gorm.DB, *security.CredentialVault, []sharedTestEntry) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec("CREATE TABLE data_sources (id text primary key, name text, type text, config json not null, status text, owner_id text not null, tenant_id text not null, shared_read_only boolean not null default false, created_at datetime, updated_at datetime)").Error; err != nil {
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
	return db, vault, []sharedTestEntry{{Key: "sample", Name: "Sample", Type: model.DatabaseTypeMySQL, ReadOnly: true, Config: model.DataSourceConfig{Host: "10.2.0.1", Port: 3306, Database: "sample", Username: "reader", Password: "synthetic", SSL: true, TLSServerName: "sample.example"}}}
}

func addMigrationFixture(t *testing.T, db *gorm.DB, vault *security.CredentialVault, subject, tenant, key string) string {
	t.Helper()
	id := uuid.NewSHA1(uuid.NameSpaceURL, []byte("data-fabric-shared-test\x00https://issuer.example\x00"+subject+"\x00"+key)).String()
	repo, err := repository.NewDataSourceRepository(db, vault)
	if err != nil {
		t.Fatal(err)
	}
	source := &model.DataSource{ID: id, Name: "synthetic", Type: model.DatabaseTypeMySQL, Status: model.DataSourceStatusActive, OwnerID: subject, TenantID: tenant, Config: model.DataSourceConfig{Host: "10.2.0.1", Port: 3306, Database: "sample", Username: "reader", Password: "synthetic"}}
	if err = repo.Create(context.Background(), source); err != nil {
		t.Fatal(err)
	}
	if err = db.Create(&sharedTestSourceRecord{SourceID: id, OwnerID: subject, TenantID: tenant, CatalogKey: key}).Error; err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSharedMigrationPlanReadOnlyAndGrantClassification(t *testing.T) {
	db, vault, catalog := migrationPlanFixture(t)
	ctx := context.Background()
	store, err := onboarding.NewGrantStore(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		if err = store.Provision(ctx, "https://issuer.example", name, name, "tenant-"+name); err != nil {
			t.Fatal(err)
		}
		addMigrationFixture(t, db, vault, name, "tenant-"+name, "sample")
	}
	if err = store.Revoke(ctx, "https://issuer.example", "bob"); err != nil {
		t.Fatal(err)
	}
	addMigrationFixture(t, db, vault, "charlie", "tenant-charlie", "sample") // missing grant
	var before []struct {
		ID     string
		Config string
		Status string
	}
	if err = db.Table("data_sources").Select("id,config,status").Order("id").Scan(&before).Error; err != nil {
		t.Fatal(err)
	}
	plan, err := planSharedMigration(ctx, db, vault, "https://issuer.example", catalog, []string{"sample"}, 1)
	if err != nil || plan.Scanned != 3 || plan.WouldUpdate != 1 || plan.Revoked != 1 || plan.MissingGrant != 1 || !plan.Blocked {
		t.Fatalf("unexpected aggregate plan: %+v, %v", plan, err)
	}
	partial, err := planSharedMigrationWithLimit(ctx, db, vault, "https://issuer.example", catalog, []string{"sample"}, 1, 2)
	if err != nil || !partial.Truncated || !partial.Blocked || partial.Scanned != 2 {
		t.Fatalf("partial plan was not blocked: %+v, %v", partial, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := planSharedMigration(cancelled, db, vault, "https://issuer.example", catalog, []string{"sample"}, 1); err == nil {
		t.Fatal("cancelled plan was accepted")
	}
	var after []struct {
		ID     string
		Config string
		Status string
	}
	if err = db.Table("data_sources").Select("id,config,status").Order("id").Scan(&after).Error; err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatal("dry run changed source records")
	}
	if _, _, enabled, err := store.Resolve(ctx, "https://issuer.example", "bob"); err == nil || enabled {
		t.Fatal("revoked grant restored")
	}
}

func TestSharedMigrationPlanRejectsDuplicateOrOrphanRegistry(t *testing.T) {
	for _, mode := range []string{"duplicate", "orphan", "bad-id", "wrong-owner", "wrong-tenant", "db-error", "unknown-config-field", "additional-props", "case-only-key", "revoked-invalid-status", "null-config", "null-required", "missing-required", "oversized-config"} {
		t.Run(mode, func(t *testing.T) {
			db, vault, catalog := migrationPlanFixture(t)
			id := addMigrationFixture(t, db, vault, "alice", "tenant-alice", "sample")
			store, _ := onboarding.NewGrantStore(db)
			if err := store.Provision(context.Background(), "https://issuer.example", "alice", "alice", "tenant-alice"); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "duplicate":
				if err := db.Create(&sharedTestSourceRecord{SourceID: uuid.NewString(), OwnerID: "alice", TenantID: "tenant-alice", CatalogKey: "sample"}).Error; err != nil {
					t.Fatal(err)
				}
			case "orphan":
				if err := db.Exec("DELETE FROM data_sources WHERE id = ?", id).Error; err != nil {
					t.Fatal(err)
				}
			case "bad-id":
				if err := db.Model(&sharedTestSourceRecord{}).Where("source_id = ?", id).Update("source_id", uuid.NewString()).Error; err != nil {
					t.Fatal(err)
				}
			case "wrong-owner":
				if err := db.Exec("UPDATE data_sources SET owner_id = ? WHERE id = ?", "mallory", id).Error; err != nil {
					t.Fatal(err)
				}
			case "wrong-tenant":
				if err := db.Exec("UPDATE data_sources SET tenant_id = ? WHERE id = ?", "other-tenant", id).Error; err != nil {
					t.Fatal(err)
				}
			case "db-error":
				if err := db.Migrator().DropTable("df_onboarding_identity_grants"); err != nil {
					t.Fatal(err)
				}
			case "unknown-config-field":
				var raw string
				if err := db.Table("data_sources").Select("config").Where("id = ?", id).Scan(&raw).Error; err != nil {
					t.Fatal(err)
				}
				var value map[string]any
				if err := json.Unmarshal([]byte(raw), &value); err != nil {
					t.Fatal(err)
				}
				value["futureUnknownField"] = "synthetic"
				encoded, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Exec("UPDATE data_sources SET config = ? WHERE id = ?", string(encoded), id).Error; err != nil {
					t.Fatal(err)
				}
			case "additional-props":
				var raw string
				if err := db.Table("data_sources").Select("config").Where("id = ?", id).Scan(&raw).Error; err != nil {
					t.Fatal(err)
				}
				var value map[string]any
				if err := json.Unmarshal([]byte(raw), &value); err != nil {
					t.Fatal(err)
				}
				value["additionalProps"] = map[string]any{"nested": map[string]any{"unknown": "synthetic"}}
				encoded, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Exec("UPDATE data_sources SET config = ? WHERE id = ?", string(encoded), id).Error; err != nil {
					t.Fatal(err)
				}
			case "case-only-key":
				if err := db.Model(&sharedTestSourceRecord{}).Where("source_id = ?", id).Update("catalog_key", "SAMPLE").Error; err != nil {
					t.Fatal(err)
				}
			case "revoked-invalid-status":
				if err := store.Revoke(context.Background(), "https://issuer.example", "alice"); err != nil {
					t.Fatal(err)
				}
				if err := db.Exec("UPDATE data_sources SET status = ? WHERE id = ?", "error", id).Error; err != nil {
					t.Fatal(err)
				}
			case "null-config":
				if err := db.Exec("UPDATE data_sources SET config = ? WHERE id = ?", "null", id).Error; err != nil {
					t.Fatal(err)
				}
			case "oversized-config":
				value := `{"host":"` + strings.Repeat("x", maxSharedPlanConfigBytes) + `","port":3306,"database":"sample","username":"reader","password":"synthetic","ssl":false}`
				if err := db.Exec("UPDATE data_sources SET config = ? WHERE id = ?", value, id).Error; err != nil {
					t.Fatal(err)
				}
			case "null-required", "missing-required":
				var raw string
				if err := db.Table("data_sources").Select("config").Where("id = ?", id).Scan(&raw).Error; err != nil {
					t.Fatal(err)
				}
				var value map[string]any
				if err := json.Unmarshal([]byte(raw), &value); err != nil {
					t.Fatal(err)
				}
				if mode == "null-required" {
					value["ssl"] = nil
				} else {
					delete(value, "host")
				}
				encoded, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Exec("UPDATE data_sources SET config = ? WHERE id = ?", string(encoded), id).Error; err != nil {
					t.Fatal(err)
				}
			}
			if _, err := planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, []string{"sample"}, 2); err == nil {
				t.Fatal("unsafe registry or database error was accepted")
			}
		})
	}
}

func TestValidateStoredPlanConfigRejectsNullMissingAndDuplicateFields(t *testing.T) {
	valid := map[string]any{"host": "synthetic.example", "port": 3306, "database": "sample", "username": "reader", "password": "encrypted", "ssl": false}
	encoded, err := json.Marshal(valid)
	if err != nil || validateStoredPlanConfig(encoded) != nil {
		t.Fatal("valid synthetic config rejected")
	}
	for _, raw := range []string{"null", "[]", `{"host":"x","host":"y"}`, `{"host":"x"} {}`} {
		if validateStoredPlanConfig([]byte(raw)) == nil {
			t.Fatal("invalid object accepted")
		}
	}
	alias := make(map[string]any, len(valid)+1)
	for key, value := range valid {
		alias[key] = value
	}
	alias["Host"] = "synthetic-other"
	encoded, _ = json.Marshal(alias)
	if validateStoredPlanConfig(encoded) == nil {
		t.Fatal("case-variant field alias accepted")
	}
	for _, name := range []string{"host", "port", "database", "username", "password", "ssl"} {
		copyValue := make(map[string]any, len(valid))
		for key, value := range valid {
			copyValue[key] = value
		}
		delete(copyValue, name)
		encoded, _ = json.Marshal(copyValue)
		if validateStoredPlanConfig(encoded) == nil {
			t.Fatalf("missing %s accepted", name)
		}
		copyValue[name] = nil
		encoded, _ = json.Marshal(copyValue)
		if validateStoredPlanConfig(encoded) == nil {
			t.Fatalf("null %s accepted", name)
		}
	}
}

func TestSharedMigrationPlanRejectsApplyAndUnselectedKeys(t *testing.T) {
	if err := runSharedMigrationPlan(nil, nil, []string{"--apply"}); err == nil {
		t.Fatal("apply unexpectedly accepted")
	}
	db, vault, catalog := migrationPlanFixture(t)
	for _, keys := range [][]string{nil, {"missing"}, {"sample", "sample"}, {"Sample"}} {
		if _, err := planSharedMigration(context.Background(), db, vault, "https://issuer.example", catalog, keys, 2); err == nil {
			t.Fatal("invalid key selection accepted")
		}
	}
	caseCatalog := append([]sharedTestEntry(nil), catalog...)
	caseEntry := catalog[0]
	caseEntry.Key = "SAMPLE"
	caseCatalog = append(caseCatalog, caseEntry)
	if _, err := planSharedMigration(context.Background(), db, vault, "https://issuer.example", caseCatalog, []string{"sample", "SAMPLE"}, 2); err == nil {
		t.Fatal("case-folded selections accepted")
	}
	withProps := append([]sharedTestEntry(nil), catalog...)
	withProps[0].Config.AdditionalProps = map[string]any{"synthetic": "value"}
	if _, err := planSharedMigration(context.Background(), db, vault, "https://issuer.example", withProps, []string{"sample"}, 2); err == nil {
		t.Fatal("target additional properties accepted")
	}
}

func TestSharedMigrationPlanRejectsNonSelfServiceDeployment(t *testing.T) {
	cfg := &config.Config{}
	t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", "true")
	if err := runSharedMigrationPlan(cfg, nil, []string{"--keys=sample"}); err == nil {
		t.Fatal("disabled MCP accepted")
	}
	cfg.MCP.Enabled = true
	t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", "false")
	if err := runSharedMigrationPlan(cfg, nil, []string{"--keys=sample"}); err == nil {
		t.Fatal("disabled self-service accepted")
	}
}

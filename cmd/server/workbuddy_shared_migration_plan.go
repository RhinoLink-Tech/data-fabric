package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/onboarding"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type sharedMigrationPlan struct {
	Mode               string `json:"mode"`
	Scanned            int    `json:"scanned"`
	WouldUpdate        int    `json:"would_update"`
	Unchanged          int    `json:"unchanged"`
	Revoked            int    `json:"revoked"`
	Inactive           int    `json:"inactive"`
	MissingGrant       int    `json:"missing_grant"`
	KeysWithoutRecords int    `json:"keys_without_records"`
	Truncated          bool   `json:"truncated"`
	Blocked            bool   `json:"blocked"`
}

const maxSharedPlanRecords = 10000
const maxSharedPlanConfigBytes = 65536

var migrationPlanKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

var storedPlanFieldNames = func() map[string]bool {
	result := map[string]bool{}
	t := reflect.TypeOf(model.DataSourceConfig{})
	for i := 0; i < t.NumField(); i++ {
		name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			result[name] = true
		}
	}
	return result
}()

func sharedPlanTransactionOptions(db *gorm.DB) *sql.TxOptions {
	options := &sql.TxOptions{ReadOnly: true}
	if db.Dialector.Name() == "mysql" {
		options.Isolation = sql.LevelRepeatableRead
	}
	return options
}

// validateStoredPlanConfig rejects null, non-objects, duplicate keys and
// missing/null essential fields before Go can normalize them to zero values.
// Raw config can contain credentials and must never be included in errors.
func validateStoredPlanConfig(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return errors.New("unsupported source configuration")
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		field, err := decoder.Token()
		if err != nil {
			return errors.New("unsupported source configuration")
		}
		name, ok := field.(string)
		if !ok || !storedPlanFieldNames[name] {
			return errors.New("unsupported source configuration")
		}
		if _, exists := fields[name]; exists {
			return errors.New("unsupported source configuration")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return errors.New("unsupported source configuration")
		}
		fields[name] = value
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') {
		return errors.New("unsupported source configuration")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("unsupported source configuration")
	}
	for _, name := range []string{"host", "port", "database", "username", "password", "ssl"} {
		value, exists := fields[name]
		if !exists || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errors.New("unsupported source configuration")
		}
	}
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	var stored model.DataSourceConfig
	if err := strict.Decode(&stored); err != nil || len(stored.AdditionalProps) != 0 || strings.TrimSpace(stored.Host) == "" || stored.Port < 1 || stored.Port > 65535 || strings.TrimSpace(stored.Database) == "" || strings.TrimSpace(stored.Username) == "" {
		return errors.New("unsupported source configuration")
	}
	return nil
}

// This command cannot apply changes. It must not be used as a fence or as a
// substitute for a separately protected and tested full-config snapshot.
func runSharedMigrationPlan(cfg *config.Config, vault *security.CredentialVault, args []string) error {
	fs := flag.NewFlagSet("workbuddy-plan-shared-migration", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	selected := fs.String("keys", "", "comma-separated exact shared catalog keys")
	pageSize := fs.Int("page-size", 100, "bounded registry page size")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *pageSize < 1 || *pageSize > 1000 || *selected == "" {
		return errors.New("invalid plan arguments; apply is unavailable")
	}
	keys := strings.Split(*selected, ",")
	if len(keys) > 16 {
		return errors.New("invalid plan arguments")
	}
	for _, key := range keys {
		if !migrationPlanKey.MatchString(key) {
			return errors.New("invalid plan arguments")
		}
	}
	if cfg == nil || !cfg.MCP.Enabled || strings.TrimSpace(os.Getenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE")) != "true" || (cfg.Database.Driver != "" && !strings.EqualFold(cfg.Database.Driver, "mysql")) {
		return errors.New("MySQL metadata required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wb, err := readWorkbuddyConfig(cfg)
	if err != nil || wb == nil {
		return errors.New("isolated WorkBuddy onboarding required")
	}
	path := strings.TrimSpace(os.Getenv("DATA_FABRIC_WORKBUDDY_SHARED_TEST_CATALOG"))
	if path == "" {
		return errors.New("shared catalog required")
	}
	catalog, err := loadSharedTestCatalog(path, wb.policy)
	if err != nil {
		return errors.New("shared catalog unavailable or not accepted")
	}
	db, err := config.OpenPlanningDatabase(ctx, cfg)
	if err != nil {
		return errors.New("metadata unavailable")
	}
	defer func() {
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	}()
	db = db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	plan, err := planSharedMigration(ctx, db, vault, cfg.MCP.OIDCIssuer, catalog, keys, *pageSize)
	if err != nil {
		return errors.New("migration plan blocked")
	}
	output, err := json.Marshal(plan)
	if err != nil {
		return errors.New("migration plan unavailable")
	}
	fmt.Println(string(output))
	if plan.Blocked {
		return errors.New("migration plan blocked")
	}
	return nil
}

// planSharedMigration emits aggregate counts only. Its read-only snapshot is
// advisory and does not establish exclusive access or authorize later writes.
func planSharedMigration(ctx context.Context, db *gorm.DB, vault *security.CredentialVault, issuer string, catalog []sharedTestEntry, keys []string, pageSize int) (sharedMigrationPlan, error) {
	return planSharedMigrationWithLimit(ctx, db, vault, issuer, catalog, keys, pageSize, maxSharedPlanRecords)
}

func planSharedMigrationWithLimit(ctx context.Context, db *gorm.DB, vault *security.CredentialVault, issuer string, catalog []sharedTestEntry, keys []string, pageSize, maxRecords int) (sharedMigrationPlan, error) {
	result := sharedMigrationPlan{Mode: "dry-run"}
	if db == nil || vault == nil || issuer == "" || len(keys) == 0 || len(keys) > 16 || pageSize < 1 || pageSize > 1000 || maxRecords < 1 || maxRecords > maxSharedPlanRecords {
		return result, errors.New("invalid plan")
	}
	entries := make(map[string]sharedTestEntry, len(catalog))
	for _, e := range catalog {
		if e.Key == "" || entries[e.Key].Key != "" {
			return result, errors.New("invalid catalog")
		}
		entries[e.Key] = e
	}
	selected := map[string]bool{}
	foldedKeys := make(map[string]bool, len(keys))
	foldedList := make([]string, 0, len(keys))
	for _, key := range keys {
		folded := strings.ToLower(key)
		if !migrationPlanKey.MatchString(key) || selected[key] || foldedKeys[folded] || entries[key].Key == "" || len(entries[key].Config.AdditionalProps) != 0 {
			return result, errors.New("invalid selection")
		}
		selected[key] = true
		foldedKeys[folded] = true
		foldedList = append(foldedList, folded)
	}
	seen := map[string]bool{}
	type registryIdentity struct{ tenant, owner, key string }
	identities := map[registryIdentity]bool{}
	err := db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		store, err := onboarding.NewGrantStore(tx)
		if err != nil {
			return errors.New("grant unavailable")
		}
		repo, err := repository.NewDataSourceRepository(tx, vault)
		if err != nil {
			return errors.New("source unavailable")
		}
		cursor := ""
		for {
			var rows []sharedTestSourceRecord
			q := tx.Where("LOWER(catalog_key) IN ?", foldedList).Order("source_id ASC").Limit(pageSize)
			if cursor != "" {
				q = q.Where("source_id > ?", cursor)
			}
			if err := q.Find(&rows).Error; err != nil {
				return errors.New("registry unavailable")
			}
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				if result.Scanned >= maxRecords {
					result.Truncated = true
					result.Blocked = true
					return nil
				}
				if row.SourceID == "" || row.OwnerID == "" || row.TenantID == "" || !selected[row.CatalogKey] {
					return errors.New("invalid registry")
				}
				identity := registryIdentity{strings.ToLower(row.TenantID), strings.ToLower(row.OwnerID), strings.ToLower(row.CatalogKey)}
				if identities[identity] {
					return errors.New("invalid registry")
				}
				identities[identity] = true
				want := uuid.NewSHA1(uuid.NameSpaceURL, []byte("data-fabric-shared-test\x00"+issuer+"\x00"+row.OwnerID+"\x00"+row.CatalogKey)).String()
				if row.SourceID != want {
					return errors.New("invalid registry")
				}
				// GORM's regular JSON decoder ignores unknown fields. Refuse to
				// call a modeled comparison complete if a stored config carries
				// fields this binary cannot interpret. Never log raw JSON.
				var size sql.NullInt64
				if err := tx.Raw("SELECT LENGTH(config) FROM data_sources WHERE id = ?", row.SourceID).Row().Scan(&size); err != nil || !size.Valid || size.Int64 < 2 || size.Int64 > maxSharedPlanConfigBytes {
					return errors.New("unsupported source configuration")
				}
				var raw []byte
				if err := tx.Raw("SELECT config FROM data_sources WHERE id = ?", row.SourceID).Row().Scan(&raw); err != nil {
					return errors.New("source unavailable")
				}
				if len(raw) > maxSharedPlanConfigBytes {
					return errors.New("unsupported source configuration")
				}
				if err := validateStoredPlanConfig(raw); err != nil {
					return errors.New("unsupported source configuration")
				}
				source, err := repo.GetByID(ctx, row.SourceID)
				if err != nil || source.ID != row.SourceID || source.OwnerID != row.OwnerID || source.TenantID != row.TenantID || source.Type != entries[row.CatalogKey].Type || source.Name == "" {
					return errors.New("source mismatch")
				}
				if source.Type != model.DatabaseTypeTrino && source.Config.Password == "" {
					return errors.New("unsupported source configuration")
				}
				if source.Status != model.DataSourceStatusActive && source.Status != model.DataSourceStatusInactive {
					return errors.New("source status unavailable")
				}
				grant, err := store.InspectGrantForMigration(ctx, issuer, row.OwnerID, row.OwnerID, row.TenantID)
				if err != nil {
					return errors.New("grant unavailable")
				}
				seen[row.CatalogKey] = true
				result.Scanned++
				switch grant {
				case "missing":
					result.MissingGrant++
					result.Blocked = true
				case "revoked":
					result.Revoked++
				case "active":
					if source.Status == model.DataSourceStatusInactive {
						result.Inactive++
						continue
					}
					if reflect.DeepEqual(source.Config, entries[row.CatalogKey].Config) {
						result.Unchanged++
					} else {
						result.WouldUpdate++
					}
				default:
					return errors.New("grant unavailable")
				}
			}
			cursor = rows[len(rows)-1].SourceID
		}
		return nil
	}, sharedPlanTransactionOptions(db))
	if err != nil {
		return sharedMigrationPlan{}, errors.New("migration plan unavailable")
	}
	for _, key := range keys {
		if !seen[key] {
			result.KeysWithoutRecords++
		}
	}
	if result.KeysWithoutRecords > 0 {
		result.Blocked = true
	}
	return result, nil
}

//go:build datafabric_sqlite && cgo

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

const sqliteUpgradeOldRevision = "a83f2bbc8945a052e5d8f5d5574f3f4b33665ce3"

func sqliteUpgradeImageRevision(t *testing.T, image, want string) {
	t.Helper()
	if image == "" || want == "" {
		t.Fatal("isolated upgrade image and revision are required")
	}
	cmd := exec.Command("docker", "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.revision"}}`, image)
	output, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(output)) != want {
		t.Fatal("upgrade image revision does not match the pinned source")
	}
}

func sqliteUpgradeDigest(t *testing.T, path string) [32]byte {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(contents)
}

// sqliteUpgradeInspect checks state only on stopped, isolated fixture files.
// It opens the metadata store without running the data-source migration.
func sqliteUpgradeInspect(t *testing.T, path, sourceID string, wantNewColumn bool, minimumEvents int64) int64 {
	t.Helper()
	db, err := config.InitDatabase(&config.Config{Database: config.DatabaseConfig{Driver: "sqlite", SQLitePath: path}})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var columnCount int64
	if err = db.Raw("SELECT COUNT(*) FROM pragma_table_info('data_sources') WHERE name = ?", "shared_read_only").Scan(&columnCount).Error; err != nil {
		t.Fatal("cannot inspect synthetic source schema")
	}
	if (columnCount == 1) != wantNewColumn {
		t.Fatalf("unexpected shared-read-only column count %d", columnCount)
	}
	if wantNewColumn {
		var shared bool
		if err = db.Raw("SELECT shared_read_only FROM data_sources WHERE id = ?", sourceID).Scan(&shared).Error; err != nil || shared {
			t.Fatal("migrated source did not retain the safe non-shared default")
		}
	}
	var stored string
	if err = db.Raw("SELECT config FROM data_sources WHERE id = ?", sourceID).Scan(&stored).Error; err != nil ||
		strings.Contains(stored, sqliteRuntimePassword) || !strings.Contains(stored, "dfcred:v1:") {
		t.Fatal("synthetic source credential is missing or not encrypted")
	}
	var revision int64
	if err = db.Raw("SELECT revision FROM table_policy_head WHERE id = 1").Scan(&revision).Error; err != nil || revision != 2 {
		t.Fatalf("synthetic policy revision not preserved: %d", revision)
	}
	var events int64
	if err = db.Table("audit_events").Where("tenant_id = ?", "team-a").Count(&events).Error; err != nil || events < minimumEvents || events == 0 {
		t.Fatal("synthetic audit history not preserved")
	}
	return events
}

func sqliteUpgradeCheckAccess(t *testing.T, restAddress, mcpAddress, sourceID, alice, foreign string) {
	t.Helper()
	api := "http://" + restAddress
	allowed := map[string]any{"dataSourceId": sourceID, "sql": "SELECT id FROM public.df_runtime_orders ORDER BY id", "batch_size": 2}
	status, response := sqliteREST(t, http.MethodPost, api+"/api/v1/fetch", alice, allowed)
	if status != http.StatusOK {
		t.Fatalf("authorized REST query returned %d", status)
	}
	data, ok := response["data"].(map[string]any)
	if !ok {
		t.Fatal("authorized REST result missing")
	}
	rows, ok := data["entries"].([]any)
	if !ok || len(rows) != 2 {
		t.Fatal("authorized REST result incomplete")
	}
	status, _ = sqliteREST(t, http.MethodPost, api+"/api/v1/fetch", alice, map[string]any{
		"dataSourceId": sourceID, "sql": "SELECT status FROM public.df_runtime_orders", "batch_size": 2,
	})
	if status != http.StatusForbidden {
		t.Fatalf("restricted column REST query returned %d", status)
	}
	status, _ = sqliteREST(t, http.MethodPost, api+"/api/v1/fetch", foreign, allowed)
	if status != http.StatusForbidden && status != http.StatusNotFound {
		t.Fatalf("foreign tenant REST query returned %d", status)
	}
	client := sqliteMCPClient(t, mcpAddress, alice)
	result, failed := sqliteMCPCall(t, client, "execute_sql_query", map[string]any{
		"datasource_id": sourceID, "sql": "SELECT id FROM public.df_runtime_orders ORDER BY id", "batch_size": 2, "execution_mode": "pagination",
	})
	if failed {
		client.Close()
		t.Fatal("authorized MCP query failed")
	}
	mcpRows, ok := result["entries"].([]any)
	if !ok || len(mcpRows) != 2 {
		client.Close()
		t.Fatal("authorized MCP result incomplete")
	}
	_, denied := sqliteMCPCall(t, client, "execute_sql_query", map[string]any{
		"datasource_id": sourceID, "sql": "SELECT status FROM public.df_runtime_orders", "execution_mode": "pagination",
	})
	client.Close()
	if !denied {
		t.Fatal("restricted column MCP query was accepted")
	}
	outsider := sqliteMCPClient(t, mcpAddress, foreign)
	_, denied = sqliteMCPCall(t, outsider, "execute_sql_query", map[string]any{
		"datasource_id": sourceID, "sql": "SELECT id FROM public.df_runtime_orders", "execution_mode": "pagination",
	})
	outsider.Close()
	if !denied {
		t.Fatal("foreign tenant MCP query was accepted")
	}
}

// Run the candidate against a read-only copy, require a real nonzero failure
// specifically indicating read-only storage, and never print captured logs.
func sqliteUpgradeExpectReadOnlyFailure(t *testing.T, image, dbPath, configDir, jwtSecret, keyJSON string) {
	t.Helper()
	_, port, err := net.SplitHostPort(freeSQLiteRuntimeAddress(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	args := []string{"run", "--rm", "--network", "host", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--mount", "type=bind,source=" + filepath.Dir(dbPath) + ",target=" + filepath.Dir(dbPath) + ",readonly",
		"--mount", "type=bind,source=" + configDir + ",target=/app/configs,readonly",
		"-e", "DATABASE_DRIVER=sqlite", "-e", "DATABASE_SQLITE_PATH=" + dbPath,
		"-e", "SERVER_MODE=debug", "-e", "SERVER_HOST=127.0.0.1", "-e", "SERVER_PORT=" + port,
		"-e", "SECURITY_ENABLE_AUTH=true", "-e", "SECURITY_ENFORCE_READ_ONLY=true", "-e", "SECURITY_JWT_SECRET=" + jwtSecret,
		"-e", "DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID=fixture", "-e", "DATA_FABRIC_CREDENTIAL_KEYS=" + keyJSON,
		image}
	output, runErr := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if ctx.Err() != nil {
		t.Fatal("read-only upgrade failure injection timed out")
	}
	if runErr == nil {
		t.Fatal("candidate unexpectedly started against read-only metadata")
	}
	lower := strings.ToLower(string(output))
	if !strings.Contains(lower, "readonly") && !strings.Contains(lower, "read-only") {
		t.Fatal("upgrade failed for a reason other than the injected read-only metadata")
	}
	if bytes.Contains(output, []byte(sqliteRuntimePassword)) || bytes.Contains(output, []byte(jwtSecret)) || bytes.Contains(output, []byte(keyJSON)) {
		t.Fatal("upgrade failure logs exposed fixture credentials")
	}
}

func TestSQLiteVersionedUpgradeAndIsolatedRollback(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("DF_SQLITE_UPGRADE_ACCEPTANCE") != "github-ci" {
		t.Skip("isolated GitHub upgrade fixture required")
	}
	oldImage, candidateImage := os.Getenv("DF_SQLITE_UPGRADE_OLD_IMAGE"), os.Getenv("DF_SQLITE_UPGRADE_NEW_IMAGE")
	sqliteUpgradeImageRevision(t, oldImage, sqliteUpgradeOldRevision)
	sqliteUpgradeImageRevision(t, candidateImage, os.Getenv("GITHUB_SHA"))
	port := setupSQLiteRuntimeSource(t)
	parserPath := os.Getenv("DF_SQLITE_RUNTIME_SQLGLOT")
	if parserPath == "" {
		t.Fatal("isolated SQL parser path required")
	}

	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("table_authorization:\n  enabled: true\n  data_sources: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DF_SQLITE_UPGRADE_CONFIG_DIR", configDir)
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	keyJSON, err := json.Marshal(map[string]string{"fixture": base64.StdEncoding.EncodeToString(key)})
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "original-keyring.json")
	if err = os.WriteFile(keyPath, keyJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	savedKeys, err := os.ReadFile(keyPath)
	if err != nil || !bytes.Equal(savedKeys, keyJSON) {
		t.Fatal("separate synthetic keyring backup unavailable")
	}
	jwtSecret := "sqlite-upgrade-synthetic-secret-0123456789abcdef"
	tokens := security.NewJWTManager(jwtSecret, time.Hour)
	alice, err := tokens.GenerateToken("alice", "team-a", "alice", []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := tokens.GenerateToken("bob", "team-b", "bob", []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	admin, err := tokens.GenerateToken("operator", "team-a", "operator", []string{"admin"})
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	original := filepath.Join(dir, "original.sqlite")
	snapshot := filepath.Join(dir, "pre-upgrade.sqlite")
	upgraded := filepath.Join(dir, "upgraded.sqlite")
	failedAttempt := filepath.Join(dir, "read-only-attempt.sqlite")
	rolledBack := filepath.Join(dir, "rolled-back.sqlite")
	restAddress, mcpAddress := freeSQLiteRuntimeAddress(t), freeSQLiteRuntimeAddress(t)
	t.Setenv("DF_SQLITE_RUNTIME_IMAGE", oldImage)
	rest := startSQLiteRuntime(t, original, restAddress, jwtSecret, string(savedKeys), parserPath, false)
	code, created := sqliteREST(t, http.MethodPost, "http://"+restAddress+"/api/v1/datasources", alice, map[string]any{
		"name": "upgrade-orders", "type": "postgresql", "config": map[string]any{
			"host": "127.0.0.1", "port": port, "database": "df_fixture", "username": "df_runtime_reader", "password": sqliteRuntimePassword, "ssl": false,
		},
	})
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("old-version source creation returned %d", code)
	}
	data, ok := created["data"].(map[string]any)
	if !ok {
		t.Fatal("old-version source response missing")
	}
	sourceID, ok := data["id"].(string)
	if !ok || sourceID == "" {
		t.Fatal("old-version source ID missing")
	}
	policy := security.TableAuthorizationConfig{Enabled: true, DataSources: map[string]security.DataSourceTablePolicy{
		sourceID: {Rules: []security.TableAccessRule{{UserID: "alice", TenantID: "team-a", Read: []security.TableScope{
			{Schema: "public", Table: "df_runtime_orders", Columns: []string{"id"}},
		}}}},
	}}
	code, publication := sqliteREST(t, http.MethodPost, "http://"+restAddress+"/internal/table-policy/publish", admin,
		map[string]any{"expectedRevision": 1, "policy": policy})
	if code != http.StatusOK || publication["revision"] != "2" {
		t.Fatalf("old-version policy publication returned %d", code)
	}
	mcp := startSQLiteRuntime(t, original, mcpAddress, jwtSecret, string(savedKeys), parserPath, true)
	sqliteUpgradeCheckAccess(t, restAddress, mcpAddress, sourceID, alice, foreign)
	mcp.stop()
	rest.stop()
	beforeEvents := sqliteUpgradeInspect(t, original, sourceID, false, 1)
	sqliteRuntimeSnapshot(t, original, snapshot, false)
	originalDigest := sqliteUpgradeDigest(t, original)
	t.Log("Old-version synthetic source, policy revision, audit and authorization verified; snapshot and separate keyring preserved")

	t.Setenv("DF_SQLITE_RUNTIME_IMAGE", candidateImage)
	sqliteRuntimeSnapshot(t, snapshot, upgraded, true)
	rest = startSQLiteRuntime(t, upgraded, restAddress, jwtSecret, string(savedKeys), parserPath, false)
	mcp = startSQLiteRuntime(t, upgraded, mcpAddress, jwtSecret, string(savedKeys), parserPath, true)
	sqliteUpgradeCheckAccess(t, restAddress, mcpAddress, sourceID, alice, foreign)
	mcp.stop()
	rest.stop()
	sqliteUpgradeInspect(t, upgraded, sourceID, true, beforeEvents)
	rest = startSQLiteRuntime(t, upgraded, restAddress, jwtSecret, string(savedKeys), parserPath, false)
	mcp = startSQLiteRuntime(t, upgraded, mcpAddress, jwtSecret, string(savedKeys), parserPath, true)
	sqliteUpgradeCheckAccess(t, restAddress, mcpAddress, sourceID, alice, foreign)
	mcp.stop()
	rest.stop()
	sqliteUpgradeInspect(t, upgraded, sourceID, true, beforeEvents)
	t.Log("Candidate upgraded and restarted a separate copy; new schema default, preserved policy/audit and access denials verified")

	sqliteRuntimeSnapshot(t, snapshot, failedAttempt, true)
	sqliteUpgradeExpectReadOnlyFailure(t, candidateImage, failedAttempt, configDir, jwtSecret, string(savedKeys))
	sqliteRuntimeSnapshot(t, snapshot, rolledBack, true)
	t.Setenv("DF_SQLITE_RUNTIME_IMAGE", oldImage)
	rest = startSQLiteRuntime(t, rolledBack, restAddress, jwtSecret, string(savedKeys), parserPath, false)
	mcp = startSQLiteRuntime(t, rolledBack, mcpAddress, jwtSecret, string(savedKeys), parserPath, true)
	sqliteUpgradeCheckAccess(t, restAddress, mcpAddress, sourceID, alice, foreign)
	mcp.stop()
	rest.stop()
	sqliteUpgradeInspect(t, rolledBack, sourceID, false, beforeEvents)
	if sqliteUpgradeDigest(t, original) != originalDigest {
		t.Fatal("original metadata changed during isolated upgrade or rollback")
	}
	afterKeys, err := os.ReadFile(keyPath)
	if err != nil || !bytes.Equal(afterKeys, savedKeys) {
		t.Fatal("original synthetic keyring backup changed")
	}
	t.Log("Read-only upgrade failure and restore to a separate old-version target verified; original metadata and keyring unchanged")
}

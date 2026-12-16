package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

func configureCatalogPreflightTest(t *testing.T) *config.Config {
	t.Helper()
	for key, value := range map[string]string{
		"DATA_FABRIC_WORKBUDDY_ONBOARDING":          "true",
		"DATA_FABRIC_WORKBUDDY_SELF_SERVICE":        "true",
		"DATA_FABRIC_WORKBUDDY_HOSTED_SOURCE_TYPES": "true",
		"DATA_FABRIC_WORKBUDDY_ALLOWED_CIDRS":       "10.83.0.0/16",
		"DATA_FABRIC_WORKBUDDY_ALLOWED_PORTS":       "3306,4000,9440",
		"DATA_FABRIC_WORKBUDDY_ORIGIN":              "https://fabric.example.invalid",
		"DATA_FABRIC_WORKBUDDY_OIDC_CLIENT_ID":      "synthetic-client",
		"DATA_FABRIC_WORKBUDDY_OIDC_AUTH_URL":       "https://issuer.example.invalid/auth",
		"DATA_FABRIC_WORKBUDDY_OIDC_TOKEN_URL":      "https://issuer.example.invalid/token",
		"DATA_FABRIC_WORKBUDDY_CA_FILE":             "",
		"DATA_FABRIC_WORKBUDDY_SYNTHETIC_TRINO_IP":  "",
		"DATA_FABRIC_WORKBUDDY_PUBLIC_DATABASES":    "false",
		"DATA_FABRIC_WORKBUDDY_MARIADB":             "false",
		"DATA_FABRIC_WORKBUDDY_OPENGAUSS":           "false",
		"DATA_FABRIC_WORKBUDDY_TIDB":                "false",
		"DATA_FABRIC_WORKBUDDY_CLICKHOUSE":          "false",
		"DATA_FABRIC_WORKBUDDY_SOURCE_UPDATES":      "false",
		"DATA_FABRIC_WORKBUDDY_BRIDGE":              "false",
	} {
		t.Setenv(key, value)
	}
	cfg := &config.Config{}
	cfg.MCP.Enabled = true
	cfg.MCP.Transport = config.MCPTransportStreamableHTTP
	cfg.MCP.AuthMode = config.MCPAuthModeOIDC
	cfg.MCP.OIDCIssuer = "https://issuer.example.invalid"
	cfg.MCP.Address = "127.0.0.1:8081"
	cfg.Audit.Enabled = true
	return cfg
}

func writePreflightCatalog(t *testing.T, entries []sharedTestEntry) string {
	t.Helper()
	content, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATA_FABRIC_WORKBUDDY_SHARED_TEST_CATALOG", path)
	return path
}

func syntheticPreflightEntry(kind model.DatabaseType, tls bool) sharedTestEntry {
	port := 4000
	if kind == model.DatabaseTypeClickHouse {
		port = 9440
	}
	entry := sharedTestEntry{Key: string(kind), Name: string(kind), Type: kind, ReadOnly: true,
		Config: model.DataSourceConfig{Host: "10.83.1.2", Port: port, Database: "fixture",
			Username: "reader", Password: "synthetic-secret", SSL: tls}}
	if tls {
		entry.Config.TLSServerName = "fixture.example.invalid"
	}
	return entry
}

func TestWorkbuddyCatalogPreflightUsesStartupPolicy(t *testing.T) {
	cfg := configureCatalogPreflightTest(t)
	entries := []sharedTestEntry{
		syntheticPreflightEntry(model.DatabaseTypeTiDB, true),
		syntheticPreflightEntry(model.DatabaseTypeClickHouse, true),
	}
	path := writePreflightCatalog(t, entries)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := checkWorkbuddySharedCatalog(cfg); err != nil || count != 2 {
		t.Fatalf("valid TLS catalog: count=%d err=%v", count, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("preflight changed the catalog")
	}
	for _, kind := range []model.DatabaseType{model.DatabaseTypeTiDB, model.DatabaseTypeClickHouse} {
		writePreflightCatalog(t, []sharedTestEntry{syntheticPreflightEntry(kind, false)})
		_, err := checkWorkbuddySharedCatalog(cfg)
		if err == nil || !strings.Contains(err.Error(), "entry 1 ("+string(kind)+") is outside egress policy") {
			t.Fatalf("plaintext %s accepted: %v", kind, err)
		}
		if strings.Contains(err.Error(), "synthetic-secret") || strings.Contains(err.Error(), "10.83.1.2") {
			t.Fatal("error disclosed catalog credentials or address")
		}
	}
	writePreflightCatalog(t, entries)
	t.Setenv("DATA_FABRIC_WORKBUDDY_HOSTED_SOURCE_TYPES", "false")
	if _, err := checkWorkbuddySharedCatalog(cfg); err == nil {
		t.Fatal("disabled hosted source types accepted")
	}
}

func TestWorkbuddyCatalogPreflightRequiresEnabledSelfServiceAndPrivateFile(t *testing.T) {
	cfg := configureCatalogPreflightTest(t)
	path := writePreflightCatalog(t, []sharedTestEntry{syntheticPreflightEntry(model.DatabaseTypeTiDB, true)})
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := checkWorkbuddySharedCatalog(cfg); err == nil {
		t.Fatal("world-readable catalog accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	writePreflightCatalog(t, []sharedTestEntry{})
	if _, err := checkWorkbuddySharedCatalog(cfg); err == nil || !strings.Contains(err.Error(), "catalog is empty") {
		t.Fatal("empty catalog accepted without a separate removal review")
	}
	t.Setenv("DATA_FABRIC_WORKBUDDY_SHARED_TEST_CATALOG", path)
	t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", "false")
	if _, err := checkWorkbuddySharedCatalog(cfg); err == nil {
		t.Fatal("disabled self-service accepted")
	}
	t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", "true")
	t.Setenv("DATA_FABRIC_WORKBUDDY_SHARED_TEST_CATALOG", "")
	if _, err := checkWorkbuddySharedCatalog(cfg); err == nil {
		t.Fatal("missing catalog accepted")
	}
	if _, err := checkWorkbuddySharedCatalog(nil); err == nil {
		t.Fatal("missing config accepted")
	}
}

func TestWorkbuddyCatalogPreflightProcess(t *testing.T) {
	if os.Getenv("DF_TEST_PREFLIGHT_CHILD") == "1" {
		os.Args = []string{"data-fabric", "workbuddy-check-shared-catalog"}
		main()
		return
	}
	configureCatalogPreflightTest(t)
	for key, value := range map[string]string{
		"DF_TEST_PREFLIGHT_CHILD": "1",
		"MCP_ENABLED":             "true", "MCP_TRANSPORT": config.MCPTransportStreamableHTTP,
		"MCP_AUTH_MODE": config.MCPAuthModeOIDC, "MCP_ADDRESS": "127.0.0.1:8081",
		"MCP_OIDC_ISSUER": "https://issuer.example.invalid", "MCP_OIDC_AUDIENCE": "synthetic-audience",
		"SERVER_MODE": "release", "DATABASE_HOST": "127.0.0.1", "DATABASE_PORT": "1",
	} {
		t.Setenv(key, value)
	}
	for _, tls := range []bool{false, true} {
		path := writePreflightCatalog(t, []sharedTestEntry{syntheticPreflightEntry(model.DatabaseTypeTiDB, tls)})
		cmd := exec.Command(os.Args[0], "-test.run=^TestWorkbuddyCatalogPreflightProcess$")
		cmd.Env = os.Environ()
		output, err := cmd.CombinedOutput()
		if tls && (err != nil || !strings.Contains(string(output), "passed policy validation")) {
			t.Fatalf("TLS process preflight failed: %v: %s", err, output)
		}
		if !tls && (err == nil || !strings.Contains(string(output), "outside egress policy")) {
			t.Fatalf("plaintext process preflight unexpectedly passed: %v: %s", err, output)
		}
		for _, secret := range []string{"synthetic-secret", "10.83.1.2", path} {
			if strings.Contains(string(output), secret) {
				t.Fatalf("process output disclosed a sensitive catalog value")
			}
		}
	}
}

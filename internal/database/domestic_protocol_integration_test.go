package database

import (
	"context"
	"encoding/json"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"os"
	"testing"
)

// These compatibility tests intentionally use MySQL and PostgreSQL fixtures.
// They validate the restricted connector paths, not vendor-specific servers.
func TestDomesticRestrictedProtocolIntegration(t *testing.T) {
	fixtures := map[string]model.DataSourceConfig{}
	for protocol, env := range map[string]string{"mysql": "DF_PROTOCOL_TEST_MYSQL", "postgresql": "DF_PROTOCOL_TEST_POSTGRES"} {
		value := os.Getenv(env)
		if value == "" {
			t.Skip("isolated protocol fixtures are not configured")
		}
		var config model.DataSourceConfig
		if err := json.Unmarshal([]byte(value), &config); err != nil {
			t.Fatal(err)
		}
		fixtures[protocol] = config
	}
	policy, err := NewFixedIPEgressPolicy([]string{"10.254.81.10/32", "10.254.81.13/32"}, []int{3306, 5432})
	if err != nil {
		t.Fatal(err)
	}
	policy.EnableHostedSourceTypes()
	pool, err := NewRestrictedConnectionPool(nil, nil, nil, true, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseAll()
	types := []model.DatabaseType{model.DatabaseTypeOpenGauss, model.DatabaseTypeGaussDBPostgres, model.DatabaseTypeKingbaseES, model.DatabaseTypeOscar, model.DatabaseTypeOceanBaseMySQL, model.DatabaseTypeTDSQL}
	for _, typ := range types {
		t.Run(string(typ), func(t *testing.T) {
			config := fixtures[RestrictedOnboardingProtocol(typ)]
			hc := NewHealthChecker(pool)
			if err := hc.ValidateDataSourceConfiguration(&config, typ); err != nil {
				t.Fatalf("configuration validation: %v", err)
			}
			s := model.DataSource{ID: string(typ), Type: typ, Config: config}
			db, err := pool.GetConnection(context.Background(), &s)
			if err != nil {
				t.Fatal(err)
			}
			var one int
			if err = db.QueryRowContext(context.Background(), "SELECT 1").Scan(&one); err != nil || one != 1 {
				t.Fatalf("query failed: %v", err)
			}
			var readOnly string
			query := "SHOW transaction_read_only"
			if RestrictedOnboardingProtocol(typ) == "mysql" {
				query = "SELECT @@transaction_read_only"
			}
			if err = db.QueryRowContext(context.Background(), query).Scan(&readOnly); err != nil || (readOnly != "on" && readOnly != "1") {
				t.Fatalf("read-only session not enforced: %q %v", readOnly, err)
			}
		})
	}
}

func TestOceanBaseUsernameAllowedInRestrictedPolicy(t *testing.T) {
	p, err := NewFixedIPEgressPolicy([]string{"10.254.81.10/32"}, []int{3306})
	if err != nil {
		t.Fatal(err)
	}
	p.EnableHostedSourceTypes()
	s := model.DataSource{Type: model.DatabaseTypeOceanBaseMySQL, Config: model.DataSourceConfig{Host: "10.254.81.10", Port: 3306, Database: "orders", Username: "reader@tenant#cluster", Password: "example"}}
	if err := p.Check(&s); err != nil {
		t.Fatal(err)
	}
	s.Config.Username = "reader:secret"
	if p.Check(&s) == nil {
		t.Fatal("invalid username accepted")
	}
}

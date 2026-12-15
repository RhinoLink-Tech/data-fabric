package database

import (
	"context"
	"errors"
	"fmt"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"net"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestFixedIPEgressPolicyDeniesBypass(t *testing.T) {
	p, err := NewFixedIPEgressPolicy([]string{"127.0.0.0/8"}, []int{5432, 3306})
	if err != nil {
		t.Fatal(err)
	}
	source := model.DataSource{ID: "test", Type: model.DatabaseTypePostgreSQL, Config: model.DataSourceConfig{Host: "127.0.0.1", Port: 5432, Username: "synthetic", Password: "synthetic", Database: "demo"}}
	if err := p.Check(&source); err != nil {
		t.Fatal(err)
	}
	source.Config.Password = "p@ss:/?&=中文"
	if err := p.Check(&source); err != nil {
		t.Fatal("special password rejected")
	}
	tests := []struct {
		name   string
		mutate func(*model.DataSource)
	}{
		{"dns name", func(d *model.DataSource) { d.Config.Host = "localhost" }},
		{"ipv6", func(d *model.DataSource) { d.Config.Host = "::1" }},
		{"outside prefix", func(d *model.DataSource) { d.Config.Host = "169.254.169.254" }},
		{"outside port", func(d *model.DataSource) { d.Config.Port = 22 }},
		{"unsupported driver", func(d *model.DataSource) { d.Type = model.DatabaseTypeS3CSV }},
		{"password control", func(d *model.DataSource) { d.Config.Password = "safe\x00password" }},
		{"empty username", func(d *model.DataSource) { d.Config.Username = "" }},
		{"empty database", func(d *model.DataSource) { d.Config.Database = "" }},
		{"database injection", func(d *model.DataSource) { d.Config.Database = "demo?host=169.254.169.254" }},
		{"username injection", func(d *model.DataSource) { d.Config.Username = "user:secret" }},
		{"timezone injection", func(d *model.DataSource) { d.Config.Timezone = "UTC&host=169.254.169.254" }},
		{"tls file", func(d *model.DataSource) { d.Config.SSLRootCert = "/dev/zero" }},
		{"extra driver params", func(d *model.DataSource) {
			d.Config.AdditionalProps = map[string]interface{}{"host": "169.254.169.254"}
		}},
	}
	pool, err := NewRestrictedConnectionPool(nil, nil, nil, true, p)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseAll()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := source
			tt.mutate(&d)
			if !errors.Is(p.Check(&d), ErrEgressDenied) {
				t.Fatal("allowed")
			}
			if _, e := pool.GetConnection(context.Background(), &d); !errors.Is(e, ErrEgressDenied) {
				t.Fatalf("pool: %v", e)
			}
			if _, _, e := pool.GetNativeAPIExecutor(context.Background(), &d); !errors.Is(e, ErrEgressDenied) {
				t.Fatalf("native: %v", e)
			}
			if e := NewHealthChecker(pool).CheckStoredSourceConnectivity(context.Background(), &d); !errors.Is(e, ErrEgressDenied) {
				t.Fatalf("stored probe: %v", e)
			}
			if _, e := NewHealthChecker(pool).CheckDataSourceConnectivity(context.Background(), &d.Config, d.Type); !errors.Is(e, ErrEgressDenied) {
				t.Fatalf("direct probe: %v", e)
			}
		})
	}
	if _, e := NewFixedIPEgressPolicy(nil, []int{5432}); !errors.Is(e, ErrEgressDenied) {
		t.Fatal("empty network accepted")
	}
	if _, e := NewRestrictedConnectionPool(nil, nil, nil, false, nil); !errors.Is(e, ErrEgressDenied) {
		t.Fatal("nil accepted")
	}
}

func TestMariaDBRestrictedPolicy(t *testing.T) {
	p, err := NewFixedIPEgressPolicyWithCAAndMariaDB([]string{"127.0.0.1/32"}, []int{3306}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	s := model.DataSource{Type: model.DatabaseTypeMariaDB, Config: model.DataSourceConfig{Host: "127.0.0.1", Port: 3306, Database: "orders", Username: "reader", Password: "example"}}
	if !p.AllowsSourceType(s.Type) || p.Check(&s) != nil {
		t.Fatal("MariaDB should be allowed within the approved network")
	}
	s.Config.Host = "127.0.0.2"
	if !errors.Is(p.Check(&s), ErrEgressDenied) {
		t.Fatal("MariaDB escaped the approved network")
	}
}

func TestPublicDatabasePolicyRequiresTLSAndRejectsInternalAddresses(t *testing.T) {
	p, err := NewFixedIPEgressPolicy([]string{"10.254.81.10/32"}, []int{5432})
	if err != nil {
		t.Fatal(err)
	}
	s := model.DataSource{Type: model.DatabaseTypePostgreSQL, Config: model.DataSourceConfig{Host: "8.8.8.8", Port: 5432, Database: "orders", Username: "reader", Password: "example", SSL: true, TLSServerName: "db.example.com"}}
	if p.Check(&s) == nil {
		t.Fatal("public address was allowed before operator opt-in")
	}
	p.EnablePublicDatabaseEndpoints()
	if err := p.Check(&s); err != nil {
		t.Fatal(err)
	}
	s.Config.SSL = false
	s.Config.TLSServerName = ""
	if p.Check(&s) == nil {
		t.Fatal("unencrypted public address allowed")
	}
	s.Config.SSL = true
	s.Config.TLSServerName = "db.example.com"
	for _, host := range []string{"127.0.0.1", "10.1.2.3", "172.16.1.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "192.0.2.1", "198.18.0.1", "203.0.113.1", "224.0.0.1", "240.0.0.1"} {
		s.Config.Host = host
		if p.Check(&s) == nil {
			t.Fatalf("non-public address %s allowed", host)
		}
	}
}

func TestMariaDBRestrictedIntegration(t *testing.T) {
	host, password := os.Getenv("DF_EGRESS_TEST_MARIADB"), os.Getenv("DF_EGRESS_TEST_MARIADB_PASSWORD")
	if host == "" || password == "" {
		t.Skip("synthetic MariaDB is not configured")
	}
	p, err := NewFixedIPEgressPolicy([]string{host + "/32"}, []int{3306})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := NewRestrictedConnectionPool(nil, nil, nil, true, p)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseAll()
	s := model.DataSource{ID: "synthetic-mariadb", Type: model.DatabaseTypeMariaDB, Config: model.DataSourceConfig{Host: host, Port: 3306, Database: "wb_synthetic_mariadb", Username: "df_mariadb_reader", Password: password}}
	db, err := pool.GetConnection(context.Background(), &s)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM customer_orders").Scan(&count); err != nil || count < 1 {
		t.Fatalf("query failed or no synthetic rows: %v", err)
	}
	if _, err := db.ExecContext(context.Background(), "INSERT INTO customer_orders (id, amount) VALUES (999999, 1)"); err == nil {
		t.Fatal("read-only connection accepted a write")
	}
}

func TestClickHouseRestrictedIntegration(t *testing.T) {
	host, password := os.Getenv("DF_EGRESS_TEST_CLICKHOUSE"), os.Getenv("DF_EGRESS_TEST_CLICKHOUSE_PASSWORD")
	if host == "" || password == "" {
		t.Skip("synthetic ClickHouse is not configured")
	}
	p, err := NewFixedIPEgressPolicy([]string{host + "/32"}, []int{9000})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := NewRestrictedConnectionPool(nil, nil, nil, true, p)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseAll()
	user := os.Getenv("DF_EGRESS_TEST_CLICKHOUSE_USER")
	if user == "" {
		user = "df_synthetic"
	}
	s := model.DataSource{ID: "synthetic-clickhouse", Type: model.DatabaseTypeClickHouse, Config: model.DataSourceConfig{Host: host, Port: 9000, Database: "wb_synthetic", Username: user, Password: password}}
	db, err := pool.GetConnection(context.Background(), &s)
	if err != nil {
		t.Fatal(err)
	}
	var count uint64
	if err := db.QueryRowContext(context.Background(), "SELECT count() FROM customer_orders").Scan(&count); err != nil || count < 1 {
		t.Fatalf("query failed or no synthetic rows: %v", err)
	}
	if _, err := db.ExecContext(context.Background(), "INSERT INTO customer_orders (id, amount) VALUES (999999, 1)"); err == nil {
		t.Fatal("read-only connection accepted a write")
	}
	if _, err := db.ExecContext(context.Background(), "SET readonly = 0"); err == nil {
		t.Fatal("read-only restriction could be disabled")
	}
}

func TestTiDBRestrictedIntegration(t *testing.T) {
	host, password := os.Getenv("DF_EGRESS_TEST_TIDB"), os.Getenv("DF_EGRESS_TEST_TIDB_PASSWORD")
	if host == "" || password == "" {
		t.Skip("synthetic TiDB is not configured")
	}
	p, err := NewFixedIPEgressPolicy([]string{host + "/32"}, []int{4000})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := NewRestrictedConnectionPool(nil, nil, nil, true, p)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseAll()
	s := model.DataSource{ID: "synthetic-tidb", Type: model.DatabaseTypeTiDB, Config: model.DataSourceConfig{Host: host, Port: 4000, Database: "wb_synthetic", Username: "df_reader", Password: password}}
	db, err := pool.GetConnection(context.Background(), &s)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM customer_orders").Scan(&count); err != nil || count < 1 {
		t.Fatalf("query failed or no synthetic rows: %v", err)
	}
	if _, err := db.ExecContext(context.Background(), "INSERT INTO customer_orders (id, amount) VALUES (999999, 1)"); err == nil {
		t.Fatal("read-only account accepted a write")
	}
	s.ID, s.Config.Username, s.Config.Password = "synthetic-tidb-admin", "root", os.Getenv("DF_EGRESS_TEST_TIDB_ADMIN_PASSWORD")
	if s.Config.Password == "" {
		t.Skip("synthetic TiDB admin credential is not configured")
	}
	if _, err := pool.GetConnection(context.Background(), &s); err == nil {
		t.Fatal("privileged TiDB account accepted")
	}
}

func TestPinnedSyntheticTrinoCannotEscape(t *testing.T) {
	p, err := NewFixedIPEgressPolicy([]string{"10.254.81.10/32"}, []int{5432})
	if err != nil {
		t.Fatal(err)
	}
	d := model.DataSource{Type: model.DatabaseTypeTrino, Config: model.DataSourceConfig{Host: "10.254.81.7", Port: 8080, Database: "business_pg", Schema: "public", Username: "workbuddy_federated"}}
	if !errors.Is(p.Check(&d), ErrEgressDenied) {
		t.Fatal("unconfigured coordinator accepted")
	}
	if err := p.PinSyntheticTrino("10.254.81.7"); err != nil {
		t.Fatal(err)
	}
	if err := p.Check(&d); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*model.DataSource){
		"address":           func(s *model.DataSource) { s.Config.Host = "10.254.81.8" },
		"port":              func(s *model.DataSource) { s.Config.Port = 8081 },
		"catalog":           func(s *model.DataSource) { s.Config.Database = "system" },
		"user":              func(s *model.DataSource) { s.Config.Username = "admin" },
		"password":          func(s *model.DataSource) { s.Config.Password = "password" },
		"tls":               func(s *model.DataSource) { s.Config.SSL = true },
		"driver parameters": func(s *model.DataSource) { s.Config.AdditionalProps = map[string]interface{}{"host": "other"} },
	} {
		s := d
		mutate(&s)
		if !errors.Is(p.Check(&s), ErrEgressDenied) {
			t.Fatalf("%s was accepted", name)
		}
	}
	if p.AllowsSourceType(model.DatabaseTypeTrino) {
		t.Fatal("Trino was exposed through the self-service type policy")
	}
	pool, err := NewRestrictedConnectionPool(nil, nil, nil, true, p)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseAll()
	if err := pool.SetBoundedSourceFreshness(time.Second, func(context.Context, *model.DataSource) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, supported, err := pool.GetNativeSQLAPIExecutor(context.Background(), &d); err != nil || supported {
		t.Fatalf("pinned Trino should use database/sql: supported=%v err=%v", supported, err)
	}
	d.Config.Host = "10.254.81.8"
	if _, _, err := pool.GetNativeSQLAPIExecutor(context.Background(), &d); err == nil {
		t.Fatal("unapproved coordinator accepted in bounded mode")
	}
}

func TestPinnedSyntheticTrinoIntegration(t *testing.T) {
	host := os.Getenv("DF_PINNED_SYNTHETIC_TRINO_IP")
	if host == "" {
		t.Skip("synthetic coordinator is not configured")
	}
	p, err := NewFixedIPEgressPolicy([]string{"127.0.0.1/32"}, []int{5432})
	if err != nil {
		t.Fatal(err)
	}
	if err = p.PinSyntheticTrino(host); err != nil {
		t.Fatal(err)
	}
	pool, err := NewRestrictedConnectionPool(nil, nil, nil, true, p)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseAll()
	if err = pool.SetBoundedSourceFreshness(30*time.Second, func(context.Context, *model.DataSource) error { return nil }); err != nil {
		t.Fatal(err)
	}
	d := &model.DataSource{ID: "synthetic", Type: model.DatabaseTypeTrino, Config: model.DataSourceConfig{Host: host, Port: 8080, Database: "business_pg", Schema: "public", Username: "workbuddy_federated"}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, supported, err := pool.GetNativeSQLAPIExecutor(ctx, d); err != nil || supported {
		t.Fatalf("native mode: %v %v", supported, err)
	}
	db, err := pool.GetConnection(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	q := "SELECT COUNT(*) FROM business_pg.public.showcase_orders_20261210 o JOIN business_mysql.df_federated_synthetic.customers c ON o.customer_id=c.customer_id"
	if err = db.QueryRowContext(ctx, q).Scan(&n); err != nil || n != 1200 {
		t.Fatalf("cross-source count %d: %v", n, err)
	}
	if _, err = db.ExecContext(ctx, "DELETE FROM business_mysql.df_federated_synthetic.customers WHERE customer_id=1"); err == nil {
		t.Fatal("write unexpectedly allowed")
	}
}

// Integration test is opt-in against isolated synthetic databases only.
func TestRestrictedPoolAgainstSyntheticDatabases(t *testing.T) {
	for _, tc := range []struct {
		name, env string
		typ       model.DatabaseType
	}{{"postgres", "DF_EGRESS_TEST_POSTGRES", model.DatabaseTypePostgreSQL}, {"mysql", "DF_EGRESS_TEST_MYSQL", model.DatabaseTypeMySQL}} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := os.Getenv(tc.env)
			if endpoint == "" {
				t.Skip("isolated DB not configured")
			}
			host, portStr, err := net.SplitHostPort(endpoint)
			if err != nil {
				t.Fatal(err)
			}
			port, err := strconv.Atoi(portStr)
			if err != nil {
				t.Fatal(err)
			}
			p, err := NewFixedIPEgressPolicy([]string{"127.0.0.0/8"}, []int{port})
			if err != nil {
				t.Fatal(err)
			}
			pool, err := NewRestrictedConnectionPool(nil, nil, nil, true, p)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.CloseAll()
			d := &model.DataSource{ID: "synthetic", Type: tc.typ, Config: model.DataSourceConfig{Host: host, Port: port, Username: "synthetic", Password: "synthetic", Database: "synthetic"}}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			db, err := pool.GetConnection(ctx, d)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			if err = db.QueryRowContext(ctx, "SELECT 1").Scan(&n); err != nil || n != 1 {
				t.Fatalf("query %d %v", n, err)
			}
			// Altering a reused source to a blocked IP must never return its pool.
			d.Config.Host = "169.254.169.254"
			if _, err = pool.GetConnection(ctx, d); !errors.Is(err, ErrEgressDenied) {
				t.Fatalf("expected deny: %v", err)
			}
			if e := db.PingContext(ctx); e == nil {
				t.Fatal(fmt.Errorf("cached pool remained usable after denied lease"))
			}
		})
	}
}

func TestMariaDBRestrictedPolicyRequiresExplicitOptIn(t *testing.T) {
	disabled, err := NewFixedIPEgressPolicyWithCAAndMariaDB([]string{"192.0.2.0/24"}, []int{3306}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := NewFixedIPEgressPolicyWithCAAndMariaDB([]string{"192.0.2.0/24"}, []int{3306}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	source := &model.DataSource{Type: model.DatabaseTypeMariaDB, Config: model.DataSourceConfig{Host: "192.0.2.1", Port: 3306, Database: "orders", Username: "reader", Password: "synthetic"}}
	if err := disabled.Check(source); !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("default permitted MariaDB: %v", err)
	}
	if err := enabled.Check(source); err != nil {
		t.Fatalf("explicit policy rejected MariaDB: %v", err)
	}
	source.Config.Host = "169.254.169.254"
	if err := enabled.Check(source); !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("disallowed IP accepted: %v", err)
	}
	source.Config.Host = "192.0.2.1"
	source.Config.Port = 3307
	if err := enabled.Check(source); !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("disallowed port accepted: %v", err)
	}
	source.Type = model.DatabaseTypeTiDB
	source.Config.Port = 3306
	if err := enabled.Check(source); !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("other type accepted: %v", err)
	}
}

func TestHostedSourceTypesRequireSeparateOptIn(t *testing.T) {
	p, err := NewFixedIPEgressPolicy([]string{"10.254.81.10/32"}, []int{3306})
	if err != nil {
		t.Fatal(err)
	}
	p.EnablePublicDatabaseEndpoints()
	if p.AllowsSourceType(model.DatabaseTypeOceanBaseMySQL) {
		t.Fatal("public address opt-in unexpectedly enabled hosted source types")
	}
	p.EnableHostedSourceTypes()
	if !p.AllowsSourceType(model.DatabaseTypeOceanBaseMySQL) {
		t.Fatal("explicit hosted source opt-in was not applied")
	}
	if p.AllowsSourceType(model.DatabaseTypeTrino) {
		t.Fatal("hosted source opt-in exposed the synthetic Trino connector")
	}
}

func TestRestrictedUnverifiedMySQLReadOnlyFailsClosed(t *testing.T) {
	p, err := NewFixedIPEgressPolicy([]string{"10.254.81.10/32"}, []int{9088})
	if err != nil {
		t.Fatal(err)
	}
	p.EnableHostedSourceTypes()
	source := &model.DataSource{Type: model.DatabaseTypeGBase8t, Config: model.DataSourceConfig{
		Host: "10.254.81.10", Port: 9088, Database: "orders", Username: "reader", Password: "example",
	}}
	if err := p.Check(source); err != nil {
		t.Fatalf("fixture must pass the endpoint policy: %v", err)
	}
	if db, err := p.OpenRestrictedDatabase(source, true); !errors.Is(err, ErrEgressDenied) {
		if db != nil {
			db.Close()
		}
		t.Fatalf("unverified read-only source was accepted: %v", err)
	}
}

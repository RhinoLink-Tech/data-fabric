package metadata

import (
	"context"
	"database/sql"
	"net"
	"os"
	"testing"

	clickhouse "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/go-sql-driver/mysql"
)

func TestWorkBuddySourceMetadataIntegration(t *testing.T) {
	cases := []struct {
		name           string
		typ            model.DatabaseType
		host, password string
		open           func() *sql.DB
	}{
		{"clickhouse", model.DatabaseTypeClickHouse, os.Getenv("DF_EGRESS_TEST_CLICKHOUSE"), os.Getenv("DF_EGRESS_TEST_CLICKHOUSE_PASSWORD"), func() *sql.DB {
			return clickhouse.OpenDB(&clickhouse.Options{Addr: []string{net.JoinHostPort(os.Getenv("DF_EGRESS_TEST_CLICKHOUSE"), "9000")}, Auth: clickhouse.Auth{Database: "wb_synthetic", Username: "df_synthetic", Password: os.Getenv("DF_EGRESS_TEST_CLICKHOUSE_PASSWORD")}, Settings: clickhouse.Settings{"readonly": 1}})
		}},
		{"tidb", model.DatabaseTypeTiDB, os.Getenv("DF_EGRESS_TEST_TIDB"), os.Getenv("DF_EGRESS_TEST_TIDB_PASSWORD"), func() *sql.DB {
			c := mysql.NewConfig()
			c.Net = "tcp"
			c.Addr = net.JoinHostPort(os.Getenv("DF_EGRESS_TEST_TIDB"), "4000")
			c.User = "df_reader"
			c.Passwd = os.Getenv("DF_EGRESS_TEST_TIDB_PASSWORD")
			c.DBName = "wb_synthetic"
			connector, err := mysql.NewConnector(c)
			if err != nil {
				t.Fatal(err)
			}
			return sql.OpenDB(connector)
		}},
	}
	e := &MetadataExtractor{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.host == "" || tc.password == "" {
				t.Skip("synthetic database is not configured")
			}
			db := tc.open()
			defer db.Close()
			rows, err := db.QueryContext(context.Background(), e.getTableQuery(tc.typ))
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for rows.Next() {
				var name, kind string
				var schema sql.NullString
				if err := e.scanTableRow(rows, &name, &kind, &schema); err != nil {
					t.Fatal(err)
				}
				if name == "customer_orders" && schema.String == "wb_synthetic" {
					found = true
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			if !found {
				t.Fatal("synthetic table was not listed")
			}
			rows, err = db.QueryContext(context.Background(), e.getColumnQuery(tc.typ, "customer_orders", "wb_synthetic"))
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			count := 0
			for rows.Next() {
				var n, typ string
				var nullable bool
				var def, comment sql.NullString
				if err := e.scanColumnRow(rows, tc.typ, &n, &typ, &nullable, &def, &comment); err != nil {
					t.Fatal(err)
				}
				count++
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if count != 2 {
				t.Fatalf("got %d columns", count)
			}
		})
	}
}

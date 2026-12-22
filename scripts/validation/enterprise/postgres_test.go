package enterprise

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

// TestPostgresReference computes expected sets inside the disposable container.
// Selection predicates are controlled by the test, never sent to a gateway.
func TestPostgresReference(t *testing.T) {
	if os.Getenv("DF_E01_DISPOSABLE") != "1" {
		t.Skip("use run-postgres.sh for the isolated PostgreSQL fixture")
	}
	m := load(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db, err := sql.Open("postgres", "host=/var/run/postgresql dbname=df_e01 user=postgres sslmode=disable connect_timeout=5")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var version string
	if err := tx.QueryRowContext(ctx, "SHOW server_version_num").Scan(&version); err != nil || version != "170011" {
		t.Fatalf("PostgreSQL version %q: %v", version, err)
	}
	sqlBytes, err := os.ReadFile(filepath.Join(assetDir, "orders.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, string(sqlBytes)); err != nil {
		t.Fatal(err)
	}
	var all string
	if err := tx.QueryRowContext(ctx, `SELECT string_agg(concat_ws('/',tenant_id,region,order_id,status,amount), ',' ORDER BY order_id) FROM public.orders`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if all != "B/east/B01/待发货/400,A/east/E01/待发货/100,A/east/E02/已发货/200,A/south/S01/已发货/300" {
		t.Fatalf("unexpected fixture: %s", all)
	}
	for _, s := range m.Subjects {
		if len(s.Read) == 0 {
			continue
		} // denial is not a successful zero-row query
		var keys string
		var n, amount int
		err := tx.QueryRowContext(ctx, `SELECT string_agg(order_id, ',' ORDER BY order_id), count(order_id), sum(amount)
             FROM public.orders WHERE tenant_id=$1 AND ($2='all' OR region=$2)`, s.Tenant, s.Region).Scan(&keys, &n, &amount)
		if err != nil {
			t.Fatal(err)
		}
		ids := strings.Split(keys, ",")
		if n != len(s.IDs) || !slices.Equal(ids, s.IDs) {
			t.Errorf("%s: %v, want %v", s.ID, ids, s.IDs)
		}
		if s.ID == "a-review" && amount != 600 {
			t.Errorf("review amount=%d", amount)
		}
		t.Logf("oracle %s: %s", s.ID, keys)
	}
	var foreign int
	if err := tx.QueryRowContext(ctx, "SELECT count(order_id) FROM public.orders WHERE tenant_id='A' AND region='east' AND order_id='B01'").Scan(&foreign); err != nil || foreign != 0 {
		t.Fatalf("foreign match count %d: %v", foreign, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var clean bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('public.orders') IS NULL").Scan(&clean); err != nil || !clean {
		t.Fatalf("fixture cleanup=%t: %v", clean, err)
	}
}

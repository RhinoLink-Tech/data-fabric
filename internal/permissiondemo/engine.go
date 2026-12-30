package permissiondemo

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/lib/pq"
)

type Engine struct{ db *sql.DB }

var unavailable = errors.New("permission demo database is unavailable or does not match the fixture")

func connectionConfig(ctx context.Context, dsn string) (pq.Config, error) {
	cfg, err := pq.NewConfig(dsn)
	if err != nil || strings.TrimSpace(dsn) == "" || cfg.Database != database || cfg.User != reader ||
		cfg.Options != "" || len(cfg.Multi) != 0 || cfg.Service != "" || cfg.Hostaddr.IsValid() || cfg.Host == "" || cfg.Port == 0 {
		return pq.Config{}, unavailable
	}
	// Pin one private or loopback IP. Unix sockets are local to the demo.
	if !strings.HasPrefix(cfg.Host, "/") {
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", cfg.Host)
		if err != nil || len(ips) == 0 {
			return pq.Config{}, unavailable
		}
		for _, addr := range ips {
			ip := addr.Unmap()
			if !ip.IsPrivate() && !ip.IsLoopback() {
				return pq.Config{}, unavailable
			}
			if !cfg.Hostaddr.IsValid() || ip.Is4() {
				cfg.Hostaddr = ip
			}
		}
	}
	cfg.Runtime = map[string]string{"default_transaction_read_only": "on", "search_path": "pg_catalog", "statement_timeout": "5000"}
	cfg.ConnectTimeout = 5 * time.Second
	return cfg, nil
}

// Open takes deployment configuration only. A query cannot choose a source,
// credentials, table, SQL expression or predicate.
func Open(ctx context.Context, dsn string) (*Engine, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg, err := connectionConfig(ctx, dsn)
	if err != nil {
		return nil, err
	}
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		return nil, unavailable
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(4)
	engine := &Engine{db: db}
	all := []string{"id", "region", "customer", "amount"}
	if _, err = engine.Read(ctx, "fixture-check", "fixture-check", Policy{Columns: all}, all); err != nil {
		engine.Close()
		return nil, err
	}
	return engine, nil
}

func (e *Engine) Close() {
	if e != nil && e.db != nil {
		_ = e.db.Close()
	}
}

// The catalog checks run in the same read-only snapshot as the final SELECT.
// A view, inherited table, writable login or role change is never accepted.
const checkRole = `
SELECT current_database()='df_permission_demo'
   AND current_user='df_demo_reader' AND session_user='df_demo_reader'
   AND current_setting('transaction_read_only')='on'
   AND r.rolcanlogin AND NOT (r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls)
   AND t.relkind='r' AND NOT (t.relrowsecurity OR t.relhassubclass OR t.relhasrules)
   AND NOT has_schema_privilege('permission_demo','CREATE')
   AND has_table_privilege(t.oid,'SELECT')
   AND NOT has_table_privilege(t.oid,'INSERT,UPDATE,DELETE,TRUNCATE,TRIGGER,REFERENCES')
   AND NOT has_any_column_privilege(t.oid,'INSERT,UPDATE,REFERENCES')
   AND 4=(SELECT count(*) FROM pg_catalog.pg_attribute a
           WHERE a.attrelid=t.oid AND a.attnum>0 AND NOT a.attisdropped)
FROM pg_catalog.pg_roles r, pg_catalog.pg_class t
WHERE r.rolname=current_user AND t.oid='permission_demo.orders'::regclass`

// This invariant returns only one boolean, never an unrestricted data page.
const checkFixture = `
SELECT count(*)=3
   AND count(*) FILTER (WHERE id=1001 AND region='华东' AND customer='张三' AND amount=8000)=1
   AND count(*) FILTER (WHERE id=1002 AND region='华南' AND customer='李四' AND amount=6000)=1
   AND count(*) FILTER (WHERE id=1003 AND region='华东' AND customer='王五' AND amount=3000)=1
FROM permission_demo.orders`

func (e *Engine) Read(ctx context.Context, tenant, actor string, policy Policy, columns []string) ([]map[string]any, error) {
	columns = slices.Clone(columns)
	if policy.Dataset != nil {
		ds := *policy.Dataset
		ds.Fields = slices.Clone(ds.Fields)
		policy.Dataset = &ds
	}
	stmt, args, err := plan(ctx, tenant, actor, policy, columns)
	if err != nil {
		return nil, security.ErrTableAccessDenied
	}
	if e == nil || e.db == nil {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	tx, err := e.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, dbError(ctx)
	}
	defer tx.Rollback()
	for _, check := range []string{checkRole, checkFixture} {
		var ok bool
		if tx.QueryRowContext(ctx, check).Scan(&ok) != nil || !ok {
			return nil, dbError(ctx)
		}
	}
	rows, err := tx.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, dbError(ctx)
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != len(columns) {
		return nil, unavailable
	}
	dest := make([]any, len(columns))
	for i, col := range columns {
		expected := "TEXT"
		dest[i] = new(string)
		if policy.Dataset == nil && (col == "id" || col == "amount") {
			expected = "INT4"
			dest[i] = new(int)
		}
		name := col
		if policy.Dataset != nil {
			name = policy.Dataset.identifier(col)
		}
		if types[i].Name() != name || types[i].DatabaseTypeName() != expected {
			return nil, unavailable
		}
	}
	var out []map[string]any
	for rows.Next() {
		if len(out) >= 3 || rows.Scan(dest...) != nil {
			return nil, dbError(ctx)
		}
		record := make(map[string]any, len(columns))
		for i, name := range columns {
			switch v := dest[i].(type) {
			case *int:
				record[name] = *v
			case *string:
				record[name] = *v
			}
		}
		out = append(out, record)
	}
	if rows.Err() != nil {
		return nil, dbError(ctx)
	}
	if policy.Dataset != nil {
		if !policy.Dataset.matches(out, policy.Region, columns) {
			return nil, unavailable
		}
	} else if !matchesFixture(out, policy.Region, columns) {
		return nil, unavailable
	}
	return out, nil
}

func dbError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return unavailable
}

// Compare the actual projected rows in order. Never manufacture a result
// from the fixture or release a partial/mismatched result.
func matchesFixture(rows []map[string]any, region string, columns []string) bool {
	expected := []map[string]any{
		{"id": 1001, "region": "华东", "customer": "张三", "amount": 8000},
		{"id": 1002, "region": "华南", "customer": "李四", "amount": 6000},
		{"id": 1003, "region": "华东", "customer": "王五", "amount": 3000},
	}
	n := 0
	for _, order := range expected {
		if region != "" && order["region"] != region {
			continue
		}
		projection := make(map[string]any, len(columns))
		for _, name := range columns {
			projection[name] = order[name]
		}
		if n >= len(rows) || !maps.Equal(rows[n], projection) {
			return false
		}
		n++
	}
	return n > 0 && len(rows) == n
}

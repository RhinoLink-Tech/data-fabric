package permissiondemo

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

func TestPlanUsesIndependentPolicy(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	foreign := security.NewTableAuthorizer(security.TableAuthorizationConfig{}).PinRequest(ctx)
	columns := []string{"id", "customer"}
	for _, region := range []string{"华东", "华南"} {
		sql, args, err := plan(foreign, "tenant", "actor", Policy{Region: region, Columns: columns}, []string{"customer"})
		const want = `SELECT "customer" FROM "permission_demo"."orders" WHERE CAST("region" AS text) COLLATE "C" = $1 ORDER BY "id"`
		if err != nil || sql != want || !slices.Equal(args, []any{region}) {
			t.Fatalf("unsafe or missing row restriction: %s %v", sql, err)
		}
	}
	stmt, args, err := plan(foreign, "tenant", "actor", Policy{Region: "", Columns: columns}, []string{"id"})
	if err != nil || stmt != "SELECT id FROM permission_demo.orders ORDER BY id" || len(args) > 0 {
		t.Fatal("unexpected preview plan", err)
	}
	masked := demoContext{foreign}
	if _, ok := masked.Deadline(); !ok {
		t.Fatal("lost deadline")
	}
	cancel()
	if !errors.Is(masked.Err(), context.Canceled) {
		t.Error("lost cancellation")
	}
}

func TestDeniedBeforeAccessingDatabase(t *testing.T) {
	ctx := security.NewTableAuthorizer(security.TableAuthorizationConfig{}).PinRequest(t.Context())
	id := []string{"id"}
	allowed := Policy{Region: "华东", Columns: id}
	for _, tc := range []struct {
		tenant, user string
		p            Policy
		cols         []string
	}{
		{"", "user", allowed, id}, {"team", "", allowed, id}, {"team", security.SystemUserID, allowed, id},
		{"team", "user", Policy{Region: "华北", Columns: id}, id}, {"team", "user", Policy{Region: "华东", Columns: nil}, id},
		{"team", "user", Policy{Region: "", Columns: id}, []string{"id", "amount"}},
		{"team", "user", Policy{Region: "华东", Columns: []string{"id", "*"}}, id},
		{"team", "user", Policy{Region: "华南", Columns: []string{"customer"}}, []string{"customer"}},
		{"team", "user", allowed, []string{"region"}}, {"team", "user", allowed, []string{"id", "id"}},
		{"team", "user", allowed, []string{"id; select 1"}}, {"team", "user", allowed, nil},
	} {
		got, err := (*Engine)(nil).Read(ctx, tc.tenant, tc.user, tc.p, tc.cols)
		if got != nil || !errors.Is(err, security.ErrTableAccessDenied) {
			t.Fatalf("accepted illegal projection: %+v", tc)
		}
	}
}

func TestProjectedFixtureCheck(t *testing.T) {
	columns := []string{"id"}
	if !matchesFixture([]map[string]any{{"id": 1001}, {"id": 1003}}, "华东", columns) {
		t.Fatal("rejected fixed projection")
	}
	for _, rows := range [][]map[string]any{
		nil, {{"id": 1001}}, {{"id": 1003}, {"id": 1001}}, {{"id": 1001}, {"id": 1002}},
		{{"id": 1001, "customer": "张三"}, {"id": 1003}}, {{"id": 1001}, {"id": 1003}, {"id": 1004}},
	} {
		if matchesFixture(rows, "华东", columns) {
			t.Fatal("accepted unexpected rows")
		}
	}
}

func TestDemoConnectionConfig(t *testing.T) {
	for _, dsn := range []string{
		"postgres://df_demo_reader:synthetic@127.0.0.1/df_permission_demo?sslmode=disable",
		"host=10.0.0.2 user=df_demo_reader dbname=df_permission_demo sslmode=disable",
		"host=/var/run/postgresql user=df_demo_reader dbname=df_permission_demo",
	} {
		cfg, err := connectionConfig(t.Context(), dsn)
		if err != nil || cfg.Runtime["default_transaction_read_only"] != "on" || cfg.Runtime["search_path"] != "pg_catalog" {
			t.Fatal("invalid read-only configuration", err)
		}
	}
	for _, dsn := range []string{
		"", "postgres://admin:synthetic@127.0.0.1/df_permission_demo",
		"postgres://df_demo_reader:synthetic@127.0.0.1/other",
		"postgres://df_demo_reader:synthetic@192.0.2.1/df_permission_demo",
		"host=127.0.0.1,10.0.0.1 user=df_demo_reader dbname=df_permission_demo",
		"host=127.0.0.1 user=df_demo_reader dbname=df_permission_demo options='-c role=other'",
	} {
		_, err := connectionConfig(t.Context(), dsn)
		if err == nil || strings.Contains(err.Error(), "synthetic") {
			t.Fatal("unsafe DSN accepted or disclosed")
		}
	}
}

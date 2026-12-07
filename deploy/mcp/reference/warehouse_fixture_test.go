package reference

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

func TestTableAuthorizationPolicyHonorsExplicitSourceScopes(t *testing.T) {
	env := &Environment{Sources: map[string]Source{
		"warehouse": {ID: "warehouse-id", Schema: "public", Scopes: warehouseScopesForTest()},
	}, TenantBSources: map[string]Source{}}
	policy := env.tableAuthorizationPolicy()
	rules := policy.DataSources["warehouse-id"].Rules
	if len(rules) != 1 || len(rules[0].Read) != 2 || rules[0].Read[0].Table != "pallet_tasks" || rules[0].Read[1].Table != "tray_records" {
		t.Fatalf("explicit warehouse scopes were not preserved: %#v", rules)
	}
}

// This opt-in integration test is deliberately cache-only. CI does not set
// DATA_FABRIC_REFERENCE_IMAGE, so it never downloads an image merely to run
// this test. A maintainer can execute it with the exact candidate image.
func TestProvisionWarehouseRouteFixtureAgainstCachedReferenceImage(t *testing.T) {
	image := os.Getenv("DATA_FABRIC_REFERENCE_IMAGE")
	if image == "" {
		t.Skip("set DATA_FABRIC_REFERENCE_IMAGE to run cached reference integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	err := Run(ctx, Options{
		Image: image, NoPull: true, DirectContainerNetworking: true,
		MySQLImage: "mysql:8.4.13", PostgreSQLImage: "postgres:17-alpine",
	}, func(ctx context.Context, env *Environment) error {
		source, err := env.ProvisionWarehouseRouteFixture(ctx)
		if err != nil {
			return err
		}
		client, err := env.openMCP(ctx, "app-a")
		if err != nil {
			return err
		}
		defer client.Close()
		var query struct {
			Entries [][]json.RawMessage `json:"entries"`
		}
		if err := mcpCall(ctx, client, "execute_sql_query", map[string]any{
			"datasource_id": source.ID,
			"sql":           "SELECT batch_no, status FROM public.pallet_tasks ORDER BY batch_no LIMIT 1",
		}, false, &query); err != nil {
			return fmt.Errorf("query warehouse fixture: %w", err)
		}
		if len(query.Entries) != 1 {
			return fmt.Errorf("warehouse fixture query returned %d rows, want 1", len(query.Entries))
		}
		var tables struct {
			Entries [][]json.RawMessage `json:"entries"`
		}
		if err := mcpCall(ctx, client, "list_tables", map[string]any{"datasource_id": source.ID}, false, &tables); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, entry := range tables.Entries {
			if len(entry) != 1 {
				return fmt.Errorf("warehouse table entry has %d columns, want 1", len(entry))
			}
			var name string
			if err := json.Unmarshal(entry[0], &name); err != nil {
				return fmt.Errorf("decode warehouse table name: %w", err)
			}
			seen[name] = true
		}
		if !seen["pallet_tasks"] || !seen["tray_records"] {
			return fmt.Errorf("warehouse source tables are incomplete: %#v", tables.Entries)
		}
		var description struct {
			Table struct {
				Columns []struct {
					Name string `json:"name"`
				} `json:"columns"`
			} `json:"table"`
		}
		if err := mcpCall(ctx, client, "describe_table", map[string]any{
			"datasource_id": source.ID,
			"schema":        "public",
			"table_name":    "pallet_tasks",
		}, false, &description); err != nil {
			return err
		}
		columns := map[string]bool{}
		for _, column := range description.Table.Columns {
			columns[column.Name] = true
		}
		if !columns["batch_no"] || !columns["status"] || len(columns) != 8 {
			return fmt.Errorf("warehouse table schema is not the approved scope: %#v", columns)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTableAuthorizationPolicyKeepsDefaultOrdersScope(t *testing.T) {
	env := &Environment{Sources: map[string]Source{
		"postgresql": {ID: "postgres-id", Schema: "public"},
	}, TenantBSources: map[string]Source{}}
	policy := env.tableAuthorizationPolicy()
	rules := policy.DataSources["postgres-id"].Rules
	if len(rules) != 1 || len(rules[0].Read) != 2 || rules[0].Read[0].Table != "orders" || rules[0].Read[1].Table != "order_items" {
		t.Fatalf("default orders scope changed: %#v", rules)
	}
}

func warehouseScopesForTest() []security.TableScope {
	return []security.TableScope{{Schema: "public", Table: "pallet_tasks"}, {Schema: "public", Table: "tray_records"}}
}

package reference

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

const warehouseRouteSourceKey = "warehouse-route-v1"

// ProvisionWarehouseRouteFixture loads the versioned, synthetic warehouse
// schema into this run's disposable PostgreSQL service and registers a second
// least-privilege PostgreSQL source. It accepts no caller-provided SQL, paths,
// credentials, or table names.
func (env *Environment) ProvisionWarehouseRouteFixture(ctx context.Context) (Source, error) {
	if env == nil || env.stack == nil {
		return Source{}, fmt.Errorf("reference source fixture is unavailable")
	}
	if source, exists := env.Sources[warehouseRouteSourceKey]; exists {
		return source, nil
	}
	fixtureRoot := filepath.Join(env.stack.root, "examples", "warehouse-batch-route")
	schema, err := os.ReadFile(filepath.Join(fixtureRoot, "schema.sql"))
	if err != nil {
		return Source{}, fmt.Errorf("read warehouse schema fixture: %w", err)
	}
	seed, err := os.ReadFile(filepath.Join(fixtureRoot, "seed.sql"))
	if err != nil {
		return Source{}, fmt.Errorf("read warehouse seed fixture: %w", err)
	}
	input := append(append(bytes.Clone(schema), '\n'), seed...)
	// The source uses the fixture's least-privilege reader, never the bootstrap
	// PostgreSQL owner. These two grants are fixed with the two fixture tables.
	input = append(input, []byte("\nGRANT SELECT ON public.pallet_tasks, public.tray_records TO sample_reader;\n")...)
	if _, err := env.stack.composeWithStdin(ctx, bytes.NewReader(input), "exec", "-T", "sample-postgres",
		"psql", "-X", "-q", "-U", "postgres", "-d", "sample", "-v", "ON_ERROR_STOP=1"); err != nil {
		return Source{}, fmt.Errorf("load synthetic warehouse fixture: %w", err)
	}
	var created sourceRecord
	body := map[string]any{
		"name": "reference-warehouse-route-v1", "type": "postgresql",
		"config": map[string]any{
			"host": "sample-postgres", "port": 5432, "database": "sample", "schema": "public",
			"username": "sample_reader", "password": env.stack.env["DF_REFERENCE_POSTGRES_READER_PASSWORD"],
		},
	}
	if err := env.rest(ctx, "app-a", "POST", "/api/v1/datasources", body, 201, &created); err != nil {
		return Source{}, fmt.Errorf("register synthetic warehouse source: %w", err)
	}
	if created.ID == "" {
		return Source{}, fmt.Errorf("register synthetic warehouse source returned an empty ID")
	}
	source := Source{ID: created.ID, Type: "postgresql", Schema: "public", Scopes: []security.TableScope{
		{Schema: "public", Table: "pallet_tasks", Columns: []string{"batch_no", "start_command_id", "pallet_started_command_id", "material_finished_command_id", "empty_started_command_id", "pallet_finished_command_id", "status", "created_at"}},
		{Schema: "public", Table: "tray_records", Columns: []string{"id", "batch_no", "tray_no", "tray_type", "rack_no", "status", "started_at", "finished_at", "created_at"}},
	}}
	env.Sources[warehouseRouteSourceKey] = source
	if err := env.publishManagedPolicy(ctx); err != nil {
		delete(env.Sources, warehouseRouteSourceKey)
		return Source{}, fmt.Errorf("publish synthetic warehouse policy: %w", err)
	}
	return source, nil
}

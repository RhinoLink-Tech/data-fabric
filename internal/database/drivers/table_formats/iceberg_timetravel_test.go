package table_formats

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// GetSchemaAtSnapshot must return the schema the snapshot actually used, not
// the table's current schema. The metadata below has two schema versions: the
// current one (schema 3, "order_id") and an older one (schema 1, "old_id").
// Snapshot 90 was written with schema 1, so this must resolve to schema 1.
func TestGetSchemaAtSnapshotReturnsSnapshotsSchemaNotCurrent(t *testing.T) {
	response := map[string]any{
		"metadata-location": "s3://warehouse/sales/orders/metadata/v2.metadata.json",
		"metadata": map[string]any{
			"format-version":    2,
			"current-schema-id": 3,
			"schemas": []any{
				map[string]any{"schema-id": 1, "fields": []any{map[string]any{"id": 1, "name": "old_id", "type": "long"}}},
				map[string]any{"schema-id": 3, "fields": []any{map[string]any{"id": 2, "name": "order_id", "type": "long"}}},
			},
			"current-snapshot-id": 90,
			"snapshots": []any{map[string]any{
				"snapshot-id": 90, "schema-id": 1, "timestamp-ms": 1000,
				"manifest-list": "s3://warehouse/sales/orders/metadata/snap-90.avro",
				"summary":       map[string]string{"operation": "append"},
			}},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	driver, err := NewIcebergDriver(&IcebergConfig{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("create iceberg driver: %v", err)
	}
	tt := NewIcebergTimeTravel(driver)

	schema, err := tt.GetSchemaAtSnapshot(context.Background(), "sales", "orders", 90)
	if err != nil {
		t.Fatalf("GetSchemaAtSnapshot() error = %v", err)
	}
	if schema.SchemaID != 1 {
		t.Fatalf("GetSchemaAtSnapshot() SchemaID = %d, want 1 (the snapshot's schema, not current schema 3)", schema.SchemaID)
	}
	if len(schema.Fields) != 1 || schema.Fields[0].Name != "old_id" {
		t.Fatalf("GetSchemaAtSnapshot() returned %+v, want the schema{1:[old_id]} that snapshot 90 used", schema.Fields)
	}
}

func TestQueryForSnapshotValidatesVersion(t *testing.T) {
	driver, err := NewIcebergDriver(&IcebergConfig{BaseURL: "http://catalog.invalid"})
	if err != nil {
		t.Fatalf("create iceberg driver: %v", err)
	}
	tt := NewIcebergTimeTravel(driver)
	snapshotID := int64(90)

	for _, test := range []struct {
		name      string
		req       TimeTravelQuery
		wantQuery string
		wantErr   string
	}{
		{name: "positive version", req: TimeTravelQuery{Table: "orders", VersionAsOf: 42}, wantQuery: "SELECT * FROM orders VERSION AS OF 42"},
		{name: "negative version", req: TimeTravelQuery{Table: "orders", VersionAsOf: -1}, wantErr: "version must be a positive snapshot ID, got -1"},
		{name: "smallest version", req: TimeTravelQuery{Table: "orders", VersionAsOf: math.MinInt64}, wantErr: "version must be a positive snapshot ID, got -9223372036854775808"},
		{name: "no selector", req: TimeTravelQuery{Table: "orders"}, wantErr: "must specify either snapshot_id, timestamp, or version"},
		{name: "snapshot ID", req: TimeTravelQuery{Table: "orders", SnapshotID: &snapshotID}, wantQuery: "SELECT * FROM orders VERSION AS OF 90"},
		{name: "snapshot ID with negative version", req: TimeTravelQuery{Table: "orders", SnapshotID: &snapshotID, VersionAsOf: -1}, wantQuery: "SELECT * FROM orders VERSION AS OF 90"},
	} {
		t.Run(test.name, func(t *testing.T) {
			query, err := tt.QueryForSnapshot(context.Background(), &test.req)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("QueryForSnapshot() = %q, error %v; want error containing %q", query, err, test.wantErr)
				}
				if query != "" {
					t.Fatalf("QueryForSnapshot() returned query %q with an error", query)
				}
				return
			}
			if err != nil {
				t.Fatalf("QueryForSnapshot() error = %v", err)
			}
			if query != test.wantQuery {
				t.Fatalf("QueryForSnapshot() = %q, want %q", query, test.wantQuery)
			}
		})
	}
}

// An explicit timestamp selects the snapshot even when a version is also set.
func TestQueryForSnapshotTimestampTakesPrecedenceOverVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metadata": map[string]any{
				"format-version": 2,
				"snapshots": []any{
					map[string]any{"snapshot-id": 90, "timestamp-ms": 1000},
					map[string]any{"snapshot-id": 91, "timestamp-ms": 2000},
				},
			},
		})
	}))
	defer server.Close()

	driver, err := NewIcebergDriver(&IcebergConfig{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("create iceberg driver: %v", err)
	}
	tt := NewIcebergTimeTravel(driver)
	timestamp := time.UnixMilli(1500)

	for _, test := range []struct {
		name    string
		version int64
	}{
		{name: "timestamp only"},
		{name: "with positive version", version: 42},
		{name: "with negative version", version: -1},
	} {
		t.Run(test.name, func(t *testing.T) {
			query, err := tt.QueryForSnapshot(context.Background(), &TimeTravelQuery{
				Namespace: "sales", Table: "orders", Timestamp: &timestamp, VersionAsOf: test.version,
			})
			if err != nil {
				t.Fatalf("QueryForSnapshot() error = %v", err)
			}
			if want := "SELECT * FROM orders VERSION AS OF 90"; query != want {
				t.Fatalf("QueryForSnapshot() = %q, want %q", query, want)
			}
		})
	}
}

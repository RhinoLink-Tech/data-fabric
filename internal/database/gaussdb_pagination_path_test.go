//go:build !datafabric_core

package database

import (
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

func TestGaussDBConnectionPoolPaginationTerminatedStatement(t *testing.T) {
	pool := NewConnectionPool(nil, nil, nil, false)
	query := "SELECT id FROM orders;"
	for _, tc := range []struct {
		offset int64
		want   string
	}{
		{0, "SELECT id FROM orders LIMIT 2"},
		{2, "SELECT id FROM orders LIMIT 2 OFFSET 2"},
	} {
		got, err := pool.ApplyBatchPagination(model.DatabaseTypeGaussDBPostgres, query, 2, tc.offset)
		if err != nil {
			t.Fatalf("offset %d: %v", tc.offset, err)
		}
		if got != tc.want {
			t.Fatalf("offset %d: got %q, want %q", tc.offset, got, tc.want)
		}
	}
	if _, err := pool.ApplyBatchPagination(model.DatabaseTypeGaussDBPostgres, "SELECT 1; SELECT 2", 2, 0); err == nil {
		t.Fatal("multiple statements must be refused through the connection pool")
	}
	got, err := pool.ApplyBatchPagination(model.DatabaseTypeGaussDBPostgres, "SELECT $tag$a;b$tag$ FROM orders;", 2, 0)
	if err != nil {
		t.Fatalf("dollar-quoted statement: %v", err)
	}
	if got != "SELECT $tag$a;b$tag$ FROM orders LIMIT 2" {
		t.Fatalf("dollar-quoted statement: got %q", got)
	}
}

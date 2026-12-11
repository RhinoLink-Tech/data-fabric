//go:build !datafabric_core

package database

import (
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

func TestOracleConnectionPoolPaginationTerminatedStatement(t *testing.T) {
	pool := NewConnectionPool(nil, nil, nil, false)
	query := "SELECT q'\u00a7O'Reilly; FETCH\u00a7' AS label FROM dual -- tail\n;"
	for _, tc := range []struct {
		offset int64
		want   string
	}{
		{0, "SELECT q'\u00a7O'Reilly; FETCH\u00a7' AS label FROM dual -- tail\n FETCH FIRST 2 ROWS ONLY"},
		{2, "SELECT q'\u00a7O'Reilly; FETCH\u00a7' AS label FROM dual -- tail\n OFFSET 2 ROWS FETCH FIRST 2 ROWS ONLY"},
	} {
		got, err := pool.ApplyBatchPagination(model.DatabaseTypeOracle, query, 2, tc.offset)
		if err != nil {
			t.Fatalf("offset %d: %v", tc.offset, err)
		}
		if got != tc.want {
			t.Fatalf("offset %d: got %q, want %q", tc.offset, got, tc.want)
		}
	}
}

package domestic

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

// Historical-query helpers must refuse instead of presenting current rows as
// data from the requested point in time.
func TestDaMengHistoricalQueriesAreUnsupported(t *testing.T) {
	handler := NewDaMengFlashbackHandler(&DaMengDriver{})
	const query = "SELECT id FROM orders"

	tests := []struct {
		name string
		run  func(*sql.DB) (*DaMengQueryResult, error)
	}{
		{"QueryAtTimestamp", func(db *sql.DB) (*DaMengQueryResult, error) {
			return handler.QueryAtTimestamp(context.Background(), db, query, time.Unix(1700000000, 0))
		}},
		{"QueryAtSCN", func(db *sql.DB) (*DaMengQueryResult, error) {
			return handler.QueryAtSCN(context.Background(), db, query, 42)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var queries []string
			db := sql.OpenDB(cannedConnector{lookup: func(q string) driver.Rows {
				queries = append(queries, q)
				return &cannedRows{cols: []string{"id"}, vals: [][]driver.Value{{int64(1)}}}
			}})
			defer db.Close()

			result, err := tt.run(db)
			if len(queries) != 0 {
				t.Errorf("sent %q to the database, want no query", queries)
			}
			if result != nil {
				t.Errorf("result = %#v, want nil", result)
			}
			if !errors.Is(err, errors.ErrUnsupported) {
				t.Fatalf("err = %v, want errors.ErrUnsupported", err)
			}
			if !strings.Contains(err.Error(), tt.name) {
				t.Errorf("err = %q, want it to name %s", err, tt.name)
			}
		})
	}
}

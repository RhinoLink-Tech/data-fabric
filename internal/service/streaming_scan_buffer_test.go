package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

// Sweep E4: fetchStreamChunk allocated a fresh scan-pointer buffer per row
// (rowPointers) on top of the unavoidable per-row row destination, so a batch
// of R rows cost 2R heap allocations. The pointer buffer is transient — it
// only lives until Scan — and every element is overwritten with &row[i] before
// each Scan, so it can live in a pool and be refilled per row. The test pins
// the allocation budget: a 50x4 batch must stay at or below 110 allocations,
// measured before the fix at 138 (= 2 per row + fixed setup). After pooling
// the pointer buffer the same fetch stays near 88.

type e4Rows struct {
	cols int
	left int
}

func (r *e4Rows) Columns() []string {
	out := make([]string, r.cols)
	for i := range out {
		out[i] = "c"
	}
	return out
}
func (r *e4Rows) Close() error { return nil }
func (r *e4Rows) Next(dest []driver.Value) error {
	if r.left > 0 {
		for i := range dest {
			dest[i] = int64(i)
		}
		r.left--
		return nil
	}
	return driver.ErrSkip
}

type e4Conn struct{ rows *e4Rows }

func (c e4Conn) Prepare(string) (driver.Stmt, error) { return nil, errE4 }
func (c e4Conn) Close() error                        { return nil }
func (c e4Conn) Begin() (driver.Tx, error)           { return nil, errE4 }
func (c e4Conn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return c.rows, nil
}

type e4Connector struct{ rows *e4Rows }

func (c e4Connector) Connect(context.Context) (driver.Conn, error) { return e4Conn{c.rows}, nil }
func (c e4Connector) Driver() driver.Driver                        { return e4Driver{} }

type e4Driver struct{}

func (e4Driver) Open(string) (driver.Conn, error) { return nil, errE4 }

var errE4 = e4Err{}

type e4Err struct{}

func (e4Err) Error() string { return "e4 harness" }

// e4Stream builds a service + stream whose Rows yields rows x cols values in
// one exhausted pass (batchSize == rows).
func e4Stream(t *testing.T, rows, cols int) (*streamingService, *ActiveStream) {
	t.Helper()
	db := sql.OpenDB(e4Connector{&e4Rows{cols: cols, left: rows}})
	t.Cleanup(func() { _ = db.Close() })
	sqlRows, err := db.Query("SELECT 1")
	if err != nil {
		t.Fatalf("Query() error = %v", err)
	}
	t.Cleanup(func() { _ = sqlRows.Close() })
	columns := make([]model.ColumnInfo, cols)
	for i := range columns {
		columns[i] = model.ColumnInfo{Name: "c"}
	}
	stream := &ActiveStream{
		ID:             "e4",
		Rows:           sqlRows,
		Columns:        columns,
		LastActivityAt: time.Now(),
	}
	return &streamingService{activeStreams: map[string]*ActiveStream{stream.ID: stream}}, stream
}

func TestFetchStreamChunkReusesScanPointerBuffer(t *testing.T) {
	allocs := testing.AllocsPerRun(200, func() {
		svc, _ := e4Stream(t, 50, 4)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if _, err := svc.fetchStreamChunk(ctx, "e4", 50, false); err != nil {
			t.Fatalf("fetchStreamChunk() error = %v", err)
		}
	})
	const budget = 110 // between the pre-fix 138 (2/row) and the pooled ~88 (1/row)
	if allocs > budget {
		t.Fatalf("fetchStreamChunk over 50x4 rows = %.0f allocs/run, want <= %d: the per-row scan-pointer buffer should be pooled", allocs, budget)
	}
	t.Logf("allocs/run = %.2f (pre-fix 138, pooled target ~88)", allocs)
}

package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"
)

// Sweep E3: fetchStreamChunk spawned a watchdog goroutine per call
// (streaming_service.go:582-599) to fan the fetch ctx's cancellation into
// stream.CancelFunc, even when the ctx was never cancelled and the fetch
// completed in a tight loop. A context.AfterFunc callback replaces the
// per-fetch goroutine entirely: nothing is spawned unless the ctx is done.
// The test pins the resource contract (exactly one goroutine above baseline
// while a fetch is blocked in Rows.Next, not two) and the cancellation
// contract (a cancelled fetch ctx still aborts the in-flight query).

// blockUntilAbortRows blocks the iteration in Next until the abort channel
// closes, mirroring a database/sql driver sitting inside a blocking read.
// It closes started when the (first) Next call begins so the test can sample
// goroutine counts while the fetch is genuinely blocked.
type blockUntilAbortRows struct {
	abort    <-chan struct{}
	started  chan struct{}
	startedU sync.Once
}

func (r *blockUntilAbortRows) Columns() []string { return []string{"c"} }
func (r *blockUntilAbortRows) Close() error      { return nil }
func (r *blockUntilAbortRows) Next(dest []driver.Value) error {
	r.startedU.Do(func() { close(r.started) })
	<-r.abort
	return errors.New("query aborted")
}

type blockingQueryConn struct {
	abort   <-chan struct{}
	started chan struct{}
}

func (c blockingQueryConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare unused; QueryContext covers the stream")
}
func (c blockingQueryConn) Close() error { return nil }
func (c blockingQueryConn) Begin() (driver.Tx, error) {
	return nil, errors.New("transactions unused")
}
func (c blockingQueryConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &blockUntilAbortRows{abort: c.abort, started: c.started}, nil
}

type blockingQueryConnector struct {
	abort   <-chan struct{}
	started chan struct{}
}

func (c blockingQueryConnector) Connect(context.Context) (driver.Conn, error) {
	return blockingQueryConn{abort: c.abort, started: c.started}, nil
}
func (c blockingQueryConnector) Driver() driver.Driver { return blockingQueryDriver{} }

type blockingQueryDriver struct{}

func (blockingQueryDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("open via connector only")
}

// newBlockedStreamRows builds a *sql.Rows whose Next blocks until abort closes
// and signals started once the first Next call begins.
func newBlockedStreamRows(t *testing.T, abort <-chan struct{}, started chan struct{}) *sql.Rows {
	t.Helper()
	db := sql.OpenDB(blockingQueryConnector{abort: abort, started: started})
	t.Cleanup(func() { _ = db.Close() })
	rows, err := db.Query("SELECT 1")
	if err != nil {
		t.Fatalf("Query() error = %v", err)
	}
	t.Cleanup(func() { _ = rows.Close() })
	return rows
}

func TestFetchStreamChunkSpawnsNoDeadWatchdogGoroutine(t *testing.T) {
	abort := make(chan struct{})
	started := make(chan struct{})
	var cancelCalls int
	var cancelOnce sync.Once
	cancelFunc := func() { cancelOnce.Do(func() { close(abort) }) }

	stream := &ActiveStream{
		ID:             "watchdog-stream",
		Rows:           newBlockedStreamRows(t, abort, started),
		LastActivityAt: time.Now(),
		CancelFunc:     func() { cancelCalls++; cancelFunc() },
	}
	svc := &streamingService{activeStreams: map[string]*ActiveStream{stream.ID: stream}}

	baseline := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	var fetchErr error
	fetchDone := make(chan struct{})
	// Always tear the fetch down, even when t.Fatalf short-circuits the body.
	// Register the drain first so LIFO runs cancel() (closing abort, releasing
	// the blocked Rows.Next) before the drain; no goroutine leaks on the RED path.
	defer func() { <-fetchDone }()
	defer cancel()
	go func() {
		_, fetchErr = svc.fetchStreamChunk(ctx, stream.ID, 1, false)
		close(fetchDone)
	}()

	<-started // the fetch is blocked inside Rows.Next; a per-call watchdog
	// goroutine (pre-fix) is already live by now, a callback-based
	// implementation (post-fix) has spawned none.

	if during := runtime.NumGoroutine(); during != baseline+1 {
		// RED (pre-fix): baseline+2 — the fetch goroutine plus a watchdog
		// goroutine that exists for the whole blocked call even though the
		// ctx is not cancelled.
		t.Fatalf("during the blocked fetch got %d extra goroutines over baseline %d, want exactly 1 (the fetching goroutine, no watchdog)", during-baseline, baseline)
	}

	cancel() // abort the in-flight query through the fetch ctx
	<-fetchDone
	if !errors.Is(fetchErr, context.Canceled) {
		t.Fatalf("fetchStreamChunk() after cancellation = %v, want context.Canceled", fetchErr)
	}
	if cancelCalls == 0 {
		t.Fatal("cancelled fetch ctx did not reach stream.CancelFunc")
	}
}

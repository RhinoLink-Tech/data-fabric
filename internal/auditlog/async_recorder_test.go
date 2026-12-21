package auditlog

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/RhinoLink-Tech/data-fabric/internal/middleware"
)

// blockingRecorder simulates an audit database that is slow to acknowledge a
// write. Record signals entered when persistence begins and does not finish
// until release is closed, so tests can hold a write in flight on purpose.
type blockingRecorder struct {
	entered  chan struct{}
	release  chan struct{}
	mu       sync.Mutex
	recorded []Event
}

func newBlockingRecorder() *blockingRecorder {
	return &blockingRecorder{entered: make(chan struct{}), release: make(chan struct{})}
}

func (r *blockingRecorder) Record(ctx context.Context, event Event) error {
	select {
	case <-r.entered:
	default:
		close(r.entered)
	}
	select {
	case <-r.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	r.mu.Lock()
	r.recorded = append(r.recorded, event)
	r.mu.Unlock()
	return nil
}

func (r *blockingRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.recorded)
}

func (r *blockingRecorder) waitFor(t *testing.T, n int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if r.count() >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("persistence of %d event(s) did not complete: recorded %d", n, r.count())
}

// countingRecorder appends every event it receives, in arrival order.
type countingRecorder struct {
	mu      sync.Mutex
	records []Event
}

func (r *countingRecorder) Record(_ context.Context, event Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, event)
	return nil
}

// The whole point of the async layer (S2): Record must return while the inner
// recorder is still busy writing, so a slow audit database never delays the
// HTTP response.
func TestAsyncRecorderRecordReturnsBeforePersistence(t *testing.T) {
	inner := newBlockingRecorder()
	ar := NewAsyncRecorder(inner, 1)
	defer ar.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	result := make(chan error, 1)
	go func() {
		result <- ar.Record(ctx, Event{Operation: "GET /api/v1/health"})
	}()

	// Record must not wait for the inner write to finish.
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("Record returned error: %v", err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Record blocked on the slow inner recorder; async persistence (S2) is missing")
	}

	// The worker picked the event up; releasing it must complete persistence.
	select {
	case <-inner.entered:
	case <-time.After(time.Second):
		t.Fatal("worker never started persisting the event")
	}
	close(inner.release)
	inner.waitFor(t, 1, 2*time.Second)
}

// Close must not lose events that are still queued when the server winds down.
func TestAsyncRecorderCloseDrainsQueuedEvents(t *testing.T) {
	inner := &countingRecorder{}
	ar := NewAsyncRecorder(inner, 2)
	const n = 5
	for i := 0; i < n; i++ {
		if err := ar.Record(context.Background(), Event{Operation: fmt.Sprintf("op-%d", i)}); err != nil {
			t.Fatalf("Record(%d): %v", i, err)
		}
	}
	ar.Close()

	inner.mu.Lock()
	got := append([]Event(nil), inner.records...)
	inner.mu.Unlock()
	if len(got) != n {
		t.Fatalf("persisted %d event(s), want %d after Close drained the queue", len(got), n)
	}
	for i, event := range got {
		if want := fmt.Sprintf("op-%d", i); event.Operation != want {
			t.Errorf("event %d = %q, want %q (order must be preserved)", i, event.Operation, want)
		}
	}
}

// Close blocks until an in-flight write has finished rather than abandoning it.
func TestAsyncRecorderCloseWaitsForInFlightPersistence(t *testing.T) {
	inner := newBlockingRecorder()
	ar := NewAsyncRecorder(inner, 1)
	if err := ar.Record(context.Background(), Event{Operation: "op"}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	select {
	case <-inner.entered:
	case <-time.After(time.Second):
		t.Fatal("worker never started persisting")
	}

	closed := make(chan struct{})
	go func() { ar.Close(); close(closed) }()

	select {
	case <-closed:
		t.Fatal("Close returned while the inner recorder was still writing")
	case <-time.After(100 * time.Millisecond):
	}
	close(inner.release)

	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return once persistence finished")
	}
	inner.waitFor(t, 1, time.Second)
}

// After Close reports success, Record must refuse new events.
func TestAsyncRecorderRejectsRecordAfterClose(t *testing.T) {
	inner := &countingRecorder{}
	ar := NewAsyncRecorder(inner, 1)
	if err := ar.Record(context.Background(), Event{Operation: "op"}); err != nil {
		t.Fatalf("Record before Close: %v", err)
	}
	ar.Close()
	if err := ar.Record(context.Background(), Event{Operation: "after"}); err == nil {
		t.Error("Record after Close succeeded, want an error")
	}
}

func TestAsyncRecorderConcurrentCloseDrainsAcceptedEvents(t *testing.T) {
	for iteration := 0; iteration < 100; iteration++ {
		inner := &countingRecorder{}
		ar := NewAsyncRecorder(inner, 2)
		var accepted sync.WaitGroup
		var producers sync.WaitGroup
		var acceptedMu sync.Mutex
		acceptedCount := 0
		start := make(chan struct{})
		for i := 0; i < 16; i++ {
			producers.Add(1)
			go func() {
				defer producers.Done()
				<-start
				if ar.Record(context.Background(), Event{Operation: "concurrent"}) == nil {
					acceptedMu.Lock()
					acceptedCount++
					acceptedMu.Unlock()
				}
			}()
		}
		accepted.Add(1)
		go func() { defer accepted.Done(); <-start; ar.Close() }()
		close(start)
		producers.Wait()
		accepted.Wait()
		inner.mu.Lock()
		got := len(inner.records)
		inner.mu.Unlock()
		if got != acceptedCount {
			t.Fatalf("persisted %d events; accepted %d", got, acceptedCount)
		}
	}
}

func TestAsyncRecorderCloseWakesBlockedProducer(t *testing.T) {
	inner := newBlockingRecorder()
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(inner.release) }) }
	defer release()
	ar := NewAsyncRecorder(inner, 1)
	if err := ar.Record(context.Background(), Event{Transport: "mcp", Operation: "in-flight"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-inner.entered:
	case <-time.After(time.Second):
		t.Fatal("worker never started persisting")
	}
	if err := ar.Record(context.Background(), Event{Transport: "mcp", Operation: "queued"}); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- ar.Record(context.Background(), Event{Operation: "blocked"}) }()
	select {
	case err := <-result:
		t.Fatalf("producer unexpectedly returned before shutdown: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	closed := make(chan struct{})
	go func() { ar.Close(); close(closed) }()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("blocked producer unexpectedly accepted after close")
		}
	case <-time.After(time.Second):
		t.Fatal("close did not wake the blocked producer")
	}
	release()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("close did not finish draining the queue")
	}
}

func TestAsyncRecorderCloseCancelsSlowDrain(t *testing.T) {
	inner := newBlockingRecorder()
	ar := NewAsyncRecorder(inner, 1)
	ar.drainTimeout = 20 * time.Millisecond
	if err := ar.Record(context.Background(), Event{Transport: "mcp", Operation: "in-flight"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-inner.entered:
	case <-time.After(time.Second):
		t.Fatal("worker never started persisting")
	}
	if err := ar.Record(context.Background(), Event{Transport: "mcp", Operation: "queued"}); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { ar.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("close did not cancel a slow drain")
	}
	if got := inner.count(); got != 0 {
		t.Fatalf("persisted %d events after cancellation, want zero", got)
	}
}

// fingerprinterInner mimics a Store so the forwarding test uses no database.
type fingerprinterInner struct {
	query string
}

func (f *fingerprinterInner) Record(context.Context, Event) error { return nil }
func (f *fingerprinterInner) Fingerprint(query string) string {
	f.query = query
	return "fp-" + query
}

// Wrapping a store in the async layer must not disable query fingerprint
// capture, which the REST middleware obtains by asserting on the optional
// fingerprinter interface.
func TestAsyncRecorderForwardsFingerprint(t *testing.T) {
	inner := &fingerprinterInner{}
	ar := NewAsyncRecorder(inner, 1)
	defer ar.Close()

	// The REST middleware holds a Recorder and asserts on the optional
	// fingerprinter interface; exercise exactly that path.
	var rec Recorder = ar
	f, ok := rec.(fingerprinter)
	if !ok {
		t.Fatal("AsyncRecorder must expose the fingerprinter interface so captureRequestMetadata keeps working")
	}
	if got := f.Fingerprint("SELECT 1"); got != "fp-SELECT 1" {
		t.Errorf("Fingerprint = %q, want the wrapped store's result forwarded", got)
	}
}

// failingRecorder rejects every write the async worker attempts, like a
// metadata database that is stopped for fault injection.
type failingRecorder struct{}

func (failingRecorder) Record(context.Context, Event) error {
	return errors.New("metadata database is stopped")
}

// The audit persist-failure metric is labeled by the transport the event came
// from (reference acceptance A27 keys on transport="rest" growing during a
// metadata outage). The async worker must keep the event's label instead of
// recording failures under an invented transport.
func TestAsyncRecorderFailureKeepsEventTransportLabel(t *testing.T) {
	middleware.InitMetrics()
	ar := NewAsyncRecorder(failingRecorder{}, 1)
	if err := ar.Record(context.Background(), Event{Transport: "rest", Operation: "GET /api/v1/health"}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	ar.Close() // drains the queue; the worker's write fails and records one failure.

	if got := auditPersistenceFailureTotal(t, "rest"); got != 1 {
		t.Fatalf("audit persist failures for transport=%q = %g, want 1", "rest", got)
	}
	if other := auditPersistenceFailureTotal(t, "other"); other != 0 {
		t.Fatalf("audit persist failures under the fallback transport %q = %g, want 0", "other", other)
	}
}

func auditPersistenceFailureTotal(t *testing.T, transport string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != "data_fabric_audit_persist_failures_total" {
			continue
		}
		var total float64
		for _, metric := range family.GetMetric() {
			value := ""
			for _, label := range metric.GetLabel() {
				if label.GetName() == "transport" {
					value = label.GetValue()
				}
			}
			if value == transport {
				total += metric.GetCounter().GetValue()
			}
		}
		return total
	}
	return 0
}

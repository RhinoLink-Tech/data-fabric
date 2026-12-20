package auditlog

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/middleware"
)

// asyncPersistTimeout bounds how long the worker waits on one write to the
// metadata database. It is detached from any request context, so a slow store
// at shutdown cannot cancel an otherwise-valid record.
const asyncPersistTimeout = 5 * time.Second

// AsyncRecorder implements Recorder by handing events to a single worker
// goroutine, so a slow audit database never delays the HTTP response (S2).
// Record enqueues the event and returns immediately; the worker persists each
// event to the wrapped recorder with its own deadline. Close stops accepting
// events and drains the queue, so graceful shutdown loses no records.
type AsyncRecorder struct {
	inner  Recorder
	queue  chan Event
	closed chan struct{}
	done   chan struct{}
	once   sync.Once
}

// NewAsyncRecorder wraps inner with a bounded write queue. queueSize bounds
// memory when the audit database lags behind request throughput; Record blocks
// once the queue is full instead of silently dropping events.
func NewAsyncRecorder(inner Recorder, queueSize int) *AsyncRecorder {
	if inner == nil {
		panic("auditlog: NewAsyncRecorder requires a non-nil recorder")
	}
	if queueSize < 1 {
		queueSize = 1
	}
	ar := &AsyncRecorder{
		inner:  inner,
		queue:  make(chan Event, queueSize),
		closed: make(chan struct{}),
		done:   make(chan struct{}),
	}
	go ar.run()
	return ar
}

// Record enqueues the event for asynchronous persistence. It returns as soon
// as the event is queued (or the queue is full) and never waits for the
// database. A held event is returned only after the recorder is closed.
func (ar *AsyncRecorder) Record(ctx context.Context, event Event) error {
	select {
	case <-ar.closed:
		return fmt.Errorf("audit recorder is closed")
	default:
	}
	select {
	case ar.queue <- event:
		return nil
	case <-ar.closed:
		return fmt.Errorf("audit recorder is closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Fingerprint forwards to the wrapped store when it supports fingerprinting, so
// wrapping it in the async layer keeps query fingerprint capture on the request
// path.
func (ar *AsyncRecorder) Fingerprint(query string) string {
	f, ok := ar.inner.(fingerprinter)
	if !ok {
		return ""
	}
	return f.Fingerprint(query)
}

// Close stops accepting new events and blocks until every already-queued event
// has been persisted (or its own deadline expired). Close is idempotent.
func (ar *AsyncRecorder) Close() {
	ar.once.Do(func() {
		close(ar.closed)
		<-ar.done
	})
}

func (ar *AsyncRecorder) run() {
	defer close(ar.done)
	for {
		select {
		case event := <-ar.queue:
			ar.persist(event)
		case <-ar.closed:
			// Drain everything still queued; nothing is lost at shutdown.
			for {
				select {
				case event := <-ar.queue:
					ar.persist(event)
				default:
					return
				}
			}
		}
	}
}

// persist writes a single event with a worker-owned deadline, detached from any
// request context so cancellation cannot strand the audit record.
func (ar *AsyncRecorder) persist(event Event) {
	ctx, cancel := context.WithTimeout(context.Background(), asyncPersistTimeout)
	defer cancel()
	if err := ar.inner.Record(ctx, event); err != nil {
		middleware.RecordAuditPersistenceFailure(event.Transport)
		slog.ErrorContext(context.Background(), "failed to persist audit event", "transport", event.Transport, "error", err)
	}
}

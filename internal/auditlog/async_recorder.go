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

// asyncDrainTimeout bounds graceful shutdown if the store honors cancellation.
const asyncDrainTimeout = 10 * time.Second

// AsyncRecorder implements Recorder by handing events to a single worker
// goroutine, so a slow audit database never delays the HTTP response (S2).
// Record enqueues the event and returns immediately; the worker persists each
// event to the wrapped recorder with its own deadline. Close stops accepting
// events and attempts to drain the queue; persistence errors are logged and
// counted, but are not retried.
type AsyncRecorder struct {
	inner        Recorder
	queue        chan Event
	closed       chan struct{}
	drain        chan struct{}
	done         chan struct{}
	once         sync.Once
	mu           sync.Mutex
	inflight     sync.WaitGroup
	ctx          context.Context
	cancel       context.CancelFunc
	drainTimeout time.Duration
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
	ctx, cancel := context.WithCancel(context.Background())
	ar := &AsyncRecorder{
		inner:        inner,
		queue:        make(chan Event, queueSize),
		closed:       make(chan struct{}),
		drain:        make(chan struct{}),
		done:         make(chan struct{}),
		ctx:          ctx,
		cancel:       cancel,
		drainTimeout: asyncDrainTimeout,
	}
	go ar.run()
	return ar
}

// Record enqueues the event for asynchronous persistence. It returns as soon
// as the event is queued; if the queue is full it waits for space, cancellation,
// or closure.
func (ar *AsyncRecorder) Record(ctx context.Context, event Event) error {
	ar.mu.Lock()
	select {
	case <-ar.closed:
		ar.mu.Unlock()
		ar.noteDiscard(event)
		return fmt.Errorf("audit recorder is closed")
	default:
	}
	ar.inflight.Add(1)
	ar.mu.Unlock()
	defer ar.inflight.Done()
	select {
	case ar.queue <- event:
		return nil
	case <-ar.closed:
		ar.noteDiscard(event)
		return fmt.Errorf("audit recorder is closed")
	case <-ctx.Done():
		ar.noteDiscard(event)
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

// Close stops accepting events and attempts to drain the queue. After the drain
// deadline, pending writes are cancelled and remaining events are counted as
// failures. The underlying recorder must honor context cancellation. Close is
// idempotent.
func (ar *AsyncRecorder) Close() {
	ar.once.Do(func() {
		ar.mu.Lock()
		close(ar.closed)
		ar.mu.Unlock()
		// Wake blocked producers first. Wait until each sender has exited before
		// the worker begins its final drain, so an accepted event cannot arrive
		// after the queue has been drained.
		ar.inflight.Wait()
		close(ar.drain)
		timer := time.NewTimer(ar.drainTimeout)
		defer timer.Stop()
		select {
		case <-ar.done:
		case <-timer.C:
			ar.cancel()
			<-ar.done
		}
		ar.cancel()
	})
}

func (ar *AsyncRecorder) run() {
	defer close(ar.done)
	for {
		if ar.ctx.Err() != nil {
			ar.discardQueued()
			return
		}
		select {
		case event := <-ar.queue:
			ar.persist(event)
		case <-ar.ctx.Done():
			ar.discardQueued()
			return
		case <-ar.drain:
			// All producers have exited, so no more events can arrive.
			for {
				if ar.ctx.Err() != nil {
					ar.discardQueued()
					return
				}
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

// Only account for events which never reached Store.Record. The store
// observes its own insert failures, including a cancelled in-flight write.
func (ar *AsyncRecorder) noteDiscard(event Event) {
	if store, ok := ar.inner.(*Store); ok && store != nil {
		store.gaps.observe(event.Transport, true)
	}
}

func (ar *AsyncRecorder) discardQueued() {
	count := 0
	for {
		select {
		case event := <-ar.queue:
			ar.noteDiscard(event)
			middleware.RecordAuditPersistenceFailure(event.Transport)
			count++
		default:
			if count > 0 {
				slog.Error("discarded queued audit events after shutdown deadline", "count", count)
			}
			return
		}
	}
}

// persist writes a single event with a worker-owned deadline, detached from any
// request context so cancellation cannot strand the audit record.
func (ar *AsyncRecorder) persist(event Event) {
	ctx, cancel := context.WithTimeout(ar.ctx, asyncPersistTimeout)
	defer cancel()
	if err := ar.inner.Record(ctx, event); err != nil {
		middleware.RecordAuditPersistenceFailure(event.Transport)
		slog.ErrorContext(context.Background(), "failed to persist audit event", "transport", middleware.AuditTransportLabel(event.Transport))
	}
}

package auditlog

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func gapExec(t *testing.T, store *Store, sql string) {
	t.Helper()
	if err := store.db.Exec(sql).Error; err != nil {
		t.Fatal(err)
	}
}

func flushGaps(t *testing.T, store *Store) {
	t.Helper()
	if err := store.FlushGaps(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func gapPage(t *testing.T, store *Store, want int) GapPage {
	t.Helper()
	page, err := store.ListGaps(t.Context())
	if err != nil || page.Gaps == nil || len(page.Gaps) != want {
		t.Fatalf("ListGaps returned %+v, err=%v, want %d observations", page, err, want)
	}
	return page
}

func TestGapSurvivesWriterRestartWithoutReplayingAccess(t *testing.T) {
	store := testStore(t, "", 3)
	other, err := NewStore(store.db, "", 3)
	if err != nil {
		t.Fatal(err)
	}
	gapPage(t, store, 0)
	gapExec(t, store, "CREATE TRIGGER deny_events BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'sensitive-error'); END")
	before := time.Now().UTC()
	event := Event{Transport: "rest", ActorID: "sensitive-actor", TenantID: "sensitive-tenant", Tables: []string{"sensitive-table"}, OccurredAt: before.AddDate(0, 0, -10)}
	for i := 0; i < 2; i++ {
		if err := store.Record(t.Context(), event); err == nil {
			t.Fatal("expected access insert failure")
		}
	}
	gap := gapPage(t, store, 1).Gaps[0]
	if gap.FailedWrites != 2 || gap.Transport != "rest" || gap.RecoveredAt != nil ||
		gap.FirstFailureAt.Before(before) || gap.LastFailureAt.Before(gap.FirstFailureAt) {
		t.Fatalf("unexpected gap: %+v", gap)
	}
	gapPage(t, other, 0)
	gapExec(t, store, "CREATE TRIGGER deny_summaries BEFORE INSERT ON audit_write_gaps BEGIN SELECT RAISE(ABORT,'unavailable'); END")
	if store.FlushGaps(t.Context()) == nil {
		t.Fatal("lost failure persisting summary")
	}
	gapPage(t, store, 1)
	gapExec(t, store, "DROP TRIGGER deny_summaries")
	flushGaps(t, store)
	flushGaps(t, store)
	if read := gapPage(t, other, 1).Gaps[0]; read.ID != gap.ID || read.FailedWrites != 2 {
		t.Fatalf("unexpected durable gap: %+v", read)
	}
	if err := store.Record(t.Context(), event); err == nil {
		t.Fatal("expected third failure")
	}
	gapExec(t, store, "DROP TRIGGER deny_events")
	for _, tc := range []struct {
		writer    *Store
		transport string
	}{{other, "rest"}, {store, "mcp-stdio"}} {
		if err := tc.writer.Record(t.Context(), Event{Transport: tc.transport}); err != nil {
			t.Fatal(err)
		}
	}
	pending := gapPage(t, store, 1).Gaps[0]
	if pending.RecoveredAt != nil || pending.FailedWrites != 3 {
		t.Fatalf("false recovery or stale count: %+v", pending)
	}
	if err := store.Record(t.Context(), Event{Transport: "rest"}); err != nil {
		t.Fatal(err)
	}
	flushGaps(t, store)
	page := gapPage(t, other, 1)
	resumed := page.Gaps[0]
	if resumed.RecoveredAt == nil || resumed.RecoveredAt.Before(resumed.LastFailureAt) || resumed.FailedWrites != 3 || resumed.ID != gap.ID {
		t.Fatalf("unexpected recovery: %+v", resumed)
	}
	body, err := json.Marshal(page)
	if err != nil || strings.Contains(string(body), "sensitive") || strings.Contains(string(body), gap.ID) {
		t.Fatal("summary exposes private fields")
	}
	events, err := other.List(t.Context(), Filter{})
	if err != nil || events.Total != 3 {
		t.Fatalf("want only three subsequent inserts, got %+v err=%v", events, err)
	}
	store.gaps.observe("rest", true)
	if latest := gapPage(t, store, 2).Gaps[0]; latest.ID == gap.ID || latest.FailedWrites != 1 || latest.RecoveredAt != nil {
		t.Fatal("new failure should start a separate summary")
	}
}

func TestGapConcurrentFlushPreservesNewObservations(t *testing.T) {
	store := testStore(t, "", 1)
	store.gaps.observe("rest", true)
	store.gaps.observe("rest", false)
	// A new failure arrives while the previous recovery is being saved.
	if err := store.db.Callback().Create().Before("gorm:create").Register("test:new-failures", func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_write_gaps" {
			var workers sync.WaitGroup
			for i := 0; i < 20; i++ {
				workers.Go(func() { store.gaps.observe("rest", true) })
			}
			workers.Wait()
		}
	}); err != nil {
		t.Fatal(err)
	}
	flushGaps(t, store)
	if err := store.db.Callback().Create().Remove("test:new-failures"); err != nil {
		t.Fatal(err)
	}
	flushGaps(t, store)
	gap := gapPage(t, store, 1).Gaps[0]
	if gap.FailedWrites != 21 || gap.RecoveredAt != nil {
		t.Fatalf("concurrent updates lost: %+v", gap)
	}
}

func TestGapRetentionLimitAndBoundedLabels(t *testing.T) {
	store := testStore(t, "", 1)
	for _, name := range []string{"REST", "mcp-http", "stdio", "mcp-stdio", "other", "sensitive-name"} {
		store.gaps.observe(name, true)
	}
	flushGaps(t, store)
	counts := map[string]int64{}
	for _, gap := range gapPage(t, store, 4).Gaps {
		counts[gap.Transport] = gap.FailedWrites
	}
	if counts["rest"] != 1 || counts["mcp-http"] != 1 || counts["mcp-stdio"] != 2 || counts["other"] != 2 {
		t.Fatalf("unexpected labels %v", counts)
	}
	now := time.Now().UTC()
	for i := 1; i <= gapPageSize; i++ {
		at := now.Add(-time.Duration(i) * time.Minute)
		if i == gapPageSize {
			at = now.AddDate(0, 0, -2)
		}
		if err := store.db.Create(&WriteGap{ID: uuid.NewString(), Transport: "rest", FailedWrites: 1, FirstFailureAt: at, LastFailureAt: at}).Error; err != nil {
			t.Fatal(err)
		}
	}
	page := gapPage(t, store, gapPageSize)
	if !page.Truncated || page.RetentionDays != 1 {
		t.Fatal("missing truncation or retention information")
	}
	for i := 1; i < len(page.Gaps); i++ {
		if page.Gaps[i-1].LastFailureAt.Before(page.Gaps[i].LastFailureAt) {
			t.Fatal("out of order")
		}
	}
	if n, err := store.PruneExpired(t.Context()); err != nil || n != 0 {
		t.Fatalf("summary counted as an access event: %d %v", n, err)
	}
	var records int64
	if err := store.db.Model(&WriteGap{}).Count(&records).Error; err != nil || records != gapPageSize+3 {
		t.Fatalf("unexpected retained rows: %d %v", records, err)
	}
}

func TestGapAsyncAdmissionAndDrainCountOnce(t *testing.T) {
	store := testStore(t, "", 1)
	gapExec(t, store, "CREATE TRIGGER deny_events BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'offline'); END")
	ar := NewAsyncRecorder(store, 1)
	if err := ar.Record(t.Context(), Event{Transport: "rest"}); err != nil {
		t.Fatal(err)
	}
	ar.Close()
	if ar.Record(t.Context(), Event{Transport: "rest"}) == nil {
		t.Fatal("accepted after close")
	}
	// Hold the queue full without a worker to deterministically exercise
	// rejected admission and deadline discard as two distinct failures.
	full := &AsyncRecorder{inner: store, queue: make(chan Event, 1), closed: make(chan struct{})}
	full.queue <- Event{Transport: "rest"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := full.Record(ctx, Event{Transport: "rest"}); err != context.Canceled {
		t.Fatalf("got %v", err)
	}
	full.discardQueued()
	flushGaps(t, store)
	if gap := gapPage(t, store, 1).Gaps[0]; gap.FailedWrites != 4 {
		t.Fatalf("want four distinct failures, got %+v", gap)
	}
}

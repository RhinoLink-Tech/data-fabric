package approval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func proposal() Proposal {
	return Proposal{
		Target:  Target{"tenant-a", "application", "east-agent", "orders-source", "enterprise_e05", "orders", "east"},
		Columns: Columns{Read: []string{"order_id"}, Metadata: []string{"order_id"}},
		Purpose: "核对东区订单", ValidFrom: 1000, ExpiresAt: 1600,
	}
}

type identityKey struct{}

func as(a Authority) context.Context {
	return context.WithValue(context.Background(), identityKey{}, a)
}

func authority(actor string) Authority {
	return Authority{
		Actor: actor, Tenant: "tenant-a", Sponsor: "alice", Target: proposal().Target,
		Versions: Versions{1, 1, 1}, Allowed: proposal().Columns, ReviewSeconds: 600,
	}
}

func storeForTest(t *testing.T, db *gorm.DB) *Store {
	t.Helper()
	s, err := New(db, func(ctx context.Context, _ *gorm.DB, _ Target) (Authority, error) {
		if a, ok := ctx.Value(identityKey{}).(Authority); ok {
			return a, nil
		}
		return Authority{}, ErrDenied
	})
	if err != nil {
		t.Fatal(err)
	}
	if now, err := primaryTime(db); err != nil || now <= 0 {
		t.Fatal("missing metadata clock")
	}
	s.clock = func(*gorm.DB) (int64, error) { return 1100, nil }
	return s
}

func database(t *testing.T, dialector gorm.Dialector) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal("open disposable review database")
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return db
}

func fixture(t *testing.T) *Store {
	t.Helper()
	db := database(t, sqlite.Open(filepath.Join(t.TempDir(), "review.db")))
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	return storeForTest(t, db)
}

func submit(t *testing.T, s *Store) Request {
	t.Helper()
	r, err := s.Submit(as(authority("alice")), proposal())
	if err != nil || r.State != Pending || r.Version != 1 {
		t.Fatalf("submit: %s %v", r.State, err)
	}
	return r
}

func TestReviewFrozenScopeAndIndependentReviewer(t *testing.T) {
	s := fixture(t)
	r := submit(t, s)
	r.Proposal.Columns.Read[0] = "amount"
	if _, err := s.Submit(as(authority("alice")), proposal()); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate request: %v", err)
	}
	for _, change := range []func(*Authority){
		func(a *Authority) { a.Actor = "alice" },
		func(a *Authority) { a.Actor = "east-agent" },
		func(a *Authority) { a.Tenant = "tenant-b" },
		func(a *Authority) { a.Sponsor = "other-sponsor" },
		func(a *Authority) { a.Target.Source = "other-source" },
		func(a *Authority) { a.Target.RowScope = "south" },
		func(a *Authority) { a.Target.Table = "other_table" },
		func(a *Authority) { a.Allowed.Read = []string{} },
		func(a *Authority) { a.Allowed.Metadata = []string{"status"} },
		func(a *Authority) { a.ReviewSeconds = 599 },
		func(a *Authority) { a.Versions.Subject++ },
		func(a *Authority) { a.Versions.Source++ },
		func(a *Authority) { a.Versions.Binding++ },
	} {
		a := authority("bob")
		change(&a)
		if _, err := s.Review(as(a), r.ID, r.Version, true); !errors.Is(err, ErrDenied) {
			t.Fatalf("unauthorized reviewer returned %v", err)
		}
	}
	bob := as(authority("bob"))
	if _, err := s.Review(bob, r.ID, 0, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale review: %v", err)
	}
	decision, err := s.Review(bob, r.ID, r.Version, true)
	if err != nil || decision.State != ApprovedPendingPublication || decision.Reviewer != "bob" ||
		decision.Proposal.Columns.Read[0] != "order_id" || decision.Version != 2 {
		t.Fatalf("unexpected approval: %+v %v", decision, err)
	}
	if _, err := s.Review(bob, r.ID, r.Version, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("late rejection: %v", err)
	}
	// Recreate the store, then withdraw without reviving a decision.
	s = storeForTest(t, s.db)
	if result, err := s.Withdraw(as(authority("alice")), r.ID, decision.Version); err != nil ||
		result.State != Withdrawn || result.Reviewer != "bob" {
		t.Fatalf("withdrawal: %+v %v", result, err)
	}
	if _, err := s.Review(bob, r.ID, 3, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("approved withdrawn request: %v", err)
	}
	if next := submit(t, s); next.ID == r.ID {
		t.Fatal("reused withdrawn ID")
	}
	var history []event
	if err := s.db.Where("request_id = ?", r.ID).Order("version").Find(&history).Error; err != nil ||
		len(history) != 3 || history[0].State != Pending || history[1].State != ApprovedPendingPublication ||
		history[2].State != Withdrawn || history[2].Actor != "alice" {
		t.Fatalf("review history: %+v %v", history, err)
	}
}

func TestMemberCanOnlyApplyForSelf(t *testing.T) {
	s := fixture(t)
	p := proposal()
	p.Target.Kind, p.Target.Subject = "member", "sam"
	p.Columns.Read = []string{}
	a := authority("sam")
	a.Sponsor, a.Target = "", p.Target
	other := a
	other.Actor = "another-member"
	if _, err := s.Submit(as(other), p); !errors.Is(err, ErrDenied) {
		t.Fatal("requested on another member's behalf")
	}
	r, err := s.Submit(as(a), p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Review(as(a), r.ID, 1, true); !errors.Is(err, ErrDenied) {
		t.Fatal("member approved own request")
	}
	reviewed, err := s.Review(as(other), r.ID, 1, false)
	if err != nil || reviewed.State != Rejected || reviewed.Proposal.Columns.Read == nil {
		t.Fatalf("rejection: %+v %v", reviewed, err)
	}
	if _, err := s.Review(as(other), r.ID, 2, true); !errors.Is(err, ErrConflict) {
		t.Fatal("reopened a rejection")
	}
}

func TestInvalidOrUnverifiedScope(t *testing.T) {
	s := fixture(t)
	for i, mutate := range []func(*Proposal){
		func(p *Proposal) { p.Target.RowScope = "region = 'east'" },
		func(p *Proposal) { p.Target.Table = "*" },
		func(p *Proposal) { p.Columns.Read = nil },
		func(p *Proposal) { p.Columns.Metadata = nil },
		func(p *Proposal) { p.Columns = Columns{[]string{}, []string{}} },
		func(p *Proposal) { p.Columns.Read = []string{"order_id", "order_id"} },
		func(p *Proposal) { p.Columns.Read = []string{"*"} },
		func(p *Proposal) { p.Purpose = "   " },
		func(p *Proposal) { p.ExpiresAt = p.ValidFrom },
		func(p *Proposal) { p.ExpiresAt = 1100 },
	} {
		p := proposal()
		mutate(&p)
		if _, err := s.Submit(as(authority("alice")), p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	p := proposal()
	p.Columns.Read = []string{"amount"}
	if _, err := s.Submit(as(authority("alice")), p); !errors.Is(err, ErrDenied) {
		t.Fatal("accepted widened column list")
	}
	r := submit(t, s)
	for _, id := range []string{r.ID, uuid.NewString()} {
		if _, err := s.Get(context.Background(), id); !errors.Is(err, ErrDenied) {
			t.Fatalf("unknown identity: %v", err)
		}
	}
}

func TestDeadlineWithoutCleanup(t *testing.T) {
	for _, reviewed := range []bool{false, true} {
		s := fixture(t)
		r := submit(t, s)
		bob := as(authority("bob"))
		if reviewed {
			var err error
			r, err = s.Review(bob, r.ID, 1, true)
			if err != nil {
				t.Fatal(err)
			}
		}
		s.clock = func(*gorm.DB) (int64, error) { return 1600, nil }
		if got, err := s.Get(bob, r.ID); err != nil || got.State != Expired {
			t.Fatalf("exact deadline: %+v, %v", got, err)
		}
		if _, err := s.Review(bob, r.ID, r.Version, true); !errors.Is(err, ErrConflict) {
			t.Fatalf("late decision: %v", err)
		}
		next := proposal()
		next.ValidFrom, next.ExpiresAt = 1600, 2200
		if _, err := s.Submit(as(authority("alice")), next); err != nil {
			t.Fatal(err)
		}
		if previous, err := s.Get(bob, r.ID); err != nil || previous.State != Expired || previous.Version != r.Version+1 {
			t.Fatalf("old request: %+v %v", previous, err)
		}
	}
}

func TestEventFailureRollsBackDecisionAndMissingTimeFailsClosed(t *testing.T) {
	s := fixture(t)
	r := submit(t, s)
	if err := s.db.Migrator().DropTable(&event{}); err != nil {
		t.Fatal(err)
	}
	ctx := as(authority("bob"))
	if _, err := s.Review(ctx, r.ID, 1, true); !errors.Is(err, ErrUnavailable) {
		t.Fatal("missing review event did not stop decision")
	}
	if got, err := s.Get(ctx, r.ID); err != nil || got.State != Pending || got.Version != 1 {
		t.Fatalf("partial commit: %+v %v", got, err)
	}
	s.clock = func(*gorm.DB) (int64, error) { return 0, ErrUnavailable }
	if _, err := s.Get(ctx, r.ID); !errors.Is(err, ErrUnavailable) {
		t.Fatal("accepted unavailable clock")
	}
}

func TestDeadlineAndClockChangesDuringDecision(t *testing.T) {
	for _, tc := range []struct {
		last int64
		want error
	}{{1600, ErrConflict}, {1099, ErrUnavailable}} {
		s := fixture(t)
		r := submit(t, s)
		first := true
		s.clock = func(*gorm.DB) (int64, error) {
			if first {
				first = false
				return 1100, nil
			}
			return tc.last, nil
		}
		if _, err := s.Review(as(authority("bob")), r.ID, 1, true); !errors.Is(err, tc.want) {
			t.Fatalf("unstable clock: %v", err)
		}
		var events int64
		if err := s.db.Model(&event{}).Count(&events).Error; err != nil || events != 1 {
			t.Fatalf("unexpected event count %d: %v", events, err)
		}
		var after record
		if err := s.db.Where("id = ?", r.ID).Take(&after).Error; err != nil || after.State != Pending || after.Version != 1 {
			t.Fatal("uncommitted decision persisted")
		}
	}
}

func TestSlotBoundToTenantAndRelation(t *testing.T) {
	s := fixture(t)
	submit(t, s)
	p := proposal()
	p.Target.RowScope = "south"
	a := authority("alice")
	a.Target = p.Target
	if _, err := s.Submit(as(a), p); !errors.Is(err, ErrConflict) {
		t.Fatal("second row binding opened a parallel request")
	}
	p.Target.Tenant = "tenant-b"
	a.Target, a.Tenant = p.Target, p.Target.Tenant
	r, err := s.Submit(as(a), p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(as(authority("alice")), r.ID); !errors.Is(err, ErrDenied) {
		t.Fatal("same subject in another tenant could read a request")
	}
}

func concurrentReview(t *testing.T, a, b *Store) {
	t.Helper()
	r := submit(t, a)
	var winners atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			s := []*Store{a, b}[i%2]
			_, err := s.Review(as(authority(fmt.Sprintf("reviewer-%d", i))), r.ID, 1, i%2 == 0)
			if err == nil {
				winners.Add(1)
			} else if !errors.Is(err, ErrConflict) && !errors.Is(err, ErrUnavailable) {
				t.Errorf("unexpected decision result %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	var count int64
	if err := a.db.Model(&event{}).Where("request_id = ?", r.ID).Count(&count).Error; err != nil || count != 2 || winners.Load() != 1 {
		t.Fatalf("winners=%d history rows=%d err=%v", winners.Load(), count, err)
	}
}

func TestConcurrentReview(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "concurrent.db") + "?_journal_mode=WAL&_busy_timeout=5000"
	a, b := database(t, sqlite.Open(dsn)), database(t, sqlite.Open(dsn))
	if err := Migrate(a); err != nil {
		t.Fatal(err)
	}
	concurrentReview(t, storeForTest(t, a), storeForTest(t, b))
}

// Supply a fresh, disposable schema only. This test creates review tables.
func TestMySQLConcurrentReview(t *testing.T) {
	dsn := os.Getenv("DF_APPROVAL_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("no disposable MySQL database")
	}
	a, b := database(t, mysql.Open(dsn)), database(t, mysql.Open(dsn))
	if err := Migrate(a); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(b); err != nil {
		t.Fatal("repeat MySQL migration failed")
	}
	concurrentActivation(t, storeForTest(t, a), storeForTest(t, b))
	concurrentReview(t, storeForTest(t, a), storeForTest(t, b))
}

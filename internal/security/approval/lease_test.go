package approval

import (
	"context"
	"errors"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"path/filepath"
	"testing"
)

func verified(actor string) context.Context {
	a := authority(actor)
	a.BoundReviewer = "bob"
	a.ExecutionReady = true
	return as(a)
}

func activateForTest(t *testing.T, s *Store) Request {
	t.Helper()
	r := submit(t, s)
	decision, err := s.Review(verified("bob"), r.ID, r.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	active, err := s.Activate(verified("bob"), r.ID, decision.Version)
	if err != nil || active.State != Active || active.Version != 3 {
		t.Fatalf("activation: %v", err)
	}
	return active
}

func TestIndependentActivationIsNotAnApproval(t *testing.T) {
	s := fixture(t)
	r := submit(t, s)
	if _, err := s.Current(verified("east-agent"), r.Proposal.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("pending grant")
	}
	reviewer := verified("bob")
	if _, err := s.Review(reviewer, r.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Current(verified("east-agent"), r.Proposal.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("review published access")
	}
	for _, ctx := range []context.Context{verified("alice"), verified("east-agent"), verified("carol"), as(authority("bob"))} {
		if _, err := s.Activate(ctx, r.ID, 2); !errors.Is(err, ErrDenied) {
			t.Fatal("unverified activation", err)
		}
	}
	if _, err := s.Activate(reviewer, r.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Activate(reviewer, r.ID, 2); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate activation")
	}
	s = storeForTest(t, s.db)
	lease, err := s.Current(verified("east-agent"), r.Proposal.Target)
	if err != nil || lease.RequestID != r.ID || lease.Version != 3 || lease.ExpiresAt != 1600 || lease.CheckedAt != 1100 {
		t.Fatalf("restart %v", err)
	}
	if _, err := s.Current(reviewer, r.Proposal.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("reviewer inherited read access")
	}
	if _, err := s.Revoke(verified("carol"), r.ID, 3); !errors.Is(err, ErrDenied) {
		t.Fatal("unrelated revoke")
	}
	if _, err := s.Revoke(reviewer, r.ID, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Current(verified("east-agent"), r.Proposal.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("revocation ignored")
	}
	if next := activateForTest(t, s); next.ID == lease.RequestID {
		t.Fatal("reused grant")
	}
}

func TestLeaseRequiresLiveEvidenceAndExpiresWithoutWorker(t *testing.T) {
	s := fixture(t)
	r := activateForTest(t, s)
	for _, change := range []func(*Authority){
		func(a *Authority) { a.ExecutionReady = false }, func(a *Authority) { a.BoundReviewer = "other" },
		func(a *Authority) { a.Versions.Subject++ }, func(a *Authority) { a.Versions.Source++ }, func(a *Authority) { a.Versions.Binding++ },
		func(a *Authority) { a.Sponsor = "other" }, func(a *Authority) { a.Allowed.Read = nil },
	} {
		a := authority("east-agent")
		a.ExecutionReady = true
		a.BoundReviewer = "bob"
		change(&a)
		if _, err := s.Current(as(a), r.Proposal.Target); !errors.Is(err, ErrDenied) {
			t.Fatal("stale lease accepted", err)
		}
	}
	ctx := verified("east-agent")
	now := int64(1599)
	s.clock = func(*gorm.DB) (int64, error) { return now, nil }
	if _, err := s.Current(ctx, r.Proposal.Target); err != nil {
		t.Fatal(err)
	}
	now = 1600
	if _, err := s.Current(ctx, r.Proposal.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("deadline ignored")
	}
	now = 1400
	if _, err := s.Current(ctx, r.Proposal.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("expiry resurrected")
	}
	got, err := s.Get(verified("bob"), r.ID)
	if err != nil || got.State != Expired || got.Version != 4 {
		t.Fatalf("missing expiry observation: %v", err)
	}
}

func TestActivationRollbackAndFutureStart(t *testing.T) {
	s := fixture(t)
	p := proposal()
	p.ValidFrom = 1200
	r, err := s.Submit(verified("alice"), p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Review(verified("bob"), r.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Activate(verified("bob"), r.ID, 2); !errors.Is(err, ErrConflict) {
		t.Fatal("early activation")
	}
	s.clock = func(*gorm.DB) (int64, error) { return 1200, nil }
	if err := s.db.Exec("CREATE TRIGGER reject_activation BEFORE INSERT ON df_access_review_events WHEN NEW.state='active' BEGIN SELECT RAISE(ABORT,'test'); END").Error; err != nil {
		t.Fatal(err)
	}
	if _, err = s.Activate(verified("bob"), r.ID, 2); !errors.Is(err, ErrUnavailable) {
		t.Fatal("audit event failure ignored")
	}
	if _, err = s.Current(verified("east-agent"), p.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("grant after rollback")
	}
	if check, err := s.Get(verified("alice"), r.ID); err != nil || check.State != ApprovedPendingPublication {
		t.Fatal("partial state committed")
	}
}

func concurrentActivation(t *testing.T, a, b *Store) {
	t.Helper()
	r := submit(t, a)
	if _, err := b.Review(verified("bob"), r.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func(s *Store) {
			<-start
			_, err := s.Activate(verified("bob"), r.ID, 2)
			results <- err
		}([]*Store{a, b}[i%2])
	}
	close(start)
	winners := 0
	for i := 0; i < 8; i++ {
		if err := <-results; err == nil {
			winners++
		} else if !errors.Is(err, ErrConflict) && !errors.Is(err, ErrUnavailable) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("activation winners %d", winners)
	}
	if _, err := a.Current(verified("east-agent"), r.Proposal.Target); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Revoke(verified("bob"), r.ID, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Current(verified("east-agent"), r.Proposal.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("other instance ignored revoke")
	}
	var n int64
	if err := a.db.Model(&event{}).Where("request_id = ?", r.ID).Count(&n).Error; err != nil || n != 4 {
		t.Fatal("event count", n)
	}
}

func TestIndependentStoresSerializeActivation(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "leases.db") + "?_journal_mode=WAL&_busy_timeout=5000"
	a, b := database(t, sqlite.Open(dsn)), database(t, sqlite.Open(dsn))
	if err := Migrate(a); err != nil {
		t.Fatal(err)
	}
	concurrentActivation(t, storeForTest(t, a), storeForTest(t, b))
}

func TestMissingActivationEvidenceBlocksDisplayAndReadButNotRevocation(t *testing.T) {
	s := fixture(t)
	r := activateForTest(t, s)
	if err := s.db.Where("request_id = ? AND version = ?", r.ID, r.Version).Delete(&event{}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(verified("bob"), r.ID); !errors.Is(err, ErrUnavailable) {
		t.Fatal("displayed unverified status", err)
	}
	if _, err := s.Current(verified("east-agent"), r.Proposal.Target); !errors.Is(err, ErrUnavailable) {
		t.Fatal("accepted unverified status", err)
	}
	if _, err := s.Revoke(verified("bob"), r.ID, r.Version); err != nil {
		t.Fatal(err)
	}
}

func TestDeadlineCrossedWhileCheckingEvidence(t *testing.T) {
	s := fixture(t)
	r := activateForTest(t, s)
	now := int64(1598)
	s.clock = func(*gorm.DB) (int64, error) { now++; return now, nil }
	if _, err := s.Current(verified("east-agent"), r.Proposal.Target); !errors.Is(err, ErrDenied) {
		t.Fatal("late read", err)
	}
}

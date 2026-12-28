package approval

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Lookup returns only the caller's currently configured slot. It does not
// enumerate historical purposes or reveal other tenants' request IDs.
func (s *Store) Lookup(ctx context.Context, target Target) (Request, error) {
	return s.transaction(ctx, func(tx *gorm.DB) (Request, error) {
		a, err := s.resolve(ctx, tx, target)
		if err != nil || a.Target != target || !a.ExecutionReady || a.Tenant != target.Tenant ||
			!(a.Actor == a.requester() || a.Actor == a.BoundReviewer && a.ReviewSeconds > 0) {
			return Request{}, ErrDenied
		}
		slot := slotKey(target)
		var r record
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("slot = ?", slot).Take(&r).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Request{}, nil
		}
		if err != nil {
			return Request{}, err
		}
		if r.Versions != a.Versions {
			return Request{}, nil
		}
		if r.Slot == nil || *r.Slot != slot || r.Proposal.Target != target || !r.Proposal.valid() || r.Deadline != r.Proposal.ExpiresAt ||
			!a.covers(r.Proposal) || a.requester() != r.Requester ||
			(r.State != Pending && r.State != ApprovedPendingPublication && r.State != Active) ||
			(r.State != Pending && r.Reviewer != a.BoundReviewer) {
			return Request{}, ErrUnavailable
		}
		now, err := s.clock(tx)
		if err != nil || now < r.SubmittedAt || now < r.ReviewedAt {
			return Request{}, ErrUnavailable
		}
		if now >= r.Deadline {
			return transition(tx, r, Expired, "", now)
		}
		if r.State == Active && !hasActivation(tx, r, now) {
			return Request{}, ErrUnavailable
		}
		return r.Request, nil
	})
}

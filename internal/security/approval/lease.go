package approval

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Lease intentionally omits the business purpose and the reviewer's identity.
// Never use it as a bearer credential or reuse it across response boundaries.
type Lease struct {
	RequestID string
	Version   int64
	Columns   Columns
	ExpiresAt int64
	CheckedAt int64
}

// Current resolves the beneficiary on the metadata primary. A matching
// approval without the activation event is not an executable lease.
func (s *Store) Current(ctx context.Context, target Target) (Lease, error) {
	var checked int64
	result, err := s.transaction(ctx, func(tx *gorm.DB) (Request, error) {
		a, err := s.resolve(ctx, tx, target)
		if err != nil || !a.ExecutionReady || a.Actor != target.Subject || a.Target != target || a.Tenant != target.Tenant {
			return Request{}, ErrDenied
		}
		slot := slotKey(target)
		var row record
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("slot = ?", slot).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Request{}, ErrDenied
		}
		if err != nil {
			return Request{}, err
		}
		p := row.Proposal
		if row.State != Active || !p.valid() || row.Deadline != p.ExpiresAt || p.Target != target ||
			row.Slot == nil || *row.Slot != slot || !a.covers(p) || row.Versions != a.Versions || row.Requester != a.requester() ||
			row.Reviewer != a.BoundReviewer || !key.MatchString(row.Reviewer) || row.Reviewer == row.Requester ||
			row.Reviewer == target.Subject || row.ReviewedAt < row.SubmittedAt {
			return Request{}, ErrDenied
		}
		var activated event
		if err := tx.Where("request_id = ? AND version = ?", row.ID, row.Version).Take(&activated).Error; err != nil ||
			activated.RequestID != row.ID || activated.Tenant != target.Tenant || activated.Actor != row.Reviewer ||
			activated.State != Active || activated.At < row.ReviewedAt || activated.At < p.ValidFrom || activated.At >= row.Deadline {
			return Request{}, ErrUnavailable
		}
		now, err := s.clock(tx)
		if err != nil || now < activated.At {
			return Request{}, ErrUnavailable
		}
		if now >= row.Deadline {
			// Commit the expiry observation before reporting the denial.
			return transition(tx, row, Expired, "", now)
		}
		checked = now
		return row.Request, nil
	})
	if err != nil {
		return Lease{}, err
	}
	if result.State != Active {
		return Lease{}, ErrDenied
	}
	return Lease{RequestID: result.ID, Version: result.Version, Columns: result.Proposal.Columns, ExpiresAt: result.Proposal.ExpiresAt, CheckedAt: checked}, nil
}

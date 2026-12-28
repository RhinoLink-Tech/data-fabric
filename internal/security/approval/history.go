package approval

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type AuditStep struct {
	Version int64  `json:"version"`
	State   State  `json:"state"`
	Actor   string `json:"actor,omitempty"`
	At      int64  `json:"at"`
}

type ReviewHistory struct {
	RequestID string      `json:"requestId"`
	SourceID  string      `json:"sourceId"`
	Subject   string      `json:"subject"`
	Schema    string      `json:"schema"`
	Table     string      `json:"table"`
	Scope     string      `json:"scope"`
	Read      []string    `json:"read"`
	Metadata  []string    `json:"metadata"`
	ExpiresAt int64       `json:"expiresAt"`
	Steps     []AuditStep `json:"steps"`
}

// History is a review journal, not an access grant. Only the tenant-scoped
// auditor route calls it. Exclude purposes, conditions and source credentials.
func (s *Store) History(ctx context.Context, tenant, id string) (ReviewHistory, error) {
	var out ReviewHistory
	if s == nil || !key.MatchString(tenant) || uuid.Validate(id) != nil {
		return out, ErrDenied
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row record
		err := tx.Where("id = ?", id).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrDenied
		}
		if err != nil {
			return ErrUnavailable
		}
		p := row.Proposal
		if row.ID != id || p.Target.Tenant != tenant {
			return ErrDenied
		}
		if !p.valid() || row.Version < 1 || row.Version > 4 {
			return ErrUnavailable
		}
		var steps []event
		if err := tx.Where("request_id = ? AND tenant = ?", id, tenant).Order("version ASC").Limit(5).Find(&steps).Error; err != nil || int64(len(steps)) != row.Version {
			return ErrUnavailable
		}
		out = ReviewHistory{
			RequestID: id, SourceID: p.Target.Source, Subject: p.Target.Subject,
			Scope: p.Target.RowScope, Schema: p.Target.Schema, Table: p.Target.Table,
			Read: p.Columns.Read, Metadata: p.Columns.Metadata, ExpiresAt: p.ExpiresAt,
		}
		for i, e := range steps {
			if e.RequestID != id || e.Tenant != tenant || e.Version != int64(i+1) || (i == 0 && e.State != Pending) ||
				(i == len(steps)-1 && e.State != row.State) {
				return ErrUnavailable
			}
			out.Steps = append(out.Steps, AuditStep{Version: e.Version, State: e.State, Actor: e.Actor, At: e.At})
		}
		return nil
	})
	if err != nil {
		return ReviewHistory{}, err
	}
	return out, nil
}

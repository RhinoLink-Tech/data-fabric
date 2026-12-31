package auditlog

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/middleware"
	"github.com/google/uuid"
	"gorm.io/gorm/clause"
)

// WriteGap is an observation by one access-event writer. It never contains
// request data, driver errors or an identity. RecoveredAt means a subsequent
// insert succeeded on the same writer/transport, not that evidence was replayed.
type WriteGap struct {
	ID             string     `json:"-" gorm:"type:char(36);primaryKey"`
	Transport      string     `json:"transport" gorm:"size:16;not null"`
	FailedWrites   int64      `json:"failedWrites" gorm:"not null"`
	FirstFailureAt time.Time  `json:"firstFailureAt" gorm:"not null"`
	LastFailureAt  time.Time  `json:"lastFailureAt" gorm:"not null;index"`
	RecoveredAt    *time.Time `json:"recoveredAt"`
}

func (WriteGap) TableName() string { return "audit_write_gaps" }

type GapPage struct {
	Gaps          []WriteGap `json:"gaps"`
	Truncated     bool       `json:"truncated"`
	RetentionDays int        `json:"retentionDays"`
}

const gapPageSize = 50

// Keep at most one pending summary per bounded transport. If the summary
// store is offline across multiple recoveries, coalesce the observations.
// Never block an event producer on summary I/O.
type gapTracker struct {
	flushMu sync.Mutex
	mu      sync.Mutex
	current map[string]trackedGap
}

type trackedGap struct {
	WriteGap
	dirty bool
}

func (t *gapTracker) observe(transport string, failed bool) {
	transport = middleware.AuditTransportLabel(transport)
	t.mu.Lock()
	defer t.mu.Unlock()
	gap, active := t.current[transport]
	if !failed && (!active || gap.RecoveredAt != nil) {
		return
	}
	now := time.Now().UTC()
	if !active {
		if t.current == nil {
			t.current = make(map[string]trackedGap)
		}
		gap.WriteGap = WriteGap{ID: uuid.NewString(), Transport: transport, FirstFailureAt: now}
	}
	if failed {
		gap.FailedWrites++
		gap.LastFailureAt = now
		gap.RecoveredAt = nil
	} else {
		gap.RecoveredAt = &now
	}
	gap.dirty = true
	t.current[transport] = gap
}

func (t *gapTracker) snapshot(cutoff time.Time) []WriteGap {
	t.mu.Lock()
	defer t.mu.Unlock()
	gaps := make([]WriteGap, 0, len(t.current))
	for transport, gap := range t.current {
		if gap.LastFailureAt.Before(cutoff) {
			delete(t.current, transport)
			continue
		}
		if gap.dirty {
			gaps = append(gaps, gap.WriteGap)
		}
	}
	return gaps
}

// FlushGaps retries only aggregate metadata, never the failed requests.
// Absolute counts and stable IDs make retries safe after an ambiguous commit.
func (s *Store) FlushGaps(ctx context.Context) error {
	t := &s.gaps
	t.flushMu.Lock()
	defer t.flushMu.Unlock()
	pending := t.snapshot(time.Now().UTC().AddDate(0, 0, -s.retentionDays))
	if len(pending) == 0 {
		return nil
	}
	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"failed_writes", "last_failure_at", "recovered_at"}),
	}).Create(&pending).Error
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, gap := range pending {
		if t.current[gap.Transport].WriteGap != gap {
			continue // newer observations arrived during the write
		}
		if gap.RecoveredAt == nil {
			t.current[gap.Transport] = trackedGap{WriteGap: gap}
		} else {
			delete(t.current, gap.Transport)
		}
	}
	return nil
}

// ListGaps combines recent persisted observations with this writer's snapshot.
// A failed read must not be reported as an empty history.
func (s *Store) ListGaps(ctx context.Context) (GapPage, error) {
	if s == nil || s.db == nil {
		return GapPage{}, fmt.Errorf("audit store is unavailable")
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -s.retentionDays)
	gaps := s.gaps.snapshot(cutoff)
	query := s.db.WithContext(ctx).Where("last_failure_at >= ?", cutoff)
	if len(gaps) > 0 {
		ids := make([]string, 0, len(gaps))
		for _, gap := range gaps {
			ids = append(ids, gap.ID)
		}
		query = query.Where("id NOT IN ?", ids)
	}
	var stored []WriteGap
	if err := query.Order("last_failure_at DESC, id DESC").Limit(gapPageSize + 1).Find(&stored).Error; err != nil {
		return GapPage{}, err
	}
	for _, gap := range stored {
		gap.Transport = middleware.AuditTransportLabel(gap.Transport)
		gap.FirstFailureAt = gap.FirstFailureAt.UTC()
		gap.LastFailureAt = gap.LastFailureAt.UTC()
		if gap.RecoveredAt != nil {
			recovered := gap.RecoveredAt.UTC()
			gap.RecoveredAt = &recovered
		}
		gaps = append(gaps, gap)
	}
	sort.Slice(gaps, func(i, j int) bool {
		if gaps[i].LastFailureAt.Equal(gaps[j].LastFailureAt) {
			return gaps[i].ID > gaps[j].ID
		}
		return gaps[i].LastFailureAt.After(gaps[j].LastFailureAt)
	})
	truncated := len(gaps) > gapPageSize
	if truncated {
		gaps = gaps[:gapPageSize]
	}
	return GapPage{Gaps: gaps, Truncated: truncated, RetentionDays: s.retentionDays}, nil
}

// Recheck the cutoff during deletion in case another writer refreshed a
// long-running incident since the batch was selected.
func (s *Store) pruneGaps(ctx context.Context, cutoff time.Time) error {
	db := s.db.WithContext(ctx)
	for {
		var ids []string
		if err := db.Model(&WriteGap{}).Where("last_failure_at < ?", cutoff).
			Order("last_failure_at ASC, id ASC").Limit(1000).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		result := db.Where("id IN ? AND last_failure_at < ?", ids, cutoff).Delete(&WriteGap{})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
	}
}

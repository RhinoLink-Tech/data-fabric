package approval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type record struct {
	Request  `gorm:"embedded"`
	Versions `gorm:"embedded;embeddedPrefix:generation_"`
	// NULL for terminal rows. A unique non-null slot prevents overlapping
	// requests for one subject and relation, even on different row scopes.
	Slot     *string `gorm:"size:64;uniqueIndex"`
	Deadline int64   `gorm:"not null"`
}

func (record) TableName() string { return "df_access_requests" }

type event struct {
	RequestID     string `gorm:"size:36;primaryKey"`
	Version       int64  `gorm:"primaryKey;autoIncrement:false"`
	Tenant, Actor string `gorm:"size:255;not null"`
	State         State  `gorm:"size:40;not null"`
	At            int64  `gorm:"not null"`
}

func (event) TableName() string { return "df_access_review_events" }

// Migrate is explicit. Only opt-in gateway startup calls it. New never migrates.
func Migrate(db *gorm.DB) error {
	if !supported(db) {
		return ErrUnavailable
	}
	if db.Dialector.Name() == "sqlite" {
		if err := db.AutoMigrate(&record{}, &event{}); err != nil {
			return ErrUnavailable
		}
		return nil
	}
	// On repeated MySQL migrations GORM can mistake a unique index for a
	// differently named constraint. Create absent tables only. Check existing
	// columns, transactional engines and complete keys without altering them.
	for _, model := range []any{&record{}, &event{}} {
		if !db.Migrator().HasTable(model) {
			if err := db.Set("gorm:table_options", "ENGINE=InnoDB").Migrator().CreateTable(model); err != nil {
				return ErrUnavailable
			}
		}
	}
	return verifyMySQL(db)
}

func verifyMySQL(db *gorm.DB) error {
	requests, events := record{}.TableName(), event{}.TableName()
	var n int64
	if err := db.Raw("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME IN (?, ?) AND ENGINE = 'InnoDB'",
		requests, events).Scan(&n).Error; err != nil || n != 2 {
		return ErrUnavailable
	}
	for _, model := range []any{&record{}, &event{}} {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model); err != nil {
			return ErrUnavailable
		}
		if err := db.Raw("SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=? AND COLUMN_NAME IN ?",
			stmt.Schema.Table, stmt.Schema.DBNames).Scan(&n).Error; err != nil || n != int64(len(stmt.Schema.DBNames)) {
			return ErrUnavailable
		}
	}
	const keys = `SELECT COUNT(*) FROM (
		SELECT TABLE_NAME, INDEX_NAME, GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX) AS cols
		FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME IN (?, ?) AND NON_UNIQUE=0
		GROUP BY TABLE_NAME, INDEX_NAME
		HAVING MAX(COALESCE(SUB_PART,0))=0 AND COUNT(COLUMN_NAME)=COUNT(*)
	) AS full_keys WHERE (TABLE_NAME=? AND INDEX_NAME='PRIMARY' AND cols='id')
		OR (TABLE_NAME=? AND INDEX_NAME=? AND cols='slot')
		OR (TABLE_NAME=? AND INDEX_NAME='PRIMARY' AND cols='request_id,version')`
	if err := db.Raw(keys, requests, events, requests, requests, db.NamingStrategy.IndexName(requests, "Slot"), events).Scan(&n).Error; err != nil || n != 3 {
		return ErrUnavailable
	}
	return nil
}

type Store struct {
	db      *gorm.DB
	resolve Resolve
	clock   func(*gorm.DB) (int64, error)
}

func supported(db *gorm.DB) bool {
	return db != nil && db.Dialector != nil &&
		(db.Dialector.Name() == "mysql" || db.Dialector.Name() == "sqlite")
}

func New(db *gorm.DB, resolve Resolve) (*Store, error) {
	if !supported(db) || resolve == nil {
		return nil, ErrUnavailable
	}
	if db.Dialector.Name() == "mysql" && verifyMySQL(db) != nil {
		return nil, ErrUnavailable
	}
	// Request purposes and projections are protected data. Never log the SQL
	// with interpolated arguments, even on a failed operation.
	return &Store{db: db.Session(&gorm.Session{Logger: logger.Discard}), resolve: resolve, clock: primaryTime}, nil
}

func primaryTime(tx *gorm.DB) (int64, error) {
	stmt := "SELECT UNIX_TIMESTAMP()"
	if tx.Dialector.Name() == "sqlite" {
		stmt = "SELECT CAST(strftime('%s','now') AS INTEGER)"
	}
	var now int64
	if err := tx.Raw(stmt).Scan(&now).Error; err != nil || now <= 0 {
		return 0, ErrUnavailable
	}
	return now, nil
}

func slotKey(t Target) string {
	b, _ := json.Marshal([]string{t.Tenant, t.Kind, t.Subject, t.Source, t.Schema, t.Table})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *Store) transaction(ctx context.Context, f func(*gorm.DB) (Request, error)) (Request, error) {
	if s == nil || s.db == nil || s.resolve == nil || s.clock == nil {
		return Request{}, ErrUnavailable
	}
	var result Request
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = f(tx)
		return err
	})
	if err != nil {
		switch err {
		case ErrInvalid, ErrDenied, ErrConflict:
			return Request{}, err
		default:
			return Request{}, ErrUnavailable
		}
	}
	return result, nil
}

func logEvent(tx *gorm.DB, r Request, actor string, now int64) error {
	return tx.Create(&event{RequestID: r.ID, Version: r.Version, Tenant: r.Proposal.Target.Tenant,
		Actor: actor, State: r.State, At: now}).Error
}

// Submit freezes the proposal. Actor, sponsor and resource versions are
// rederived inside the transaction and cannot be supplied by the applicant.
func (s *Store) Submit(ctx context.Context, p Proposal) (Request, error) {
	if !p.valid() {
		return Request{}, ErrInvalid
	}
	return s.transaction(ctx, func(tx *gorm.DB) (Request, error) {
		a, err := s.resolve(ctx, tx, p.Target)
		if err != nil || !a.covers(p) || a.Actor != a.requester() {
			return Request{}, ErrDenied
		}
		now, err := s.clock(tx)
		if err != nil || now <= 0 {
			return Request{}, ErrUnavailable
		}
		if now >= p.ExpiresAt {
			return Request{}, ErrInvalid
		}
		slot := slotKey(p.Target)
		var prior record
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("slot = ?", slot).Take(&prior).Error
		switch {
		case err == nil:
			if prior.Deadline != prior.Proposal.ExpiresAt || slotKey(prior.Proposal.Target) != slot {
				return Request{}, ErrUnavailable
			}
			terminal := Expired
			if now < prior.Deadline {
				// Only the current requester can retire a stale generation.
				// A different row scope cannot steal a live relation slot.
				if prior.Versions == a.Versions || (prior.Proposal.Target != p.Target && prior.Versions.Binding == a.Versions.Binding) {
					return Request{}, ErrConflict
				}
				terminal = Revoked
			}
			if _, err := transition(tx, prior, terminal, a.Actor, now); err != nil {
				return Request{}, err
			}
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return Request{}, err
		}
		r := record{Slot: &slot, Versions: a.Versions, Deadline: p.ExpiresAt, Request: Request{
			ID: uuid.NewString(), Version: 1, Proposal: p, Requester: a.Actor, State: Pending, SubmittedAt: now,
		}}
		if err := tx.Create(&r).Error; err != nil {
			return Request{}, err
		}
		if err := logEvent(tx, r.Request, a.Actor, now); err != nil {
			return Request{}, err
		}
		return s.beforeCommit(tx, r.Request, now)
	})
}

// Review only accepts the version and decision. Changing any field of the
// submitted scope or its lifetime requires a new request.
func (s *Store) Review(ctx context.Context, id string, version int64, approve bool) (Request, error) {
	to := Rejected
	if approve {
		to = ApprovedPendingPublication
	}
	return s.access(ctx, id, version, to)
}

// Withdraw cancels a pending request or a decision awaiting publication.
// Call Revoke to close a published grant.
func (s *Store) Withdraw(ctx context.Context, id string, version int64) (Request, error) {
	return s.access(ctx, id, version, Withdrawn)
}

// Activate makes the reviewed scope eligible for live execution checks.
// A pending approval is never sufficient, even after the requested start.
func (s *Store) Activate(ctx context.Context, id string, version int64) (Request, error) {
	return s.access(ctx, id, version, Active)
}

// Revoke closes the slot and journals the transition in the same transaction.
func (s *Store) Revoke(ctx context.Context, id string, version int64) (Request, error) {
	return s.access(ctx, id, version, Revoked)
}

func (s *Store) Get(ctx context.Context, id string) (Request, error) {
	return s.access(ctx, id, 0, "")
}

func (s *Store) access(ctx context.Context, id string, version int64, to State) (Request, error) {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return Request{}, ErrDenied
	}
	return s.transaction(ctx, func(tx *gorm.DB) (Request, error) {
		var r record
		err := tx.Where("id = ?", id).Take(&r).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && r.ID != id) {
			return Request{}, ErrDenied
		}
		if err != nil {
			return Request{}, err
		}
		if !r.Proposal.valid() || r.Deadline != r.Proposal.ExpiresAt {
			return Request{}, ErrUnavailable
		}
		a, err := s.resolve(ctx, tx, r.Proposal.Target)
		if err != nil || !a.covers(r.Proposal) || a.Versions != r.Versions || a.requester() != r.Requester {
			return Request{}, ErrDenied
		}
		own := a.Actor == r.Requester
		if !a.canReview(r.Request) && !(own && (to == "" || to == Withdrawn || to == Revoked)) {
			return Request{}, ErrDenied
		}
		now, err := s.clock(tx)
		if err != nil || now < r.SubmittedAt {
			return Request{}, ErrUnavailable
		}
		if r.State == Pending || r.State == ApprovedPendingPublication || r.State == Active {
			if r.Slot == nil || *r.Slot != slotKey(r.Proposal.Target) {
				return Request{}, ErrUnavailable
			}
			if now >= r.Deadline {
				if to != "" {
					return Request{}, ErrConflict
				}
				return transition(tx, r, Expired, "", now)
			}
		}
		if to == "" {
			if r.State == Active && !hasActivation(tx, r, now) {
				return Request{}, ErrUnavailable
			}
			if r.State == Active && (!a.ExecutionReady || r.Reviewer != a.BoundReviewer || now < r.Proposal.ValidFrom || now < r.ReviewedAt) {
				return Request{}, ErrDenied
			}
			return r.Request, nil
		}
		if version != r.Version {
			return Request{}, ErrConflict
		}
		switch to {
		case Active:
			if r.State != ApprovedPendingPublication || now < r.Proposal.ValidFrom || now < r.ReviewedAt {
				return Request{}, ErrConflict
			}
			if !a.ExecutionReady || a.Actor != r.Reviewer || a.BoundReviewer != r.Reviewer {
				return Request{}, ErrDenied
			}
		case Revoked:
			if r.State != Active {
				return Request{}, ErrConflict
			}
		case Withdrawn:
			if r.State != Pending && r.State != ApprovedPendingPublication {
				return Request{}, ErrConflict
			}
		case Rejected, ApprovedPendingPublication:
			if r.State != Pending {
				return Request{}, ErrConflict
			}
		default:
			return Request{}, ErrInvalid
		}
		decision, err := transition(tx, r, to, a.Actor, now)
		if err != nil {
			return Request{}, err
		}
		return s.beforeCommit(tx, decision, now)
	})
}

// Row locks or a slow event write can outlive the requested window. This
// guards the transition only. The publisher and gateway must independently
// check the deadline even after a successful commit.
func (s *Store) beforeCommit(tx *gorm.DB, r Request, started int64) (Request, error) {
	now, err := s.clock(tx)
	if err != nil || now < started {
		return Request{}, ErrUnavailable
	}
	if now >= r.Proposal.ExpiresAt {
		return Request{}, ErrConflict
	}
	return r, nil
}

// The event and the conditional update must both commit. A stale reviewer
// cannot overwrite an earlier decision, even across independent Store instances.
func transition(tx *gorm.DB, r record, to State, actor string, now int64) (Request, error) {
	updates := map[string]any{"state": to, "version": r.Version + 1}
	if to == Rejected || to == ApprovedPendingPublication {
		updates["reviewer"], updates["reviewed_at"] = actor, now
		r.Reviewer, r.ReviewedAt = actor, now
	}
	if to != ApprovedPendingPublication && to != Active {
		updates["slot"] = nil
	}
	result := tx.Model(&record{}).Where("id = ? AND version = ? AND state = ? AND slot IS NOT NULL", r.ID, r.Version, r.State).Updates(updates)
	if result.Error != nil {
		return Request{}, result.Error
	}
	if result.RowsAffected != 1 {
		return Request{}, ErrConflict
	}
	r.State, r.Version = to, r.Version+1
	return r.Request, logEvent(tx, r.Request, actor, now)
}

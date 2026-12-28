// Package approval records immutable access requests and the independent
// review of each request. An active lease is only one requirement for a read.
// Gateways must also enforce the exact policy and underlying source boundary.
package approval

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
)

var (
	ErrInvalid     = errors.New("invalid access request")
	ErrDenied      = errors.New("access request not found or permission denied")
	ErrConflict    = errors.New("access request has changed or is already open")
	ErrUnavailable = errors.New("access review unavailable")
)

type State string

const (
	Pending                    State = "pending"
	ApprovedPendingPublication State = "approved_pending_publication"
	Rejected                   State = "rejected"
	Withdrawn                  State = "withdrawn"
	Expired                    State = "expired"
	Active                     State = "active"
	Revoked                    State = "revoked"
)

// Target identifies an exact registered binding. RowScope is a server-known
// identifier, never an SQL predicate. Member and application IDs must be
// distinct in the tenant's canonical namespace.
type Target struct {
	Tenant, Kind, Subject           string
	Source, Schema, Table, RowScope string
}

// Columns requires both lists. [] disables one operation, nil is invalid.
type Columns struct {
	Read, Metadata []string
}

type Proposal struct {
	Target  Target
	Columns Columns
	Purpose string
	// UTC Unix seconds, [ValidFrom, ExpiresAt).
	ValidFrom, ExpiresAt int64
}

// Versions identify the current subject, source and proven row binding.
// Disabling and re-enabling a resource must advance its generation.
type Versions struct {
	Subject, Source, Binding int64
}

// Authority is trusted server state for a specific target, never a client DTO.
// Actor is an authenticated human member. A registered sponsor requests on
// behalf of an application. ReviewSeconds is zero for non-reviewers. Allowed
// caps the applicant's request or the reviewer's authority on this target.
type Authority struct {
	Actor, Tenant, Sponsor string
	Target                 Target
	Versions               Versions
	Allowed                Columns
	ReviewSeconds          int64
	// The resolver supplies these after verifying current execution bindings.
	// They are never accepted from the party submitting a proposal.
	ExecutionReady bool
	BoundReviewer  string
}

// Resolve must derive the authenticated actor from ctx and lock/recheck the
// relevant active identity, sponsorship, source and scope records on tx.
// It must reject unresolved principals, non-human actors and stale bindings.
type Resolve func(ctx context.Context, tx *gorm.DB, target Target) (Authority, error)

type Request struct {
	ID                      string `gorm:"size:36;primaryKey"`
	Version                 int64
	Proposal                Proposal `gorm:"serializer:json;type:longtext;not null"`
	Requester, Reviewer     string   `gorm:"size:255;not null"`
	State                   State    `gorm:"size:40;not null"`
	SubmittedAt, ReviewedAt int64
}

var (
	key        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_|@.:-]{0,254}$`)
	identifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)
)

func validColumns(names []string) bool {
	if names == nil || len(names) > 1024 {
		return false
	}
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if !identifier.MatchString(n) || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}

func (p Proposal) valid() bool {
	t := p.Target
	return (t.Kind == "member" || t.Kind == "application") &&
		key.MatchString(t.Tenant) && key.MatchString(t.Subject) && key.MatchString(t.Source) &&
		key.MatchString(t.RowScope) && identifier.MatchString(t.Schema) && identifier.MatchString(t.Table) &&
		validColumns(p.Columns.Read) && validColumns(p.Columns.Metadata) &&
		len(p.Columns.Read)+len(p.Columns.Metadata) > 0 &&
		strings.TrimSpace(p.Purpose) != "" && len(p.Purpose) <= 1024 &&
		utf8.ValidString(p.Purpose) && strings.IndexFunc(p.Purpose, unicode.IsControl) < 0 &&
		p.ValidFrom > 0 && p.ExpiresAt > p.ValidFrom
}

func subset(names, allowed []string) bool {
	for _, n := range names {
		if !slices.Contains(allowed, n) {
			return false
		}
	}
	return true
}

func (a Authority) covers(p Proposal) bool {
	v := a.Versions
	return a.Target == p.Target && key.MatchString(a.Actor) && a.Tenant == p.Target.Tenant &&
		v.Subject > 0 && v.Source > 0 && v.Binding > 0 &&
		subset(p.Columns.Read, a.Allowed.Read) && subset(p.Columns.Metadata, a.Allowed.Metadata) &&
		((p.Target.Kind == "member" && a.Sponsor == "") ||
			(p.Target.Kind == "application" && key.MatchString(a.Sponsor) && a.Sponsor != p.Target.Subject))
}

func (a Authority) requester() string {
	if a.Target.Kind == "member" {
		return a.Target.Subject
	}
	return a.Sponsor
}

func (a Authority) canReview(r Request) bool {
	return (a.BoundReviewer == "" || a.Actor == a.BoundReviewer) && a.Actor != r.Requester && a.Actor != r.Proposal.Target.Subject &&
		a.Actor != a.Sponsor && a.ReviewSeconds >= r.Proposal.ExpiresAt-r.Proposal.ValidFrom
}

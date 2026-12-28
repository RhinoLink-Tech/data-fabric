package security

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ApprovalPolicy reserves a source for reviewed, time-limited access.
// Generation is assigned by the publisher, including on historical replay.
// An empty binding list closes the source without losing this designation.
type ApprovalPolicy struct {
	Generation int64             `mapstructure:"generation" json:"generation,omitempty"`
	Bindings   []ApprovalBinding `mapstructure:"bindings" json:"bindings"`
}

// Each named binding is a maximum, not a permanent user grant. The preview
// accepts one exact relation per principal on a source.
type ApprovalBinding struct {
	Name           string          `mapstructure:"name" json:"name"`
	Kind           string          `mapstructure:"kind" json:"kind"`
	Sponsor        string          `mapstructure:"sponsor" json:"sponsor,omitempty"`
	Reviewer       string          `mapstructure:"reviewer" json:"reviewer"`
	SubjectVersion int64           `mapstructure:"subject_version" json:"subject_version"`
	MaxSeconds     int64           `mapstructure:"max_seconds" json:"max_seconds"`
	Rule           TableAccessRule `mapstructure:"rule" json:"rule"`
}

var approvalKey = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_|@.:-]{0,254}$")

func (b ApprovalBinding) Target(sourceID string) approval.Target {
	r := b.Rule
	return approval.Target{Tenant: r.TenantID, Kind: b.Kind, Subject: r.UserID, Source: sourceID,
		Schema: r.Read[0].Schema, Table: r.Read[0].Table, RowScope: b.Name}
}

func (p DataSourceTablePolicy) validateApproval(id string) error {
	if p.Approval == nil {
		return nil
	}
	if len(p.Rules) != 0 || len(p.RowRules) != 0 || p.AdminOverride || !approvalKey.MatchString(id) {
		return fmt.Errorf("approval sources cannot contain standing grants or administrator overrides")
	}
	seen := map[[2]string]bool{}
	for _, b := range p.Approval.Bindings {
		r := b.Rule
		if !approvalKey.MatchString(b.Name) || !approvalKey.MatchString(r.TenantID) || !approvalKey.MatchString(r.UserID) ||
			!approvalKey.MatchString(b.Reviewer) || b.Reviewer == r.UserID || b.Reviewer == b.Sponsor ||
			b.SubjectVersion <= 0 || b.MaxSeconds < 1 || b.MaxSeconds > 86400 ||
			!(b.Kind == "member" && b.Sponsor == "" || b.Kind == "application" && approvalKey.MatchString(b.Sponsor) && b.Sponsor != r.UserID) {
			return fmt.Errorf("invalid approval beneficiary, reviewer or duration")
		}
		key := [2]string{r.TenantID, r.UserID}
		if seen[key] {
			return fmt.Errorf("duplicate approval beneficiary on source")
		}
		seen[key] = true
		if err := (DataSourceTablePolicy{RowRules: []TableAccessRule{r}}).validateRows(); err != nil {
			return err
		}
	}
	return nil
}

func (m *TablePolicyManager) validateApprovalChange(ctx context.Context, policy TableAuthorizationConfig) error {
	if m == nil || m.authorizer == nil {
		for _, p := range policy.DataSources {
			if p.Approval != nil {
				return ErrTablePolicyInvalid
			}
		}
		return nil
	}
	old := m.CurrentSnapshot().Config.DataSources
	for id, p := range old {
		if p.Approval != nil && policy.DataSources[id].Approval == nil {
			return fmt.Errorf("%w: keep an empty approval binding list to close a managed source", ErrTablePolicyInvalid)
		}
	}
	for id, p := range policy.DataSources {
		if p.Approval == nil {
			continue
		}
		a := m.authorizer
		if a.leases == nil || a.rowSource == nil {
			return fmt.Errorf("%w: approval service unavailable", ErrTablePolicyInvalid)
		}
		prior := old[id]
		if prior.AdminOverride || len(prior.accessRules()) > 0 {
			return fmt.Errorf("%w: remove standing permissions before enrollment", ErrTablePolicyInvalid)
		}
		if len(p.Approval.Bindings) == 0 || prior.Approval != nil && reflect.DeepEqual(p.Approval.Bindings, prior.Approval.Bindings) {
			continue
		}
		ds, err := a.rowSource(ctx, id)
		if err != nil || ds == nil || ds.ID != id || ds.SharedReadOnly || ds.Status != model.DataSourceStatusActive ||
			!slices.Contains(RowFilterSources(), ds.Type) {
			return fmt.Errorf("%w: invalid approval source", ErrTablePolicyInvalid)
		}
		for _, b := range p.Approval.Bindings {
			if b.Rule.TenantID != ds.TenantID {
				return fmt.Errorf("%w: registration tenant mismatch", ErrTablePolicyInvalid)
			}
		}
	}
	return nil
}

// Never accept externally supplied generations, even on the initial seed.
func stampApprovals(policy TableAuthorizationConfig, current *TableAuthorizationSnapshot, revision int64) TableAuthorizationConfig {
	policy.DataSources = maps.Clone(policy.DataSources)
	for id, p := range policy.DataSources {
		if p.Approval == nil {
			continue
		}
		cp := *p.Approval
		cp.Generation = revision
		if current != nil {
			if previous := current.Config.DataSources[id].Approval; previous != nil && reflect.DeepEqual(previous.Bindings, cp.Bindings) {
				cp.Generation = max(1, previous.Generation)
			}
		}
		p.Approval = &cp
		policy.DataSources[id] = p
	}
	return policy
}

type approvalActorKey struct{}
type approvalActor struct {
	caller                    Caller
	runtime                   bool
	generation, sourceVersion int64
	requestedSeconds          int64
	kind                      model.DatabaseType
}

// WithApprovalActor is used only after authenticating the management token.
func WithApprovalActor(ctx context.Context, c *Caller) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, approvalActorKey{}, approvalActor{caller: *c})
}

// WithExpectedBinding pins a submission to the reviewed catalogue entry.
// It can only narrow authority. The primary independently checks the template.
func WithExpectedBinding(ctx context.Context, generation, seconds int64) context.Context {
	actor, _ := ctx.Value(approvalActorKey{}).(approvalActor)
	actor.generation = generation
	actor.requestedSeconds = seconds
	return context.WithValue(ctx, approvalActorKey{}, actor)
}

func (m *TablePolicyManager) AccessRequests() *approval.Store {
	if m == nil || m.authorizer == nil {
		return nil
	}
	return m.authorizer.leases
}

// EnableAccessApprovals is called once at startup, before serving requests,
// only in installations explicitly opting in to the additional tables.
func (m *TablePolicyManager) EnableAccessApprovals() error {
	if m == nil || m.authorizer == nil || m.authorizer.rowSource == nil {
		return approval.ErrUnavailable
	}
	if err := approval.Migrate(m.db); err != nil {
		return err
	}
	store, err := approval.New(m.db, m.resolveAuthority)
	if err != nil {
		return err
	}
	m.authorizer.leases = store
	return nil
}

// Use the same primary transaction as the decision or lease check. Never
// use the local snapshot alone to authorize a write or a buffered response.
func (m *TablePolicyManager) resolveAuthority(ctx context.Context, tx *gorm.DB, t approval.Target) (approval.Authority, error) {
	deny := approval.Authority{}
	actor, ok := ctx.Value(approvalActorKey{}).(approvalActor)
	c := actor.caller
	if !ok || c.TenantID != t.Tenant || c.UserID == SystemUserID || !approvalKey.MatchString(c.UserID) {
		return deny, approval.ErrDenied
	}
	var head tablePolicyHead
	var version tablePolicyVersion
	lock := clause.Locking{Strength: "SHARE"}
	if err := tx.Clauses(lock).First(&head, tablePolicyHeadID).Error; err != nil {
		return deny, approval.ErrUnavailable
	}
	local := m.authorizer.current.Load()
	if local == nil || m.authorizer.isStale(time.Now()) || local.Revision != strconv.FormatInt(head.Revision, 10) {
		return deny, approval.ErrDenied
	}
	if err := tx.First(&version, head.Revision).Error; err != nil {
		return deny, approval.ErrUnavailable
	}
	var config TableAuthorizationConfig
	if json.Unmarshal([]byte(version.ConfigJSON), &config) != nil || !config.Enabled {
		return deny, approval.ErrUnavailable
	}
	source := config.DataSources[t.Source]
	p := source.Approval
	if p == nil || source.validateApproval(t.Source) != nil || !reflect.DeepEqual(local.Config.DataSources[t.Source].Approval, p) {
		return deny, approval.ErrDenied
	}
	var ds model.DataSource
	if err := tx.Clauses(lock).Select("id", "type", "tenant_id", "shared_read_only", "status", "updated_at").Where("id = ?", t.Source).Take(&ds).Error; err != nil ||
		ds.ID != t.Source || ds.Status != model.DataSourceStatusActive || ds.SharedReadOnly || ds.TenantID != t.Tenant || ds.UpdatedAt.IsZero() ||
		!slices.Contains(RowFilterSources(), ds.Type) {
		return deny, approval.ErrDenied
	}
	if actor.runtime && (actor.generation != max(1, p.Generation) || actor.sourceVersion != ds.UpdatedAt.UnixNano() || actor.kind != ds.Type) {
		return deny, approval.ErrDenied
	}
	for _, b := range p.Bindings {
		if b.Target(t.Source) != t {
			continue
		}
		if !actor.runtime && actor.generation > 0 && (actor.generation != max(1, p.Generation) || actor.requestedSeconds < 1 || actor.requestedSeconds > b.MaxSeconds) {
			return deny, approval.ErrDenied
		}
		var review int64
		if !actor.runtime {
			if c.UserID == b.Reviewer && CallerHasRole(c.Roles, "access_reviewer") {
				review = b.MaxSeconds
			} else if !CallerHasRole(c.Roles, "access_requester") {
				return deny, approval.ErrDenied
			}
		}
		cols := approval.Columns{Read: b.Rule.Read[0].Columns, Metadata: []string{}}
		if len(b.Rule.Metadata) > 0 {
			cols.Metadata = b.Rule.Metadata[0].Columns
		}
		return approval.Authority{Actor: c.UserID, Tenant: t.Tenant, Sponsor: b.Sponsor, Target: t, Allowed: cols,
			Versions:      approval.Versions{Subject: b.SubjectVersion, Source: ds.UpdatedAt.UnixNano(), Binding: max(1, p.Generation)},
			ReviewSeconds: review, ExecutionReady: true, BoundReviewer: b.Reviewer}, nil
	}
	return deny, approval.ErrDenied
}

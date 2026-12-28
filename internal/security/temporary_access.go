package security

import (
	"context"
	"maps"
	"reflect"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
)

type leaseKey struct{}

// AccessCheck is scoped to one response. It contains no credential. A stream
// may pass it to its bounded first-page reader, never to another principal.
type AccessCheck struct {
	store  *approval.Store
	actor  approvalActor
	target approval.Target
	lease  approval.Lease
}

func leaseID(ctx context.Context) string {
	if ctx != nil {
		if check, ok := ctx.Value(leaseKey{}).(*AccessCheck); ok {
			return check.lease.RequestID
		}
	}
	return ""
}

// Confirm must run after the last database read, before returning a buffered
// result (including empty pages, metadata or just a count).
func (check *AccessCheck) Confirm(ctx context.Context) error {
	if check == nil {
		return nil
	}
	current, err := check.store.Current(context.WithValue(ctx, approvalActorKey{}, check.actor), check.target)
	if err != nil || current.RequestID != check.lease.RequestID || current.Version != check.lease.Version ||
		current.ExpiresAt != check.lease.ExpiresAt || current.CheckedAt < check.lease.CheckedAt ||
		!reflect.DeepEqual(current.Columns, check.lease.Columns) {
		return ErrTableAccessDenied
	}
	return nil
}

// BindAccess intersects a primary-backed lease with an already-published
// maximum. No projection is written to the global or versioned policy.
func (a *TableAuthorizer) BindAccess(ctx context.Context, caller *Caller, ds *model.DataSource) (context.Context, *AccessCheck, error) {
	ctx = a.PinRequest(ctx)
	snapshot, stale := a.activePolicy(ctx)
	if snapshot == nil || ds == nil {
		return ctx, nil, nil
	}
	source := snapshot.Config.DataSources[ds.ID]
	if source.Approval == nil {
		return ctx, nil, nil
	}
	if stale || !snapshot.Config.Enabled || caller == nil || a.leases == nil || !caller.CanRead(ds) ||
		caller.TenantID != ds.TenantID || ds.Status != model.DataSourceStatusActive || ds.SharedReadOnly ||
		source.validateApproval(ds.ID) != nil {
		return ctx, nil, ErrTableAccessDenied
	}
	for _, b := range source.Approval.Bindings {
		if b.Rule.UserID != caller.UserID || b.Rule.TenantID != caller.TenantID {
			continue
		}
		actor := approvalActor{caller: *caller, runtime: true, generation: max(1, source.Approval.Generation),
			sourceVersion: ds.UpdatedAt.UnixNano(), kind: ds.Type}
		target := b.Target(ds.ID)
		lease, err := a.leases.Current(context.WithValue(ctx, approvalActorKey{}, actor), target)
		if err != nil || len(lease.Columns.Read) == 0 {
			return ctx, nil, ErrTableAccessDenied
		}
		RecordAccessBinding(ctx, lease.RequestID, ds.ID)
		rule := b.Rule
		projection := rule.Read[0]
		projection.Columns = lease.Columns.Read
		rule.Read = []TableScope{projection}
		rule.Metadata = nil
		if len(lease.Columns.Metadata) > 0 {
			metadata := projection
			metadata.Columns = lease.Columns.Metadata
			rule.Metadata = []TableScope{metadata}
		}
		scoped := *snapshot
		scoped.Config.DataSources = maps.Clone(snapshot.Config.DataSources)
		scoped.Config.DataSources[ds.ID] = DataSourceTablePolicy{RowRules: []TableAccessRule{rule}}
		check := &AccessCheck{store: a.leases, actor: actor, target: target, lease: lease}
		ctx = context.WithValue(ctx, tablePolicyRequestContextKey{}, pinnedTablePolicy{snapshot: &scoped})
		ctx = context.WithValue(ctx, leaseKey{}, check)
		return ctx, check, nil
	}
	return ctx, nil, ErrTableAccessDenied
}

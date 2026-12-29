package security

import (
	"context"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
)

// AccessRequestView keeps REST and MCP on the same public request representation.
func AccessRequestView(result approval.Request) map[string]any {
	p := result.Proposal
	return map[string]any{"id": result.ID, "version": result.Version, "state": result.State,
		"requester": result.Requester, "reviewer": result.Reviewer, "submitted_at": result.SubmittedAt,
		"reviewed_at": result.ReviewedAt, "tenant_id": p.Target.Tenant, "source_id": p.Target.Source,
		"subject": p.Target.Subject, "kind": p.Target.Kind, "schema": p.Target.Schema, "table": p.Target.Table,
		"row_scope": p.Target.RowScope, "read": p.Columns.Read, "metadata": p.Columns.Metadata, "purpose": p.Purpose,
		"valid_from": p.ValidFrom, "expires_at": p.ExpiresAt}
}

// AccessCatalog lists assigned scopes, never the source policy or filter values.
func (m *TablePolicyManager) AccessCatalog(ctx context.Context, caller *Caller) (map[string]any, error) {
	if m.AccessRequests() == nil || caller == nil || caller.UserID == "" || caller.TenantID == "" || caller.UserID == SystemUserID {
		return nil, approval.ErrDenied
	}
	ctx = WithApprovalActor(ctx, caller)
	snapshot := m.CurrentSnapshot()
	options := make([]map[string]any, 0)
	for id, source := range snapshot.Config.DataSources {
		if source.Approval == nil {
			continue
		}
		for _, b := range source.Approval.Bindings {
			target := b.Target(id)
			if target.Tenant != caller.TenantID {
				continue
			}
			sponsor := b.Sponsor
			if target.Kind == "member" {
				sponsor = target.Subject
			}
			review := b.Reviewer == caller.UserID && CallerHasRole(caller.Roles, "access_reviewer")
			request := sponsor == caller.UserID && CallerHasRole(caller.Roles, "access_requester")
			if !review && !request {
				continue
			}
			if len(options) >= 100 {
				return nil, approval.ErrUnavailable
			}
			current, err := m.AccessRequests().Lookup(ctx, target)
			if err != nil {
				return nil, err
			}
			metadata := []string{}
			if len(b.Rule.Metadata) > 0 {
				metadata = b.Rule.Metadata[0].Columns
			}
			option := map[string]any{"generation": max(1, source.Approval.Generation), "source_id": id, "kind": target.Kind, "subject": target.Subject, "tenant_id": target.Tenant,
				"schema": target.Schema, "table": target.Table, "row_scope": target.RowScope,
				"read": b.Rule.Read[0].Columns, "metadata": metadata, "max_seconds": b.MaxSeconds,
				"can_review": review, "can_request": request}
			if current.ID != "" {
				option["request"] = AccessRequestView(current)
			}
			options = append(options, option)
		}
	}
	if m.Status().Revision != snapshot.Revision || !m.Status().Fresh {
		return nil, approval.ErrUnavailable
	}
	return map[string]any{"bindings": options, "revision": snapshot.Revision}, nil
}

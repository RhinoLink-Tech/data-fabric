package mcp

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
)

// A preview is a short-lived, single-use reference, never an authority by
// itself. Only the resolved rule is retained, not a copy of the whole policy.
type memberDraft struct {
	tenant, actor, revision string
	target                  security.MemberGrantTarget
	expires                 time.Time
}

type memberGrants struct {
	directory *security.GrantDirectory
	manager   *security.TablePolicyManager
	mu        sync.Mutex
	drafts    map[string]memberDraft
}

func (s *MCPServer) EnableMemberGrants(directory *security.GrantDirectory) error {
	if s == nil || s.tablePolicyManager == nil || !s.tablePolicyManager.CanPreview() || directory == nil {
		return errors.New("member permissions require a trusted directory and managed policies with metadata validation")
	}
	g := &memberGrants{directory: directory, manager: s.tablePolicyManager, drafts: make(map[string]memberDraft)}
	preview := mcp.NewTool("preview_member_access",
		mcp.WithDescription("Validate one member's table, row and column access without changing it. Use the user's business terms verbatim. The service resolves all identities and schema names. No global policy access."),
		mcp.WithString("member", mcp.Required(), mcp.Description("Member name in the request.")),
		mcp.WithString("table", mcp.Required(), mcp.Description("Business table name.")),
		mcp.WithArray("columns", mcp.Required(), mcp.WithStringItems(), mcp.Description("Business column names, without the table prefix.")),
		mcp.WithString("row", mcp.Description("Business row restriction. Omit only for an explicitly unfiltered grant.")))
	commit := mcp.NewTool("publish_member_access",
		mcp.WithDescription("Publish the exact validated permission preview only after the user confirms its impact in a subsequent turn. One use within five minutes. Never auto-retry."),
		mcp.WithString("preview_id", mcp.Required()))
	s.addTool("preview_member_access", preview, g.preview)
	s.addTool("publish_member_access", commit, g.publish)
	return nil
}

func grantActor(ctx context.Context) *security.Caller {
	c, _ := ctx.Value(callerContextKey{}).(*security.Caller)
	if c == nil || c.UserID == "" || c.UserID == security.SystemUserID || c.TenantID == "" || !slices.Contains(c.Scopes, accessManagementScope) || !security.CallerHasRole(c.Roles, "access_manager") {
		return nil
	}
	return c
}

const memberDenied = "member permission denied: check the assigned manager, tenant and authorization scope"
const expiredDraft = "permission preview expired or changed; inspect a new preview and request confirmation again"

func (g *memberGrants) preview(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	caller := grantActor(ctx)
	if caller == nil {
		return mcp.NewToolResultError(memberDenied), nil
	}
	args := r.GetArguments()
	member, _ := args["member"].(string)
	table, _ := args["table"].(string)
	cols, err := r.RequireStringSlice("columns")
	row, ok := args["row"].(string)
	_, hasRow := args["row"]
	if err != nil || len(cols) == 0 || len(cols) > 128 || member == "" || table == "" || (hasRow && (!ok || row == "" || len(args) != 4)) || (!hasRow && len(args) != 3) {
		return mcp.NewToolResultError("expected member, table, columns and optional row only"), nil
	}
	target, err := g.directory.Resolve(caller.TenantID, caller.UserID, member, table, cols, row)
	if err != nil {
		return mcp.NewToolResultError("the member or requested business scope could not be verified for this account; clarify one item or contact the administrator"), nil
	}
	_, revision, prior, err := g.manager.PrepareMemberGrant(ctx, caller.TenantID, target.Source, target.Rule)
	if err != nil {
		return mcp.NewToolResultError("the table, fields or current permissions cannot be safely changed; no preview created"), nil
	}
	out := map[string]any{"valid": true, "expected_revision": revision, "member": member, "table": table, "columns": cols, "row": row, "published": false, "replaces_existing": prior != nil}
	if prior != nil {
		out["previous_read"] = prior.Read
		out["previous_metadata"] = prior.Metadata
		out["previous_row_filtered"] = len(prior.Filters) > 0
		if reflect.DeepEqual(*prior, target.Rule) {
			out["unchanged"] = true
			return mcpTablePolicyJSON(out)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	count := 0
	for k, v := range g.drafts {
		if !now.Before(v.expires) {
			delete(g.drafts, k)
			continue
		}
		if v.tenant == caller.TenantID && v.actor == caller.UserID {
			count++
		}
	}
	if count >= 32 || len(g.drafts) >= 1024 {
		return mcp.NewToolResultError("too many pending previews; try later"), nil
	}
	id := uuid.NewString()
	g.drafts[id] = memberDraft{tenant: caller.TenantID, actor: caller.UserID, revision: revision, target: target, expires: now.Add(5 * time.Minute)}
	out["preview_id"] = id
	out["expires_in_seconds"] = 300
	return mcpTablePolicyJSON(out)
}

func (g *memberGrants) publish(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	caller := grantActor(ctx)
	if caller == nil {
		return mcp.NewToolResultError(memberDenied), nil
	}
	id, ok := r.GetArguments()["preview_id"].(string)
	if !ok || id == "" || len(r.GetArguments()) != 1 {
		return mcp.NewToolResultError("only preview_id is accepted"), nil
	}
	g.mu.Lock()
	draft, found := g.drafts[id]
	owned := found && draft.tenant == caller.TenantID && draft.actor == caller.UserID
	if owned {
		delete(g.drafts, id)
	}
	g.mu.Unlock()
	if !owned || !time.Now().Before(draft.expires) {
		return mcp.NewToolResultError(expiredDraft), nil
	}
	policy, revision, _, err := g.manager.PrepareMemberGrant(ctx, draft.tenant, draft.target.Source, draft.target.Rule)
	expected, parseErr := strconv.ParseInt(draft.revision, 10, 64)
	if err != nil || revision != draft.revision || parseErr != nil || !time.Now().Before(draft.expires) {
		return mcp.NewToolResultError(expiredDraft), nil
	}
	result, err := g.manager.Publish(ctx, expected, caller.UserID, policy)
	if err != nil {
		return mcp.NewToolResultError("no confirmed publication; inspect the current permissions before requesting a new preview"), nil
	}
	return mcpTablePolicyJSON(result)
}

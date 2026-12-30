package security

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
)

// PrepareMemberGrant constructs a private draft for one verified member and table.
// The caller checks the operator, scope and directory binding. The full draft
// stays server-side; only the member's change is suitable for confirmation.
// Publication must still compare against the returned revision.
func (m *TablePolicyManager) PrepareMemberGrant(ctx context.Context, tenant, source string, rule TableAccessRule) (TableAuthorizationConfig, string, *TableAccessRule, error) {
	var none TableAuthorizationConfig
	if !m.CanPreview() || m.db == nil {
		return none, "", nil, ErrTablePolicyUnavailable
	}
	if !approvalKey.MatchString(tenant) || !approvalKey.MatchString(source) ||
		rule.TenantID != tenant || !approvalKey.MatchString(rule.UserID) || rule.UserID == SystemUserID {
		return none, "", nil, ErrTableAccessDenied
	}
	if len(rule.Read) != 1 || !reflect.DeepEqual(rule.Read, rule.Metadata) {
		return none, "", nil, ErrTablePolicyInvalid
	}
	target := rule.Read[0]
	if target.Catalog != "" || !rowIdentifier.MatchString(target.Schema) || !rowIdentifier.MatchString(target.Table) || len(target.Columns) == 0 {
		return none, "", nil, ErrTablePolicyInvalid
	}
	seen := map[string]bool{}
	for _, col := range target.Columns {
		if !rowIdentifier.MatchString(col) || seen[col] {
			return none, "", nil, ErrTablePolicyInvalid
		}
		seen[col] = true
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	snapshot := m.CurrentSnapshot()
	rev, err := strconv.ParseInt(snapshot.Revision, 10, 64)
	if err != nil || rev <= 0 || !snapshot.Config.Enabled {
		return none, "", nil, ErrTablePolicyUnavailable
	}
	if err := m.requireHead(ctx, rev); err != nil {
		return none, "", nil, err
	}
	ds, err := m.authorizer.rowSource(ctx, source)
	if err != nil || ds == nil || ds.ID != source || ds.Status != model.DataSourceStatusActive ||
		ds.SharedReadOnly || ds.TenantID != tenant || ds.UpdatedAt.IsZero() {
		return none, "", nil, ErrTableAccessDenied
	}
	kind, updated := ds.Type, ds.UpdatedAt
	ref := qualifyTableReference(ds, sqlanalysis.TableReference{Schema: target.Schema, Table: target.Table})
	if !tableScopeMatches(target, ref) {
		return none, "", nil, ErrScopeMismatch
	}

	cfg := cloneMemberPolicy(snapshot.Config)
	p := cfg.DataSources[source]
	if p.Approval != nil || p.AdminOverride || (len(p.Rules) > 0 && len(p.RowRules) > 0) {
		return none, "", nil, ErrTablePolicyInvalid
	}
	rules := p.accessRules()
	index, err := memberRuleIndex(rules, &Caller{TenantID: tenant, UserID: rule.UserID}, ref)
	if err != nil {
		return none, "", nil, err
	}
	filtered := len(rule.Filters) != 0
	// A mode change is safe only if the sole existing grant is the exact
	// grant being replaced. Never drop other users or tables to switch modes.
	if filtered != (len(p.RowRules) > 0) && len(rules) > 0 && (index < 0 || len(rules) != 1) {
		return none, "", nil, ErrTablePolicyInvalid
	}
	if !filtered {
		rule.Filters = nil
	}
	var prior *TableAccessRule
	rule = cloneMemberRule(rule)
	if index < 0 {
		rules = append(rules, rule)
	} else {
		old := rules[index]
		prior = &old
		rules[index] = rule
	}
	if filtered {
		p.RowRules, p.Rules = rules, nil
	} else {
		p.Rules, p.RowRules = rules, nil
	}
	cfg.DataSources[source] = p
	if err := m.ValidateContext(ctx, cfg); err != nil {
		return none, "", nil, err
	}
	// ValidateContext only probes changed row grants on approval-enabled
	// deployments. A member draft also needs evidence for ordinary columns
	// and unchanged grants, regardless of the approval feature flag.
	cols, err := m.columns(ctx, source, target.Schema, target.Table)
	if err != nil || !validFields(rule, cols) {
		return none, "", nil, errors.Join(ErrTablePolicyInvalid, ErrScopeMismatch)
	}
	after, err := m.authorizer.rowSource(ctx, source)
	if err != nil || after == nil || after.ID != source || after.Status != model.DataSourceStatusActive ||
		after.SharedReadOnly || after.TenantID != tenant || after.Type != kind || !after.UpdatedAt.Equal(updated) {
		return none, "", nil, ErrTableAccessDenied
	}
	if err := m.requireHead(ctx, rev); err != nil {
		return none, "", nil, err
	}
	return cfg, snapshot.Revision, prior, nil
}

// Both discovery and read grants are additive. A matching wildcard, a
// multi-table grant or multiple matching rules cannot be replaced as a unit.
func memberRuleIndex(rules []TableAccessRule, member *Caller, table sqlanalysis.TableReference) (int, error) {
	index := -1
	exact := func(s TableScope) bool {
		return s.Catalog == table.Catalog && s.Schema == table.Schema && s.Table == table.Table
	}
	for i, old := range rules {
		if old.TenantID != "" && old.TenantID != member.TenantID {
			return -1, ErrTableAccessDenied
		}
		single := rules[i : i+1]
		if !hasTableGrant(member, single, table, TablePermissionRead) && !hasTableGrant(member, single, table, TablePermissionMetadata) {
			continue
		}
		if index >= 0 || old.UserID != member.UserID || old.TenantID != member.TenantID ||
			len(old.Read) != 1 || !exact(old.Read[0]) || len(old.Metadata) > 1 ||
			len(old.Metadata) == 1 && !exact(old.Metadata[0]) {
			return -1, ErrTablePolicyInvalid
		}
		index = i
	}
	return index, nil
}

func cloneMemberRule(r TableAccessRule) TableAccessRule {
	clone := func(scopes []TableScope) []TableScope {
		out := slices.Clone(scopes)
		for i := range out {
			out[i].Columns = slices.Clone(out[i].Columns)
		}
		return out
	}
	r.Read, r.Metadata, r.Filters = clone(r.Read), clone(r.Metadata), slices.Clone(r.Filters)
	return r
}

// Keep nil vs. empty column allowlists intact, including on other sources.
func cloneMemberPolicy(cfg TableAuthorizationConfig) TableAuthorizationConfig {
	out := make(map[string]DataSourceTablePolicy, len(cfg.DataSources))
	for id, p := range cfg.DataSources {
		p.Rules, p.RowRules = slices.Clone(p.Rules), slices.Clone(p.RowRules)
		for _, rules := range [][]TableAccessRule{p.Rules, p.RowRules} {
			for i := range rules {
				rules[i] = cloneMemberRule(rules[i])
			}
		}
		if p.Approval != nil {
			a := *p.Approval
			a.Bindings = slices.Clone(a.Bindings)
			for i := range a.Bindings {
				a.Bindings[i].Rule = cloneMemberRule(a.Bindings[i].Rule)
			}
			p.Approval = &a
		}
		out[id] = p
	}
	cfg.DataSources = out
	return cfg
}

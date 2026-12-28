package security

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
)

// RowFilter is an equality against a verified identity field or an operator
// supplied string. Only policy administrators can supply a fixed value.
type RowFilter struct {
	Column string `mapstructure:"column" json:"column"`
	From   string `mapstructure:"from" json:"from"`
	Value  string `mapstructure:"value" json:"value,omitempty"`
}

var rowIdentifier = regexp.MustCompile("^[a-z_][a-z0-9_]{0,62}$")

func (p DataSourceTablePolicy) accessRules() []TableAccessRule {
	if len(p.RowRules) > 0 {
		return p.RowRules
	}
	return p.Rules
}

func (p DataSourceTablePolicy) validateRows() error {
	for _, rule := range p.Rules {
		if rule.Filters != nil {
			return fmt.Errorf("filters require row_rules")
		}
	}
	if len(p.RowRules) == 0 {
		return nil
	}
	if p.AdminOverride || len(p.Rules) > 0 {
		return fmt.Errorf("row_rules cannot share a source with unrestricted rules or admin_override")
	}
	seen := map[[4]string]bool{}
	for _, r := range p.RowRules {
		if strings.TrimSpace(r.TenantID) == "" || strings.TrimSpace(r.UserID) == "" || len(r.Read) != 1 || len(r.Metadata) > 1 || len(r.Filters) == 0 || len(r.Filters) > 8 {
			return fmt.Errorf("row_rules require tenant_id, user_id, one read scope and 1-8 filters")
		}
		target := r.Read[0]
		if !rowIdentifier.MatchString(target.Schema) || !rowIdentifier.MatchString(target.Table) || target.Catalog != "" {
			return fmt.Errorf("row_rules require an exact schema and table")
		}
		key := [4]string{r.TenantID, r.UserID, target.Schema, target.Table}
		if seen[key] {
			return fmt.Errorf("duplicate row scope for this identity")
		}
		seen[key] = true
		for _, scopes := range [][]TableScope{r.Read, r.Metadata} {
			for _, s := range scopes {
				if s.Schema != target.Schema || s.Table != target.Table || s.Catalog != "" || len(s.Columns) == 0 {
					return fmt.Errorf("row scope requires explicit columns on the same table")
				}
				for _, name := range s.Columns {
					if !rowIdentifier.MatchString(name) {
						return fmt.Errorf("invalid row scope column")
					}
				}
			}
		}
		keys := map[string]bool{}
		for _, filter := range r.Filters {
			if !rowIdentifier.MatchString(filter.Column) || keys[filter.Column] {
				return fmt.Errorf("invalid or duplicate row filter column")
			}
			keys[filter.Column] = true
			switch filter.From {
			case "tenant_id", "user_id":
				if filter.Value != "" {
					return fmt.Errorf("identity filters cannot accept a fixed value")
				}
			case "fixed":
				if strings.TrimSpace(filter.Value) == "" || len(filter.Value) > 255 || strings.ContainsRune(filter.Value, 0) {
					return fmt.Errorf("invalid fixed row value")
				}
			default:
				return fmt.Errorf("unknown row filter source")
			}
		}
	}
	return nil
}

// RowFilterSources reports gateway capabilities, independent of native RLS.
func RowFilterSources() []model.DatabaseType {
	return []model.DatabaseType{model.DatabaseTypePostgreSQL, model.DatabaseTypeMySQL}
}

func (p DataSourceTablePolicy) supportsRows(ds *model.DataSource) bool {
	return len(p.RowRules) == 0 || (ds != nil && slices.Contains(RowFilterSources(), ds.Type))
}

func NewTableAuthorizerWithRowSources(config TableAuthorizationConfig, load func(context.Context, string) (*model.DataSource, error)) *TableAuthorizer {
	a := NewTableAuthorizer(config)
	a.rowSource = load
	return a
}

// Managed publication verifies connector support with the registered source,
// never with a type supplied by a client. Revocations must survive source outages.
func (m *TablePolicyManager) validateRowSources(ctx context.Context, policy TableAuthorizationConfig) error {
	for id, p := range policy.DataSources {
		if len(p.RowRules) == 0 {
			continue
		}
		if m == nil || m.authorizer == nil || m.authorizer.rowSource == nil {
			return fmt.Errorf("%w: row filter source resolver unavailable", ErrTablePolicyInvalid)
		}
		previous := m.CurrentSnapshot().Config.DataSources[id].RowRules
		added := false
		for _, rule := range p.RowRules {
			if !slices.ContainsFunc(previous, func(old TableAccessRule) bool { return reflect.DeepEqual(old, rule) }) {
				added = true
				break
			}
		}
		if !added {
			continue
		}
		source, err := m.authorizer.rowSource(ctx, id)
		if err != nil || source == nil || source.ID != id || !p.supportsRows(source) {
			return fmt.Errorf("%w: row filters require a registered supported source", ErrTablePolicyInvalid)
		}
		for _, rule := range p.RowRules {
			if !source.SharedReadOnly && source.TenantID != rule.TenantID {
				return fmt.Errorf("%w: row rule tenant does not match source", ErrTablePolicyInvalid)
			}
		}
	}
	return nil
}

// HasRowRules is a capability hint for already authorized schema responses.
// It never returns predicate names, values, or subject mappings.
func (a *TableAuthorizer) HasRowRules(ctx context.Context, id string) bool {
	snapshot, stale := a.activePolicy(ctx)
	return snapshot != nil && !stale && snapshot.Config.Enabled && len(snapshot.Config.DataSources[id].RowRules) > 0
}

// RowGuard binds an open cursor to its effective policy and source. Never
// resume a result built before a row grant was added, removed or modified.
type RowGuard [sha256.Size]byte

func (a *TableAuthorizer) RowGuard(ctx context.Context, ds *model.DataSource, caller *Caller) RowGuard {
	snapshot, _ := a.activePolicy(ctx)
	if snapshot == nil || !snapshot.Config.Enabled || ds == nil || caller == nil {
		return RowGuard{}
	}
	p := snapshot.Config.DataSources[ds.ID]
	if len(p.RowRules) == 0 {
		return RowGuard{}
	}
	data, _ := json.Marshal([]any{ds.ID, ds.Type, ds.UpdatedAt.UTC().Format(time.RFC3339Nano), caller.TenantID, caller.UserID, p.RowRules, leaseID(ctx)})
	return sha256.Sum256(data)
}

// PlanRead returns executable SQL and parameters. For a protected source the
// incoming SQL is discarded entirely. Only an authorized AST plan can execute.
func (a *TableAuthorizer) PlanRead(ctx context.Context, caller *Caller, ds *model.DataSource, analysis sqlanalysis.Analysis, query string, params []any) (string, []any, error) {
	ctx = a.PinRequest(ctx)
	if err := a.AuthorizeAnalysis(ctx, caller, ds, analysis, TablePermissionRead); err != nil {
		return "", nil, err
	}
	snapshot, _ := a.activePolicy(ctx)
	if snapshot == nil || !snapshot.Config.Enabled {
		return query, params, nil
	}
	policy := snapshot.Config.DataSources[ds.ID]
	if policy.Approval != nil {
		return "", nil, ErrTableAccessDenied
	}
	if len(policy.RowRules) == 0 {
		return query, params, nil
	}
	plan := analysis.RowSelect
	if plan == nil || len(analysis.Tables) != 1 || analysis.UnresolvedColumns || !policy.supportsRows(ds) || policy.validateRows() != nil {
		return "", nil, ErrTableAccessDenied
	}
	table := qualifyTableReference(ds, analysis.Tables[0])
	for _, r := range policy.RowRules {
		if caller.TenantID == r.TenantID && caller.UserID == r.UserID && tableScopeMatches(r.Read[0], table) {
			return buildRowSelect(ds.Type, r, *plan, params)
		}
	}
	return "", nil, ErrTableAccessDenied
}

// No user SQL or administrator-supplied values are interpolated. Every name
// comes from a validated policy or is checked against its column allowlist.
func buildRowSelect(kind model.DatabaseType, rule TableAccessRule, plan sqlanalysis.RowSelect, params []any) (string, []any, error) {
	scope := rule.Read[0]
	if len(plan.Columns) == 0 || len(plan.Equals) != len(params) || ((plan.Count || plan.Alias != "") && len(plan.Columns) != 1) || (plan.Count && plan.Order != "") {
		return "", nil, ErrTableAccessDenied
	}
	for _, names := range [][]string{plan.Columns, plan.Equals} {
		for _, name := range names {
			if !slices.Contains(scope.Columns, name) {
				return "", nil, ErrTableAccessDenied
			}
		}
	}
	if plan.Order != "" && !slices.Contains(scope.Columns, plan.Order) || plan.Alias != "" && !rowIdentifier.MatchString(plan.Alias) {
		return "", nil, ErrTableAccessDenied
	}
	delimiter := "\""
	if kind == model.DatabaseTypeMySQL {
		delimiter = "`"
	}
	quote := func(name string) string { return delimiter + name + delimiter }
	bind := func(i int) string {
		if kind == model.DatabaseTypeMySQL {
			return "?"
		}
		return "$" + strconv.Itoa(i)
	}
	columns := make([]string, len(plan.Columns))
	for i, name := range plan.Columns {
		columns[i] = quote(name)
	}
	projection := strings.Join(columns, ", ")
	if plan.Count {
		projection = "COUNT(" + projection + ")"
	}
	if plan.Alias != "" {
		projection += " AS " + quote(plan.Alias)
	}
	args := slices.Clone(params)
	var predicates []string
	for i, name := range plan.Equals {
		predicates = append(predicates, quote(name)+" = "+bind(i+1))
	}
	for _, f := range rule.Filters {
		value := f.Value
		switch f.From {
		case "tenant_id":
			value = rule.TenantID
		case "user_id":
			value = rule.UserID
		}
		args = append(args, value)
		// Compare text keys exactly even for a case-insensitive default collation.
		name, marker := quote(f.Column), bind(len(args))
		switch kind {
		case model.DatabaseTypePostgreSQL:
			predicates = append(predicates, "CAST("+name+" AS text) COLLATE \"C\" = "+marker)
		case model.DatabaseTypeMySQL:
			predicates = append(predicates, "CAST("+name+" AS BINARY) = CAST("+marker+" AS BINARY)")
		default:
			return "", nil, ErrTableAccessDenied
		}
	}
	statement := "SELECT " + projection + " FROM " + quote(scope.Schema) + "." + quote(scope.Table) + " WHERE " + strings.Join(predicates, " AND ")
	if plan.Order != "" {
		statement += " ORDER BY " + quote(plan.Order)
		if plan.Desc {
			statement += " DESC"
		}
	}
	return statement, args, nil
}

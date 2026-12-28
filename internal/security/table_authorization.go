package security

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
)

var (
	ErrTableAccessDenied = errors.New("table access denied")
	// ErrTableAuthorizationUnavailable means the configured policy cannot be
	// enforced because dialect-aware AST analysis is unavailable.
	ErrTableAuthorizationUnavailable = errors.New("table authorization requires SQL AST analysis")
	// ErrTablePolicyUnavailable means the local policy replica has not observed
	// the shared policy head within its freshness window and must fail closed.
	ErrTablePolicyUnavailable = errors.New("table authorization policy is stale or unavailable")
)

type TablePermission string

const (
	TablePermissionRead     TablePermission = "read"
	TablePermissionMetadata TablePermission = "metadata"
)

// TableAuthorizationConfig defines static, per-data-source table policies.
// An enabled policy is deny-by-default: an absent source policy or unmatched
// rule grants no table access.
type TableAuthorizationConfig struct {
	Enabled     bool                             `mapstructure:"enabled" json:"enabled"`
	DataSources map[string]DataSourceTablePolicy `mapstructure:"data_sources" json:"data_sources,omitempty"`
}

type DataSourceTablePolicy struct {
	// A template never grants access by itself. Only a verified, active
	// lease can project this into a request-local row rule.
	Approval      *ApprovalPolicy   `mapstructure:"approval" json:"approval,omitempty"`
	AdminOverride bool              `mapstructure:"admin_override" json:"admin_override,omitempty"`
	Rules         []TableAccessRule `mapstructure:"rules" json:"rules,omitempty"`
	// Kept separate so older policy readers cannot turn a filtered grant into an unfiltered one.
	RowRules []TableAccessRule `mapstructure:"row_rules" json:"row_rules,omitempty"`
}

type TableAccessRule struct {
	UserID   string       `mapstructure:"user_id" json:"user_id,omitempty"`
	TenantID string       `mapstructure:"tenant_id" json:"tenant_id,omitempty"`
	Read     []TableScope `mapstructure:"read" json:"read,omitempty"`
	Metadata []TableScope `mapstructure:"metadata" json:"metadata,omitempty"`
	Filters  []RowFilter  `mapstructure:"filters" json:"filters,omitempty"`
}

// TableScope names one table, or an explicit wildcard scope. Empty catalog or
// schema means the reference must also be unqualified at that level.
type TableScope struct {
	Catalog string `mapstructure:"catalog" json:"catalog,omitempty"`
	Schema  string `mapstructure:"schema" json:"schema,omitempty"`
	Table   string `mapstructure:"table" json:"table"`
	// Columns is an optional exact-name allowlist. Omitted means all columns;
	// an explicit empty list denies every column in the matched table scope.
	Columns []string `mapstructure:"columns" json:"columns"`
}

// Validate checks policy structure before the server opens its metadata DB.
func (c TableAuthorizationConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	for sourceID, policy := range c.DataSources {
		if strings.TrimSpace(sourceID) == "" {
			return fmt.Errorf("table_authorization.data_sources contains an empty data-source ID")
		}
		if err := policy.validateApproval(sourceID); err != nil {
			return err
		}
		if err := policy.validateRows(); err != nil {
			return err
		}
		for ruleIndex, rule := range policy.accessRules() {
			if strings.TrimSpace(rule.UserID) == "" && strings.TrimSpace(rule.TenantID) == "" {
				return fmt.Errorf("table_authorization.data_sources.%s.rules[%d] requires user_id or tenant_id", sourceID, ruleIndex)
			}
			for _, permission := range []struct {
				name   string
				scopes []TableScope
			}{{"read", rule.Read}, {"metadata", rule.Metadata}} {
				for scopeIndex, scope := range permission.scopes {
					if strings.TrimSpace(scope.Table) == "" {
						return fmt.Errorf("table_authorization.data_sources.%s.rules[%d].%s[%d].table is required", sourceID, ruleIndex, permission.name, scopeIndex)
					}
					for columnIndex, column := range scope.Columns {
						if strings.TrimSpace(column) == "" || strings.TrimSpace(column) == "*" {
							return fmt.Errorf("table_authorization.data_sources.%s.rules[%d].%s[%d].columns[%d] must be a specific column name", sourceID, ruleIndex, permission.name, scopeIndex, columnIndex)
						}
					}
				}
			}
		}
	}
	return nil
}

// TableAuthorizationSnapshot is immutable after publication. A request pins
// one snapshot so an in-flight operation cannot mix policy versions.
type TableAuthorizationSnapshot struct {
	Config      TableAuthorizationConfig `json:"config"`
	Revision    string                   `json:"revision"`
	PublishedBy string                   `json:"publishedBy,omitempty"`
	SourceLabel string                   `json:"sourceLabel,omitempty"`
	UpdatedAt   time.Time                `json:"updatedAt"`
}

type tablePolicyRequestContextKey struct{}

type pinnedTablePolicy struct {
	snapshot *TableAuthorizationSnapshot
	stale    bool
}

type TableAuthorizer struct {
	leases     *approval.Store
	rowSource  func(context.Context, string) (*model.DataSource, error)
	current    atomic.Pointer[TableAuthorizationSnapshot]
	managed    atomic.Bool
	lastSyncNS atomic.Int64
	staleAfter atomic.Int64
}

func NewTableAuthorizer(config TableAuthorizationConfig) *TableAuthorizer {
	authorizer := &TableAuthorizer{}
	authorizer.current.Store(&TableAuthorizationSnapshot{Config: config})
	return authorizer
}

func (a *TableAuthorizer) Enabled() bool {
	if a == nil {
		return false
	}
	snapshot := a.current.Load()
	return snapshot != nil && snapshot.Config.Enabled
}

// PinRequest captures the current policy version for the lifetime of one
// REST request or MCP tool call. Freshness is evaluated once at the boundary.
func (a *TableAuthorizer) PinRequest(ctx context.Context) context.Context {
	if _, pinned := ctx.Value(tablePolicyRequestContextKey{}).(pinnedTablePolicy); a == nil || pinned {
		return ctx
	}
	snapshot := a.current.Load()
	if snapshot == nil {
		return ctx
	}
	pinned := pinnedTablePolicy{snapshot: snapshot, stale: a.isStale(time.Now())}
	return context.WithValue(ctx, tablePolicyRequestContextKey{}, pinned)
}

// PolicyRevisionFromContext returns the revision pinned to a request. It is
// used by audit middleware to correlate an access decision with its policy.
func PolicyRevisionFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if pinned, ok := ctx.Value(tablePolicyRequestContextKey{}).(pinnedTablePolicy); ok && pinned.snapshot != nil {
		return pinned.snapshot.Revision
	}
	return ""
}

func (a *TableAuthorizer) activePolicy(ctx context.Context) (*TableAuthorizationSnapshot, bool) {
	if a == nil {
		return nil, false
	}
	if ctx != nil {
		if pinned, ok := ctx.Value(tablePolicyRequestContextKey{}).(pinnedTablePolicy); ok {
			return pinned.snapshot, pinned.stale
		}
	}
	return a.current.Load(), a.isStale(time.Now())
}

func (a *TableAuthorizer) isStale(now time.Time) bool {
	if a == nil || !a.managed.Load() {
		return false
	}
	lastSync := a.lastSyncNS.Load()
	staleAfter := time.Duration(a.staleAfter.Load())
	return lastSync == 0 || staleAfter <= 0 || now.Sub(time.Unix(0, lastSync)) > staleAfter
}

func (a *TableAuthorizer) install(snapshot *TableAuthorizationSnapshot, staleAfter time.Duration) {
	copyOfSnapshot := *snapshot
	newRevision, newErr := strconv.ParseInt(snapshot.Revision, 10, 64)
	for {
		current := a.current.Load()
		if current != nil {
			currentRevision, currentErr := strconv.ParseInt(current.Revision, 10, 64)
			if newErr == nil && currentErr == nil && currentRevision >= newRevision {
				break
			}
		}
		if a.current.CompareAndSwap(current, &copyOfSnapshot) {
			break
		}
	}
	a.staleAfter.Store(int64(staleAfter))
	a.managed.Store(true)
	a.lastSyncNS.Store(time.Now().UnixNano())
}

func (a *TableAuthorizer) markSynchronized() {
	if a != nil {
		a.lastSyncNS.Store(time.Now().UnixNano())
	}
}

// AuthorizeAnalysis checks every physical table and column found by the SQL AST
// parser. Unresolved sources fail closed whenever table authorization is enabled.
func (a *TableAuthorizer) AuthorizeAnalysis(ctx context.Context, caller *Caller, dataSource *model.DataSource, analysis sqlanalysis.Analysis, permission TablePermission) error {
	snapshot, stale := a.activePolicy(ctx)
	if snapshot != nil && snapshot.Config.Enabled && stale {
		return ErrTablePolicyUnavailable
	}
	if snapshot == nil || !snapshot.Config.Enabled {
		return nil
	}
	if caller == nil || dataSource == nil || analysis.UnresolvedTables {
		return ErrTableAccessDenied
	}
	if err := a.AuthorizeReferences(ctx, caller, dataSource, analysis.Tables, permission); err != nil {
		return err
	}
	if len(analysis.Tables) == 0 {
		if p := snapshot.Config.DataSources[dataSource.ID]; len(p.RowRules) > 0 || p.Approval != nil {
			return ErrTableAccessDenied
		}
		if len(analysis.Columns) == 0 && !analysis.UnresolvedColumns {
			return nil
		}
		return ErrTableAccessDenied
	}
	policy, exists := snapshot.Config.DataSources[dataSource.ID]
	if !exists {
		return ErrTableAccessDenied
	}
	if caller != nil && caller.IsAdmin() && policy.AdminOverride {
		return nil
	}

	for _, column := range analysis.Columns {
		table := qualifyTableReference(dataSource, sqlanalysis.TableReference{
			Catalog: column.Catalog, Schema: column.Schema, Table: column.Table, Unqualified: column.Unqualified,
		})
		granted, restricted, allowed := columnGrant(caller, policy.accessRules(), table, permission, column.Column)
		if !granted || restricted && !allowed {
			slog.WarnContext(ctx, "column authorization denied",
				"data_source_id", dataSource.ID,
				"user_id", caller.UserID,
				"tenant_id", caller.TenantID,
				"permission", permission,
				"table", auditTableNames([]sqlanalysis.TableReference{table}),
				"column", column.Column,
			)
			return ErrTableAccessDenied
		}
	}

	if analysis.UnresolvedColumns {
		for _, reference := range analysis.Tables {
			table := qualifyTableReference(dataSource, reference)
			if hasRestrictedColumns(caller, policy.accessRules(), table, permission) {
				slog.WarnContext(ctx, "column authorization denied for unresolved column reference",
					"data_source_id", dataSource.ID,
					"user_id", caller.UserID,
					"tenant_id", caller.TenantID,
					"permission", permission,
					"table", auditTableNames([]sqlanalysis.TableReference{table}),
				)
				return ErrTableAccessDenied
			}
		}
	}
	return nil
}

func (a *TableAuthorizer) AuthorizeReferences(ctx context.Context, caller *Caller, dataSource *model.DataSource, tables []sqlanalysis.TableReference, permission TablePermission) error {
	allowed, err := a.FilterReferences(ctx, caller, dataSource, tables, permission)
	if err != nil {
		return err
	}
	if len(allowed) != len(tables) {
		return ErrTableAccessDenied
	}
	return nil
}

// FilterColumns returns the visible subset of metadata column names. The
// boolean reports whether a restrictive column allowlist applies to this table.
func (a *TableAuthorizer) FilterColumns(ctx context.Context, caller *Caller, dataSource *model.DataSource, table sqlanalysis.TableReference, names []string, permission TablePermission) ([]string, bool, error) {
	snapshot, stale := a.activePolicy(ctx)
	if snapshot != nil && snapshot.Config.Enabled && stale {
		return nil, false, ErrTablePolicyUnavailable
	}
	if snapshot == nil || !snapshot.Config.Enabled {
		return append([]string(nil), names...), false, nil
	}
	if caller == nil || dataSource == nil {
		return nil, false, ErrTableAccessDenied
	}
	policy, exists := snapshot.Config.DataSources[dataSource.ID]
	if !exists {
		return nil, false, ErrTableAccessDenied
	}
	if caller.IsAdmin() && policy.AdminOverride {
		return append([]string(nil), names...), false, nil
	}
	table = qualifyTableReference(dataSource, table)
	if !hasTableGrant(caller, policy.accessRules(), table, permission) {
		return nil, false, ErrTableAccessDenied
	}
	if !policy.supportsRows(dataSource) {
		return nil, false, ErrTableAccessDenied
	}
	_, restricted, _ := columnGrant(caller, policy.accessRules(), table, permission, "")
	if !restricted {
		return append([]string(nil), names...), false, nil
	}
	visible := make([]string, 0, len(names))
	for _, name := range names {
		_, _, allowed := columnGrant(caller, policy.accessRules(), table, permission, name)
		if allowed {
			visible = append(visible, name)
		}
	}
	if filteredCount := len(names) - len(visible); filteredCount > 0 {
		slog.InfoContext(ctx, "column metadata filtered",
			"data_source_id", dataSource.ID,
			"user_id", caller.UserID,
			"tenant_id", caller.TenantID,
			"permission", permission,
			"table", auditTableNames([]sqlanalysis.TableReference{table}),
			"visible_column_count", len(visible),
			"filtered_column_count", filteredCount,
		)
	}
	return visible, true, nil
}

// FilterReferences returns only table references whose subject has the
// requested permission. It is used by metadata listing so hidden names never
// enter an MCP response.
func (a *TableAuthorizer) FilterReferences(ctx context.Context, caller *Caller, dataSource *model.DataSource, tables []sqlanalysis.TableReference, permission TablePermission) ([]sqlanalysis.TableReference, error) {
	snapshot, stale := a.activePolicy(ctx)
	if snapshot != nil && snapshot.Config.Enabled && stale {
		return nil, ErrTablePolicyUnavailable
	}
	if snapshot == nil || !snapshot.Config.Enabled {
		return append([]sqlanalysis.TableReference(nil), tables...), nil
	}
	if len(tables) == 0 {
		return []sqlanalysis.TableReference{}, nil
	}
	if caller == nil || dataSource == nil {
		return []sqlanalysis.TableReference{}, nil
	}

	policy, exists := snapshot.Config.DataSources[dataSource.ID]
	if !exists {
		return []sqlanalysis.TableReference{}, nil
	}
	if caller.IsAdmin() && policy.AdminOverride {
		slog.WarnContext(ctx, "table authorization admin override",
			"data_source_id", dataSource.ID,
			"user_id", caller.UserID,
			"tenant_id", caller.TenantID,
			"permission", permission,
			"tables", auditTableNames(tables),
			"table_count", len(tables),
		)
		return append([]sqlanalysis.TableReference(nil), tables...), nil
	}

	filtered := make([]sqlanalysis.TableReference, 0, len(tables))
	for _, table := range tables {
		table = qualifyTableReference(dataSource, table)
		if hasTableGrant(caller, policy.accessRules(), table, permission) {
			filtered = append(filtered, table)
		}
	}
	if len(filtered) > 0 && !policy.supportsRows(dataSource) {
		return nil, ErrTableAccessDenied
	}
	return filtered, nil
}

func hasTableGrant(caller *Caller, rules []TableAccessRule, table sqlanalysis.TableReference, permission TablePermission) bool {
	for _, rule := range rules {
		if rule.UserID != "" && rule.UserID != caller.UserID {
			continue
		}
		if rule.TenantID != "" && rule.TenantID != caller.TenantID {
			continue
		}

		var scopes []TableScope
		switch permission {
		case TablePermissionRead:
			scopes = rule.Read
		case TablePermissionMetadata:
			scopes = rule.Metadata
		default:
			continue
		}
		for _, scope := range scopes {
			if tableScopeMatches(scope, table) {
				return true
			}
		}
	}
	return false
}

// columnGrant combines matching table scopes using additive grant semantics.
// Any matching scope with Columns omitted grants all columns; otherwise the
// caller receives the union of explicitly named columns.
func columnGrant(caller *Caller, rules []TableAccessRule, table sqlanalysis.TableReference, permission TablePermission, column string) (granted, restricted, allowed bool) {
	if caller == nil {
		return false, false, false
	}
	columnAllowed := false
	for _, rule := range rules {
		if rule.UserID != "" && rule.UserID != caller.UserID {
			continue
		}
		if rule.TenantID != "" && rule.TenantID != caller.TenantID {
			continue
		}
		var scopes []TableScope
		switch permission {
		case TablePermissionRead:
			scopes = rule.Read
		case TablePermissionMetadata:
			scopes = rule.Metadata
		default:
			continue
		}
		for _, scope := range scopes {
			if !tableScopeMatches(scope, table) {
				continue
			}
			granted = true
			if scope.Columns == nil {
				return true, false, true
			}
			restricted = true
			for _, name := range scope.Columns {
				if column != "" && name == column {
					columnAllowed = true
				}
			}
		}
	}
	if column == "" {
		return granted, restricted, false
	}
	return granted, restricted, columnAllowed
}

func hasRestrictedColumns(caller *Caller, rules []TableAccessRule, table sqlanalysis.TableReference, permission TablePermission) bool {
	_, restricted, _ := columnGrant(caller, rules, table, permission, "")
	return restricted
}

// RequiresColumnAuthorization reports whether any referenced table has an
// effective column allowlist for this caller. It lets paginated sessions retain
// table-only behavior while rechecking saved SQL when column policy is active.
func (a *TableAuthorizer) RequiresColumnAuthorization(ctx context.Context, caller *Caller, dataSource *model.DataSource, tables []sqlanalysis.TableReference, permission TablePermission) bool {
	snapshot, stale := a.activePolicy(ctx)
	if snapshot == nil || !snapshot.Config.Enabled || stale || caller == nil || dataSource == nil {
		return false
	}
	policy, exists := snapshot.Config.DataSources[dataSource.ID]
	if !exists || caller.IsAdmin() && policy.AdminOverride {
		return false
	}
	if len(tables) == 0 {
		for _, rule := range policy.accessRules() {
			if rule.UserID != "" && rule.UserID != caller.UserID || rule.TenantID != "" && rule.TenantID != caller.TenantID {
				continue
			}
			var scopes []TableScope
			switch permission {
			case TablePermissionRead:
				scopes = rule.Read
			case TablePermissionMetadata:
				scopes = rule.Metadata
			}
			for _, scope := range scopes {
				if scope.Columns != nil {
					return true
				}
			}
		}
	}
	for _, reference := range tables {
		if hasRestrictedColumns(caller, policy.accessRules(), qualifyTableReference(dataSource, reference), permission) {
			return true
		}
	}
	return false
}

func tableScopeMatches(scope TableScope, table sqlanalysis.TableReference) bool {
	// An unqualified identifier has no provable schema. Only an explicit
	// schema wildcard can authorize it unless the datasource default resolved it.
	if table.Unqualified && scope.Schema != "*" {
		return false
	}
	return matchesTableScopePart(scope.Catalog, table.Catalog) &&
		matchesTableScopePart(scope.Schema, table.Schema) &&
		matchesTableScopePart(scope.Table, table.Table)
}

func matchesTableScopePart(scope, actual string) bool {
	if scope == "*" {
		return true
	}
	return scope == actual
}

func qualifyTableReference(dataSource *model.DataSource, table sqlanalysis.TableReference) sqlanalysis.TableReference {
	if dataSource == nil {
		return table
	}
	switch dataSource.Type {
	case model.DatabaseTypeTrino, model.DatabaseTypePresto, model.DatabaseTypeOpenLooKeng:
		// The protocol driver sends Config.Database and Config.Schema as the
		// default catalog and schema for every statement.
		if table.Catalog == "" {
			table.Catalog = dataSource.Config.Database
		}
		if table.Schema == "" {
			table.Schema = dataSource.Config.Schema
		}
		if table.Catalog != "" && table.Schema != "" {
			table.Unqualified = false
		}
	case model.DatabaseTypeMySQL, model.DatabaseTypeMariaDB, model.DatabaseTypeTiDB,
		model.DatabaseTypeOceanBaseMySQL, model.DatabaseTypeTDSQL, model.DatabaseTypeGaussDBMySQL,
		model.DatabaseTypeGBase8s, model.DatabaseTypeGBase8t:
		if table.Schema == "" {
			table.Schema = dataSource.Config.Schema
			if table.Schema == "" {
				table.Schema = dataSource.Config.Database
			}
		}
	case model.DatabaseTypePostgreSQL, model.DatabaseTypeGaussDBPostgres, model.DatabaseTypeKingbaseES,
		model.DatabaseTypeOpenGauss, model.DatabaseTypeHologres:
		if table.Schema == "" {
			table.Schema = dataSource.Config.Schema
		}
	}
	if table.Schema != "" {
		table.Unqualified = false
	}
	return table
}

func auditTableNames(tables []sqlanalysis.TableReference) []string {
	const maxNames = 25
	names := make([]string, 0, min(len(tables), maxNames))
	for _, table := range tables {
		if len(names) == maxNames {
			break
		}
		name := table.Table
		if table.Schema != "" {
			name = table.Schema + "." + name
		}
		if table.Catalog != "" {
			name = table.Catalog + "." + name
		}
		names = append(names, name)
	}
	return names
}

// Package permissiondemo reads only fixed or generated synthetic fixtures.
package permissiondemo

import (
	"context"
	"slices"
	"strings"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
)

const (
	database = "df_permission_demo"
	reader   = "df_demo_reader"
	schema   = "permission_demo"
	table    = "orders"
)

// Policy is supplied by the trusted demo controller, never by a query form.
// An empty region is reserved for the full-sample preview.
type Policy struct {
	Region  string   `json:"region"`
	Columns []string `json:"columns"`
	Dataset *Dataset `json:"dataset,omitempty"`
}

func validColumns(columns []string) bool {
	if len(columns) == 0 || len(columns) > 4 {
		return false
	}
	for i, name := range columns {
		switch name {
		case "id", "region", "customer", "amount":
		default:
			return false
		}
		if slices.Contains(columns[:i], name) {
			return false
		}
	}
	return true
}

func validIdentity(value string) bool {
	return value != "" && value != "*" && value != security.SystemUserID && value == strings.TrimSpace(value) && !strings.ContainsAny(value, "\x00\r\n")
}

// demoContext preserves deadlines and cancellation, but cannot inherit a
// pinned policy snapshot from another service's request context.
type demoContext struct{ context.Context }

func (demoContext) Value(any) any { return nil }

// There is no raw SQL input. Build a single typed SELECT from exact allowed
// identifiers. The ORDER BY column is a read reference even when not projected.
func plan(ctx context.Context, tenant, actor string, policy Policy, columns []string) (string, []any, error) {
	deny := security.ErrTableAccessDenied
	if !validIdentity(tenant) || !validIdentity(actor) {
		return "", nil, deny
	}
	relation, order, filter := table, "id", "region"
	allowed := policy.Columns
	if ds := policy.Dataset; ds != nil {
		if ds.Validate() != nil || (policy.Region != "" && policy.Region != "A组" && policy.Region != "B组") {
			return "", nil, deny
		}
		var err error
		if allowed, err = ds.projection(policy.Columns); err != nil {
			return "", nil, deny
		}
		if columns, err = ds.projection(columns); err != nil {
			return "", nil, deny
		}
		relation, order, filter = "synthetic", syntheticOrder, ds.identifier(ds.Filter)
		// The internal ordinal has no corresponding label and is never projected.
		allowed = append(allowed, order)
	} else if !validColumns(allowed) || !validColumns(columns) || (policy.Region != "" && policy.Region != "华东" && policy.Region != "华南") {
		return "", nil, deny
	}
	scope := security.TableScope{Schema: schema, Table: relation, Columns: slices.Clone(allowed)}
	rule := security.TableAccessRule{TenantID: tenant, UserID: actor, Read: []security.TableScope{scope}}
	var grant security.DataSourceTablePolicy
	switch policy.Region {
	case "":
		grant.Rules = []security.TableAccessRule{rule}
	default:
		rule.Filters = []security.RowFilter{{Column: filter, From: "fixed", Value: policy.Region}}
		grant.RowRules = []security.TableAccessRule{rule}
	}
	cfg := security.TableAuthorizationConfig{Enabled: true, DataSources: map[string]security.DataSourceTablePolicy{database: grant}}
	if cfg.Validate() != nil {
		return "", nil, deny
	}
	source := &model.DataSource{ID: database, Type: model.DatabaseTypePostgreSQL, TenantID: tenant}
	caller := &security.Caller{TenantID: tenant, UserID: actor, StrictTenantIsolation: true}
	facts := sqlanalysis.Analysis{StatementCount: 1, IsQuery: true,
		Tables:    []sqlanalysis.TableReference{{Schema: schema, Table: relation}},
		RowSelect: &sqlanalysis.RowSelect{Columns: columns, Order: order},
	}
	for _, name := range append(slices.Clone(columns), order) {
		facts.Columns = append(facts.Columns, sqlanalysis.ColumnReference{Schema: schema, Table: relation, Column: name})
	}
	// Only an unfiltered preview uses this statement. A row-restricted
	// statement must be fully reconstructed and bound by PlanRead.
	query := ""
	if policy.Region == "" {
		target := "permission_demo.orders"
		if policy.Dataset != nil {
			target = syntheticTable
		}
		query = "SELECT " + strings.Join(columns, ", ") + " FROM " + target + " ORDER BY " + order
	}
	authorizer := security.NewTableAuthorizer(cfg)
	// Isolate this purely in-memory check from other authorizers' pinned
	// policies on an incoming context. Database I/O uses the original context.
	stmt, args, err := authorizer.PlanRead(demoContext{ctx}, caller, source, facts, query, nil)
	if err != nil || stmt == "" || policy.Region != "" && (len(args) != 1 || args[0] != policy.Region) {
		return "", nil, deny
	}
	if policy.Dataset != nil {
		return policy.Dataset.bindRows(stmt, args)
	}
	return stmt, args, nil
}

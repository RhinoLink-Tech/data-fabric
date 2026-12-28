package security

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
)

func scopedOrders() TableAuthorizationConfig {
	scope := TableScope{Schema: "sales", Table: "orders", Columns: []string{"id", "status"}}
	return TableAuthorizationConfig{Enabled: true, DataSources: map[string]DataSourceTablePolicy{
		"shared": {RowRules: []TableAccessRule{{UserID: "agent", TenantID: "tenant-a", Read: []TableScope{scope},
			Metadata: []TableScope{scope}, Filters: []RowFilter{
				{Column: "tenant", From: "tenant_id"}, {Column: "owner_id", From: "user_id"}, {Column: "region", From: "fixed", Value: "East's sales"},
			}}}},
	}}
}

func rowSelectFacts() sqlanalysis.Analysis {
	return sqlanalysis.Analysis{StatementCount: 1, IsQuery: true,
		Tables:    []sqlanalysis.TableReference{{Schema: "sales", Table: "orders"}},
		Columns:   []sqlanalysis.ColumnReference{{Schema: "sales", Table: "orders", Column: "id"}, {Schema: "sales", Table: "orders", Column: "status"}},
		RowSelect: &sqlanalysis.RowSelect{Columns: []string{"id"}, Order: "id", Equals: []string{"status"}},
	}
}

func TestGatewayRowPlanBindsIdentityAndHidesPolicyColumns(t *testing.T) {
	cfg := scopedOrders()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	a := NewTableAuthorizer(cfg)
	c := &Caller{UserID: "agent", TenantID: "tenant-a"}
	ctx := context.Background()
	for _, kind := range []model.DatabaseType{model.DatabaseTypeMySQL, model.DatabaseTypePostgreSQL} {
		source := &model.DataSource{ID: "shared", Type: kind}
		facts := rowSelectFacts()
		params := []any{"shipped"}
		sql, values, err := a.PlanRead(ctx, c, source, facts, "never re-use this SQL", params)
		if err != nil || !reflect.DeepEqual(values, []any{"shipped", "tenant-a", "agent", "East's sales"}) || !reflect.DeepEqual(params, []any{"shipped"}) {
			t.Fatalf("%s invalid binds %v", kind, err)
		}
		if strings.Contains(sql, "East") || strings.Contains(sql, "never") || strings.Count(sql, " AND ") != 3 || !strings.Contains(sql, " ORDER BY ") {
			t.Fatal(sql)
		}
		if kind == model.DatabaseTypePostgreSQL && !strings.Contains(sql, "$4") || kind == model.DatabaseTypeMySQL && strings.Count(sql, "?") != 4 {
			t.Fatal(sql)
		}
		visible, restricted, err := a.FilterColumns(ctx, c, source, facts.Tables[0], []string{"id", "owner_id", "tenant", "region"}, TablePermissionMetadata)
		if err != nil || !restricted || !reflect.DeepEqual(visible, []string{"id"}) {
			t.Fatalf("policy fields exposed: %v", visible)
		}
	}
}

func TestGatewayRowPolicyRejectsAmbiguity(t *testing.T) {
	for name, change := range map[string]func(*DataSourceTablePolicy){
		"override":          func(p *DataSourceTablePolicy) { p.AdminOverride = true },
		"unscoped grant":    func(p *DataSourceTablePolicy) { p.Rules = []TableAccessRule{{TenantID: "tenant-a"}} },
		"duplicate":         func(p *DataSourceTablePolicy) { p.RowRules = append(p.RowRules, p.RowRules[0]) },
		"missing identity":  func(p *DataSourceTablePolicy) { p.RowRules[0].UserID = "" },
		"wildcard":          func(p *DataSourceTablePolicy) { p.RowRules[0].Read[0].Schema = "*" },
		"empty columns":     func(p *DataSourceTablePolicy) { p.RowRules[0].Read[0].Columns = nil },
		"empty filters":     func(p *DataSourceTablePolicy) { p.RowRules[0].Filters = nil },
		"identity override": func(p *DataSourceTablePolicy) { p.RowRules[0].Filters[0].Value = "other" },
		"invalid key":       func(p *DataSourceTablePolicy) { p.RowRules[0].Filters[0].Column = "tenant.id" },
		"unknown operator":  func(p *DataSourceTablePolicy) { p.RowRules[0].Filters[0].From = "custom" },
		"mixed scopes":      func(p *DataSourceTablePolicy) { p.RowRules[0].Metadata[0].Table = "archive" },
		"misplaced filter":  func(p *DataSourceTablePolicy) { p.Rules, p.RowRules = p.RowRules, nil },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := scopedOrders()
			p := cfg.DataSources["shared"]
			change(&p)
			cfg.DataSources["shared"] = p
			if err := cfg.Validate(); err == nil || strings.Contains(err.Error(), "East's sales") {
				t.Fatalf("expected safe validation error, got %v", err)
			}
		})
	}
	// Readers that only understand rules must see no unfiltered grants.
	raw, _ := json.Marshal(scopedOrders().DataSources["shared"])
	var old struct{ Rules []TableAccessRule }
	if err := json.Unmarshal(raw, &old); err != nil || len(old.Rules) != 0 {
		t.Fatal("legacy readers must deny rows")
	}
}

func TestRowPlanFailsClosed(t *testing.T) {
	a := NewTableAuthorizer(scopedOrders())
	for _, scenario := range []string{"legacy analyzer", "unsupported source", "hidden order", "hidden bind", "hidden column", "two sources", "tableless", "different tenant", "different user", "missing parameter", "duplicate parameter"} {
		t.Run(scenario, func(t *testing.T) {
			caller := &Caller{UserID: "agent", TenantID: "tenant-a"}
			source := &model.DataSource{ID: "shared", Type: model.DatabaseTypePostgreSQL}
			facts := rowSelectFacts()
			params := []any{"new"}
			switch scenario {
			case "legacy analyzer":
				facts.RowSelect = nil
			case "unsupported source":
				source.Type = model.DatabaseTypeTrino
			case "hidden order":
				facts.RowSelect.Order = "tenant"
			case "hidden bind":
				facts.RowSelect.Equals[0] = "owner_id"
			case "hidden column":
				facts.RowSelect.Columns[0] = "region"
			case "two sources":
				facts.Tables = append(facts.Tables, facts.Tables[0])
			case "tableless":
				facts.Tables = nil
				facts.Columns = nil
			case "different user":
				caller.UserID = "someone"
			case "different tenant":
				caller.TenantID = "tenant-b"
			case "missing parameter":
				params = nil
			case "duplicate parameter":
				params = append(params, "new")
			}
			query, values, err := a.PlanRead(context.Background(), caller, source, facts, "unsafe", params)
			if !errors.Is(err, ErrTableAccessDenied) || query != "" || values != nil {
				t.Fatal("expected rejection before execution")
			}
		})
	}
}

func TestManagedRowSourceCapabilityAndCursorFencing(t *testing.T) {
	cfg := scopedOrders()
	source := &model.DataSource{ID: "shared", Type: model.DatabaseTypeTrino, TenantID: "tenant-a"}
	a := NewTableAuthorizerWithRowSources(TableAuthorizationConfig{Enabled: true}, func(context.Context, string) (*model.DataSource, error) { return source, nil })
	m := &TablePolicyManager{authorizer: a}
	if !errors.Is(m.Validate(cfg), ErrTablePolicyInvalid) {
		t.Fatal("unsupported source accepted")
	}
	source.Type = model.DatabaseTypeMySQL
	source.TenantID = "tenant-b"
	if !errors.Is(m.Validate(cfg), ErrTablePolicyInvalid) {
		t.Fatal("mismatched tenant accepted")
	}
	source.TenantID = "tenant-a"
	if err := m.Validate(cfg); err != nil {
		t.Fatal(err)
	}
	c := &Caller{UserID: "agent", TenantID: "tenant-a"}
	ctx := context.Background()
	old := a.RowGuard(ctx, source, c)
	a.current.Store(&TableAuthorizationSnapshot{Config: cfg})
	bound := a.RowGuard(ctx, source, c)
	if old == bound {
		t.Fatal("new policy didn't close old results")
	}
	next := scopedOrders()
	next.DataSources["shared"].RowRules[0].Filters[2].Value = "south"
	pinned := a.PinRequest(ctx)
	a.current.Store(&TableAuthorizationSnapshot{Config: next})
	if a.RowGuard(ctx, source, c) == bound || a.RowGuard(a.PinRequest(pinned), source, c) != bound {
		t.Fatal("unexpected request snapshot or guard")
	}
}

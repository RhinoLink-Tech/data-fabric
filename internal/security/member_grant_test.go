package security

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/google/uuid"
)

func memberTestRule(user, table string, filtered bool) TableAccessRule {
	scope := func() []TableScope {
		return []TableScope{{Schema: "sales", Table: table, Columns: []string{"id"}}}
	}
	r := TableAccessRule{TenantID: "tenant-a", UserID: user, Read: scope(), Metadata: scope()}
	if filtered {
		r.Filters = []RowFilter{{Column: "status", From: "fixed", Value: "shipped"}}
	}
	return r
}

func memberTestManager(t *testing.T, sources map[string]DataSourceTablePolicy) (*TablePolicyManager, *model.DataSource) {
	t.Helper()
	ds := &model.DataSource{ID: "orders-db", Type: model.DatabaseTypePostgreSQL, TenantID: "tenant-a", Status: model.DataSourceStatusActive, UpdatedAt: time.Now().UTC()}
	cfg := TableAuthorizationConfig{Enabled: true, DataSources: sources}
	a := NewTableAuthorizerWithRowSources(cfg, func(_ context.Context, id string) (*model.DataSource, error) {
		if id != ds.ID {
			return nil, ErrTableAccessDenied
		}
		return ds, nil
	})
	db := openTablePolicyTestDB(t, "file:"+uuid.NewString()+"?mode=memory&cache=shared")
	m, err := NewTablePolicyManager(db, a, cfg, "member-test")
	if err != nil {
		t.Fatal(err)
	}
	m.SetColumnProbe(func(ctx context.Context, id, schema, table string) (map[string]string, error) {
		if id != "orders-db" || schema != "sales" || table != "orders" {
			t.Fatal("unexpected probe", id, schema, table)
		}
		return sampleProbe(ctx, id, schema, table)
	})
	return m, ds
}

func TestPrepareMemberGrantIsolatedDraft(t *testing.T) {
	before := memberTestRule("wang", "orders", true)
	before.Read[0].Columns = []string{"id", "amount"}
	before.Metadata[0].Columns = []string{"id", "amount"}
	before.Filters[0].Value = "new"
	peer := memberTestRule("li", "orders", true)
	other := memberTestRule("wang", "items", true)
	tenantB := memberTestRule("wang", "orders", false)
	tenantB.TenantID = "tenant-b"
	tenantB.Metadata[0].Columns = []string{}
	tenantB.Read[0].Columns = nil
	cfg := map[string]DataSourceTablePolicy{
		"orders-db": {RowRules: []TableAccessRule{peer, before, other}},
		"other-db":  {Rules: []TableAccessRule{tenantB}},
		"review-db": {Approval: &ApprovalPolicy{Generation: 1, Bindings: []ApprovalBinding{
			{Name: "orders", Kind: "member", Reviewer: "reviewer", SubjectVersion: 1, MaxSeconds: 120, Rule: peer},
		}}},
	}
	m, ds := memberTestManager(t, cfg)
	if err := m.EnableAccessApprovals(); err != nil {
		t.Fatal(err)
	}
	change := memberTestRule("wang", "orders", true)
	got, rev, old, err := m.PrepareMemberGrant(t.Context(), ds.TenantID, ds.ID, change)
	if err != nil || rev != "1" || !reflect.DeepEqual(old, &before) {
		t.Fatal(rev, old, err)
	}
	if !reflect.DeepEqual(got.DataSources["orders-db"].RowRules, []TableAccessRule{peer, change, other}) ||
		!reflect.DeepEqual(got.DataSources["other-db"], cfg["other-db"]) ||
		!reflect.DeepEqual(got.DataSources["review-db"], cfg["review-db"]) {
		t.Fatal("unrelated change", got)
	}
	change.Read[0].Columns[0] = "changed"
	if got.DataSources["orders-db"].RowRules[1].Read[0].Columns[0] != "id" {
		t.Fatal("draft aliases input")
	}
	old.Read[0].Columns[0] = "changed"
	old.Filters[0].Value = "changed"
	got.DataSources["orders-db"].RowRules[0].Metadata[0].Columns[0] = "changed"
	got.DataSources["orders-db"].RowRules[2].Filters[0].Value = "changed"
	got.DataSources["review-db"].Approval.Bindings[0].Rule.Read[0].Columns[0] = "changed"
	delete(got.DataSources, "other-db")
	snap := m.CurrentSnapshot()
	if snap.Revision != "1" || !reflect.DeepEqual(snap.Config.DataSources, cfg) {
		t.Fatal("mutated policy", snap)
	}
	if events, err := m.Publications(t.Context(), 10); err != nil || len(events) != 1 {
		t.Fatal("unexpected write", events, err)
	}
}

func TestPrepareMemberGrantNewAndReplacement(t *testing.T) {
	plain := memberTestRule("wang", "orders", false)
	filtered := memberTestRule("wang", "orders", true)
	for _, tc := range []struct {
		name    string
		sources map[string]DataSourceTablePolicy
		change  TableAccessRule
		prior   *TableAccessRule
	}{
		{"empty policy", nil, plain, nil},
		{"empty source", map[string]DataSourceTablePolicy{"orders-db": {}}, filtered, nil},
		{"exact replacement", map[string]DataSourceTablePolicy{"orders-db": {Rules: []TableAccessRule{plain}}}, filtered, &plain},
		{"unchanged", map[string]DataSourceTablePolicy{"orders-db": {Rules: []TableAccessRule{plain}}}, plain, &plain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, ds := memberTestManager(t, tc.sources)
			got, rev, prior, err := m.PrepareMemberGrant(t.Context(), ds.TenantID, ds.ID, tc.change)
			p := got.DataSources[ds.ID]
			if err != nil || rev != "1" || !got.Enabled || !reflect.DeepEqual(prior, tc.prior) ||
				!reflect.DeepEqual(p.accessRules(), []TableAccessRule{tc.change}) || (len(p.RowRules) > 0) != (len(tc.change.Filters) > 0) {
				t.Fatal(got, rev, prior, err)
			}
		})
	}
}

func TestPrepareMemberGrantRejectsAmbiguousAccess(t *testing.T) {
	plain := memberTestRule("wang", "orders", false)
	row := memberTestRule("wang", "orders", true)
	tenant := memberTestRule("", "orders", false)
	user := memberTestRule("wang", "orders", false)
	user.TenantID = ""
	otherTenant := memberTestRule("wang", "orders", false)
	otherTenant.TenantID = "tenant-b"
	combined := memberTestRule("wang", "orders", false)
	combined.Metadata = append(combined.Metadata, TableScope{Schema: "sales", Table: "items"})
	metadata := TableAccessRule{TenantID: "tenant-a", Metadata: []TableScope{{Schema: "*", Table: "*"}}}
	for name, p := range map[string]DataSourceTablePolicy{
		"approval":                {Approval: &ApprovalPolicy{}},
		"override":                {AdminOverride: true},
		"whole tenant":            {Rules: []TableAccessRule{tenant}},
		"whole tenant plus exact": {Rules: []TableAccessRule{tenant, plain}},
		"no tenant":               {Rules: []TableAccessRule{user}},
		"wrong tenant":            {Rules: []TableAccessRule{otherTenant}},
		"overlapping metadata":    {Rules: []TableAccessRule{plain, metadata}},
		"wildcard":                {Rules: []TableAccessRule{memberTestRule("wang", "*", false)}},
		"combined tables":         {Rules: []TableAccessRule{combined}},
		"duplicate":               {Rules: []TableAccessRule{plain, plain}},
		"other filtered grant":    {RowRules: []TableAccessRule{row, memberTestRule("li", "orders", true)}},
	} {
		t.Run(name, func(t *testing.T) {
			m, ds := memberTestManager(t, map[string]DataSourceTablePolicy{"orders-db": p})
			m.SetColumnProbe(func(context.Context, string, string, string) (map[string]string, error) {
				t.Fatal("conflict reached source metadata")
				return nil, nil
			})
			got, rev, prior, err := m.PrepareMemberGrant(t.Context(), ds.TenantID, ds.ID, plain)
			if err == nil || rev != "" || prior != nil || got.Enabled {
				t.Fatal(got, rev, prior, err)
			}
		})
	}
}

func TestPrepareMemberGrantRejectsInvalidInputs(t *testing.T) {
	m, ds := memberTestManager(t, nil)
	for name, mutate := range map[string]func(*TableAccessRule){
		"empty user":        func(r *TableAccessRule) { r.UserID = "" },
		"system":            func(r *TableAccessRule) { r.UserID = SystemUserID },
		"tenant mismatch":   func(r *TableAccessRule) { r.TenantID = "tenant-b" },
		"no read":           func(r *TableAccessRule) { r.Read = nil },
		"metadata mismatch": func(r *TableAccessRule) { r.Metadata[0].Columns = []string{"status"} },
		"wildcard table":    func(r *TableAccessRule) { r.Read[0].Table = "*"; r.Metadata = r.Read },
		"no schema":         func(r *TableAccessRule) { r.Read[0].Schema = ""; r.Metadata = r.Read },
		"no columns":        func(r *TableAccessRule) { r.Read[0].Columns = nil; r.Metadata = r.Read },
		"duplicate columns": func(r *TableAccessRule) { r.Read[0].Columns = []string{"id", "id"}; r.Metadata = r.Read },
		"all columns":       func(r *TableAccessRule) { r.Read[0].Columns = []string{"*"}; r.Metadata = r.Read },
		"unknown ordinary column": func(r *TableAccessRule) {
			r.Filters = nil
			r.Read[0].Columns = []string{"no_such"}
			r.Metadata = r.Read
		},
		"unknown filter":  func(r *TableAccessRule) { r.Filters[0].Column = "missing" },
		"non-text filter": func(r *TableAccessRule) { r.Filters[0].Column = "amount" },
		"invalid filter":  func(r *TableAccessRule) { r.Filters[0].From = "untrusted" },
	} {
		t.Run(name, func(t *testing.T) {
			r := memberTestRule("wang", "orders", true)
			mutate(&r)
			if _, _, _, err := m.PrepareMemberGrant(t.Context(), ds.TenantID, ds.ID, r); err == nil {
				t.Fatal("accepted invalid grant")
			}
		})
	}
}

func TestPrepareMemberGrantRechecksSourceAndHead(t *testing.T) {
	grant := memberTestRule("wang", "orders", true)
	for _, name := range []string{"wrong tenant", "inactive", "shared", "unsupported rows", "missing probe", "probe fails", "stale", "changed during probe", "new revision"} {
		t.Run(name, func(t *testing.T) {
			m, ds := memberTestManager(t, nil)
			want := ErrTableAccessDenied
			switch name {
			case "wrong tenant":
				ds.TenantID = "tenant-b"
			case "inactive":
				ds.Status = model.DataSourceStatusInactive
			case "shared":
				ds.SharedReadOnly = true
			case "unsupported rows":
				ds.Type = model.DatabaseTypeTrino
				want = ErrTablePolicyInvalid
			case "missing probe":
				m.SetColumnProbe(nil)
				want = ErrTablePolicyUnavailable
			case "probe fails":
				m.SetColumnProbe(func(context.Context, string, string, string) (map[string]string, error) {
					return nil, errors.New("offline")
				})
				want = ErrScopeMismatch
			case "stale":
				m.authorizer.lastSyncNS.Store(0)
				want = ErrTablePolicyUnavailable
			case "changed during probe", "new revision":
				if name == "new revision" {
					want = ErrTablePolicyRevisionConflict
				}
				m.SetColumnProbe(func(ctx context.Context, src, schema, table string) (map[string]string, error) {
					if name == "changed during probe" {
						ds.UpdatedAt = ds.UpdatedAt.Add(time.Second)
					} else {
						if err := m.db.Model(&tablePolicyHead{}).Where("id = ?", tablePolicyHeadID).Update("revision", 2).Error; err != nil {
							t.Fatal(err)
						}
					}
					return sampleProbe(ctx, src, schema, table)
				})
			}
			if _, _, _, err := m.PrepareMemberGrant(t.Context(), "tenant-a", ds.ID, grant); !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
}

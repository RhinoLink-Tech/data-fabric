package security

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
)

// TestEnterpriseMatrixTableAndColumnAuthorization checks source access and the
// authorizer's decisions for resolved references. The row IDs in the matrix
// are deliberately out of scope: this test neither parses SQL nor reads rows.
func TestEnterpriseMatrixTableAndColumnAuthorization(t *testing.T) {
	raw, err := os.ReadFile("../../docs/validation/enterprise/v1/matrix.json")
	if err != nil {
		t.Fatal(err)
	}
	var matrix struct {
		Subjects []struct {
			ID       string   `json:"id"`
			Tenant   string   `json:"tenant"`
			Source   string   `json:"source"`
			Read     []string `json:"read"`
			Metadata []string `json:"metadata"`
		} `json:"subjects"`
	}
	if err := json.Unmarshal(raw, &matrix); err != nil {
		t.Fatal(err)
	}

	columns := []string{"tenant_id", "region", "order_id", "status", "amount"}
	orders := sqlanalysis.TableReference{Schema: "public", Table: "orders"}
	sources := map[string]*model.DataSource{
		"orders-a": {ID: "orders-a", TenantID: "A", Type: model.DatabaseTypePostgreSQL},
		"orders-b": {ID: "orders-b", TenantID: "B", Type: model.DatabaseTypePostgreSQL},
	}
	scopes := func(names []string) []TableScope {
		if len(names) == 0 {
			return nil // No table grant. A scope with omitted columns would grant all columns.
		}
		for i, name := range names {
			if !slices.Contains(columns, name) || slices.Contains(names[:i], name) {
				t.Fatalf("unknown or repeated column %q", name)
			}
		}
		return []TableScope{{Schema: orders.Schema, Table: orders.Table, Columns: names}}
	}
	config := TableAuthorizationConfig{Enabled: true, DataSources: make(map[string]DataSourceTablePolicy)}
	seen := make(map[[2]string]bool)
	coverage := make(map[[2]bool]bool)
	for _, s := range matrix.Subjects {
		key := [2]string{s.Tenant, s.ID}
		source := sources[s.Source]
		if source == nil || source.TenantID != s.Tenant || s.ID == "" || seen[key] {
			t.Fatalf("invalid or repeated subject %q in tenant %q for %q", s.ID, s.Tenant, s.Source)
		}
		seen[key] = true
		coverage[[2]bool{len(s.Read) > 0, len(s.Metadata) > 0}] = true
		policy := config.DataSources[s.Source]
		policy.Rules = append(policy.Rules, TableAccessRule{
			UserID: s.ID, TenantID: s.Tenant, Read: scopes(s.Read), Metadata: scopes(s.Metadata),
		})
		config.DataSources[s.Source] = policy
	}
	if len(config.DataSources) != 2 || len(coverage) != 4 {
		t.Fatal("matrix must exercise both sources and all four combinations of read and metadata grants")
	}
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	authorizer := NewTableAuthorizer(config)
	for _, s := range matrix.Subjects {
		t.Run(s.Tenant+"/"+s.ID, func(t *testing.T) {
			ctx := authorizer.PinRequest(t.Context())
			caller := &Caller{UserID: s.ID, TenantID: s.Tenant}
			source := sources[s.Source]
			check := func(label string, err error, allow bool) {
				t.Helper()
				if (allow && err != nil) || (!allow && !errors.Is(err, ErrTableAccessDenied)) {
					t.Errorf("%s: want allowed=%v, got %v", label, allow, err)
				}
			}
			if !caller.CanRead(source) {
				t.Fatal("own-tenant source access denied before table policy")
			}
			refs := []sqlanalysis.TableReference{orders}
			unlisted := []sqlanalysis.TableReference{{Schema: "public", Table: "unlisted"}}
			check("table read", authorizer.AuthorizeReferences(ctx, caller, source, refs, TablePermissionRead), len(s.Read) > 0)
			check("table metadata", authorizer.AuthorizeReferences(ctx, caller, source, refs, TablePermissionMetadata), len(s.Metadata) > 0)
			for _, permission := range []TablePermission{TablePermissionRead, TablePermissionMetadata} {
				check("unlisted table "+string(permission), authorizer.AuthorizeReferences(ctx, caller, source, unlisted, permission), false)
			}
			for id, other := range sources {
				if id == source.ID {
					continue
				}
				if caller.CanRead(other) {
					t.Errorf("unexpected access to foreign source %q", id)
				}
				wrongTenant := &Caller{UserID: s.ID, TenantID: other.TenantID}
				for _, permission := range []TablePermission{TablePermissionRead, TablePermissionMetadata} {
					check("foreign source "+string(permission), authorizer.AuthorizeReferences(ctx, caller, other, refs, permission), false)
					check("foreign tenant "+string(permission), authorizer.AuthorizeReferences(ctx, wrongTenant, source, refs, permission), false)
				}
			}

			analysis := sqlanalysis.Analysis{IsQuery: true, Tables: refs}
			for _, name := range columns {
				analysis.Columns = []sqlanalysis.ColumnReference{{Schema: orders.Schema, Table: orders.Table, Column: name}}
				check("read "+name, authorizer.AuthorizeAnalysis(ctx, caller, source, analysis, TablePermissionRead), slices.Contains(s.Read, name))
			}
			analysis.Columns = nil
			analysis.UnresolvedColumns = true
			check("unresolved columns", authorizer.AuthorizeAnalysis(ctx, caller, source, analysis, TablePermissionRead), false)

			visible, _, err := authorizer.FilterColumns(ctx, caller, source, orders, columns, TablePermissionMetadata)
			check("metadata", err, len(s.Metadata) > 0)
			want := slices.Clone(s.Metadata)
			slices.Sort(want)
			slices.Sort(visible)
			if !slices.Equal(visible, want) {
				t.Errorf("metadata columns = %v, want %v", visible, want)
			}
		})
	}
}

package security

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

var previewAdmin = &Caller{UserID: "admin", TenantID: "tenant-a", Roles: []string{AdminRole}}

func previewInput() EffectiveAccessInput {
	return EffectiveAccessInput{Source: "shared", Subject: "agent", Schema: "sales", Table: "orders", ExpectedRevision: 2}
}
func sampleProbe(context.Context, string, string, string) (map[string]string, error) {
	return map[string]string{"tenant": "varchar(16)", "owner_id": "text", "region": "character varying", "id": "int", "status": "varchar", "amount": "decimal"}, nil
}

func TestEffectiveAccessBoundToPrimaryAndLease(t *testing.T) {
	f := temporaryFixtureForTest(t)
	in := previewInput()
	ctx := context.Background()
	calls := 0
	f.manager.SetColumnProbe(func(ctx context.Context, src, schema, table string) (map[string]string, error) {
		calls++
		if src != "shared" || schema != "sales" || table != "orders" {
			t.Fatal("unverified scope reached database")
		}
		return sampleProbe(ctx, src, schema, table)
	})
	if _, err := f.manager.EffectiveAccess(ctx, previewAdmin, in); err == nil {
		t.Fatal("pending template should not grant")
	}
	r := f.grant(t)
	for _, op := range []*Caller{nil, f.user, {TenantID: "tenant-b", UserID: "admin", Roles: []string{AdminRole}}} {
		if _, err := f.manager.EffectiveAccess(ctx, op, in); err == nil {
			t.Fatal("unauthorized preview")
		}
	}
	changed := in
	changed.Schema = "another"
	if _, err := f.manager.EffectiveAccess(ctx, previewAdmin, changed); err == nil {
		t.Fatal("different schema")
	}
	if calls != 0 {
		t.Fatal("denial reached metadata")
	}
	got, err := f.manager.EffectiveAccess(ctx, previewAdmin, in)
	if err != nil || !got.Filtered || got.RequestID != r.ID || got.Matched != 1 || got.ExpiresAt != r.Proposal.ExpiresAt ||
		!reflect.DeepEqual(got.Read, []string{"id"}) || !reflect.DeepEqual(got.Metadata, []string{"id"}) {
		t.Fatal("incorrect effective response", got, err)
	}
	f.manager.SetColumnProbe(func(ctx context.Context, src, schema, table string) (map[string]string, error) {
		if _, err := f.manager.AccessRequests().Revoke(f.reviewer, r.ID, r.Version); err != nil {
			t.Fatal(err)
		}
		return sampleProbe(ctx, src, schema, table)
	})
	if res, err := f.manager.EffectiveAccess(ctx, previewAdmin, in); err == nil || res.RequestID != "" || len(res.Read) > 0 {
		t.Fatal("released revoked preview")
	}
}

func TestEffectiveAccessOverlappingAndUnrestricted(t *testing.T) {
	f := temporaryFixtureForTest(t)
	source := f.source
	source.ID = "other"
	f.a.rowSource = func(context.Context, string) (*model.DataSource, error) { return &source, nil }
	f.manager.SetColumnProbe(sampleProbe)
	cfg := f.policy()
	scope := func(cols ...string) []TableScope {
		return []TableScope{{Schema: "sales", Table: "orders", Columns: cols}}
	}
	cfg.DataSources["other"] = DataSourceTablePolicy{AdminOverride: true, Rules: []TableAccessRule{
		{TenantID: "tenant-a", Read: scope("id"), Metadata: scope("id")},
		{UserID: "agent", Read: scope("status")},
		{UserID: "manager", Read: scope()},
	}}
	if _, err := f.manager.Publish(context.Background(), 2, "operator", cfg); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := previewInput()
	in.Source = "other"
	if _, err := f.manager.EffectiveAccess(ctx, previewAdmin, in); !errors.Is(err, ErrTablePolicyRevisionConflict) {
		t.Fatal(err)
	}
	in.ExpectedRevision = 3
	res, err := f.manager.EffectiveAccess(ctx, previewAdmin, in)
	if err != nil || res.Matched != 2 || res.ReadAll || !res.AdminOverride || !reflect.DeepEqual(res.Read, []string{"id", "status"}) ||
		!reflect.DeepEqual(res.Metadata, []string{"id"}) {
		t.Fatal(err, res)
	}
	in.Subject = "manager"
	res, err = f.manager.EffectiveAccess(ctx, previewAdmin, in)
	if err != nil || !res.ReadAll || res.MetadataAll || len(res.Read) != 6 || len(res.Metadata) != 1 {
		t.Fatal(err, res)
	}
}

func TestEffectiveAccessPreflightDoesNotBlockRemoval(t *testing.T) {
	f := temporaryFixtureForTest(t)
	ctx := context.Background()
	cfg := f.policy()
	x := cfg.DataSources["shared"].Approval.Bindings[0]
	x.Rule.Filters = append([]RowFilter(nil), x.Rule.Filters...)
	x.Rule.Filters[0].Column = "amount"
	cfg.DataSources["shared"].Approval.Bindings[0] = x
	f.manager.SetColumnProbe(sampleProbe)
	if err := f.manager.ValidateContext(ctx, cfg); !errors.Is(err, ErrScopeMismatch) {
		t.Fatal("numeric filter was accepted", err)
	}
	x.Rule.Filters[0].Column = "missing"
	if err := f.manager.ValidateContext(ctx, cfg); !errors.Is(err, ErrScopeMismatch) {
		t.Fatal("unknown filter was accepted", err)
	}
	cfg.DataSources["shared"].Approval.Bindings = nil
	f.manager.SetColumnProbe(func(context.Context, string, string, string) (map[string]string, error) {
		t.Fatal("lookup on revoke")
		return nil, nil
	})
	if _, err := f.manager.Publish(ctx, 2, "operator", cfg); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalIdentityChangeFencesExistingReads(t *testing.T) {
	for _, change := range []string{"application disabled", "sponsor changed", "reviewer changed", "new subject version"} {
		t.Run(change, func(t *testing.T) {
			f := temporaryFixtureForTest(t)
			f.grant(t)
			ctx := context.Background()
			bound, check, err := f.a.BindAccess(ctx, f.user, &f.source)
			if err != nil || check == nil {
				t.Fatal(err)
			}
			cfg := f.policy()
			p := cfg.DataSources[f.source.ID].Approval
			switch change {
			case "application disabled":
				p.Bindings = nil
			case "sponsor changed":
				p.Bindings[0].Sponsor = "new-owner"
			case "reviewer changed":
				p.Bindings[0].Reviewer = "new-reviewer"
			case "new subject version":
				p.Bindings[0].SubjectVersion++
			}
			if _, err = f.manager.Publish(ctx, 2, "operator", cfg); err != nil {
				t.Fatal(err)
			}
			if check.Confirm(bound) == nil {
				t.Fatal("buffered result survived an identity change")
			}
			if _, _, err = f.a.BindAccess(ctx, f.user, &f.source); err == nil {
				t.Fatal("old identity still has access")
			}
			if _, err = f.manager.Publish(ctx, 3, "operator", f.policy()); err != nil {
				t.Fatal(err)
			}
			if _, _, err = f.a.BindAccess(ctx, f.user, &f.source); err == nil {
				t.Fatal("restoring a binding restored a revoked lease")
			}
		})
	}
}

func TestApprovalContinuationEvidenceStaysOnOriginalGrant(t *testing.T) {
	f := temporaryFixtureForTest(t)
	r := f.grant(t)
	ctx := WithAccessCapture(context.Background())
	RecordAccessBinding(ctx, "old", f.source.ID)
	if _, _, err := f.a.BindAccess(ctx, f.user, &f.source); err != nil {
		t.Fatal(err)
	}
	if got := AccessBinding(ctx); got.RequestID != "old" {
		t.Fatal("original grant was replaced")
	}
	fresh := WithAccessCapture(context.Background())
	if _, _, err := f.a.BindAccess(fresh, f.user, &f.source); err != nil {
		t.Fatal(err)
	}
	if got := AccessBinding(fresh); got.RequestID != r.ID || got.SourceID != f.source.ID {
		t.Fatal("missing current grant")
	}
}

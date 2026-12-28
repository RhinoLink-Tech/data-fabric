package security

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
	"gorm.io/gorm"
)

type temporaryFixture struct {
	db                  *gorm.DB
	source              model.DataSource
	a                   *TableAuthorizer
	manager             *TablePolicyManager
	binding             ApprovalBinding
	user                *Caller
	requester, reviewer context.Context
}

func temporaryFixtureForTest(t *testing.T) *temporaryFixture {
	t.Helper()
	db := openTablePolicyTestDB(t, filepath.Join(t.TempDir(), "grants.db"))
	if err := db.AutoMigrate(&model.DataSource{}); err != nil {
		t.Fatal(err)
	}
	ds := model.DataSource{ID: "shared", Name: "orders-only", Type: model.DatabaseTypeMySQL, Status: model.DataSourceStatusActive, OwnerID: "registrar", TenantID: "tenant-a"}
	if err := db.Create(&ds).Error; err != nil {
		t.Fatal(err)
	}
	binding := ApprovalBinding{Name: "east", Kind: "application", SubjectVersion: 1, Sponsor: "sponsor", Reviewer: "reviewer", MaxSeconds: 600,
		Rule: scopedOrders().DataSources["shared"].RowRules[0]}
	initial := TableAuthorizationConfig{Enabled: true}
	a := NewTableAuthorizerWithRowSources(initial, func(ctx context.Context, id string) (*model.DataSource, error) { return &ds, nil })
	m, err := NewTablePolicyManager(db, a, initial, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.EnableAccessApprovals(); err != nil {
		t.Fatal(err)
	}
	f := &temporaryFixture{db: db, source: ds, a: a, manager: m, binding: binding, user: &Caller{UserID: "agent", TenantID: "tenant-a"},
		requester: WithApprovalActor(context.Background(), &Caller{UserID: "sponsor", TenantID: "tenant-a", Roles: []string{"access_requester"}}),
		reviewer:  WithApprovalActor(context.Background(), &Caller{UserID: "reviewer", TenantID: "tenant-a", Roles: []string{"access_reviewer"}})}
	if _, err := m.Publish(context.Background(), 1, "admin", f.policy()); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *temporaryFixture) policy() TableAuthorizationConfig {
	return TableAuthorizationConfig{Enabled: true, DataSources: map[string]DataSourceTablePolicy{
		f.source.ID: {Approval: &ApprovalPolicy{Bindings: []ApprovalBinding{f.binding}}},
	}}
}

func (f *temporaryFixture) grant(t *testing.T) approval.Request {
	t.Helper()
	store := f.manager.AccessRequests()
	now := time.Now().Unix()
	p := approval.Proposal{Target: f.binding.Target(f.source.ID), ValidFrom: now - 5, ExpiresAt: now + 300,
		Columns: approval.Columns{Read: []string{"id"}, Metadata: []string{"id"}}, Purpose: "test"}
	r, err := store.Submit(f.requester, p)
	if err != nil {
		t.Fatal("submit", err)
	}
	if _, err = store.Review(f.reviewer, r.ID, 1, true); err != nil {
		t.Fatal("review", err)
	}
	if _, _, err = f.a.BindAccess(context.Background(), f.user, &f.source); err == nil {
		t.Fatal("review opened access")
	}
	active, err := store.Activate(f.reviewer, r.ID, 2)
	if err != nil {
		t.Fatal("activate", err)
	}
	return active
}

func TestApprovalBufferedResponseAndReissue(t *testing.T) {
	f := temporaryFixtureForTest(t)
	first := f.grant(t)
	ctx, check, err := f.a.BindAccess(context.Background(), f.user, &f.source)
	if err != nil || check == nil || check.Confirm(ctx) != nil {
		t.Fatal("expected eligible lease", err)
	}
	original := f.a.RowGuard(ctx, &f.source, f.user)
	// The maximum includes status but this request only asked for id.
	facts := rowSelectFacts()
	if _, _, err := f.a.PlanRead(ctx, f.user, &f.source, facts, "", []any{"new"}); !errors.Is(err, ErrTableAccessDenied) {
		t.Fatal("wider than approved")
	}
	facts.Columns = facts.Columns[:1]
	facts.RowSelect.Equals = nil
	if _, args, err := f.a.PlanRead(ctx, f.user, &f.source, facts, "", nil); err != nil || len(args) != 3 {
		t.Fatal("missing required row predicates", err)
	}
	if _, _, err := f.a.PlanRead(context.Background(), f.user, &f.source, facts, "", nil); err == nil {
		t.Fatal("unbound caller")
	}
	if _, err := f.manager.AccessRequests().Revoke(f.reviewer, first.ID, 3); err != nil {
		t.Fatal(err)
	}
	if check.Confirm(ctx) == nil {
		t.Fatal("released buffered response after revoke")
	}
	second := f.grant(t)
	next, _, err := f.a.BindAccess(context.Background(), f.user, &f.source)
	if err != nil || first.ID == second.ID || check.Confirm(ctx) == nil || original == f.a.RowGuard(next, &f.source, f.user) {
		t.Fatal("new approval adopted stale cursor")
	}
}

func TestApprovalTemplateIsStickyAndReplayCannotRevive(t *testing.T) {
	f := temporaryFixtureForTest(t)
	f.grant(t)
	ctx := context.Background()
	old := f.manager.CurrentSnapshot().Config
	for _, p := range []TableAuthorizationConfig{scopedOrders(), {Enabled: true}} {
		if _, err := f.manager.Publish(ctx, 2, "admin", p); !errors.Is(err, ErrTablePolicyInvalid) {
			t.Fatal("removed designation", err)
		}
	}
	_, check, err := f.a.BindAccess(ctx, f.user, &f.source)
	if err != nil {
		t.Fatal(err)
	}
	unrelated := f.policy()
	unrelated.DataSources["other"] = DataSourceTablePolicy{Rules: []TableAccessRule{{UserID: "other"}}}
	if _, err := f.manager.Publish(ctx, 2, "admin", unrelated); err != nil || check.Confirm(ctx) != nil {
		t.Fatal("unrelated publication", err)
	}
	closed := f.policy()
	closed.DataSources["shared"].Approval.Bindings = []ApprovalBinding{}
	if _, err := f.manager.Publish(ctx, 3, "admin", closed); err != nil {
		t.Fatal(err)
	}
	if check.Confirm(ctx) == nil {
		t.Fatal("removed binding remained usable")
	}
	if _, err := f.manager.Publish(ctx, 4, "admin", old); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.a.BindAccess(ctx, f.user, &f.source); err == nil {
		t.Fatal("historical replay restored old lease")
	}
	if _, err := f.manager.AccessRequests().Lookup(f.requester, f.binding.Target("shared")); err != nil {
		t.Fatal(err)
	}
	f.grant(t)
}

func TestApprovalLiveSourceAndPolicyAreMandatory(t *testing.T) {
	for _, name := range []string{"stale owner", "missing journal", "source disabled", "unavailable primary", "missing store", "tenant mismatch", "changed source"} {
		t.Run(name, func(t *testing.T) {
			f := temporaryFixtureForTest(t)
			f.grant(t)
			ctx, check, err := f.a.BindAccess(context.Background(), f.user, &f.source)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "stale owner":
				f.a.lastSyncNS.Store(0)
			case "missing journal":
				if err := f.db.Exec("DELETE FROM df_access_review_events WHERE state = 'active'").Error; err != nil {
					t.Fatal(err)
				}
			case "source disabled":
				if err := f.db.Model(&f.source).Update("status", model.DataSourceStatusInactive).Error; err != nil {
					t.Fatal(err)
				}
			case "unavailable primary":
				if err := f.db.Exec("DROP TABLE df_access_requests").Error; err != nil {
					t.Fatal(err)
				}
			case "missing store":
				f.a.leases = nil
			case "tenant mismatch":
				f.user.TenantID = "different"
			case "changed source":
				if err := f.db.Model(&f.source).UpdateColumn("updated_at", f.source.UpdatedAt.Add(time.Second)).Error; err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := f.a.BindAccess(context.Background(), f.user, &f.source); err == nil {
				t.Fatal("expected read rejection")
			}
			if name != "missing store" && name != "tenant mismatch" && check.Confirm(ctx) == nil {
				t.Fatal("released unverified page")
			}
		})
	}
}

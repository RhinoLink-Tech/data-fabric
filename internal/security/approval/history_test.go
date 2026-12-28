package approval

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestApprovalHistoryOnlyForExactTenant(t *testing.T) {
	s := fixture(t)
	r := submit(t, s)
	if _, err := s.Review(verified("bob"), r.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Activate(verified("bob"), r.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revoke(verified("bob"), r.ID, 3); err != nil {
		t.Fatal(err)
	}
	tenant := r.Proposal.Target.Tenant
	history, err := s.History(context.Background(), tenant, r.ID)
	if err != nil || len(history.Steps) != 4 || history.Steps[3].State != Revoked || history.RequestID != r.ID || history.Schema != r.Proposal.Target.Schema || history.Table != r.Proposal.Target.Table {
		t.Fatal("invalid journal", err)
	}
	for _, other := range []string{"", tenant + "-other", strings.ToUpper(tenant)} {
		if other == tenant {
			continue
		}
		if got, err := s.History(context.Background(), other, r.ID); !errors.Is(err, ErrDenied) || got.RequestID != "" {
			t.Fatal("cross-tenant history")
		}
	}
	if err = s.db.Exec("DELETE FROM df_access_review_events WHERE request_id = ? AND version = ?", r.ID, 2).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = s.History(context.Background(), tenant, r.ID); !errors.Is(err, ErrUnavailable) {
		t.Fatal("gap was not surfaced")
	}
}

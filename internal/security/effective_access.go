package security

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
)

// ColumnProbe is installed before a manager starts serving requests.
type ColumnProbe func(ctx context.Context, source, schema, table string) (map[string]string, error)

func (m *TablePolicyManager) SetColumnProbe(probe ColumnProbe) { m.columns = probe }
func (m *TablePolicyManager) CanPreview() bool {
	return m != nil && m.columns != nil && m.authorizer != nil && m.authorizer.rowSource != nil
}

type EffectiveAccessInput struct {
	ExpectedRevision int64  `json:"expectedRevision"`
	Source           string `json:"sourceId"`
	Subject          string `json:"subject"`
	Schema           string `json:"schema"`
	Table            string `json:"table"`
}

type EffectiveAccess struct {
	Revision      string   `json:"revision"`
	Tenant        string   `json:"tenant"`
	Read          []string `json:"read"`
	Metadata      []string `json:"metadata"`
	ReadAll       bool     `json:"readAll"`
	MetadataAll   bool     `json:"metadataAll"`
	Matched       int      `json:"matchedRules"`
	Filtered      bool     `json:"rowFiltered"`
	AdminOverride bool     `json:"adminOverride"`
	RequestID     string   `json:"requestId,omitempty"`
	ExpiresAt     int64    `json:"expiresAt,omitempty"`
}

var ErrScopeMismatch = errors.New("managed table or column cannot be verified")

func validFields(rule TableAccessRule, columns map[string]string) bool {
	for _, scopes := range [][]TableScope{rule.Read, rule.Metadata} {
		for _, s := range scopes {
			for _, name := range s.Columns {
				if columns[name] == "" {
					return false
				}
			}
		}
	}
	for _, filter := range rule.Filters {
		t, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(columns[filter.Column])), "(")
		// Fixed-length and non-text comparison semantics are not part of the pilot.
		switch strings.TrimSpace(t) {
		case "text", "varchar", "character varying", "tinytext", "mediumtext", "longtext":
		default:
			return false
		}
	}
	return true
}

func rowBindings(p DataSourceTablePolicy) []TableAccessRule {
	if p.Approval == nil {
		return p.RowRules
	}
	rules := make([]TableAccessRule, 0, len(p.Approval.Bindings))
	for _, b := range p.Approval.Bindings {
		rules = append(rules, b.Rule)
	}
	return rules
}

// Probe only added or modified grants. A broken/offline source must not
// prevent removal of its grants or unrelated policy updates.
func (m *TablePolicyManager) validateManagedFields(ctx context.Context, cfg TableAuthorizationConfig) error {
	if !m.CanPreview() || m.AccessRequests() == nil {
		return nil
	}
	old := m.CurrentSnapshot().Config.DataSources
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	checked := map[[3]string]map[string]string{}
	for id, p := range cfg.DataSources {
		prior := rowBindings(old[id])
		for _, rule := range rowBindings(p) {
			if slices.ContainsFunc(prior, func(r TableAccessRule) bool { return reflect.DeepEqual(r, rule) }) {
				continue
			}
			s := rule.Read[0]
			key := [3]string{id, s.Schema, s.Table}
			if _, ok := checked[key]; !ok {
				cols, err := m.columns(ctx, id, s.Schema, s.Table)
				if err != nil {
					return errors.Join(ErrTablePolicyInvalid, ErrScopeMismatch)
				}
				checked[key] = cols
			}
			if !validFields(rule, checked[key]) {
				return errors.Join(ErrTablePolicyInvalid, ErrScopeMismatch)
			}
		}
	}
	return nil
}

func (m *TablePolicyManager) requireHead(ctx context.Context, rev int64) error {
	var head tablePolicyHead
	if err := m.db.WithContext(ctx).First(&head, tablePolicyHeadID).Error; err != nil {
		return ErrTablePolicyUnavailable
	}
	status := m.Status()
	if !status.Fresh {
		return ErrTablePolicyUnavailable
	}
	if rev != head.Revision || status.Revision != strconv.FormatInt(rev, 10) {
		return ErrTablePolicyRevisionConflict
	}
	return nil
}

// EffectiveAccess previews the current policy for a non-administrative
// identity in the operator's own tenant. It never assumes the operator's roles
// or returns ungranted schema, raw filters, column defaults or sample data.
func (m *TablePolicyManager) EffectiveAccess(ctx context.Context, operator *Caller, in EffectiveAccessInput) (EffectiveAccess, error) {
	var none EffectiveAccess
	if !m.CanPreview() || operator == nil || !operator.IsAdmin() || operator.TenantID == "" ||
		in.Subject == SystemUserID || !approvalKey.MatchString(in.Subject) || !approvalKey.MatchString(in.Source) ||
		!rowIdentifier.MatchString(in.Schema) || !rowIdentifier.MatchString(in.Table) || in.ExpectedRevision < 1 {
		return none, ErrTableAccessDenied
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	a := m.authorizer
	ctx = a.PinRequest(ctx)
	if err := m.requireHead(ctx, in.ExpectedRevision); err != nil {
		return none, err
	}
	if PolicyRevisionFromContext(ctx) != strconv.FormatInt(in.ExpectedRevision, 10) {
		return none, ErrTablePolicyRevisionConflict
	}
	subject := &Caller{UserID: in.Subject, TenantID: operator.TenantID, StrictTenantIsolation: true}
	source, err := a.rowSource(ctx, in.Source)
	if err != nil || source == nil || source.ID != in.Source || source.Status != model.DataSourceStatusActive || source.SharedReadOnly ||
		!subject.CanRead(source) || source.UpdatedAt.IsZero() {
		return none, ErrTableAccessDenied
	}
	ctx, check, err := a.BindAccess(ctx, subject, source)
	if err != nil {
		return none, err
	}
	snapshot, stale := a.activePolicy(ctx)
	if stale || snapshot == nil || !snapshot.Config.Enabled {
		return none, ErrTablePolicyUnavailable
	}
	p := snapshot.Config.DataSources[in.Source]
	ref := sqlanalysis.TableReference{Schema: in.Schema, Table: in.Table}
	table := qualifyTableReference(source, ref)
	out := EffectiveAccess{Revision: snapshot.Revision, Tenant: subject.TenantID, AdminOverride: p.AdminOverride, Filtered: len(p.RowRules) > 0}
	if check != nil {
		out.RequestID = check.lease.RequestID
		out.ExpiresAt = check.lease.ExpiresAt
	}
	var applicable []TableAccessRule
	for _, r := range p.accessRules() {
		single := []TableAccessRule{r}
		if hasTableGrant(subject, single, table, TablePermissionRead) || hasTableGrant(subject, single, table, TablePermissionMetadata) {
			applicable = append(applicable, r)
		}
	}
	out.Matched = len(applicable)
	if out.Matched == 0 {
		return none, ErrTableAccessDenied
	}
	cols, err := m.columns(ctx, in.Source, in.Schema, in.Table)
	if err != nil || len(cols) == 0 {
		return none, ErrScopeMismatch
	}
	if out.Filtered {
		for _, rule := range applicable {
			if !validFields(rule, cols) {
				return none, ErrScopeMismatch
			}
		}
	}
	names := make([]string, 0, len(cols))
	for name := range cols {
		names = append(names, name)
	}
	slices.Sort(names)
	get := func(perm TablePermission) ([]string, bool, error) {
		if !hasTableGrant(subject, applicable, table, perm) {
			return []string{}, false, nil
		}
		authorized, restricted, err := a.FilterColumns(ctx, subject, source, ref, names, perm)
		if err != nil {
			return nil, false, err
		}
		return authorized, !restricted, nil
	}
	out.Read, out.ReadAll, err = get(TablePermissionRead)
	if err != nil {
		return none, err
	}
	out.Metadata, out.MetadataAll, err = get(TablePermissionMetadata)
	if err != nil {
		return none, err
	}
	after, err := a.rowSource(ctx, in.Source)
	if err != nil || after == nil || after.ID != in.Source || after.Type != source.Type || !source.UpdatedAt.Equal(after.UpdatedAt) ||
		!subject.CanRead(after) || after.SharedReadOnly || after.Status != model.DataSourceStatusActive {
		return none, ErrTableAccessDenied
	}
	if err = m.requireHead(ctx, in.ExpectedRevision); err != nil {
		return none, err
	}
	if err = check.Confirm(ctx); err != nil {
		return none, err
	}
	return out, nil
}

package reference

import (
	"context"
	"fmt"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/golang-jwt/jwt/v5"
)

// EnrollApprovalSources changes only the disposable, cache-only reference
// project. First withdraw existing test access, then publish two templates.
func (env *Environment) EnrollApprovalSources(ctx context.Context) error {
	if env == nil || !env.accessApprovals || env.stack == nil || !env.stack.noPull || env.stack.trinoIntegration || env.stack.comparisonMetadata != "" {
		return fmt.Errorf("requires an isolated approval test stack")
	}
	for actor, roles := range map[string][]string{
		"requester":        {"access_requester", "access_reviewer"},
		"reviewer":         {"access_reviewer"},
		"another-reviewer": {"access_reviewer"},
		"auditor":          {"access_auditor"},
		"foreign-auditor":  {"access_auditor"},
	} {
		id := Identity{Subject: actor, Tenant: "tenant-a"}
		if actor == "foreign-auditor" {
			id.Tenant = "tenant-b"
		}
		env.Identities[actor] = id
		token, err := env.MintREST(actor, func(claims jwt.MapClaims) { claims["roles"] = roles })
		if err != nil {
			return err
		}
		id.RESTToken = token
		env.Identities[actor] = id
	}
	policy := env.tableAuthorizationPolicy()
	for _, kind := range []string{"mysql", "postgresql"} {
		source := env.Sources[kind]
		policy.DataSources[source.ID] = security.DataSourceTablePolicy{}
	}
	if err := env.publishReferencePolicy(ctx, policy, ""); err != nil {
		return fmt.Errorf("withdraw standing access: %w", err)
	}
	for _, kind := range []string{"mysql", "postgresql"} {
		source := env.Sources[kind]
		scope := []security.TableScope{{Schema: source.Schema, Table: "orders", Columns: []string{"id", "amount"}}}
		binding := func(subject, status string) security.ApprovalBinding {
			return security.ApprovalBinding{Name: "allowed-orders", Kind: "application", SubjectVersion: 1,
				Sponsor: "requester", Reviewer: "reviewer", MaxSeconds: 600,
				Rule: security.TableAccessRule{TenantID: "tenant-a", UserID: subject, Read: scope, Metadata: scope,
					Filters: []security.RowFilter{{Column: "status", From: "fixed", Value: status}}}}
		}
		policy.DataSources[source.ID] = security.DataSourceTablePolicy{
			Approval: &security.ApprovalPolicy{Bindings: []security.ApprovalBinding{binding("app-a", "shipped"), binding("app-b", "new")}},
		}
	}
	return env.publishReferencePolicy(ctx, policy, "")
}

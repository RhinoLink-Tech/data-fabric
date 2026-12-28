package reference

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// ProvisionEnterpriseRows is only for a fresh, disposable reference.Run.
// The returned map is indexed by token alias. A policy must bind the verified
// subject and tenant together because two of the tokens share a subject.
func (env *Environment) ProvisionEnterpriseRows(ctx context.Context) (map[string]Source, error) {
	if env == nil || env.stack == nil || !env.stack.noPull || env.stack.multiReplica ||
		env.stack.trinoIntegration || env.stack.comparisonMetadata != "" {
		return nil, fmt.Errorf("enterprise rows require the isolated single-owner, cache-only reference stack")
	}
	const schema = "enterprise_e05"
	roles := []struct{ alias, subject, tenant, login string }{
		{"app-a", "app-a", "tenant-a", "df_a_east"},
		{"app-b", "app-b", "tenant-a", "df_a_south"},
		{"app-a-tenant-b", "app-a", "tenant-b", "df_b_east"},
	}
	fixture, err := os.ReadFile(filepath.Join(env.stack.root, "examples", "enterprise-row-security", "fixture.sql"))
	if err != nil {
		return nil, fmt.Errorf("read enterprise row fixture: %w", err)
	}
	input := bytes.NewBuffer(fixture)
	passwords := make(map[string]string)
	for _, role := range roles {
		id := env.Identities[role.alias]
		if id.Subject != role.subject || id.Tenant != role.tenant || id.RESTToken == "" || id.MCPToken == "" {
			return nil, fmt.Errorf("unexpected identity for enterprise actor %s", role.alias)
		}
		// Only constant identifiers and generated hex are interpolated. Send
		// credentials over stdin, never as process arguments or in reports.
		passwords[role.login] = randomHex(32)
		fmt.Fprintf(input, "\nALTER ROLE %s PASSWORD '%s';\n", role.login, passwords[role.login])
	}
	if _, err := env.stack.composeWithStdin(ctx, input, "exec", "-T", "sample-postgres",
		"psql", "-X", "-q", "-U", "postgres", "-d", "sample", "-v", "ON_ERROR_STOP=1"); err != nil {
		// PostgreSQL diagnostics can include a statement containing a password.
		return nil, fmt.Errorf("failed to initialize disposable enterprise PostgreSQL roles and orders")
	}

	// This independent Agent has a narrower grant on the east login. An
	// authenticated peer in the same tenant is deliberately left unmapped.
	for _, key := range []string{"east-agent", "unmapped-peer"} {
		id := Identity{Subject: key, Tenant: "tenant-a"}
		env.Identities[key] = id
		id.RESTToken, err = env.MintREST(key, nil)
		if err != nil {
			return nil, fmt.Errorf("mint enterprise REST identity")
		}
		id.MCPToken, err = env.MintMCP(key, nil)
		if err != nil {
			return nil, fmt.Errorf("mint enterprise MCP identity")
		}
		env.Identities[key] = id
	}
	bindings := make(map[string]Source)
	policy := env.tableAuthorizationPolicy()
	for _, role := range roles {
		// The reader must not own its source. Use a separate setup identity
		// inside each tenant, rather than relying on an administrator override.
		owner := "e05-registrar-" + role.tenant
		if _, ok := env.Identities[owner]; !ok {
			identity := Identity{Subject: owner, Tenant: role.tenant}
			env.Identities[owner] = identity
			identity.RESTToken, err = env.MintREST(owner, nil)
			if err != nil {
				return nil, fmt.Errorf("mint disposable source owner credential")
			}
			env.Identities[owner] = identity
			defer delete(env.Identities, owner)
		}
		body := map[string]any{
			"name": "reference-" + role.login, "type": "postgresql",
			"config": map[string]any{
				"host": "sample-postgres", "port": 5432, "database": "sample", "schema": schema,
				"username": role.login, "password": passwords[role.login],
			},
		}
		var created sourceRecord
		if err := env.rest(ctx, owner, http.MethodPost, "/api/v1/datasources", body, http.StatusCreated, &created); err != nil || created.ID == "" {
			return nil, fmt.Errorf("register enterprise source for %s", role.alias)
		}
		// Keep these registrations out of the default tenant-wide grants.
		bindings[role.alias] = Source{ID: created.ID, Type: "postgresql", Schema: schema}
		scope := []security.TableScope{{Schema: schema, Table: "orders", Columns: []string{"order_id", "status"}}}
		rules := []security.TableAccessRule{{UserID: role.subject, TenantID: role.tenant, Read: scope, Metadata: scope}}
		if role.alias == "app-a" {
			ids := []security.TableScope{{Schema: schema, Table: "orders", Columns: []string{"order_id"}}}
			rules = append(rules, security.TableAccessRule{UserID: "east-agent", TenantID: role.tenant, Read: ids, Metadata: ids})
		}
		policy.DataSources[created.ID] = security.DataSourceTablePolicy{Rules: rules}
	}
	// Same connection, two principals, no native row policy. Only the
	// schema differs between the two ordinary sample databases.
	for _, kind := range []string{"postgresql", "mysql"} {
		source := env.Sources[kind]
		scope := []security.TableScope{{Schema: source.Schema, Table: "orders", Columns: []string{"id"}}}
		grant := func(actor, status string) security.TableAccessRule {
			return security.TableAccessRule{UserID: actor, TenantID: "tenant-a", Read: scope, Metadata: scope,
				Filters: []security.RowFilter{{Column: "status", From: "fixed", Value: status}}}
		}
		policy.DataSources[source.ID] = security.DataSourceTablePolicy{
			RowRules: []security.TableAccessRule{grant("app-a", "shipped"), grant("app-b", "new")},
		}
	}
	if err := env.publishReferencePolicy(ctx, policy, ""); err != nil {
		return nil, fmt.Errorf("activate enterprise source grants: %w", err)
	}
	return bindings, nil
}

// WithdrawEnterpriseEast removes only app-a's tenant-a grant. Retain the
// narrower Agent and the same subject in tenant-b as independent controls.
func (env *Environment) WithdrawEnterpriseEast(ctx context.Context, source Source) error {
	if env == nil || env.stack == nil || !env.stack.noPull || source.Schema != "enterprise_e05" {
		return fmt.Errorf("missing enterprise reference environment")
	}
	var head struct {
		Status security.TablePolicyStatus
		Policy security.TableAuthorizationConfig
	}
	if err := env.policyAdminRequest(ctx, "rest-a", http.MethodGet, "/internal/table-policy", nil, &head); err != nil {
		return err
	}
	p := head.Policy.DataSources[source.ID]
	if !head.Status.Fresh || head.Status.Revision == "" || !head.Policy.Enabled || len(p.Rules) != 2 ||
		p.Rules[0].TenantID != "tenant-a" || p.Rules[0].UserID != "app-a" ||
		p.Rules[1].TenantID != "tenant-a" || p.Rules[1].UserID != "east-agent" {
		return fmt.Errorf("unexpected enterprise east policy")
	}
	p.Rules = p.Rules[1:]
	head.Policy.DataSources[source.ID] = p
	return env.publishReferencePolicy(ctx, head.Policy, head.Status.Revision)
}

// ChangeGatewayRows replaces only the row predicate. Identity, table and column
// permissions stay identical, so an old cursor must still be discarded.
func (env *Environment) ChangeGatewayRows(ctx context.Context) error {
	if env == nil || env.stack == nil || !env.stack.noPull {
		return fmt.Errorf("requires disposable reference stack")
	}
	var head struct {
		Status security.TablePolicyStatus
		Policy security.TableAuthorizationConfig
	}
	if err := env.policyAdminRequest(ctx, "rest-a", http.MethodGet, "/internal/table-policy", nil, &head); err != nil {
		return err
	}
	for _, kind := range []string{"postgresql", "mysql"} {
		rules := head.Policy.DataSources[env.Sources[kind].ID].RowRules
		if len(rules) != 2 || rules[0].UserID != "app-a" || len(rules[0].Filters) != 1 || rules[0].Filters[0].Value != "shipped" {
			return fmt.Errorf("unexpected gateway row grant")
		}
		rules[0].Filters[0].Value = "new"
	}
	return env.publishReferencePolicy(ctx, head.Policy, head.Status.Revision)
}

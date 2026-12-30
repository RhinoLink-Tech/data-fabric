package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/golang-jwt/jwt/v5"
)

const (
	routeTestIssuer   = "https://issuer.example/realms/test"
	routeTestResource = "https://gateway.example/mcp"
	routeTestUpstream = "https://10.18.0.7:8443/mcp"
)

func enterpriseTestConfig(t *testing.T, mode string) *config.Config {
	t.Helper()
	var cfg config.Config
	cfg.MCP.Transport = config.MCPTransportStreamableHTTP
	cfg.MCP.AuthMode = config.MCPAuthModeOIDC
	cfg.MCP.OIDCIssuer = routeTestIssuer
	cfg.MCP.OIDCAudience = routeTestResource
	cfg.Security.EnableAuth = true
	cfg.Security.EnforceReadOnly = true
	cfg.Audit.Enabled = true
	cfg.TableAuthorization.Enabled = mode == "tenant"
	cfg.Routing.Enabled = mode == "tenant"
	t.Setenv("DATA_FABRIC_MCP_OAUTH_RESOURCE", routeTestResource)
	t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", "")
	t.Setenv("DATA_FABRIC_ENTERPRISE_MODE", mode)
	t.Setenv("DATA_FABRIC_ENTERPRISE_TENANT", "team-a")
	t.Setenv("DATA_FABRIC_ENTERPRISE_SUBJECTS", "manager,member")
	t.Setenv("DATA_FABRIC_ENTERPRISE_UPSTREAM", "")
	if mode == "entry" {
		t.Setenv("DATA_FABRIC_ENTERPRISE_UPSTREAM", routeTestUpstream)
	}
	return &cfg
}

func TestEnterpriseEndpointDisabledPreservesValidator(t *testing.T) {
	for _, key := range []string{"MODE", "TENANT", "SUBJECTS", "UPSTREAM"} {
		t.Setenv("DATA_FABRIC_ENTERPRISE_"+key, "")
	}
	t.Setenv("DATA_FABRIC_MCP_OAUTH_RESOURCE", routeTestResource)
	t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", "true")
	endpoint, err := readEnterpriseEndpoint(&config.Config{}, true)
	if err != nil || endpoint != nil {
		t.Fatal("unconfigured deployment changed", err)
	}
	original := &selfServiceTestValidator{}
	got, route, err := endpoint.configure("", original)
	if err != nil || route != nil || got != original {
		t.Fatal("disabled routing replaced the existing validator", err)
	}
}

func TestEnterpriseEndpointModes(t *testing.T) {
	for _, mode := range []string{"entry", "tenant"} {
		t.Run(mode, func(t *testing.T) {
			cfg := enterpriseTestConfig(t, mode)
			// The existing public entrance can still onboard individual accounts.
			if mode == "entry" {
				t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", "true")
			}
			e, err := readEnterpriseEndpoint(cfg, mode == "entry")
			if err != nil || e == nil || e.mode != mode || e.tenant != "team-a" || !slices.Equal(e.subjects, []string{"manager", "member"}) {
				t.Fatal("incorrect endpoint membership", err)
			}
			if _, _, err := e.configure(routeTestIssuer, &selfServiceTestValidator{}); err == nil {
				t.Fatal("accepted non-OIDC validator")
			}
			if _, _, err := e.configure(routeTestIssuer, (*security.OIDCTokenValidator)(nil)); err == nil {
				t.Fatal("accepted nil OIDC validator")
			}
			trusted := &security.OIDCTokenValidator{}
			got, route, err := e.configure(routeTestIssuer, trusted)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "entry" {
				if got != trusted || route == nil {
					t.Fatal("entrance failed to preserve validator and install router")
				}
				return
			}
			v, ok := got.(enterpriseValidator)
			if !ok || v.next != trusted || v.endpoint != e || v.issuer != routeTestIssuer || route != nil {
				t.Fatal("private instance must enforce its own identity check without forwarding")
			}
		})
	}
}

func TestEnterpriseEndpointRejectsUnsafeConfig(t *testing.T) {
	for _, tc := range []struct {
		name, mode, key, value string
	}{
		{"missing mode", "entry", "MODE", ""},
		{"unknown mode", "entry", "MODE", "other"},
		{"no tenant", "entry", "TENANT", ""},
		{"multiple tenants", "tenant", "TENANT", "one,two"},
		{"wildcard tenant", "tenant", "TENANT", "*"},
		{"blank tenant", "entry", "TENANT", "team a"},
		{"no members", "tenant", "SUBJECTS", ""},
		{"reserved subject", "tenant", "SUBJECTS", security.SystemUserID},
		{"wildcard member", "entry", "SUBJECTS", "manager,*"},
		{"empty member", "tenant", "SUBJECTS", "manager,"},
		{"duplicate member", "entry", "SUBJECTS", "member,manager,member"},
		{"padded member", "tenant", "SUBJECTS", "manager, member"},
		{"missing destination", "entry", "UPSTREAM", ""},
		{"second hop", "tenant", "UPSTREAM", routeTestUpstream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := enterpriseTestConfig(t, tc.mode)
			t.Setenv("DATA_FABRIC_ENTERPRISE_"+tc.key, tc.value)
			if e, err := readEnterpriseEndpoint(cfg, false); err == nil || e != nil {
				t.Fatal("accepted invalid enterprise configuration")
			}
		})
	}
	for _, tc := range []struct {
		name, mode string
		change     func(*testing.T, *config.Config)
	}{
		{"stdio", "entry", func(_ *testing.T, c *config.Config) { c.MCP.Transport = "stdio" }},
		{"local authentication", "tenant", func(_ *testing.T, c *config.Config) { c.MCP.AuthMode = config.MCPAuthModeLocalJWT }},
		{"empty audience", "entry", func(t *testing.T, c *config.Config) {
			c.MCP.OIDCAudience = ""
			t.Setenv("DATA_FABRIC_MCP_OAUTH_RESOURCE", "")
		}},
		{"wrong resource", "tenant", func(t *testing.T, _ *config.Config) {
			t.Setenv("DATA_FABRIC_MCP_OAUTH_RESOURCE", "https://other.example/mcp")
		}},
		{"no authentication", "entry", func(_ *testing.T, c *config.Config) { c.Security.EnableAuth = false }},
		{"write enabled", "tenant", func(_ *testing.T, c *config.Config) { c.Security.EnforceReadOnly = false }},
		{"no audit", "entry", func(_ *testing.T, c *config.Config) { c.Audit.Enabled = false }},
		{"routed entrance", "entry", func(_ *testing.T, c *config.Config) { c.Routing.Enabled = true }},
		{"no session binding", "tenant", func(_ *testing.T, c *config.Config) { c.Routing.Enabled = false }},
		{"no managed policy", "tenant", func(_ *testing.T, c *config.Config) { c.TableAuthorization.Enabled = false }},
		{"legacy audience", "tenant", func(_ *testing.T, c *config.Config) { c.MCP.OIDCLegacyAudience = "old-resource" }},
		{"self service with spaces", "tenant", func(t *testing.T, _ *config.Config) { t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", " true ") }},
		{"self service", "tenant", func(t *testing.T, _ *config.Config) { t.Setenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE", "true") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := enterpriseTestConfig(t, tc.mode)
			tc.change(t, cfg)
			if e, err := readEnterpriseEndpoint(cfg, false); err == nil || e != nil {
				t.Fatal("accepted incompatible configuration")
			}
		})
	}
	cfg := enterpriseTestConfig(t, "tenant")
	if e, err := readEnterpriseEndpoint(cfg, true); err == nil || e != nil {
		t.Fatal("accepted onboarding on tenant instance")
	}
}

func TestEnterpriseEndpointConfigureRejectsPublicUpstream(t *testing.T) {
	cfg := enterpriseTestConfig(t, "entry")
	t.Setenv("DATA_FABRIC_ENTERPRISE_UPSTREAM", "https://gateway.example:443/mcp")
	e, err := readEnterpriseEndpoint(cfg, false)
	if err != nil {
		return
	}
	if _, route, err := e.configure(routeTestIssuer, &security.OIDCTokenValidator{}); err == nil || route != nil {
		t.Fatal("accepted public upstream")
	}
}

func TestEnterpriseValidatorPinsTenantAndSubject(t *testing.T) {
	endpoint, err := readEnterpriseEndpoint(enterpriseTestConfig(t, "tenant"), false)
	if err != nil {
		t.Fatal(err)
	}
	claims := func(sub string) *security.Claims {
		return &security.Claims{UserID: sub, TenantID: "team-a", Scope: "data-fabric.query",
			RegisteredClaims: jwt.RegisteredClaims{Issuer: routeTestIssuer, Subject: sub}}
	}
	v := enterpriseValidator{issuer: routeTestIssuer, endpoint: endpoint}
	for _, sub := range []string{"member", "manager"} {
		c := claims(sub)
		if sub == "manager" {
			c.Roles = []string{"access_manager", "access_reviewer"}
			c.Scope += " data-fabric.access.manage"
		}
		v.next = selfServiceTestValidator{claims: c}
		if got, err := v.ValidateMCPToken(t.Context(), "synthetic"); err != nil || got != c {
			t.Fatal("verified member did not retain original claims", err)
		}
	}
	for name, change := range map[string]func(*security.Claims){
		"issuer":            func(c *security.Claims) { c.Issuer = "https://other.example" },
		"tenant":            func(c *security.Claims) { c.TenantID = "team-b" },
		"no tenant":         func(c *security.Claims) { c.TenantID = "" },
		"other listed user": func(c *security.Claims) { c.UserID = "manager" },
		"unlisted":          func(c *security.Claims) { c.Subject, c.UserID = "other", "other" },
		"case mismatch":     func(c *security.Claims) { c.Subject, c.UserID = "Member", "Member" },
		"admin":             func(c *security.Claims) { c.Roles = []string{"access_manager", security.AdminRole} },
	} {
		t.Run(name, func(t *testing.T) {
			c := claims("member")
			change(c)
			v.next = selfServiceTestValidator{claims: c}
			if got, err := v.ValidateMCPToken(t.Context(), "synthetic"); err == nil || got != nil {
				t.Fatal("accepted invalid identity")
			}
		})
	}
	for _, next := range []selfServiceTestValidator{{}, {claims: claims("manager"), err: errors.New("validation failed")}} {
		v.next = next
		if got, err := v.ValidateMCPToken(t.Context(), "synthetic"); err == nil || got != nil {
			t.Fatal("ignored failed token validation")
		}
	}
}

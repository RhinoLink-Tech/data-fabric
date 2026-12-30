package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/mcp"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// The entrance and private policy instance independently pin membership.
// No client-controlled header or argument can configure either side.
type enterpriseEndpoint struct {
	mode, tenant, upstream string
	subjects               []string
}

func readEnterpriseEndpoint(cfg *config.Config, onboarding bool) (*enterpriseEndpoint, error) {
	mode := os.Getenv("DATA_FABRIC_ENTERPRISE_MODE")
	tenant := os.Getenv("DATA_FABRIC_ENTERPRISE_TENANT")
	subjects := os.Getenv("DATA_FABRIC_ENTERPRISE_SUBJECTS")
	upstream := os.Getenv("DATA_FABRIC_ENTERPRISE_UPSTREAM")
	if mode == "" && tenant == "" && subjects == "" && upstream == "" {
		return nil, nil
	}
	invalid := errors.New("invalid enterprise MCP endpoint: configure OIDC resource, mode, tenant, exact subjects and isolated policy storage")
	valid := func(s string) bool {
		return s != "" && s != "*" && s != security.SystemUserID && strings.TrimSpace(s) == s && !strings.ContainsAny(s, ", \r\n\t")
	}
	if !valid(tenant) || cfg.MCP.Transport != config.MCPTransportStreamableHTTP ||
		!strings.EqualFold(cfg.MCP.AuthMode, config.MCPAuthModeOIDC) || cfg.MCP.OIDCAudience == "" ||
		os.Getenv("DATA_FABRIC_MCP_OAUTH_RESOURCE") != cfg.MCP.OIDCAudience || !cfg.Security.EnableAuth || !cfg.Security.EnforceReadOnly || !cfg.Audit.Enabled {
		return nil, invalid
	}
	e := &enterpriseEndpoint{mode: mode, tenant: tenant, upstream: upstream, subjects: strings.Split(subjects, ",")}
	for i, sub := range e.subjects {
		if !valid(sub) || slices.Contains(e.subjects[:i], sub) {
			return nil, invalid
		}
	}
	switch mode {
	case "entry":
		if upstream == "" || cfg.Routing.Enabled {
			return nil, invalid
		}
	case "tenant":
		if upstream != "" || onboarding || !cfg.Routing.Enabled || !cfg.TableAuthorization.Enabled || cfg.MCP.OIDCLegacyAudience != "" || strings.TrimSpace(os.Getenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE")) == "true" {
			return nil, invalid
		}
	default:
		return nil, invalid
	}
	return e, nil
}

type enterpriseValidator struct {
	next     mcp.MCPTokenValidator
	issuer   string
	endpoint *enterpriseEndpoint
}

func (v enterpriseValidator) ValidateMCPToken(ctx context.Context, raw string) (*security.Claims, error) {
	c, err := v.next.ValidateMCPToken(ctx, raw)
	if err != nil || c == nil || c.Issuer != v.issuer || c.TenantID != v.endpoint.tenant || c.UserID != c.Subject || c.Subject == security.SystemUserID || !slices.Contains(v.endpoint.subjects, c.Subject) || security.CallerHasRole(c.Roles, security.AdminRole) {
		return nil, errors.New("enterprise identity required")
	}
	return c, nil
}

func (e *enterpriseEndpoint) configure(issuer string, validator mcp.MCPTokenValidator) (mcp.MCPTokenValidator, func(http.Handler) http.Handler, error) {
	if e == nil {
		return validator, nil, nil
	}
	trusted, ok := validator.(*security.OIDCTokenValidator)
	if !ok || trusted == nil {
		return nil, nil, errors.New("enterprise endpoint requires OIDC")
	}
	if e.mode == "tenant" {
		return enterpriseValidator{trusted, issuer, e}, nil, nil
	}
	route, err := mcp.NewEnterpriseRoute(mcp.EnterpriseRouteOptions{Issuer: issuer, Tenant: e.tenant, Subjects: e.subjects, Upstream: e.upstream}, trusted)
	return validator, route, err
}

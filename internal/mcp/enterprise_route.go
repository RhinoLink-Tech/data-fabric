package mcp

import (
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/middleware"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// EnterpriseRouteOptions pins one tenant and its exact OIDC subjects to a
// private instance of the SAME protected resource. That instance must verify
// the bearer token again and bind its MCP sessions to the verified principal.
type EnterpriseRouteOptions struct {
	Issuer, Tenant, Upstream string
	Subjects                 []string
}

// StreamableHTTPHandlerWithEnterpriseRoute keeps the entrance budgets ahead
// of OIDC validation for both local and enterprise requests.
func (m *MCPServer) StreamableHTTPHandlerWithEnterpriseRoute(tokenValidator MCPTokenValidator, rateLimiter *middleware.RateLimiter, limits RemoteLimits, route func(http.Handler) http.Handler) http.Handler {
	return withRemoteLimits(rateLimiter, limits, route(m.StreamableHTTPHandler(tokenValidator)))
}

// NewEnterpriseRoute is opt-in. Install inside the public discovery/guard
// wrappers, before the self-service handler, using the pure OIDC validator.
func NewEnterpriseRoute(opts EnterpriseRouteOptions, verifier *security.OIDCTokenValidator) (func(http.Handler) http.Handler, error) {
	issuer, err := url.Parse(opts.Issuer)
	if verifier == nil || err != nil || issuer.Scheme != "https" || issuer.Hostname() == "" || issuer.User != nil ||
		issuer.RawQuery != "" || issuer.ForceQuery || strings.Contains(opts.Issuer, "#") ||
		!validEnterpriseIdentity(opts.Tenant) || len(opts.Subjects) == 0 {
		return nil, errors.New("enterprise route requires OIDC issuer, tenant and subjects")
	}
	subjects := make(map[string]bool, len(opts.Subjects))
	for _, subject := range opts.Subjects {
		if !validEnterpriseIdentity(subject) || subjects[subject] {
			return nil, errors.New("invalid or duplicate enterprise subject")
		}
		subjects[subject] = true
	}
	upstream, err := enterpriseUpstream(opts.Upstream)
	if err != nil {
		return nil, err
	}
	proxy := enterpriseProxy(upstream)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/mcp" {
				next.ServeHTTP(w, r)
				return
			}
			if len(r.Header.Values("Authorization")) != 1 {
				writeMCPUnauthorized(w, r)
				return
			}
			token, err := security.ExtractBearerToken(r.Header.Get("Authorization"))
			if err != nil {
				writeMCPUnauthorized(w, r)
				return
			}
			claims, err := verifier.ValidateMCPToken(r.Context(), token)
			if err != nil || claims == nil || claims.Issuer != opts.Issuer || claims.Subject == "" || claims.UserID != claims.Subject {
				writeMCPUnauthorized(w, r)
				return
			}
			// An assigned account without its tenant claim must not be
			// provisioned as personal, nor may an unlisted account enter.
			tenant, member := claims.TenantID == opts.Tenant, subjects[claims.Subject]
			if tenant != member || (tenant && security.CallerHasRole(claims.Roles, security.AdminRole)) {
				writeRemoteError(w, http.StatusForbidden, "forbidden", "enterprise identity mismatch")
				return
			}
			if !tenant {
				next.ServeHTTP(w, r)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete {
				w.Header().Set("Allow", "GET, POST, DELETE")
				writeRemoteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "MCP method is not supported")
				return
			}
			ids := r.Header.Values("Mcp-Session-Id")
			if r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.Header.Get("Upgrade") != "" ||
				len(ids) > 1 || (len(ids) == 1 && (ids[0] == "" || strings.ContainsAny(ids[0], ", \t"))) {
				writeRemoteError(w, http.StatusBadRequest, "invalid_request", "invalid MCP request")
				return
			}
			proxy.ServeHTTP(w, r)
		})
	}, nil
}

func validEnterpriseIdentity(value string) bool {
	return value != "" && value != "*" && value != security.SystemUserID && !strings.ContainsAny(value, ", \t\r\n") && strings.TrimSpace(value) == value
}

func enterpriseUpstream(raw string) (*url.URL, error) {
	invalid := errors.New("enterprise upstream must be a fixed private HTTPS IP and port with optional /mcp path")
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawPath != "" || (u.Path != "" && u.Path != "/mcp") ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || u.String() != raw {
		return nil, invalid
	}
	endpoint, err := netip.ParseAddrPort(u.Host)
	ip := endpoint.Addr()
	if err != nil || endpoint.Port() == 0 || ip.Zone() != "" || ip.Is4In6() || (!ip.IsPrivate() && !ip.IsLoopback()) ||
		(u.Scheme != "https" && !(ip.IsLoopback() && u.Scheme == "http")) {
		return nil, invalid
	}
	u.Path = "/mcp"
	return u, nil
}

func enterpriseProxy(target *url.URL) *httputil.ReverseProxy {
	// No environment proxy, redirects, user-controlled destination or cookies.
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 15 * time.Minute,
		DisableCompression:    true,
	}
	return &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		Rewrite: func(p *httputil.ProxyRequest) {
			destination := *target
			p.Out.URL = &destination
			p.Out.Host = target.Host
			// Discovery validated the public Host and then set r.Host to
			// localhost for the local SDK. Only restore the fixed public host.
			if metadata, ok := p.In.Context().Value(oauthMetadataContextKey{}).(string); ok {
				if u, err := url.Parse(metadata); err == nil && u.Host != "" {
					p.Out.Host = u.Host
				}
			}
			p.Out.Header = make(http.Header)
			p.Out.Trailer = nil
			for _, name := range []string{"Authorization", "Accept", "Content-Type", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-Id", "Origin"} {
				for _, value := range p.In.Header.Values(name) {
					p.Out.Header.Add(name, value)
				}
			}
		},
		ModifyResponse: func(response *http.Response) error {
			if (response.StatusCode >= 300 && response.StatusCode < 400) || response.StatusCode == http.StatusSwitchingProtocols {
				return errors.New("unexpected enterprise upstream redirect or upgrade")
			}
			response.Header.Del("Set-Cookie")
			response.Header.Del("Location")
			response.Header.Set("Cache-Control", "no-store")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			writeRemoteError(w, http.StatusBadGateway, "upstream_unavailable", "enterprise MCP gateway unavailable")
		},
	}
}

// Command workbuddy-ingress runs on an unpublished Docker network. The
// trusted nginx service terminates TLS and forwards only the public /mcp path.
package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/mcp"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

type ingressConfig struct {
	nginx, smoke netip.Addr
	enableViews  bool
	route        mcp.EnterpriseRouteOptions
	oidc         security.OIDCTokenConfig
	metadata     *mcp.ProtectedResourceMetadata
}

func privatePeer(raw string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(raw)
	if err != nil || !addr.IsPrivate() || addr.Is4In6() || addr.Zone() != "" {
		return netip.Addr{}, errors.New("ingress requires an explicit private peer IP")
	}
	return addr, nil
}

func readConfig(getenv func(string) string) (ingressConfig, error) {
	var cfg ingressConfig
	var err error
	// Keep the existing deployment's default while allowing a real-only
	// installation and an explicit rollback without touching the demo DB.
	switch getenv("DATA_FABRIC_WORKBUDDY_PERMISSION_VIEW") {
	case "":
		cfg.enableViews = getenv("DATA_FABRIC_WORKBUDDY_DEMO_DSN_FILE") != ""
	case "true":
		cfg.enableViews = true
	case "false":
		cfg.enableViews = false
	default:
		return cfg, errors.New("DATA_FABRIC_WORKBUDDY_PERMISSION_VIEW must be true or false")
	}
	cfg.nginx, err = privatePeer(getenv("WORKBUDDY_INGRESS_NGINX_IP"))
	if err != nil {
		return cfg, err
	}
	if ip := getenv("WORKBUDDY_INGRESS_SMOKE_IP"); ip != "" {
		cfg.smoke, err = privatePeer(ip)
		if err != nil || cfg.smoke == cfg.nginx {
			return cfg, errors.New("invalid or duplicate smoke IP")
		}
	}
	cfg.oidc = security.OIDCTokenConfig{
		Issuer: getenv("MCP_OIDC_ISSUER"), Audience: getenv("MCP_OIDC_AUDIENCE"),
		RequiredScopes: []string{"data-fabric.query"}, TenantClaim: "tenant", RolesClaim: "roles",
	}
	cfg.metadata, err = mcp.NewProtectedResourceMetadata(cfg.oidc.Audience, cfg.oidc.Issuer, cfg.oidc.Audience)
	if err != nil {
		return cfg, err
	}
	cfg.route = mcp.EnterpriseRouteOptions{
		Issuer: cfg.oidc.Issuer, Tenant: getenv("DATA_FABRIC_ENTERPRISE_TENANT"),
		Subjects: strings.Split(getenv("DATA_FABRIC_ENTERPRISE_SUBJECTS"), ","),
		Upstream: getenv("DATA_FABRIC_ENTERPRISE_UPSTREAM"),
	}
	if len(cfg.route.Subjects) != 2 || cfg.route.Subjects[0] == cfg.route.Subjects[1] ||
		cfg.route.Subjects[0] == "" || cfg.route.Subjects[1] == "" || cfg.route.Tenant == "" || cfg.route.Upstream == "" {
		return cfg, errors.New("pilot requires one tenant, two distinct subjects and a private upstream")
	}
	return cfg, nil
}

func (cfg ingressConfig) restrict(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		peer := remote.Addr().Unmap()
		if err != nil || remote.Port() == 0 {
			http.NotFound(w, r)
			return
		}
		if peer.IsLoopback() && r.Method == http.MethodGet && r.RequestURI == "/healthz" {
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		if (peer != cfg.nginx && peer != cfg.smoke) || r.RequestURI != "/mcp" || r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		// Never service MCP on a non-private listener address, even if a
		// deployment accidentally publishes the container port.
		local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		if !ok || !local.AddrPort().Addr().Unmap().IsPrivate() {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func run(ctx context.Context) error {
	cfg, err := readConfig(os.Getenv)
	if err != nil {
		return err
	}
	oidcClient := &http.Client{
		Transport:     &http.Transport{TLSHandshakeTimeout: 5 * time.Second, IdleConnTimeout: 90 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	verifier, err := security.NewOIDCTokenValidatorWithHTTPClient(ctx, cfg.oidc, oidcClient)
	if err != nil {
		return errors.New("failed to initialize OIDC validation")
	}
	demo, err := openPermissionDemo(ctx, os.Getenv("DATA_FABRIC_WORKBUDDY_DEMO_DSN_FILE"))
	if err != nil {
		return err
	}
	if demo != nil {
		defer demo.Close()
	}
	relay, err := mcp.NewEnterpriseRelayWithPermissions(cfg.route, verifier, cfg.metadata, demo, cfg.enableViews)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: ":8082", Handler: cfg.restrict(relay),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 90 * time.Second,
		MaxHeaderBytes: 96 << 10,
		// Leave WriteTimeout unset for long-lived event streams.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(drain); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

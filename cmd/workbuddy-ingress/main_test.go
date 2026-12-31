package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/mcp"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

func testSettings() map[string]string {
	return map[string]string{
		"WORKBUDDY_INGRESS_NGINX_IP":      "172.18.0.3",
		"WORKBUDDY_INGRESS_SMOKE_IP":      "172.18.0.4",
		"MCP_OIDC_ISSUER":                 "https://issuer.example/realm",
		"MCP_OIDC_AUDIENCE":               "https://fabric.example/mcp",
		"DATA_FABRIC_ENTERPRISE_TENANT":   "team",
		"DATA_FABRIC_ENTERPRISE_SUBJECTS": "alice,bob",
		"DATA_FABRIC_ENTERPRISE_UPSTREAM": "https://172.20.0.5:8443/mcp",
	}
}
func testSettingsConfig(settings map[string]string) (ingressConfig, error) {
	return readConfig(func(key string) string { return settings[key] })
}

func TestIngressConfig(t *testing.T) {
	env := testSettings()
	delete(env, "WORKBUDDY_INGRESS_SMOKE_IP")
	cfg, err := testSettingsConfig(env)
	if err != nil || cfg.smoke.IsValid() || cfg.oidc.Audience != env["MCP_OIDC_AUDIENCE"] ||
		cfg.oidc.TenantClaim != "tenant" || cfg.oidc.RolesClaim != "roles" || strings.Join(cfg.oidc.RequiredScopes, ",") != "data-fabric.query" {
		t.Fatal("unexpected OIDC or optional peer configuration", err)
	}
	for key := range env {
		original := env[key]
		env[key] = ""
		if _, err := testSettingsConfig(env); err == nil {
			t.Errorf("missing %s was accepted", key)
		}
		env[key] = original
	}
	for _, tc := range [][2]string{
		{"WORKBUDDY_INGRESS_NGINX_IP", "127.0.0.1"}, {"WORKBUDDY_INGRESS_NGINX_IP", "192.0.2.12"},
		{"WORKBUDDY_INGRESS_NGINX_IP", "172.18.0.0/16"}, {"WORKBUDDY_INGRESS_NGINX_IP", "0.0.0.0"},
		{"WORKBUDDY_INGRESS_SMOKE_IP", "172.18.0.3"}, {"WORKBUDDY_INGRESS_SMOKE_IP", "::1"},
		{"MCP_OIDC_AUDIENCE", "https://fabric.example/metrics"}, {"MCP_OIDC_ISSUER", "http://issuer.example/realm"},
		{"DATA_FABRIC_ENTERPRISE_SUBJECTS", "alice,bob,eve"}, {"DATA_FABRIC_ENTERPRISE_SUBJECTS", "alice,alice"},
		{"DATA_FABRIC_ENTERPRISE_SUBJECTS", "alice"},
	} {
		env := testSettings()
		env[tc[0]] = tc[1]
		if _, err := testSettingsConfig(env); err == nil {
			t.Errorf("invalid setting accepted: %v", tc)
		}
	}
}

func TestIngressPrivatePeerAndResource(t *testing.T) {
	cfg, err := testSettingsConfig(testSettings())
	if err != nil {
		t.Fatal(err)
	}
	relay, err := mcp.NewEnterpriseRelay(cfg.route, &security.OIDCTokenValidator{}, cfg.metadata)
	if err != nil {
		t.Fatal(err)
	}
	handler := cfg.restrict(relay)
	const (
		nginx = "172.18.0.3:1111"
		smoke = "172.18.0.4:2222"
		loop  = "127.0.0.1:1234"
		local = "172.18.0.5:8082"
		host  = "fabric.example"
	)
	for _, tc := range []struct {
		peer, bind, method, path, host string
		want                           int
	}{
		{nginx, local, "GET", "/mcp", host, 401}, {smoke, local, "POST", "/mcp", host, 401},
		{nginx, local, "DELETE", "/mcp", host, 401}, {nginx, local, "PUT", "/mcp", host, 405},
		{nginx, local, "POST", "/mcp", "wrong.example", 400},
		{nginx, local, "GET", "/.well-known/oauth-protected-resource/mcp", host, 404},
		{nginx, local, "GET", "/mcp?tenant=team", host, 404},
		{nginx, local, "GET", "/%6dcp", host, 404}, {nginx, local, "GET", "/metrics", host, 404},
		{nginx, local, "GET", "/healthz", host, 404}, {loop, loop, "GET", "/healthz", host, 200},
		{loop, loop, "POST", "/healthz", host, 404}, {loop, local, "POST", "/mcp", host, 404},
		{"172.18.0.9:3333", local, "GET", "/mcp", host, 404}, {"bad", local, "GET", "/mcp", host, 404},
		{nginx, "192.0.2.2:8082", "GET", "/mcp", host, 404},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Host, r.RemoteAddr = tc.host, tc.peer
		r.Header.Set("X-Forwarded-For", "172.18.0.3")
		r.Header.Set("X-Forwarded-Host", host)
		r.Header.Set("X-Real-IP", "127.0.0.1")
		addr := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(tc.bind))
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, addr))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%v returned %d", tc, w.Code)
		}
		if tc.want == 401 && !strings.Contains(w.Header().Get("WWW-Authenticate"), "https://fabric.example/.well-known/oauth-protected-resource/mcp") {
			t.Error("missing public OAuth challenge")
		}
	}
}

func TestPermissionViewOptInAndRollback(t *testing.T) {
	for _, tc := range []struct {
		value, sample string
		want          bool
	}{
		{"", "", false}, {"true", "", true}, {"", "/test/sample", true}, {"false", "/test/sample", false}, {"true", "/test/sample", true},
	} {
		cfg := testSettings()
		cfg["DATA_FABRIC_WORKBUDDY_PERMISSION_VIEW"] = tc.value
		cfg["DATA_FABRIC_WORKBUDDY_DEMO_DSN_FILE"] = tc.sample
		got, err := testSettingsConfig(cfg)
		if err != nil || got.enableViews != tc.want {
			t.Errorf("config %v: %v", tc, err)
		}
	}
	cfg := testSettings()
	cfg["DATA_FABRIC_WORKBUDDY_PERMISSION_VIEW"] = "yes"
	if _, err := testSettingsConfig(cfg); err == nil {
		t.Fatal("unknown option should not expose the tool")
	}
}

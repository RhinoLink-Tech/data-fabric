package mcp

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
)

const enterpriseTestResource = "https://fabric.example/mcp"

func enterpriseTestOIDC(t *testing.T) (*security.OIDCTokenValidator, EnterpriseRouteOptions, func(string, string) string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		issuer := "https://" + r.Host
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/jwks"})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: public, Algorithm: "EdDSA", Use: "sig"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	verifier, err := security.NewOIDCTokenValidatorWithHTTPClient(t.Context(), security.OIDCTokenConfig{
		Issuer: provider.URL, Audience: enterpriseTestResource, RequiredScopes: []string{"query"},
	}, provider.Client())
	if err != nil {
		t.Fatal(err)
	}
	opts := EnterpriseRouteOptions{Issuer: provider.URL, Tenant: "team", Subjects: []string{"alice", "bob"}}
	return verifier, opts, func(sub, tenant string) string {
		token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
			"iss": provider.URL, "sub": sub, "tenant": tenant, "scope": "query", "aud": enterpriseTestResource,
			"exp": time.Now().Add(time.Minute).Unix(),
		})
		raw, err := token.SignedString(private)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
}

func TestEnterpriseRouteConfiguration(t *testing.T) {
	verifier, opts, _ := enterpriseTestOIDC(t)
	opts.Upstream = "https://10.1.2.3:8843/mcp"
	if _, err := NewEnterpriseRoute(opts, verifier); err != nil {
		t.Fatal(err)
	}
	if _, err := NewEnterpriseRoute(opts, nil); err == nil {
		t.Fatal("missing OIDC verifier accepted")
	}
	for _, subjects := range [][]string{nil, {""}, {"*"}, {security.SystemUserID}, {"alice", "alice"}, {" alice"}} {
		bad := opts
		bad.Subjects = subjects
		if _, err := NewEnterpriseRoute(bad, verifier); err == nil {
			t.Fatalf("invalid subjects %q", subjects)
		}
	}
	for _, raw := range []string{"", "http://10.1.2.3:8443", "https://example.test:443", "https://192.0.2.1:443",
		"https://10.1.2.3", "https://10.1.2.3:0", "https://10.1.2.3:44/metrics",
		"https://user@10.1.2.3:443", "https://10.1.2.3:44/mcp?x", "https://10.1.2.3:44/mcp#x"} {
		opts.Upstream = raw
		if _, err := NewEnterpriseRoute(opts, verifier); err == nil {
			t.Fatalf("unsafe upstream accepted: %s", raw)
		}
	}
}

func TestEnterpriseRouteIdentityAndForwarding(t *testing.T) {
	verifier, opts, token := enterpriseTestOIDC(t)
	var local, remote atomic.Int32
	alice := token("alice", "team")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote.Add(1)
		if r.Host != "fabric.example" || r.URL.RequestURI() != "/mcp" || r.Header.Get("Authorization") != "Bearer "+alice ||
			r.Header.Get("Mcp-Session-Id") != "session" || r.Header.Get("Mcp-Protocol-Version") != "2025-03-26" || r.Header.Get("Last-Event-Id") != "event" {
			t.Error("incorrect MCP forwarding")
		}
		for _, name := range []string{"X-Subject", "X-Tenant", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-IP", "Forwarded", "Cookie", "X-Injected"} {
			if r.Header.Get(name) != "" {
				t.Errorf("untrusted header %s", name)
			}
		}
		switch r.Method {
		case "DELETE":
			w.Header().Set("Location", "https://example.invalid")
			w.WriteHeader(307)
		case "GET":
			w.WriteHeader(503)
		default:
			body, _ := io.ReadAll(r.Body)
			if string(body) != "payload" {
				t.Error("unexpected body")
			}
			w.Header().Set("Mcp-Session-Id", "reply")
			w.Header().Set("Set-Cookie", "unexpected")
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: result\n\n")
		}
	}))
	defer upstream.Close()
	opts.Upstream = upstream.URL
	route, err := NewEnterpriseRoute(opts, verifier)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := NewProtectedResourceMetadata(enterpriseTestResource, opts.Issuer, enterpriseTestResource)
	if err != nil {
		t.Fatal(err)
	}
	handler := meta.Wrap(route(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { local.Add(1); w.WriteHeader(204) })))
	send := func(method, raw string, modify func(*http.Request)) *httptest.ResponseRecorder {
		r := ownerHTTPRequest(method, raw, "payload", "session")
		r.Host = "fabric.example"
		r.Header.Set("Mcp-Protocol-Version", "2025-03-26")
		r.Header.Set("Last-Event-Id", "event")
		for _, k := range []string{"X-Subject", "X-Tenant", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-IP", "Forwarded", "Cookie", "X-Injected"} {
			r.Header.Set(k, "bad")
		}
		if modify != nil {
			modify(r)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	discovery := httptest.NewRecorder()
	handler.ServeHTTP(discovery, httptest.NewRequest("GET", "https://fabric.example/.well-known/oauth-protected-resource/mcp", nil))
	if discovery.Code != 200 || !strings.Contains(discovery.Body.String(), enterpriseTestResource) {
		t.Fatal("discovery lost")
	}
	challenge := send("POST", "", nil)
	if challenge.Code != 401 || !strings.Contains(challenge.Header().Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatal("challenge lost")
	}
	for _, tc := range []struct {
		raw    string
		want   int
		change func(*http.Request)
	}{
		{"invalid", 401, nil}, {alice + ".", 401, nil},
		{token("other", "team"), 403, nil}, {token("alice", ""), 403, nil}, {token("alice", "different"), 403, nil},
		{alice, 401, func(r *http.Request) { r.Header.Add("Authorization", "Bearer other") }},
		{alice, 400, func(r *http.Request) { r.Header.Add("Mcp-Session-Id", "other") }},
		{alice, 400, func(r *http.Request) { r.URL.RawQuery = "unexpected=1" }},
		{alice, 400, func(r *http.Request) { r.Host = "wrong.example" }},
		{token("personal", ""), 204, nil},
	} {
		if code := send("POST", tc.raw, tc.change).Code; code != tc.want {
			t.Errorf("HTTP %d, want %d", code, tc.want)
		}
	}
	if local.Load() != 1 || remote.Load() != 0 {
		t.Fatal("invalid identity reached a backend")
	}
	reply := send("POST", alice, nil)
	if reply.Code != 200 || reply.Header().Get("Mcp-Session-Id") != "reply" || reply.Header().Get("Set-Cookie") != "" ||
		!reply.Flushed || reply.Body.String() != "data: result\n\n" {
		t.Fatalf("stream not preserved: %d", reply.Code)
	}
	if send("GET", alice, nil).Code != 503 || send("DELETE", alice, nil).Code != 502 {
		t.Fatal("upstream failure or redirect mishandled")
	}
	upstream.Close()
	if send("POST", alice, nil).Code != 502 || local.Load() != 1 || remote.Load() != 3 {
		t.Fatal("failed request fell back or was replayed")
	}
}

func TestEnterpriseRouteOwnerSessionIsolation(t *testing.T) {
	verifier, opts, token := enterpriseTestOIDC(t)
	owner := newOwnerTestTransport(t, newOwnerTestRing(t), time.Minute, 4, func(string) {}, nil)
	backend := NewMCPServer(nil, nil, nil).StreamableHTTPHandlerWithOwner(verifier, nil, RemoteLimits{}, owner)
	metadata, err := NewProtectedResourceMetadata(enterpriseTestResource, opts.Issuer, enterpriseTestResource)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(metadata.Wrap(backend))
	defer upstream.Close()
	opts.Upstream = upstream.URL + "/mcp"
	route, err := NewEnterpriseRoute(opts, verifier)
	if err != nil {
		t.Fatal(err)
	}
	entry := metadata.Wrap(NewMCPServer(nil, nil, nil).StreamableHTTPHandlerWithEnterpriseRoute(verifier, nil, RemoteLimits{MaxBodyBytes: 2048}, route))
	front := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "fabric.example"
		entry.ServeHTTP(w, r)
	})
	alice, bob := token("alice", "team"), token("bob", "team")
	if got := ownerHTTPCall(front, "POST", alice, strings.Repeat("x", 2049)).Code; got != 413 {
		t.Fatalf("entrance limit status %d", got)
	}
	id := initializeTestOwner(t, front, alice)
	for _, method := range []string{"GET", "POST", "DELETE"} {
		if got := ownerHTTPCall(front, method, bob, ownerToolBody, id).Code; got != 404 {
			t.Errorf("cross-user %s returned %d", method, got)
		}
	}
	if got := ownerHTTPCall(front, "DELETE", alice, "", id).Code; got != 200 {
		t.Errorf("delete status %d", got)
	}
	if got := ownerHTTPCall(front, "POST", alice, ownerToolBody, id).Code; got != 404 {
		t.Errorf("retired session status %d", got)
	}
}

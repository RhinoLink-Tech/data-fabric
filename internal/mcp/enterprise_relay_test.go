package mcp

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEnterpriseRelayBothGateways(t *testing.T) {
	verifier, opts, token := enterpriseTestOIDC(t)
	metadata, err := NewProtectedResourceMetadata(enterpriseTestResource, opts.Issuer, enterpriseTestResource)
	if err != nil {
		t.Fatal(err)
	}
	var pilotCalls, ordinaryCalls atomic.Int32
	pilot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pilotCalls.Add(1)
		if r.Host != "fabric.example" || r.URL.Path != "/mcp" {
			t.Error("wrong enterprise target")
		}
		w.WriteHeader(202)
	}))
	defer pilot.Close()
	opts.Upstream = pilot.URL
	wrong := opts
	wrong.Subjects = []string{"alice", "bob", "other"}
	if _, err := NewEnterpriseRelay(wrong, verifier, metadata); err == nil {
		t.Fatal("third subject permitted")
	}

	personal := token("other", "")
	canceled := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ordinaryCalls.Add(1)
		if r.Host != "fabric.example" || r.URL.RequestURI() != "/mcp" || r.Header.Get("Authorization") != "Bearer "+personal ||
			r.Header.Get("Mcp-Session-Id") != "ordinary" || r.Header.Get("Mcp-Protocol-Version") != "2025-03-26" {
			t.Error("incorrect personal MCP request")
		}
		for _, k := range []string{"Forwarded", "X-Forwarded-For", "X-Tenant", "X-Subject", "Cookie", "X-Real-IP", "X-Forwarded-Host"} {
			if r.Header.Get(k) != "" {
				t.Errorf("forwarded untrusted %s", k)
			}
		}
		switch r.Method {
		case "GET":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: first\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				close(canceled)
			case <-time.After(5 * time.Second):
				t.Error("upstream cancellation timed out")
			}
		case "DELETE":
			http.Redirect(w, r, "https://invalid.example", 307)
		default:
			payload, _ := io.ReadAll(r.Body)
			if len(payload) != 64<<10 {
				t.Error("incorrect request size")
			}
			w.Header().Set("Mcp-Session-Id", "existing")
			w.WriteHeader(200)
		}
	}))
	defer gateway.Close()
	proxy := ordinaryGateway()
	transport := proxy.Transport.(*http.Transport)
	if transport.Proxy != nil {
		t.Fatal("ordinary proxy inherited environment")
	}
	// Substitute only the TCP connection. Exercise the production URL,
	// header rewrite, cancellation and redirection handling.
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "gateway:8082" {
			return nil, fmt.Errorf("unexpected endpoint")
		}
		return (&net.Dialer{}).DialContext(ctx, network, gateway.Listener.Addr().String())
	}
	relay, err := newEnterpriseRelay(opts, verifier, metadata, proxy)
	if err != nil {
		t.Fatal(err)
	}
	headers := func(r *http.Request, raw string) {
		r.Host = "fabric.example"
		r.Header.Set("Authorization", "Bearer "+raw)
		r.Header.Set("Mcp-Session-Id", "ordinary")
		r.Header.Set("Mcp-Protocol-Version", "2025-03-26")
		for _, k := range []string{"Forwarded", "X-Forwarded-For", "X-Tenant", "X-Subject", "Cookie", "X-Real-IP", "X-Forwarded-Host"} {
			r.Header.Set(k, "forged")
		}
	}
	request := func(method, raw string, size int, chunked bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/mcp", strings.NewReader(strings.Repeat("x", size)))
		headers(r, raw)
		if chunked {
			r.ContentLength = -1
			r.TransferEncoding = []string{"chunked"}
		}
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, r)
		return w
	}
	for _, sub := range opts.Subjects {
		if w := request("POST", token(sub, opts.Tenant), 1, false); w.Code != 202 {
			t.Fatalf("pilot status %d", w.Code)
		}
	}
	for _, raw := range []string{token("other", opts.Tenant), token("alice", "")} {
		if w := request("POST", raw, 1, false); w.Code != 403 {
			t.Fatalf("mismatch status %d", w.Code)
		}
	}
	for _, chunked := range []bool{true, false} {
		if w := request("POST", personal, (64<<10)+1, chunked); w.Code != 413 {
			t.Errorf("oversize status %d", w.Code)
		}
		if w := request("POST", personal, 64<<10, chunked); w.Code != 200 || w.Header().Get("Mcp-Session-Id") != "existing" {
			t.Errorf("body at limit: %d", w.Code)
		}
	}
	if w := request("DELETE", personal, 0, false); w.Code != 502 || w.Header().Get("Location") != "" {
		t.Error("redirect leaked")
	}
	pilot.Close()
	if w := request("POST", token("alice", "team"), 1, false); w.Code != 502 {
		t.Error("failed pilot request was not rejected")
	}
	if pilotCalls.Load() != 2 || ordinaryCalls.Load() != 3 {
		t.Fatal("wrong destination or failure fallback")
	}

	frontend := httptest.NewServer(relay)
	defer frontend.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", frontend.URL+"/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	headers(req, personal)
	response, err := frontend.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	line, err := bufio.NewReader(response.Body).ReadString('\n')
	if err != nil || line != "data: first\n" {
		t.Fatal("SSE was buffered or lost", err)
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not reach the gateway")
	}
}

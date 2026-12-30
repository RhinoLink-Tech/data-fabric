package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

const (
	demoRelayList    = `{"jsonrpc":"2.0","id":"a","method":"tools/list"}`
	demoRelayCall    = `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"permission_demo","arguments":{"action":"preview","region":"华南"}}}`
	demoRelayCatalog = `{"jsonrpc":"2.0","id":"a","result":{"tools":[{"name":"list_data_sources","unknown":true}],"nextCursor":"next"}}`
)

func demoSend(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	req.Host = "fabric.example"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", "session")
	req.Header.Set("X-Subject", "forged")
	req.Header.Set("X-Tenant", "forged")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestDemoRelayVerifiedRoute(t *testing.T) {
	verifier, opts, token := enterpriseTestOIDC(t)
	meta, err := NewProtectedResourceMetadata(enterpriseTestResource, opts.Issuer, enterpriseTestResource)
	if err != nil {
		t.Fatal(err)
	}
	var ordinaryCalls int
	gateway := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ordinaryCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, demoRelayCatalog)
	})
	pilot := httptest.NewServer(gateway)
	defer pilot.Close()
	opts.Upstream = pilot.URL
	if _, err = NewEnterpriseRelayWithDemo(opts, verifier, meta, nil); err == nil {
		t.Fatal("nil reader")
	}
	d := contractServer(false).registerDemo(demoFakeDB{})
	h, err := buildEnterpriseRelay(opts, verifier, meta, gateway, d, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		token, body string
		code        int
	}{
		{"invalid", demoRelayCall, 401},
		{token("other", "team"), demoRelayCall, 403},
		{token("other", ""), strings.Repeat("x", (64<<10)+1), 413},
		{token("alice", "team"), demoRelayList, 200},
		{token("other", ""), demoRelayList, 200},
		// The fixture grants "query" only. This cannot run a demo call.
		{token("other", ""), demoRelayCall, 401},
	} {
		w := demoSend(h, tc.token, tc.body)
		if w.Code != tc.code || tc.code == 200 && !strings.Contains(w.Body.String(), demoToolName) {
			t.Fatalf("want %d, got %d %s", tc.code, w.Code, w.Body)
		}
	}
	if ordinaryCalls != 3 || len(d.sessions) != 0 {
		t.Fatal("unexpected upstream or demo access")
	}
}

func demoTestClaims() *security.Claims {
	claims := &security.Claims{UserID: "personal", Scope: "data-fabric.query"}
	claims.Subject = claims.UserID
	claims.Issuer = "https://example.invalid"
	return claims
}

func TestDemoRelayOwnerSession(t *testing.T) {
	claims := demoTestClaims()
	verifier := staticMCPTokenValidator{claims: claims}
	owner := newOwnerTestTransport(t, newOwnerTestRing(t), time.Minute, 4, func(string) {}, nil)
	backend := contractServer(false).StreamableHTTPHandlerWithOwner(verifier, nil, RemoteLimits{}, owner)
	d := contractServer(false).registerDemo(demoFakeDB{})
	handler := relayRequest(d.relay(backend, verifier, claims.Issuer))
	const token = "trusted-access-token"
	session := initializeTestOwner(t, handler, token)
	w := ownerHTTPCall(handler, "POST", token, demoRelayList, session)
	if w.Code != 200 || !strings.Contains(w.Body.String(), demoToolName) {
		t.Fatalf("missing tool on live MCP session: %d", w.Code)
	}
	if w := ownerHTTPCall(handler, "POST", token, demoRelayCall, session); w.Code != 200 || !strings.Contains(w.Body.String(), "preview_id") {
		t.Fatalf("missing preview on live MCP session: %d %s", w.Code, w.Body)
	}
	claims.Subject, claims.UserID = "other", "other"
	if w := ownerHTTPCall(handler, "POST", token, demoRelayCall, session); w.Code != 404 {
		t.Fatalf("cross-user session returned %d", w.Code)
	}
	claims.Subject, claims.UserID = "personal", "personal"
	if w := ownerHTTPCall(handler, "DELETE", token, "", session); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := ownerHTTPCall(handler, "POST", token, demoRelayCall, session); w.Code != 404 {
		t.Fatalf("closed session returned %d", w.Code)
	}
}

func TestDemoRelayIsolation(t *testing.T) {
	claims := demoTestClaims()
	d := contractServer(false).registerDemo(demoFakeDB{})
	const ordinary = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_data_sources","arguments":{}}}`
	probes := 0
	sse := false
	h := d.relay(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) == ordinary {
			w.WriteHeader(202)
			return
		}
		probe := demoObjectOf(body)
		if r.Header.Get("Mcp-Session-Id") != "session" || r.Header.Get("Authorization") != "Bearer trusted-access-token" ||
			r.ContentLength != int64(len(body)) || len(probe) != 3 ||
			probe.str("id") != "a" || probe.str("jsonrpc") != "2.0" || probe.str("method") != "tools/list" {
			t.Fatalf("not a pure catalogue request: %s", body)
		}
		probes++
		if sse {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			_, _ = io.WriteString(w, ": keepalive\r\nevent: message\r\ndata: "+demoRelayCatalog+"\r\n\r\n")
		} else {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, demoRelayCatalog)
		}
	}), staticMCPTokenValidator{claims: claims}, claims.Issuer)
	send := func(body string) []byte {
		t.Helper()
		w := demoSend(h, "trusted-access-token", body)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if sse {
			return demoSSE(w.Body.Bytes())
		}
		return w.Body.Bytes()
	}
	if w := demoSend(h, "trusted-access-token", ordinary); w.Code != 202 {
		t.Fatal("lost original tool call")
	}
	list := send(demoRelayList)
	if !bytes.Contains(list, []byte(`"unknown":true`)) || !bytes.Contains(list, []byte(`"nextCursor":"next"`)) || bytes.Count(list, []byte(`"name":"permission_demo"`)) != 1 {
		t.Fatal("catalogue not extended exactly once")
	}
	sse = true
	preview := send(demoRelayCall)
	if !json.Valid(preview) || !bytes.Contains(preview, []byte("preview_id")) || len(d.sessions) != 1 {
		t.Fatalf("preview: %s", preview)
	}
	var id string
	for key, s := range d.sessions {
		if key.Subject != "personal" || key.Issuer != claims.Issuer || !strings.HasPrefix(key.Tenant, "demo-personal-") {
			t.Fatal("unverified identity")
		}
		id = s.pending.id
	}
	confirm := strings.Replace(demoRelayCall, `"action":"preview","region":"华南"`, fmt.Sprintf(`"action":"confirm","preview_id":%q`, id), 1)
	claims.TenantID = "tenant"
	if !bytes.Contains(send(confirm), []byte(`"isError":true`)) {
		t.Fatal("cross-tenant confirmation")
	}
	claims.TenantID = ""
	claims.Subject, claims.UserID = "second", "second"
	if !bytes.Contains(send(confirm), []byte(`"isError":true`)) {
		t.Fatal("cross-subject confirmation")
	}
	claims.Subject, claims.UserID = "personal", "personal"
	if !bytes.Contains(send(confirm), []byte("active")) || probes != 5 {
		t.Fatal("confirmation lost or stale verification")
	}
}

func TestDemoRelayRequiresCurrentCatalogue(t *testing.T) {
	claims := demoTestClaims()
	d := contractServer(false).registerDemo(demoFakeDB{})
	for _, tc := range []struct {
		code              int
		contentType, body string
	}{
		{403, "application/json", demoRelayCatalog},
		{200, "application/json", strings.Replace(demoRelayCatalog, "list_data_sources", "other", 1)},
		{200, "application/json", strings.Replace(demoRelayCatalog, `"id":"a"`, `"id":"b"`, 1)},
		{200, "application/json", strings.Replace(demoRelayCatalog, `"id":"a"`, `"id":"b","id":"a"`, 1)},
		{200, "application/json", strings.Replace(demoRelayCatalog, `"id":"a"`, `"id":"a","error":{}`, 1)},
		{200, "application/json", "not-json"},
		{200, "text/event-stream", "data: " + demoRelayCatalog + "\n\ndata: " + demoRelayCatalog + "\n\n"},
		{200, "application/json", demoRelayCatalog + strings.Repeat(" ", demoCatalogueLimit)},
	} {
		h := d.relay(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.contentType)
			w.WriteHeader(tc.code)
			_, _ = io.WriteString(w, tc.body)
		}), staticMCPTokenValidator{claims: claims}, claims.Issuer)
		if w := demoSend(h, "trusted-access-token", demoRelayCall); w.Code < 400 || len(d.sessions) != 0 {
			t.Fatal("unchecked demo call")
		}
		if len(tc.body) <= demoCatalogueLimit {
			if w := demoSend(h, "trusted-access-token", demoRelayList); w.Code != tc.code || w.Body.String() != tc.body {
				t.Fatal("altered upstream result")
			}
		}
	}
	for _, body := range []string{
		"[" + demoRelayCall + "]",
		strings.Replace(demoRelayCall, `"name":`, `"name":"other","name":`, 1),
		strings.Replace(demoRelayCall, `"name":`, `"Name":`, 1),
		strings.Replace(demoRelayCall, `"id":"a"`, `"id":null`, 1),
		demoRelayCall + demoRelayList,
	} {
		if _, ok := classifyDemo([]byte(body)); ok {
			t.Fatal("ambiguous request accepted")
		}
	}
}

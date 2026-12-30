package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/permissiondemo"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/mark3labs/mcp-go/mcp"
)

const demoToolName = "permission_demo"

// NewEnterpriseRelayWithDemo adds an ingress-only synthetic tool. No demo
// arguments or grants are installed on either upstream gateway.
func NewEnterpriseRelayWithDemo(opts EnterpriseRouteOptions, verifier *security.OIDCTokenValidator, metadata *ProtectedResourceMetadata, reader *permissiondemo.Engine) (http.Handler, error) {
	if reader == nil {
		return nil, errors.New("missing permission demo engine")
	}
	return NewEnterpriseRelayWithPermissions(opts, verifier, metadata, reader, true)
}

// NewEnterpriseRelayWithPermissions selects the real and synthetic workflows
// independently. The real workflow uses only the caller's regular gateway.
func NewEnterpriseRelayWithPermissions(opts EnterpriseRouteOptions, verifier *security.OIDCTokenValidator, metadata *ProtectedResourceMetadata, reader *permissiondemo.Engine, enableViews bool) (http.Handler, error) {
	var d *demoService
	if reader != nil {
		d = &demoService{db: reader, now: time.Now, sessions: make(map[verifiedOnboardingIdentity]demoState)}
	}
	return buildEnterpriseRelay(opts, verifier, metadata, ordinaryGateway(), d, enableViews)
}

type demoObject map[string]json.RawMessage

// Reject ambiguous routing fields including escaped duplicate keys. JSON
// unmarshalling into a Go struct alone would merge case-insensitive matches.
func demoObjectOf(raw []byte) demoObject {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	obj := make(demoObject)
	for dec.More() {
		t, err := dec.Token()
		key, ok := t.(string)
		var val json.RawMessage
		if !ok || err != nil || obj[key] != nil || dec.Decode(&val) != nil {
			return nil
		}
		switch strings.ToLower(key) {
		case "jsonrpc", "id", "method", "params", "name", "arguments", "result", "error", "tools":
			if strings.ToLower(key) != key {
				return nil
			}
		}
		obj[key] = val
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return nil
	}
	return obj
}

func (o demoObject) str(key string) string {
	var s string
	_ = json.Unmarshal(o[key], &s)
	return s
}

func demoID(raw []byte) any {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	switch v, _ := dec.Token(); v.(type) {
	case string, json.Number:
		return v
	}
	return nil
}

type demoRequest struct {
	id   json.RawMessage
	call *mcp.CallToolRequest
}

// The regular relay accepts other MCP methods untouched. Mixed batches cannot
// be forwarded with a demo invocation in them, or authorized as a single RPC.
func classifyDemo(body []byte) (*demoRequest, bool) {
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		var batch []json.RawMessage
		if json.Unmarshal(body, &batch) != nil {
			return nil, false
		}
		for _, item := range batch {
			if item[0] != '{' {
				return nil, false
			}
			req, ok := classifyDemo(item)
			if !ok || (req != nil && req.call != nil) {
				return nil, false
			}
		}
		return nil, true
	}
	obj := demoObjectOf(body)
	if obj == nil {
		return nil, false
	}
	method := obj.str("method")
	var params demoObject
	if raw := obj["params"]; len(raw) > 0 && raw[0] == '{' {
		params = demoObjectOf(raw)
		if params == nil {
			return nil, false
		}
	}
	name := params.str("name")
	localTool := name == demoToolName || name == relayViewName
	if !localTool && method != "tools/list" {
		return nil, true
	}
	if obj.str("jsonrpc") != "2.0" || demoID(obj["id"]) == nil || obj["result"] != nil || obj["error"] != nil {
		return nil, false
	}
	if !localTool && params["cursor"] != nil {
		// A subsequent cursor page belongs entirely to the gateway.
		return nil, true
	}
	req := &demoRequest{id: obj["id"]}
	if localTool {
		raw := params["arguments"]
		if method != "tools/call" || demoObjectOf(raw) == nil {
			return nil, false
		}
		req.call = &mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, RawArguments: raw}}
		if name == demoToolName && json.Unmarshal(raw, &req.call.Params.Arguments) != nil {
			return nil, false
		}
	}
	return req, true
}

func (d *demoService) relay(next http.Handler, verifier MCPTokenValidator, issuer string) http.Handler {
	return permissionRelay(next, verifier, issuer, d, true)
}

func permissionRelay(next http.Handler, verifier MCPTokenValidator, issuer string, d *demoService, enableViews bool) http.Handler {
	views := newPermissionViews()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		// relayRequest has already read and bounded the entire POST.
		body, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		req, valid := classifyDemo(body)
		if err != nil || !valid {
			writeRemoteError(w, 400, "invalid_request", "invalid or ambiguous MCP request")
			return
		}
		if req == nil {
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
			return
		}
		isView := req.call != nil && req.call.Params.Name == relayViewName
		if isView {
			ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
			defer cancel()
			r = r.WithContext(ctx)
		}
		if req.call != nil {
			body, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "tools/list", "id": req.id})
		}
		// Never reuse a catalogue across calls, identities or sessions. The
		// same route validates OIDC and the selected gateway validates MCP.
		captured := demoProbe(next, r, body)
		result, sse, ok := captured.catalogue(req.id, d != nil, enableViews, req.call)
		if !ok && req.call != nil && (isView || d == nil) {
			writeViewProbeError(w, r, captured)
			return
		}
		if !ok && captured != nil && (req.call == nil || captured.status >= 400) {
			// A gateway error or a different catalogue shape must not break
			// ordinary clients. A call never accepts it as authorization.
			for key, values := range captured.header {
				w.Header()[key] = values
			}
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(captured.status)
			_, _ = w.Write(captured.buf.Bytes())
			return
		}
		if !ok {
			writeRemoteError(w, 502, "upstream_unavailable", "cannot verify MCP tool catalogue")
			return
		}
		var reply any = result
		if req.call != nil {
			ctx, ok := demoCaller(r, verifier, issuer)
			if !ok {
				writeMCPUnauthorized(w, r)
				return
			}
			if isView {
				reply = relayView(ctx, views, next, r, req.call.Params.RawArguments)
			} else {
				reply, err = d.run(ctx, *req.call)
			}
			if err != nil {
				writeRemoteError(w, 503, "demo_unavailable", "sample unavailable")
				return
			}
		}
		data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.id, "result": reply})
		if err != nil {
			writeRemoteError(w, 500, "internal_error", "cannot encode MCP result")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if sse {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message\ndata: "+string(data)+"\n\n")
		} else {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
		}
	})
}

// Revalidate the original bearer after the probe. Neither arguments, headers
// carrying user IDs, nor metadata supplied by the MCP client provide identity.
func demoCaller(r *http.Request, verifier MCPTokenValidator, issuer string) (context.Context, bool) {
	token, err := security.ExtractBearerToken(r.Header.Get("Authorization"))
	if err != nil || len(r.Header.Values("Authorization")) != 1 {
		return nil, false
	}
	claims, err := verifier.ValidateMCPToken(r.Context(), token)
	if err != nil || claims == nil || claims.Issuer != issuer || !validEnterpriseIdentity(claims.Subject) || claims.Subject != claims.UserID {
		return nil, false
	}
	c := security.CallerFromClaims(claims)
	c.StrictTenantIsolation = true
	const prefix = "demo-personal-"
	if c.TenantID == "" {
		sum := sha256.Sum256([]byte(issuer + "\x00" + claims.Subject))
		c.TenantID = prefix + hex.EncodeToString(sum[:])
	} else if !validEnterpriseIdentity(c.TenantID) || strings.HasPrefix(c.TenantID, prefix) {
		return nil, false
	}
	if !slices.Contains(c.Scopes, "data-fabric.query") {
		return nil, false
	}
	identity := verifiedOnboardingIdentity{Issuer: issuer, Subject: claims.Subject, Tenant: c.TenantID}
	ctx := context.WithValue(r.Context(), callerContextKey{}, c)
	return context.WithValue(ctx, verifiedIdentityContextKey{}, identity), true
}

// Only short catalogue replies are buffered. Other MCP calls and the GET
// event stream still flow directly through the original reverse proxy.
const demoCatalogueLimit = 1 << 20

type demoCapture struct {
	header http.Header
	status int
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (c *demoCapture) Header() http.Header { return c.header }
func (c *demoCapture) Flush()              {}
func (c *demoCapture) WriteHeader(code int) {
	if c.status == 0 {
		c.status = code
	}
}
func (c *demoCapture) Write(b []byte) (int, error) {
	c.WriteHeader(200)
	if len(b) > demoCatalogueLimit-c.buf.Len() {
		c.cancel()
		return len(b), nil
	}
	return c.buf.Write(b)
}

func demoProbe(next http.Handler, r *http.Request, body []byte) *demoCapture {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// ReverseProxy signals a truncated upstream response by aborting the
	// handler. Never authorize a call from the prefix we already received.
	defer func() {
		if v := recover(); v != nil && v != http.ErrAbortHandler {
			panic(v)
		}
	}()
	probe := r.Clone(ctx)
	probe.Body = io.NopCloser(bytes.NewReader(body))
	probe.GetBody = nil
	probe.ContentLength = int64(len(body))
	probe.Header.Del("Content-Length")
	c := &demoCapture{header: make(http.Header), cancel: cancel}
	next.ServeHTTP(c, probe)
	if ctx.Err() != nil || c.status == 0 || (c.header.Get("Mcp-Session-Id") != "" && c.header.Get("Mcp-Session-Id") != r.Header.Get("Mcp-Session-Id")) {
		return nil
	}
	return c
}

func (c *demoCapture) rpcResult(id json.RawMessage) (demoObject, bool, bool) {
	if c == nil || c.status != 200 || c.header.Get("Content-Encoding") != "" {
		return nil, false, false
	}
	contentType, _, err := mime.ParseMediaType(c.header.Get("Content-Type"))
	sse := contentType == "text/event-stream"
	if err != nil || (!sse && contentType != "application/json") {
		return nil, false, false
	}
	raw := c.buf.Bytes()
	if sse {
		raw = demoSSE(raw)
	}
	msg := demoObjectOf(raw)
	result := demoObjectOf(msg["result"])
	if msg.str("jsonrpc") != "2.0" || result == nil || demoID(msg["id"]) != demoID(id) || msg["error"] != nil || msg["method"] != nil {
		return nil, false, false
	}
	return result, sse, true
}

func (c *demoCapture) catalogue(id json.RawMessage, demoEnabled, viewsEnabled bool, requested *mcp.CallToolRequest) (demoObject, bool, bool) {
	result, sse, ok := c.rpcResult(id)
	var tools []json.RawMessage
	if !ok || json.Unmarshal(result["tools"], &tools) != nil {
		return nil, false, false
	}
	// Use only this authenticated catalogue. A discovery-only gateway can
	// still support the isolated demo, but must never advertise a real read.
	seen := make(map[string]bool, len(tools))
	for _, rawTool := range tools {
		name := demoObjectOf(rawTool).str("name")
		if name == "" || name == demoToolName || name == relayViewName || seen[name] {
			return nil, false, false
		}
		seen[name] = true
	}
	if !seen["list_data_sources"] {
		return nil, false, false
	}
	viewAvailable := viewsEnabled && seen["list_tables"] && seen["describe_table"] && seen["execute_sql_query"]
	if requested != nil {
		// Never forward an unavailable local tool to a different backend.
		if (requested.Params.Name == relayViewName && !viewAvailable) ||
			(requested.Params.Name == demoToolName && !demoEnabled) {
			return nil, false, false
		}
		return result, sse, true
	}
	var extra []any
	if demoEnabled {
		demo := permissionDemoTool()
		demo.Description = "仅在明确要模拟数据时使用。" + demo.Description
		extra = append(extra, demo)
	}
	if viewAvailable {
		extra = append(extra, permissionViewTool())
	}
	for _, local := range extra {
		tool, err := json.Marshal(local)
		if err != nil {
			return nil, false, false
		}
		tools = append(tools, tool)
	}
	encoded, err := json.Marshal(tools)
	result["tools"] = encoded
	return result, sse, err == nil
}

// Accept a single message, including multi-line data and SSE keep-alives.
func demoSSE(raw []byte) []byte {
	var data bytes.Buffer
	ended := false
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 {
			ended = data.Len() != 0
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "data":
			if ended {
				return nil
			}
			data.Write(value)
			data.WriteByte('\n')
		case "event":
			if string(value) != "message" {
				return nil
			}
		case "", "id", "retry":
		default:
			return nil
		}
	}
	if !ended {
		return nil
	}
	return data.Bytes()
}

package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
)

const relayViewName = "permission_view"

var errViewUpstream = errors.New("permission view gateway unavailable")

func writeViewProbeError(w http.ResponseWriter, r *http.Request, c *demoCapture) {
	status := http.StatusBadGateway
	if c != nil && c.status >= 400 && c.status <= 599 {
		status = c.status
	}
	if status == http.StatusUnauthorized {
		writeMCPUnauthorized(w, r)
		return
	}
	writeRemoteError(w, status, "view_unavailable", "无法在当前连接验证数据访问权限。")
}

// A CLI reconnect can change the session ID. Bind view state to the exact
// verified principal and authorize each lookup through the current session.
func viewRelayActor(ctx context.Context) string {
	identity, ok := ctx.Value(verifiedIdentityContextKey{}).(verifiedOnboardingIdentity)
	if !ok || identity.Issuer == "" || identity.Subject == "" || identity.Tenant == "" {
		return ""
	}
	key, _ := json.Marshal([3]string{identity.Issuer, identity.Tenant, identity.Subject})
	digest := sha256.Sum256(key)
	return hex.EncodeToString(digest[:])
}

func relayView(ctx context.Context, views *permissionViews, next http.Handler, r *http.Request, raw json.RawMessage) *mcp.CallToolResult {
	actor := viewRelayActor(ctx)
	if actor == "" || ctx.Err() != nil {
		return mcp.NewToolResultError(safeViewError(errViewUpstream))
	}
	result, err := views.run(actor, raw, viewUpstream(next, r))
	if err != nil {
		return mcp.NewToolResultError(safeViewError(err))
	}
	if ctx.Err() == nil && result != nil {
		if response, err := mcpTablePolicyJSON(result); err == nil {
			return response
		}
	}
	return mcp.NewToolResultError(safeViewError(errViewUpstream))
}

// Only the trusted view planner calls this closure. Never forward the outer
// tool envelope, _meta, a caller-provided token or an alternate destination.
func viewUpstream(next http.Handler, r *http.Request) viewCaller {
	remaining := 12
	return func(name string, args map[string]any) (map[string]any, error) {
		switch name {
		case "list_data_sources", "list_tables", "describe_table", "validate_sql_query", "execute_sql_query":
		default:
			return nil, errViewUpstream
		}
		if remaining == 0 || r.Context().Err() != nil {
			return nil, errViewUpstream
		}
		remaining--
		if args == nil {
			args = map[string]any{}
		}
		id, _ := json.Marshal(uuid.NewString())
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": json.RawMessage(id), "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		})
		if err != nil || len(body) > 64<<10 {
			return nil, errViewUpstream
		}
		result, _, ok := demoProbe(next, r, body).rpcResult(id)
		if !ok || (result["isError"] != nil && string(result["isError"]) != "false") {
			return nil, errViewUpstream
		}
		var blocks []json.RawMessage
		if json.Unmarshal(result["content"], &blocks) != nil || len(blocks) != 1 {
			return nil, errViewUpstream
		}
		block := demoObjectOf(blocks[0])
		if block.str("type") != "text" {
			return nil, errViewUpstream
		}
		var data map[string]any
		dec := json.NewDecoder(strings.NewReader(block.str("text")))
		dec.UseNumber()
		if dec.Decode(&data) != nil || dec.Decode(new(any)) != io.EOF || data == nil || data["error"] != nil ||
			(name == "validate_sql_query" && data["valid"] != true) {
			return nil, errViewUpstream
		}
		// A view never exposes a pagination capability or the generated SQL.
		if uri, _ := data["nextUri"].(string); uri != "" {
			data["hasMore"] = true
		}
		for _, key := range []string{"queryId", "slug", "token", "nextUri", "sql"} {
			delete(data, key)
		}
		return data, nil
	}
}

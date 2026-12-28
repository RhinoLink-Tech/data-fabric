package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

type grantReply struct {
	ID, State string
	Version   int64
}

const temporaryOrders = "SELECT id FROM orders ORDER BY id"

func (w wire) grantCommand(ctx context.Context, actor, path string, body any, status int) (grantReply, error) {
	method := http.MethodPost
	if body == nil {
		method = http.MethodGet
	}
	res, err := w.request(ctx, method, w.env.APIURL+"/api/v1/access-requests"+path, w.env.Identities[actor].RESTToken, "", body)
	if err != nil {
		return grantReply{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != status || res.Header.Get("Cache-Control") != "no-store" {
		return grantReply{}, fmt.Errorf("access command by %s got status %d, expected %d with no-store", actor, res.StatusCode, status)
	}
	if status >= 400 {
		return grantReply{}, nil
	}
	var g grantReply
	if err := json.NewDecoder(res.Body).Decode(&g); err != nil || g.ID == "" {
		return grantReply{}, fmt.Errorf("invalid access envelope")
	}
	return g, nil
}

func grantVersion(v int64) map[string]any { return map[string]any{"expected_version": v} }

func issueTemporary(ctx context.Context, w wire, source reference.Source, subject string, end int64, testDenials bool) (grantReply, error) {
	res, err := w.request(ctx, http.MethodGet, w.env.APIURL+"/api/v1/access-requests", w.env.Identities["requester"].RESTToken, "", nil)
	if err != nil {
		return grantReply{}, err
	}
	defer res.Body.Close()
	var catalog struct {
		Bindings []struct {
			Source     string `json:"source_id"`
			Subject    string
			Generation int64
			CanRequest bool `json:"can_request"`
		}
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&catalog) != nil {
		return grantReply{}, fmt.Errorf("catalog status %d", res.StatusCode)
	}
	var generation int64
	for _, b := range catalog.Bindings {
		if b.Source == source.ID && b.Subject == subject && b.CanRequest {
			generation = b.Generation
		}
	}
	if generation <= 0 {
		return grantReply{}, fmt.Errorf("missing approval template")
	}
	body := map[string]any{"expected_generation": generation, "source_id": source.ID, "schema": source.Schema, "table": "orders", "row_scope": "allowed-orders",
		"kind": "application", "subject": subject, "read": []string{"id"}, "metadata": []string{"id"}, "purpose": "Check synthetic order IDs",
		"valid_from": time.Now().Unix() - 2, "expires_at": end}
	pending, err := w.grantCommand(ctx, "requester", "", body, 201)
	if err != nil {
		return grantReply{}, err
	}
	if pending.Version != 1 || pending.State != "pending" {
		return grantReply{}, fmt.Errorf("invalid pending state")
	}
	path := "/" + pending.ID
	if testDenials {
		for _, actor := range []string{"requester", "another-reviewer", "operator"} {
			if _, err := w.grantCommand(ctx, actor, path+"/approve", grantVersion(1), 404); err != nil {
				return grantReply{}, err
			}
		}
		if err := deniedQuery(ctx, w, subject, source, temporaryOrders); err != nil {
			return grantReply{}, fmt.Errorf("pending: %w", err)
		}
	}
	decision, err := w.grantCommand(ctx, "reviewer", path+"/approve", grantVersion(1), 200)
	if err != nil {
		return grantReply{}, err
	}
	if decision.Version != 2 || decision.State != "approved_pending_publication" {
		return grantReply{}, fmt.Errorf("invalid review state")
	}
	if testDenials {
		if err := deniedQuery(ctx, w, subject, source, temporaryOrders); err != nil {
			return grantReply{}, fmt.Errorf("unpublished: %w", err)
		}
		if _, err = w.grantCommand(ctx, "reviewer", path+"/activate", grantVersion(1), 409); err != nil {
			return grantReply{}, err
		}
	}
	active, err := w.grantCommand(ctx, "reviewer", path+"/activate", grantVersion(2), 200)
	if err != nil {
		return grantReply{}, err
	}
	if active.Version != 3 || active.State != "active" || active.ID != pending.ID {
		return grantReply{}, fmt.Errorf("invalid activation")
	}
	return active, nil
}

// CheckTemporaryAccess runs real HTTP policy control, database reads and MCP
// continuation checks. Its only clients and data are the reference fixtures.
func CheckTemporaryAccess(ctx context.Context, env *reference.Environment, out io.Writer) error {
	if err := env.EnrollApprovalSources(ctx); err != nil {
		return err
	}
	client := newHTTP(env)
	defer client.CloseIdleConnections()
	api := wire{kind: rest, env: env, http: client}
	mcp := wire{kind: mcpHTTP, env: env, http: client}.withMCPState()
	defer mcp.closeMCPSessions()
	wait, cancel := context.WithTimeout(ctx, security.TablePolicyPropagationWindow+2*time.Second)
	defer cancel()
	for {
		r, err := mcp.tool(wait, "operator", "", "get_table_policy", nil)
		if err != nil {
			return err
		}
		var state struct {
			Status security.TablePolicyStatus
			Policy security.TableAuthorizationConfig
		}
		if err := r.decode(&state); err != nil {
			return err
		}
		if state.Status.Fresh && state.Policy.DataSources[env.Sources["mysql"].ID].Approval != nil {
			break
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	sources := []reference.Source{env.Sources["mysql"], env.Sources["postgresql"]}
	for _, source := range sources {
		if _, err := issueTemporary(ctx, api, source, "app-b", time.Now().Unix()+480, false); err != nil {
			return fmt.Errorf("%s independent access: %w", source.Type, err)
		}
	}
	for _, action := range []string{"revoked", "expired"} {
		expires := time.Now().Unix() + 180
		if action == "expired" {
			expires = time.Now().Unix() + 35
		}
		type pendingPage struct {
			w      wire
			page   batch
			source reference.Source
		}
		var open []pendingPage
		var grants []grantReply
		for _, source := range sources {
			g, err := issueTemporary(ctx, api, source, "app-a", expires, action == "revoked")
			if err != nil {
				return fmt.Errorf("%s application grant: %w", source.Type, err)
			}
			grants = append(grants, g)
			desc, err := mcp.tool(ctx, "app-a", "", "describe_table", map[string]any{"datasource_id": source.ID, "schema": source.Schema, "table_name": "orders"})
			if err != nil {
				return err
			}
			var d struct {
				Readable []string `json:"readable_columns"`
				Scoped   bool     `json:"row_filter_enforced"`
			}
			if desc.decode(&d) != nil || !d.Scoped || !slices.Equal(d.Readable, []string{"id"}) || bytes.Contains(desc.data, []byte(`"amount"`)) {
				return fmt.Errorf("%s temporary metadata not confined to requested columns", source.Type)
			}
			for _, w := range []wire{api, mcp} {
				if err := deniedQuery(ctx, w, "app-a", source, "SELECT amount FROM orders"); err != nil {
					return err
				}
				for _, mode := range []string{"pagination", "streaming"} {
					first, err := readBatch(w.queryWithMode(ctx, "app-a", "", source, temporaryOrders, nil, 1, 10, mode))
					if err != nil || first.ExecutionMode != mode || expectPage(first, "", "1", 2, true) != nil {
						return fmt.Errorf("%s %s %s initial grant: %v", source.Type, w.kind, mode, err)
					}
					open = append(open, pendingPage{w, first, source})
				}
			}
		}
		if action == "revoked" {
			for _, g := range grants {
				result, err := api.grantCommand(ctx, "reviewer", "/"+g.ID+"/revoke", grantVersion(3), 200)
				if err != nil || result.State != action {
					return fmt.Errorf("revoke: %v", err)
				}
			}
		} else {
			delay := time.Until(time.Unix(expires, 0))
			if delay <= 0 {
				return fmt.Errorf("deadline passed before all cursors opened")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay + time.Second):
			}
		}
		for _, c := range open {
			denied, err := c.w.next(ctx, "app-a", c.page)
			if err != nil {
				return err
			}
			if err := denied.expectError(c.w.kind, http.StatusForbidden, "TABLE_ACCESS_DENIED", tableDenied); err != nil {
				return fmt.Errorf("%s %s %s %s cursor: %w", action, c.source.Type, c.w.kind, c.page.ExecutionMode, err)
			}
		}
		for _, source := range sources {
			for _, w := range []wire{api, mcp} {
				if err := deniedQuery(ctx, w, "app-a", source, temporaryOrders); err != nil {
					return fmt.Errorf("%s fresh: %w", action, err)
				}
				peer, err := readBatch(w.query(ctx, "app-b", "", source, temporaryOrders, nil, 1, 10))
				if err != nil || expectPage(peer, "", "2", 1, false) != nil {
					return fmt.Errorf("independent grant affected: %v", err)
				}
			}
			desc, err := mcp.tool(ctx, "app-a", "", "describe_table", map[string]any{"datasource_id": source.ID, "schema": source.Schema, "table_name": "orders"})
			if err != nil || desc.expectError(mcp.kind, 403, "TABLE_ACCESS_DENIED", tableHidden) != nil {
				return fmt.Errorf("metadata remained visible after %s", action)
			}
		}
		for _, g := range grants {
			got, err := api.grantCommand(ctx, "requester", "/"+g.ID, nil, 200)
			if err != nil || got.State != action || got.Version != 4 {
				return fmt.Errorf("expected %s state: %v", action, err)
			}
		}
		fmt.Fprintf(out, "PASS %s MySQL + PostgreSQL / REST + MCP / %d old pagination and streaming cursors denied, fresh reads and discovery blocked, other grant intact\n", action, len(open))
	}
	return nil
}

package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/internal/replicarouting"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

type grantReply struct {
	ID, State string
	Version   int64
}

const temporaryOrders = "SELECT id FROM orders ORDER BY id"

func (w wire) accessOwner(reviewer bool) string {
	if !w.env.RunInfo.MultiReplica {
		return w.env.APIURL
	}
	if reviewer {
		return w.env.OwnerURLs["rest-b"]
	}
	return w.env.OwnerURLs["rest-a"]
}

func (w wire) grantCommand(ctx context.Context, actor, path string, body any, status int) (grantReply, error) {
	method := http.MethodPost
	if body == nil {
		method = http.MethodGet
	}
	res, err := w.request(ctx, method, w.accessOwner(actor == "reviewer")+"/api/v1/access-requests"+path, w.env.Identities[actor].RESTToken, "", body)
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
	res, err := w.request(ctx, http.MethodGet, w.accessOwner(false)+"/api/v1/access-requests", w.env.Identities["requester"].RESTToken, "", nil)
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

func awaitApprovalPolicy(ctx context.Context, mcp wire) error {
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
		if state.Status.Fresh && state.Policy.DataSources[mcp.env.Sources["mysql"].ID].Approval != nil {
			return nil
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// CheckTemporaryAccess runs real HTTP policy control, database reads and MCP
// continuation checks. Its only clients and data are the reference fixtures.
func CheckTemporaryAccess(ctx context.Context, env *reference.Environment, out io.Writer) error {
	if env.RunInfo.MultiReplica {
		if err := checkOwnerTopology(ctx, env, io.Discard); err != nil {
			return err
		}
	}
	if err := env.EnrollApprovalSources(ctx); err != nil {
		return err
	}
	client := newHTTP(env)
	defer client.CloseIdleConnections()
	api := wire{kind: rest, env: env, http: client}
	mcp := wire{kind: mcpHTTP, env: env, http: client}.withMCPState()
	defer mcp.closeMCPSessions()
	if err := awaitApprovalPolicy(ctx, mcp); err != nil {
		return err
	}
	sources := []reference.Source{env.Sources["mysql"], env.Sources["postgresql"]}
	for _, source := range sources {
		if _, err := issueTemporary(ctx, api, source, "app-b", time.Now().Unix()+480, false); err != nil {
			return fmt.Errorf("%s independent access: %w", source.Type, err)
		}
	}
	for _, action := range []string{"revoked", "expired"} {
		if env.RunInfo.MultiReplica {
			if err := mcp.releaseMCPSessions(ctx); err != nil {
				return err
			}
			if err := env.SetRoutedNewOwner(ctx, replicarouting.REST, "rest-a"); err != nil {
				return err
			}
			if err := env.SetRoutedNewOwner(ctx, replicarouting.MCP, "mcp-a"); err != nil {
				return err
			}
		}
		expires := time.Now().Unix() + 180
		if action == "expired" {
			expires = time.Now().Unix() + 35
			if env.RunInfo.MultiReplica {
				expires += 30
			}
		}
		type pendingPage struct {
			w      wire
			page   batch
			source reference.Source
		}
		var open []pendingPage
		var grants []grantReply
		owners := []string{"a"}
		second := wire{kind: mcpHTTP, env: env, http: client}.withMCPState()
		if env.RunInfo.MultiReplica {
			owners = append(owners, "b")
			defer second.closeMCPSessions()
		}
		for _, source := range sources {
			g, err := issueTemporary(ctx, api, source, "app-a", expires, action == "revoked")
			if err != nil {
				return fmt.Errorf("%s application grant: %w", source.Type, err)
			}
			if err := api.verifyEffective(ctx, source, g.ID, true); err != nil {
				return err
			}
			grants = append(grants, g)
		}
		for _, owner := range owners {
			reader := mcp
			if owner == "b" {
				if err := env.SetRoutedNewOwner(ctx, replicarouting.REST, "rest-b"); err != nil {
					return err
				}
				if err := env.SetRoutedNewOwner(ctx, replicarouting.MCP, "mcp-b"); err != nil {
					return err
				}
				reader = second
			}
			for _, source := range sources {
				desc, err := reader.tool(ctx, "app-a", "", "describe_table", map[string]any{"datasource_id": source.ID, "schema": source.Schema, "table_name": "orders"})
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
				for _, w := range []wire{api, reader} {
					if err := deniedQuery(ctx, w, "app-a", source, "SELECT amount FROM orders"); err != nil {
						return err
					}
					for _, mode := range []string{"pagination", "streaming"} {
						first, err := readBatch(w.queryWithMode(ctx, "app-a", "", source, temporaryOrders, nil, 1, 10, mode))
						if err != nil || first.ExecutionMode != mode || expectPage(first, "", "1", 2, true) != nil {
							return fmt.Errorf("%s %s %s initial grant: %v", source.Type, w.kind, mode, err)
						}
						if env.RunInfo.MultiReplica {
							if w.kind == rest {
								err = checkRESTPageOwner(env, first, "rest-"+owner)
							} else {
								err = checkMCPPageOwner(env, first, "mcp-"+owner)
							}
							if err != nil {
								return err
							}
						}
						open = append(open, pendingPage{w, first, source})
					}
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
		for i, g := range grants {
			if err := api.verifyEffective(ctx, sources[i], g.ID, false); err != nil {
				return err
			}
			if err := api.verifyAccessTrace(ctx, g.ID, action); err != nil {
				return err
			}
			got, err := api.grantCommand(ctx, "requester", "/"+g.ID, nil, 200)
			if err != nil || got.State != action || got.Version != 4 {
				return fmt.Errorf("expected %s state: %v", action, err)
			}
		}
		if env.RunInfo.MultiReplica {
			if len(open) != 16 {
				return fmt.Errorf("expected all 16 owner-specific cursors")
			}
			if err := second.releaseMCPSessions(ctx); err != nil {
				return err
			}
			if action == "revoked" {
				if err := checkRevokedAfterRestart(ctx, env, api, sources, expires); err != nil {
					return err
				}
				fmt.Fprintln(out, "PASS REST and MCP owner restarts preserved revocation before expiry and preserved the independent grant")
			}
			fmt.Fprintln(out, "PASS assignments checked on rest-a, rest-b, mcp-a, mcp-b with review on rest-b")
		}
		fmt.Fprintln(out, "PASS live preview, tenant-scoped review history, REST and remote MCP allow and deny observations")
		fmt.Fprintf(out, "PASS %s MySQL + PostgreSQL / REST + MCP / %d old pagination and streaming cursors denied, fresh reads and discovery blocked, other grant intact\n", action, len(open))
	}
	return nil
}

// Check the same published policy and request ID seen by the operator,
// the query owners and a separate tenant-scoped auditor.
func (w wire) verifyEffective(ctx context.Context, source reference.Source, id string, active bool) error {
	base := w.accessOwner(false) + "/internal/table-policy"
	token := w.env.Identities["operator"].RESTToken
	res, err := w.request(ctx, http.MethodGet, base, token, "", nil)
	if err != nil {
		return err
	}
	var head struct{ Status security.TablePolicyStatus }
	if err = json.NewDecoder(res.Body).Decode(&head); err != nil {
		res.Body.Close()
		return err
	}
	res.Body.Close()
	version, err := strconv.ParseInt(head.Status.Revision, 10, 64)
	if err != nil || !head.Status.Fresh {
		return fmt.Errorf("preview needs fresh policy")
	}
	payload := security.EffectiveAccessInput{Source: source.ID, Subject: "app-a", Schema: source.Schema, Table: "orders", ExpectedRevision: version}
	response, err := w.request(ctx, http.MethodPost, base+"/effective", token, "", payload)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.Header.Get("Cache-Control") != "no-store" {
		return fmt.Errorf("preview must not be cached")
	}
	if !active {
		if response.StatusCode != 404 {
			return fmt.Errorf("inactive preview returned %d", response.StatusCode)
		}
		return nil
	}
	var result security.EffectiveAccess
	if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&result) != nil || !result.Filtered ||
		result.RequestID != id || !slices.Equal(result.Read, []string{"id"}) || !slices.Equal(result.Metadata, []string{"id"}) {
		return fmt.Errorf("unexpected %s active preview, HTTP %d", source.Type, response.StatusCode)
	}
	return nil
}

func (w wire) verifyAccessTrace(ctx context.Context, id, state string) error {
	path := w.accessOwner(false) + "/api/v1/access-requests/" + id + "/audit"
	for _, actor := range []string{"requester", "foreign-auditor"} {
		response, err := w.request(ctx, http.MethodGet, path, w.env.Identities[actor].RESTToken, "", nil)
		if err != nil {
			return err
		}
		response.Body.Close()
		if response.StatusCode != 404 {
			return fmt.Errorf("unexpected audit response for %s: %d", actor, response.StatusCode)
		}
	}
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		res, err := w.request(wait, http.MethodGet, path, w.env.Identities["auditor"].RESTToken, "", nil)
		if err != nil {
			return err
		}
		var evidence struct {
			Review struct {
				RequestID string
				Table     string
				Steps     []struct{ State string }
			}
			Observations []struct{ Transport, Decision, Actor, Operation string }
		}
		buf, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" || json.Unmarshal(buf, &evidence) != nil ||
			evidence.Review.RequestID != id || evidence.Review.Table != "orders" || len(evidence.Review.Steps) != 4 || evidence.Review.Steps[3].State != state ||
			bytes.Contains(buf, []byte("Check synthetic order IDs")) || bytes.Contains(buf, []byte("SELECT ")) || bytes.Contains(buf, []byte("shipped")) {
			return fmt.Errorf("invalid or unsafe audit history, HTTP %d", res.StatusCode)
		}
		observed := map[string]bool{}
		for _, o := range evidence.Observations {
			if o.Actor != "app-a" {
				continue
			}
			if o.Decision == "deny" && !strings.Contains(o.Operation, "next") && !strings.Contains(o.Operation, ":query_id") && !strings.Contains(o.Operation, "/fetch/") {
				continue
			}
			observed[o.Transport+"-"+o.Decision] = true
		}
		if observed["rest-allow"] && observed["rest-deny"] && observed["mcp-http-allow"] && observed["mcp-http-deny"] {
			return nil
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("missing grant audit evidence %v", observed)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Restart the owners currently accepting new work while the revoked grant
// would still be within its original lifetime. An expired deadline alone
// must not make the restart check pass.
func checkRevokedAfterRestart(ctx context.Context, env *reference.Environment, api wire, sources []reference.Source, expires int64) error {
	for _, slot := range []string{"rest-b", "mcp-b"} {
		before, err := readOwnerStatus(ctx, env, slot)
		if err != nil {
			return err
		}
		if err = env.RestartReplica(ctx, slot); err != nil {
			return err
		}
		after, err := waitOwnerBoot(ctx, env, slot, before.BootID, 30*time.Second)
		if err != nil || !after.TablePolicyFresh || before.TablePolicyRevision != after.TablePolicyRevision {
			return fmt.Errorf("owner %s did not recover the published revision", slot)
		}
	}
	mcp := wire{kind: mcpHTTP, env: env, http: api.http}.withMCPState()
	defer mcp.closeMCPSessions()
	for _, s := range sources {
		for _, w := range []wire{api, mcp} {
			if err := deniedQuery(ctx, w, "app-a", s, temporaryOrders); err != nil {
				return fmt.Errorf("revocation lost on %s after restart: %w", s.Type, err)
			}
			page, err := readBatch(w.query(ctx, "app-b", "", s, temporaryOrders, nil, 1, 10))
			if err != nil || expectPage(page, "", "2", 1, false) != nil {
				return fmt.Errorf("unaffected grant unavailable after restart on %s", s.Type)
			}
		}
	}
	if time.Now().Unix() >= expires {
		return fmt.Errorf("restart check crossed the original deadline")
	}
	return nil
}

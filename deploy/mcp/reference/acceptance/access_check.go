package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/accesscheck"
)

// ObserveAccess exercises one disposable orders-dual-v1 stack. Probes must come
// from accesscheck.Parse. The sampler sees no expected results or SQL from the
// manifest. Network errors and malformed replies never count as policy denials.
func ObserveAccess(ctx context.Context, env *reference.Environment, probes []accesscheck.Probe) (map[accesscheck.Probe]accesscheck.Observation, error) {
	observed := make(map[accesscheck.Probe]accesscheck.Observation, len(probes))
	if env == nil || env.RunInfo.MultiReplica || env.EnrollApprovalSources(ctx) != nil {
		return observed, errors.New("cannot enroll isolated approval sources")
	}
	client := newHTTP(env)
	defer client.CloseIdleConnections()
	api := wire{kind: rest, env: env, http: client}
	mcp := wire{kind: mcpHTTP, env: env, http: client}.withMCPState()
	defer mcp.closeMCPSessions()
	if awaitApprovalPolicy(ctx, mcp) != nil {
		return observed, errors.New("approval configuration unavailable")
	}
	wires := map[string]wire{"rest": api, "mcp": mcp}
	sources := []reference.Source{env.Sources["mysql"], env.Sources["postgresql"]}
	peerExpires := time.Now().Unix() + 550
	for _, s := range sources {
		if _, err := issueTemporary(ctx, api, s, "app-b", peerExpires, false); err != nil {
			return observed, errors.New("independent grant unavailable")
		}
	}
	for _, phase := range []string{"revoked", "expired"} {
		end := time.Now().Unix() + 300
		if phase == "expired" {
			end = time.Now().Unix() + 55
		}
		var grants []grantReply
		for _, s := range sources {
			g, err := issueTemporary(ctx, api, s, "app-a", end, false)
			if err != nil {
				return observed, errors.New("test grant unavailable")
			}
			grants = append(grants, g)
		}
		if phase == "revoked" {
			for _, p := range probes {
				if p.Phase == "active" {
					observed[p] = sampleAccess(ctx, wires[p.Protocol], p, batch{})
				}
			}
		}
		// Keep both principals' sessions alive across the same change. Never
		// synthesize a denial if we failed to open the corresponding first page.
		pages := make(map[accesscheck.Probe]batch)
		// The reference profile has four live stream slots per server. Open
		// pagination first so the manifest order never starves these probes.
		for _, mode := range []string{"pagination", "streaming"} {
			for _, p := range probes {
				if p.Phase != phase || p.Operation != "continue" || p.Mode != mode {
					continue
				}
				w := wires[p.Protocol]
				page, err := readBatch(w.queryWithMode(ctx, p.Subject, "", env.Sources[p.Source], temporaryOrders, nil, 1, 10, p.Mode))
				if err == nil && validAccessFirstPage(p, page) {
					pages[p] = page
				} else {
					observed[p] = accesscheck.Observation{Outcome: accesscheck.Error}
				}
			}
		}
		if time.Now().Unix() >= end {
			return observed, errors.New("test grant expired during setup")
		}
		if phase == "revoked" {
			for _, g := range grants {
				revoked, err := api.grantCommand(ctx, "reviewer", "/"+g.ID+"/revoke", grantVersion(3), http.StatusOK)
				if err != nil || revoked.State != "revoked" || revoked.ID != g.ID {
					return observed, errors.New("test grant revocation failed")
				}
			}
		} else {
			select {
			case <-ctx.Done():
				return observed, ctx.Err()
			case <-time.After(time.Until(time.Unix(end+1, 0))):
			}
		}
		// Consume old cursors before issuing fresh reads to free the slots.
		for _, p := range probes {
			if page, ok := pages[p]; ok {
				observed[p] = sampleAccess(ctx, wires[p.Protocol], p, page)
			}
		}
		for _, p := range probes {
			if p.Phase == phase && p.Operation != "continue" {
				observed[p] = sampleAccess(ctx, wires[p.Protocol], p, batch{})
			}
		}
		if time.Now().Unix() >= peerExpires || (phase == "revoked" && time.Now().Unix() >= end) {
			return observed, errors.New("test overran grant window")
		}
	}
	return observed, ctx.Err()
}

// Check the first page independently. A denied, empty or mis-scoped initial
// read cannot provide evidence about enforcement on a continuation.
func validAccessFirstPage(p accesscheck.Probe, b batch) bool {
	first := "1"
	if p.Subject == "app-b" {
		first = "0"
	}
	return b.ExecutionMode == p.Mode && b.Slug != "" && b.Token != "" &&
		len(b.Columns) == 1 && b.Columns[0].Name == "id" &&
		expectPage(b, "", first, 2, true) == nil
}

func sampleAccess(ctx context.Context, w wire, p accesscheck.Probe, first batch) accesscheck.Observation {
	s := w.env.Sources[p.Source]
	var r reply
	var err error
	switch p.Operation {
	case "describe":
		r, err = w.tool(ctx, p.Subject, "", "describe_table", map[string]any{"datasource_id": s.ID, "schema": s.Schema, "table_name": "orders"})
	case "continue":
		r, err = w.next(ctx, p.Subject, first)
	case "ids", "amount":
		sql := temporaryOrders
		if p.Operation == "amount" {
			sql = "SELECT amount FROM orders"
		}
		r, err = w.queryWithMode(ctx, p.Subject, "", s, sql, nil, 10, 10, p.Mode)
	default:
		return accesscheck.Observation{Outcome: accesscheck.Error}
	}
	if err != nil {
		return accesscheck.Observation{Outcome: accesscheck.Error}
	}
	return accessResult(w.kind, p, r, first.QueryID)
}

// Keep row values out of the result except numeric synthetic IDs. In
// particular an unexpected success on amount never retains its values.
func accessResult(kind surface, p accesscheck.Probe, r reply, queryID string) accesscheck.Observation {
	invalid := accesscheck.Observation{Outcome: accesscheck.Error}
	if r.failed {
		msg := tableDenied
		if p.Operation == "describe" {
			msg = tableHidden
		}
		if r.expectError(kind, http.StatusForbidden, "TABLE_ACCESS_DENIED", msg) == nil {
			return accesscheck.Observation{Outcome: accesscheck.Denied}
		}
		return invalid
	}
	if !json.Valid(r.data) {
		return invalid
	}
	observed := accesscheck.Observation{Outcome: accesscheck.Allowed}
	if p.Operation == "describe" {
		var d struct {
			Readable []string `json:"readable_columns"`
			Scoped   bool     `json:"row_filter_enforced"`
			Table    struct {
				Name    string
				Columns []column
			}
		}
		if r.decode(&d) != nil || d.Table.Name != "orders" || d.Readable == nil || d.Table.Columns == nil {
			return invalid
		}
		// This fixture intentionally grants the same metadata and read scope.
		if len(d.Readable) != len(d.Table.Columns) {
			return invalid
		}
		for i, col := range d.Table.Columns {
			if col.Name != d.Readable[i] {
				return invalid
			}
		}
		observed.Columns = d.Readable
		observed.RowFilter = d.Scoped
		return observed
	}
	b, err := readBatch(r, nil)
	if err != nil || b.ExecutionMode != p.Mode || len(b.Columns) == 0 || b.QueryID == "" || b.Entries == nil {
		return invalid
	}
	for _, c := range b.Columns {
		observed.Columns = append(observed.Columns, c.Name)
	}
	if p.Operation == "amount" {
		return observed
	}
	total := len(b.Entries)
	if queryID != "" {
		if b.QueryID != queryID {
			return invalid
		}
		total++ // the first page held exactly one row
	}
	if b.NextURI != "" || b.TotalCount != total {
		return invalid
	}
	if len(b.Columns) != 1 || b.Columns[0].Name != "id" {
		return observed
	}
	for _, row := range b.Entries {
		if len(row) != 1 {
			return invalid
		}
		id, ok := row[0].(json.Number)
		n, err := id.Int64()
		if !ok || err != nil {
			return invalid
		}
		observed.IDs = append(observed.IDs, int(n))
	}
	return observed
}

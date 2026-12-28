package acceptance

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// Neither statement supplies a tenant or region predicate. The database login
// associated with the authorized source determines which orders are visible.
const (
	enterpriseRowsSQL  = "SELECT order_id, status FROM enterprise_e05.orders ORDER BY order_id"
	enterpriseCountSQL = "SELECT COUNT(order_id) AS row_count FROM enterprise_e05.orders"
)

type enterpriseReader struct {
	actor string
	want  [][]any
}

var enterpriseReaders = []enterpriseReader{
	{"app-a", [][]any{{"E01", "待发货"}, {"E02", "已发货"}}},
	{"app-b", [][]any{{"S01", "已发货"}}},
	{"app-a-tenant-b", [][]any{{"B01", "待发货"}}},
}

// CheckEnterpriseRows provisions a synthetic reference stack and exercises
// public REST and remote MCP queries with independently signed identities.
func CheckEnterpriseRows(ctx context.Context, env *reference.Environment, out io.Writer) error {
	sources, err := env.ProvisionEnterpriseRows(ctx)
	if err != nil {
		return err
	}
	client := newHTTP(env)
	defer client.CloseIdleConnections()
	mcp := wire{kind: mcpHTTP, env: env, http: client}.withMCPState()
	defer mcp.closeMCPSessions()
	if err := awaitEnterprisePolicy(ctx, mcp, sources, false); err != nil {
		return err
	}
	wires := []wire{{kind: rest, env: env, http: client}, mcp}
	for _, w := range wires {
		if err := checkEnterpriseAgent(ctx, w, sources["app-a"]); err != nil {
			return fmt.Errorf("%s Agent scope: %w", w.kind, err)
		}
		if err := checkEnterpriseScopes(ctx, w, sources); err != nil {
			return fmt.Errorf("%s table and column scopes: %w", w.kind, err)
		}
		fmt.Fprintf(out, "PASS %s restricted Agent, unassigned peer, table and column scopes\n", w.kind)
		for _, mode := range []string{"pagination", "streaming"} {
			for _, reader := range enterpriseReaders {
				if err := checkEnterpriseReader(ctx, w, mode, reader, sources); err != nil {
					return fmt.Errorf("%s %s %s: %w", w.kind, mode, reader.actor, err)
				}
				fmt.Fprintf(out, "PASS %s %s %s orders=%d IDs, count, pages and access denials\n", w.kind, mode, reader.actor, len(reader.want))
			}
		}
	}
	if err := checkEnterpriseWithdrawal(ctx, wires, mcp, sources, out); err != nil {
		return err
	}
	return checkGatewayRows(ctx, wires, mcp, out)
}

// The REST publisher and the MCP query gateway are different processes. Wait
// for the new source IDs, without masking transient query authorization errors.
func awaitEnterprisePolicy(ctx context.Context, w wire, sources map[string]reference.Source, withdrawn bool) error {
	ctx, cancel := context.WithTimeout(ctx, security.TablePolicyPropagationWindow)
	defer cancel()
	for {
		result, err := w.tool(ctx, "operator", "", "get_table_policy", nil)
		if err != nil {
			return fmt.Errorf("read MCP policy: %w", err)
		}
		var active struct {
			Status security.TablePolicyStatus
			Policy security.TableAuthorizationConfig
		}
		if err := result.decode(&active); err != nil {
			return fmt.Errorf("decode MCP policy: %w", err)
		}
		ready := active.Status.Fresh && active.Policy.Enabled
		for _, source := range sources {
			if _, ok := active.Policy.DataSources[source.ID]; !ok {
				ready = false
			}
		}
		east := active.Policy.DataSources[sources["app-a"].ID]
		if ready && ((!withdrawn && len(east.Rules) == 2) ||
			(withdrawn && len(east.Rules) == 1 && east.Rules[0].UserID == "east-agent")) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("MCP did not converge to the expected enterprise grants: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func checkEnterpriseReader(ctx context.Context, w wire, mode string, reader enterpriseReader, sources map[string]reference.Source) error {
	actor := reader.actor
	query := func(target, sql string) (reply, error) {
		return w.queryWithMode(ctx, actor, "", sources[target], sql, nil, 1, 10, mode)
	}
	page, err := readBatch(query(actor, enterpriseRowsSQL))
	if err != nil {
		return fmt.Errorf("read orders: %w", err)
	}
	queryID := page.QueryID
	for i, row := range reader.want {
		more := i+1 < len(reader.want)
		if page.QueryID == "" || page.QueryID != queryID || page.ExecutionMode != mode ||
			page.TotalCount != len(reader.want) || (page.NextURI != "") != more ||
			len(page.Columns) != 2 || page.Columns[0].Name != "order_id" || page.Columns[1].Name != "status" {
			return fmt.Errorf("unexpected query identity, mode, count, continuation or columns on page %d", i+1)
		}
		if err := rows(page, row); err != nil {
			return fmt.Errorf("orders page %d: %w", i+1, err)
		}
		if more {
			// A same-tenant peer and the same subject in another tenant must
			// both be rejected without consuming the reader's continuation.
			for _, other := range enterpriseReaders {
				if other.actor == actor {
					continue
				}
				foreign, err := w.next(ctx, other.actor, page)
				if err != nil {
					return err
				}
				if err := foreign.expectError(w.kind, http.StatusNotFound, "QUERY_SESSION_UNAVAILABLE", sessionError); err != nil {
					return fmt.Errorf("continuation used by %s: %w", other.actor, err)
				}
			}
			page, err = readBatch(w.next(ctx, actor, page))
			if err != nil {
				return fmt.Errorf("continue orders: %w", err)
			}
		}
	}
	count, err := readBatch(query(actor, enterpriseCountSQL))
	if err != nil {
		return fmt.Errorf("count orders: %w", err)
	}
	if err := expectPage(count, "", strconv.Itoa(len(reader.want)), 1, false); err != nil {
		return fmt.Errorf("count orders: %w", err)
	}
	for _, other := range enterpriseReaders {
		sql := enterpriseRowsSQL
		code, message := "TABLE_ACCESS_DENIED", tableDenied
		if other.actor == actor {
			sql = "SELECT amount FROM enterprise_e05.orders"
		} else if w.env.Identities[other.actor].Tenant != w.env.Identities[actor].Tenant {
			code, message = "DATASOURCE_ACCESS_DENIED", sourceDenied
		}
		denied, err := query(other.actor, sql)
		if err != nil {
			return err
		}
		if err := denied.expectError(w.kind, http.StatusForbidden, code, message); err != nil {
			return fmt.Errorf("denial on %s source: %w", other.actor, err)
		}
	}
	return nil
}

func checkEnterpriseMetadata(ctx context.Context, w wire, actor string, source reference.Source, allowed ...string) error {
	if w.kind != mcpHTTP {
		return nil // The table discovery tools are MCP-only.
	}
	list, err := w.tool(ctx, actor, "", "list_tables", map[string]any{"datasource_id": source.ID})
	if err != nil {
		return err
	}
	var tables struct {
		batch
		Identities []struct{ Name, Schema string } `json:"table_identities"`
	}
	if err := list.decode(&tables); err != nil {
		return fmt.Errorf("list tables: %w", err)
	}
	// Search results must respect the same subject-specific metadata grants.
	for _, name := range []string{"order_id", "status"} {
		result, err := w.tool(ctx, actor, "", "search_schema", map[string]any{
			"datasource_id": source.ID, "schema": source.Schema, "query": name,
		})
		if err != nil {
			return err
		}
		var search struct {
			Matches []struct {
				Table   string
				Columns []string `json:"matched_columns"`
			}
			Truncated bool
		}
		if err := result.decode(&search); err != nil {
			return fmt.Errorf("search schema: %w", err)
		}
		if search.Truncated || search.Matches == nil {
			return fmt.Errorf("incomplete schema search")
		}
		if slices.Contains(allowed, name) {
			if len(search.Matches) != 1 || search.Matches[0].Table != "orders" ||
				!slices.Equal(search.Matches[0].Columns, []string{name}) {
				return fmt.Errorf("schema search omitted a permitted column")
			}
		} else if len(search.Matches) != 0 {
			return fmt.Errorf("schema search revealed an ungranted column")
		}
	}
	desc, err := w.tool(ctx, actor, "", "describe_table", map[string]any{
		"datasource_id": source.ID, "schema": source.Schema, "table_name": "orders",
	})
	if err != nil {
		return err
	}
	if len(allowed) == 0 {
		if len(tables.Identities) != 0 || len(tables.Entries) != 0 || tables.TotalCount != 0 {
			return fmt.Errorf("ungranted subject discovered a table")
		}
		return desc.expectError(w.kind, http.StatusForbidden, "TABLE_ACCESS_DENIED", tableHidden)
	}
	if tables.TotalCount != 1 || rows(tables.batch, []any{"orders"}) != nil || len(tables.Identities) != 1 ||
		tables.Identities[0].Name != "orders" || tables.Identities[0].Schema != source.Schema {
		return fmt.Errorf("expected only the scoped orders table")
	}
	var detail struct {
		Readable []string `json:"readable_columns"`
		Table    struct {
			Name, Schema string
			Columns      []column
		}
	}
	if err := desc.decode(&detail); err != nil {
		return fmt.Errorf("describe orders: %w", err)
	}
	if detail.Table.Name != "orders" || detail.Table.Schema != source.Schema ||
		!matchesColumns(detail.Table.Columns, allowed...) || !slices.Equal(detail.Readable, allowed) {
		return fmt.Errorf("unexpected visible orders schema")
	}
	for _, hidden := range []string{"tenant_id", "region", "amount", "status"} {
		if slices.Contains(allowed, hidden) {
			continue
		}
		if bytes.Contains(desc.data, []byte(`"`+hidden+`"`)) {
			return fmt.Errorf("unexpected hidden column in metadata")
		}
	}
	return nil
}

// The Agent and app-a share one physical row scope and the same source pool.
// Only the Agent has the narrower, ID-only table policy.
func checkEnterpriseAgent(ctx context.Context, w wire, source reference.Source) error {
	const agent = "east-agent"
	if err := checkEnterpriseMetadata(ctx, w, agent, source, "order_id"); err != nil {
		return err
	}
	if err := deniedQuery(ctx, w, agent, source, enterpriseRowsSQL); err != nil {
		return fmt.Errorf("restricted status: %w", err)
	}
	page, err := readBatch(w.query(ctx, agent, "", source, "SELECT order_id FROM enterprise_e05.orders ORDER BY order_id", nil, 10, 10))
	if err != nil {
		return err
	}
	if len(page.Columns) != 1 || page.Columns[0].Name != "order_id" || page.TotalCount != 2 || page.NextURI != "" {
		return fmt.Errorf("unexpected Agent columns or count")
	}
	return rows(page, []any{"E01"}, []any{"E02"})
}

func checkEnterpriseScopes(ctx context.Context, w wire, sources map[string]reference.Source) error {
	for _, r := range enterpriseReaders {
		s := sources[r.actor]
		if err := checkEnterpriseMetadata(ctx, w, r.actor, s, "order_id", "status"); err != nil {
			return fmt.Errorf("%s: %w", r.actor, err)
		}
	}
	east := sources["app-a"]
	if err := checkEnterpriseMetadata(ctx, w, "unmapped-peer", east); err != nil {
		return fmt.Errorf("unassigned peer: %w", err)
	}
	if err := deniedQuery(ctx, w, "unmapped-peer", east, enterpriseRowsSQL); err != nil {
		return err
	}
	for _, sql := range []string{
		"SELECT id FROM public.orders",
		"SELECT * FROM enterprise_e05.orders",
		"SELECT order_id FROM enterprise_e05.orders WHERE region = 'south'",
		"SELECT order_id FROM enterprise_e05.orders ORDER BY amount",
		"SELECT e.order_id FROM enterprise_e05.orders e JOIN enterprise_e05.orders d ON e.amount = d.amount",
		"SELECT e.order_id FROM enterprise_e05.orders e WHERE e.order_id IN (SELECT d.order_id FROM enterprise_e05.orders d WHERE d.amount > 0)",
	} {
		if err := deniedQuery(ctx, w, "app-a", east, sql); err != nil {
			return err
		}
	}
	// A filter over authorized IDs may narrow the scope, never expand it.
	filtered, err := readBatch(w.query(ctx, "app-a", "", east,
		"SELECT order_id FROM enterprise_e05.orders WHERE order_id IN ('E01', 'S01', 'B01')", nil, 10, 10))
	if err != nil {
		return err
	}
	if filtered.TotalCount != 1 || rows(filtered, []any{"E01"}) != nil {
		return fmt.Errorf("filtered orders or count differed from the east grant")
	}
	// The two visible IDs form one ordered pair. The four physical orders
	// would produce six pairs without row security.
	pairs, err := readBatch(w.query(ctx, "app-a", "", east,
		"SELECT COUNT(e.order_id) FROM enterprise_e05.orders e JOIN enterprise_e05.orders d ON e.order_id < d.order_id", nil, 10, 10))
	if err != nil {
		return fmt.Errorf("aggregate join: %w", err)
	}
	if err := expectPage(pairs, "", "1", 1, false); err != nil {
		return fmt.Errorf("aggregate join: %w", err)
	}
	return nil
}

func checkEnterpriseWithdrawal(ctx context.Context, wires []wire, mcp wire, sources map[string]reference.Source, out io.Writer) error {
	type continuation struct {
		w    wire
		page batch
	}
	var open []continuation
	east := sources["app-a"]
	for _, w := range wires {
		for _, mode := range []string{"pagination", "streaming"} {
			page, err := readBatch(w.queryWithMode(ctx, "app-a", "", east, enterpriseRowsSQL, nil, 1, 10, mode))
			if err != nil {
				return err
			}
			if page.NextURI == "" || page.TotalCount != 2 || page.ExecutionMode != mode || rows(page, enterpriseReaders[0].want[0]) != nil {
				return fmt.Errorf("%s %s: missing authorized first page", w.kind, mode)
			}
			open = append(open, continuation{w, page})
		}
	}
	if err := mcp.env.WithdrawEnterpriseEast(ctx, east); err != nil {
		return err
	}
	if err := awaitEnterprisePolicy(ctx, mcp, sources, true); err != nil {
		return err
	}
	for _, c := range open {
		denied, err := c.w.next(ctx, "app-a", c.page)
		if err != nil {
			return err
		}
		if err := denied.expectError(c.w.kind, http.StatusForbidden, "TABLE_ACCESS_DENIED", tableDenied); err != nil {
			return fmt.Errorf("%s %s old cursor: %w", c.w.kind, c.page.ExecutionMode, err)
		}
	}
	for _, w := range wires {
		if err := deniedQuery(ctx, w, "app-a", east, enterpriseRowsSQL); err != nil {
			return fmt.Errorf("%s fresh read after withdrawal: %w", w.kind, err)
		}
		if err := checkEnterpriseMetadata(ctx, w, "app-a", east); err != nil {
			return fmt.Errorf("%s metadata after withdrawal: %w", w.kind, err)
		}
		if err := checkEnterpriseAgent(ctx, w, east); err != nil {
			return fmt.Errorf("%s independent Agent after withdrawal: %w", w.kind, err)
		}
		for _, r := range enterpriseReaders[1:] {
			page, err := readBatch(w.query(ctx, r.actor, "", sources[r.actor], enterpriseRowsSQL, nil, 10, 10))
			if err != nil || page.TotalCount != len(r.want) || rows(page, r.want...) != nil {
				return fmt.Errorf("%s unaffected %s lost its grant", w.kind, r.actor)
			}
		}
		fmt.Fprintf(out, "PASS %s withdrawal after policy convergence: fresh read and both cursors denied, three independent grants preserved\n", w.kind)
	}
	return nil
}

// checkGatewayRows uses the unmodified MySQL and PostgreSQL sample tables.
// Neither login has a database row policy. Both readers use the same source ID.
func checkGatewayRows(ctx context.Context, wires []wire, mcp wire, out io.Writer) error {
	const query = "SELECT id FROM orders ORDER BY id"
	type cursor struct {
		w      wire
		first  batch
		source reference.Source
	}
	var open []cursor
	for _, kind := range []string{"mysql", "postgresql"} {
		source := mcp.env.Sources[kind]
		desc, err := mcp.tool(ctx, "app-a", "", "describe_table", map[string]any{
			"datasource_id": source.ID, "schema": source.Schema, "table_name": "orders",
		})
		if err != nil {
			return err
		}
		var detail struct {
			Enforced bool     `json:"row_filter_enforced"`
			Readable []string `json:"readable_columns"`
		}
		if err := desc.decode(&detail); err != nil || !detail.Enforced || !slices.Equal(detail.Readable, []string{"id"}) ||
			bytes.Contains(desc.data, []byte(`"status"`)) || bytes.Contains(desc.data, []byte("shipped")) {
			return fmt.Errorf("%s missing Agent row indicator or leaked policy details", kind)
		}
		placeholder := "?"
		if kind == "postgresql" {
			placeholder = "$1"
		}
		for _, w := range wires {
			for _, statement := range []string{
				"SELECT status FROM orders", "SELECT id FROM orders UNION ALL SELECT id FROM orders",
				"SELECT id FROM orders WHERE id = 2", "SELECT id FROM orders LIMIT 1",
				"SELECT a.id FROM orders a JOIN orders b ON a.id = b.id",
			} {
				if err := deniedQuery(ctx, w, "app-a", source, statement); err != nil {
					return fmt.Errorf("%s %s protected scope: %w", kind, w.kind, err)
				}
			}
			if err := deniedQuery(ctx, w, "unmapped-peer", source, query); err != nil {
				return err
			}
			for _, mode := range []string{"pagination", "streaming"} {
				run := func(actor, sql string, args ...any) (batch, error) {
					return readBatch(w.queryWithMode(ctx, actor, "", source, sql, args, 1, 10, mode))
				}
				first, err := run("app-a", query)
				if err != nil {
					return fmt.Errorf("%s %s %s first page: %w", kind, w.kind, mode, err)
				}
				if first.ExecutionMode != mode || expectPage(first, "", "1", 2, true) != nil {
					return fmt.Errorf("%s %s %s incorrect first page", kind, w.kind, mode)
				}
				last, err := readBatch(w.next(ctx, "app-a", first))
				if err != nil || expectPage(last, first.QueryID, "3", 2, false) != nil {
					return fmt.Errorf("%s %s %s incorrect continuation", kind, w.kind, mode)
				}
				peer, err := run("app-b", query)
				if err != nil || expectPage(peer, "", "2", 1, false) != nil {
					return fmt.Errorf("%s %s %s incorrect peer scope", kind, w.kind, mode)
				}
				count, err := run("app-a", "SELECT COUNT(id) AS n FROM orders")
				if err != nil || expectPage(count, "", "2", 1, false) != nil {
					return fmt.Errorf("%s %s %s incorrect scoped count", kind, w.kind, mode)
				}
				absent, err := run("app-a", "SELECT id FROM orders WHERE id = "+placeholder, 2)
				if err != nil || absent.TotalCount != 0 || len(absent.Entries) != 0 || absent.NextURI != "" {
					return fmt.Errorf("%s %s %s out-of-scope bind: %v", kind, w.kind, mode, err)
				}
				page, err := run("app-a", query)
				if err != nil || page.NextURI == "" {
					return fmt.Errorf("%s %s %s open continuation", kind, w.kind, mode)
				}
				open = append(open, cursor{w, page, source})
				fmt.Fprintf(out, "PASS gateway %s %s %s shared source, two identities, hidden filter, count, bindings and pages\n", kind, w.kind, mode)
			}
		}
	}
	if err := mcp.env.ChangeGatewayRows(ctx); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, security.TablePolicyPropagationWindow)
	defer cancel()
	for {
		result, err := mcp.tool(wait, "operator", "", "get_table_policy", nil)
		if err != nil {
			return err
		}
		var current struct {
			Policy security.TableAuthorizationConfig
			Status security.TablePolicyStatus
		}
		if err := result.decode(&current); err != nil {
			return err
		}
		rules := current.Policy.DataSources[mcp.env.Sources["mysql"].ID].RowRules
		if current.Status.Fresh && len(rules) == 2 && len(rules[0].Filters) == 1 && rules[0].Filters[0].Value == "new" {
			break
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	for _, c := range open {
		reply, err := c.w.next(ctx, "app-a", c.first)
		if err != nil {
			return err
		}
		if err := reply.expectError(c.w.kind, http.StatusForbidden, "TABLE_ACCESS_DENIED", tableDenied); err != nil {
			return fmt.Errorf("old row scope continuation: %w", err)
		}
		fresh, err := readBatch(c.w.queryWithMode(ctx, "app-a", "", c.source, query, nil, 1, 10, c.first.ExecutionMode))
		if err != nil || expectPage(fresh, "", "2", 1, false) != nil {
			return fmt.Errorf("changed row scope not applied to fresh query")
		}
	}
	fmt.Fprintf(out, "PASS changed row filters invalidate %d old continuations and restrict fresh queries\n", len(open))
	return nil
}

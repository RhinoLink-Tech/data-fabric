package mcp

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/permissiondemo"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
)

// No datasource repository, policy publisher, owner impersonation or client SQL
// is reachable from this tool. A single sample is shared; grants never are.
type demoReader interface {
	Read(context.Context, string, string, permissiondemo.Policy, []string) ([]map[string]any, error)
}
type demoLease struct {
	id     string
	policy permissiondemo.Policy
	until  time.Time
}
type demoState struct{ pending, active *demoLease }
type demoService struct {
	db       demoReader
	now      func() time.Time
	mu       sync.Mutex
	sessions map[verifiedOnboardingIdentity]demoState
}

const demoTTL = 10 * time.Minute
const demoExpired = "体验已结束、过期或已变更。请重新预览，确认后再试。"
const demoInvalid = "参数无效。请核对模拟表、分组和字段范围。"
const demoUnavailable = "模拟数据暂时不可用。未访问任何真实数据源。"

var demoFields = []string{"id", "region", "customer", "amount"}

func (s *MCPServer) EnablePermissionDemo(reader *permissiondemo.Engine) error {
	if reader == nil || s == nil {
		return errors.New("permission demo needs a sample reader")
	}
	s.registerDemo(reader)
	return nil
}
func (s *MCPServer) registerDemo(reader demoReader) *demoService {
	d := &demoService{db: reader, now: time.Now, sessions: make(map[verifiedOnboardingIdentity]demoState)}
	s.addTool("permission_demo", permissionDemoTool(), d.run)
	return d
}
func permissionDemoTool() mcp.Tool {
	t := mcp.NewTool("permission_demo",
		mcp.WithDescription("用独立的模拟数据体验 AI 表、行、列权限。首次 action=preview，默认订单，自定义业务同时传 dataset,fields,filter_field,columns。展示规则后，必须等用户下一轮明确确认才传 confirm 和 preview_id。query 查询受限订单，end 结束。仅当前账号，十分钟到期。Never infer hidden values from chat history."),
		mcp.WithString("action", mcp.Required(), mcp.Enum("preview", "confirm", "query", "end")),
		mcp.WithString("dataset", mcp.Description("Custom preview only. Synthetic dataset label, no physical source IDs.")),
		mcp.WithArray("fields", mcp.WithStringItems(), mcp.Description("Custom preview: 2–24 unique field labels. Labels use Chinese, letters, numbers and underscore. Never pass row values.")),
		mcp.WithString("filter_field", mcp.Description("Custom preview: group by this field from fields.")),
		mcp.WithString("region", mcp.Enum("华东", "华南", "A组", "B组"), mcp.Description("Preview only. Orders: 华东 (default) or 华南. Custom: A组 (default) or B组.")),
		mcp.WithArray("columns", mcp.WithStringItems(), mcp.Description("Visible columns for preview, or requested columns for query. Orders: id (required in preview), region, customer, amount. Custom: exact field labels.")),
		mcp.WithString("preview_id", mcp.Description("confirm only. Use the most recent preview_id once.")))
	annotateToolSafety("permission_demo", &t)
	return t
}

// Prune on access. Expiry is also enforced when a database request returns.
// One actor cannot consume the whole bounded preview cache by retrying.
func (d *demoService) prune(now time.Time) {
	for k, v := range d.sessions {
		if v.pending != nil && !now.Before(v.pending.until) {
			v.pending = nil
		}
		if v.active != nil && !now.Before(v.active.until) {
			v.active = nil
		}
		if v.active == nil && v.pending == nil {
			delete(d.sessions, k)
		} else {
			d.sessions[k] = v
		}
	}
}
func demoColumns(raw any) ([]string, bool) {
	var fields []string
	switch v := raw.(type) {
	case []string:
		fields = slices.Clone(v)
	case []any:
		for _, item := range v {
			col, ok := item.(string)
			if !ok {
				return nil, false
			}
			fields = append(fields, col)
		}
	default:
		return nil, false
	}
	if len(fields) < 1 || len(fields) > 24 {
		return nil, false
	}
	for i, c := range fields {
		if c == "" || slices.Contains(fields[:i], c) {
			return nil, false
		}
	}
	return fields, true
}
func (d *demoService) run(ctx context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	fail := func(msg string) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(msg), nil }
	key, _ := ctx.Value(verifiedIdentityContextKey{}).(verifiedOnboardingIdentity)
	c, _ := ctx.Value(callerContextKey{}).(*security.Caller)
	if c == nil || !c.StrictTenantIsolation || key.Issuer == "" || key.Subject == "" || key.Subject == security.SystemUserID || key.Tenant == "" || key.Tenant != c.TenantID || key.Subject != c.UserID || !slices.Contains(c.Scopes, "data-fabric.query") {
		return fail("请先通过 Data Fabric 连接器登录。")
	}
	args := r.GetArguments()
	action, _ := args["action"].(string)
	var columns []string
	region := "华东"
	var dataset *permissiondemo.Dataset
	_, hasName := args["dataset"]
	_, hasFields := args["fields"]
	_, hasFilter := args["filter_field"]
	fields := demoFields
	if hasName || hasFields || hasFilter {
		name, _ := args["dataset"].(string)
		labels, ok := demoColumns(args["fields"])
		group, _ := args["filter_field"].(string)
		dataset = &permissiondemo.Dataset{Name: name, Fields: labels, Filter: group}
		if action != "preview" || !ok || dataset.Validate() != nil {
			return fail(demoInvalid)
		}
		region = "A组"
		fields = labels
	}
	for k, v := range args {
		switch k {
		case "action", "dataset", "fields", "filter_field":
		case "region":
			if action != "preview" || (dataset == nil && v != "华东" && v != "华南") || (dataset != nil && v != "A组" && v != "B组") {
				return fail(demoInvalid)
			}
			region = v.(string)
		case "columns":
			var ok bool
			columns, ok = demoColumns(v)
			if !ok || (action != "query" && action != "preview") || (action == "preview" && dataset == nil && !slices.Contains(columns, "id")) {
				return fail(demoInvalid)
			}
		case "preview_id":
			if action != "confirm" {
				return fail(demoInvalid)
			}
		default:
			return fail(demoInvalid)
		}
	}
	if action == "preview" {
		if dataset != nil && len(columns) == 0 {
			return fail(demoInvalid)
		}
		for _, col := range columns {
			if !slices.Contains(fields, col) {
				return fail(demoInvalid)
			}
		}
	}
	d.mu.Lock()
	now := d.now()
	d.prune(now)
	state, found := d.sessions[key]
	var lease *demoLease
	var desired permissiondemo.Policy
	switch action {
	case "end":
		delete(d.sessions, key)
		d.mu.Unlock()
		return mcpTablePolicyJSON(map[string]any{"demo": true, "state": "ended"})
	case "preview":
		if !found && len(d.sessions) >= 2048 {
			d.mu.Unlock()
			return fail(demoUnavailable)
		}
		if columns == nil {
			columns = []string{"id", "region", "amount"}
		}
		if state.active != nil && !reflect.DeepEqual(state.active.policy.Dataset, dataset) {
			d.mu.Unlock()
			return fail("请先结束当前模拟体验，再切换示例表。")
		}
		desired = permissiondemo.Policy{Dataset: dataset, Region: region, Columns: columns}
		// Once restricted, an edit previews from the current view, never the original rows.
		lease = state.active
	case "confirm":
		id, _ := args["preview_id"].(string)
		lease = state.pending
		if lease == nil || id != lease.id {
			d.mu.Unlock()
			return fail(demoExpired)
		}
	case "query":
		lease = state.active
		if lease == nil {
			d.mu.Unlock()
			return fail(demoExpired)
		}
	default:
		d.mu.Unlock()
		return fail(demoInvalid)
	}
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	current := permissiondemo.Policy{Dataset: dataset, Columns: slices.Clone(fields)}
	if lease != nil {
		current = lease.policy
	}
	if action != "query" || columns == nil {
		columns = current.Columns
	}
	rows, err := d.db.Read(ctx, key.Tenant, key.Subject, current, columns)
	if errors.Is(err, security.ErrTableAccessDenied) {
		return fail("当前助手无权读取请求的模拟字段，查询已拒绝。")
	}
	if err != nil {
		return fail(demoUnavailable)
	}
	out := map[string]any{"demo": true, "table": "orders", "columns": columns, "rows": rows, "row_count": len(rows)}
	if current.Dataset != nil {
		fields = current.Dataset.Fields
		out["table"] = current.Dataset.Name
		out["filter_field"] = current.Dataset.Filter
	}
	if action == "confirm" {
		var denied []string
		for _, col := range fields {
			if slices.Contains(current.Columns, col) {
				continue
			}
			// One denied column is enough for a live negative probe.
			if len(denied) == 0 {
				_, err = d.db.Read(ctx, key.Tenant, key.Subject, current, []string{col})
				if !errors.Is(err, security.ErrTableAccessDenied) {
					return fail(demoUnavailable)
				}
				out["denied_probe"] = col
				if current.Dataset == nil && col == "customer" {
					out["customer_access"] = "denied"
				}
			}
			denied = append(denied, col)
		}
		if len(denied) > 0 {
			out["hidden_columns"] = denied
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now = d.now()
	latest := d.sessions[key]
	if ctx.Err() != nil || (lease != nil && !now.Before(lease.until)) {
		return fail(demoExpired)
	}
	switch action {
	case "preview":
		if latest != state || (!found && len(d.sessions) >= 2048) {
			return fail(demoExpired)
		}
		pending := &demoLease{id: uuid.NewString(), policy: desired, until: now.Add(demoTTL)}
		state.pending = pending
		d.sessions[key] = state
		out["state"] = "preview"
		out["preview_id"] = pending.id
		out["proposed"] = desired
		out["duration_seconds"] = 600
		out["replacing_active"] = lease != nil
	case "confirm":
		if latest.pending != lease {
			return fail(demoExpired)
		}
		latest.pending = nil
		latest.active = &demoLease{policy: current, until: now.Add(demoTTL)}
		d.sessions[key] = latest
		out["state"] = "active"
		out["region"] = current.Region
		out["expires_at"] = latest.active.until.UTC().Format(time.RFC3339)
	case "query":
		if latest.active != lease {
			return fail(demoExpired)
		}
		out["state"] = "active"
		out["region"] = current.Region
		out["expires_at"] = lease.until.UTC().Format(time.RFC3339)
	}
	reportRowsReturned(ctx, int64(len(rows)))
	return mcpTablePolicyJSON(out)
}

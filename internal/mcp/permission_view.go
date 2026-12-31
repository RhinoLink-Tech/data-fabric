package mcp

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// A view is a one-shot narrowing of an authenticated read, not a published
// grant. The relay never retains tokens, rows, cursors, or a database handle.
type viewCaller func(name string, args map[string]any) (map[string]any, error)
type viewPlan struct {
	Source, Dialect, Schema, Table, FilterColumn, FilterValue string
	Columns, Hide                                             []string
	RowEnforced                                               bool
}
type viewSource struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Version string `json:"updated_at"`
	Shared  bool   `json:"shared_read_only"`
}
type viewLease struct {
	id      string
	expires time.Time
	source  viewSource
	plan    viewPlan
}
type permissionViews struct {
	mu      sync.Mutex
	now     func() time.Time
	pending map[string]viewLease
}

func newPermissionViews() *permissionViews {
	return &permissionViews{now: time.Now, pending: make(map[string]viewLease)}
}

var (
	errViewInput   = errors.New("请指定一个已授权的数据源、一张表和明确的字段，并至少设置一项限制：隐藏部分字段或按一个字段的值筛选行。")
	errViewScope   = errors.New("请重新确认当前账号可读的数据源、表和字段。无法核实范围时不会执行查询。")
	errViewExpired = errors.New("预览已失效或不属于当前账号。请重新预览，确认后再查询。")
	errViewRead    = errors.New("未能完成受限查询。请核对表、字段类型、筛选值和当前读取权限，请勿改用普通查询重试。")
	errViewDialect = errors.New("当前库或字段无法安全执行这组限制。请检查数据源类型、字段名与筛选条件。")
)

func safeViewError(err error) string {
	switch err {
	case errViewInput, errViewScope, errViewExpired, errViewRead, errViewDialect:
		return err.Error()
	}
	return errViewRead.Error()
}

func permissionViewTool() map[string]any {
	field := func(desc string) any { return map[string]any{"type": "string", "description": desc} }
	cols := func(desc string) any {
		return map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "description": desc, "maxItems": 24}
	}
	return map[string]any{
		"name":        "permission_view",
		"description": "用本人已获授权的真实共享或个人数据源试用行列限制。先选库表再 preview，只核对结构，展示限制前后字段、行条件。必须等用户下一轮明确确认后才用 confirm 和 preview_id，只读一次，最多5行。end 取消。有效期10分钟，不授予或更改权限。不得改用普通查询补齐隐藏数据。仅明确要模拟数据时使用 permission_demo。",
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"action"}, "properties": map[string]any{
			"action":        map[string]any{"type": "string", "enum": []string{"preview", "confirm", "end"}},
			"datasource_id": field("preview 必填，来自 list_data_sources。"), "schema": field("表所属 schema，按 describe_table 原样填写。"),
			"table_name": field("preview 必填，真实表名。"), "columns": cols("preview 必填，本次比较的原始可读字段，含待隐藏字段和筛选字段，不允许星号。"),
			"hide_columns":  cols("本次隐藏的字段，必须留至少一列。"),
			"filter_column": field("选填，按此字段等值筛选。"), "filter_value": field("与 filter_column 同时传入，字符串格式的值。"),
			"preview_id": field("confirm 或 end 只传 action 和本人的最新 preview_id。"),
		}},
	}
}

func decodeViewPlan(args demoObject) (viewPlan, error) {
	p := viewPlan{}
	fields := map[string]any{"datasource_id": &p.Source, "table_name": &p.Table, "schema": &p.Schema, "columns": &p.Columns,
		"hide_columns": &p.Hide, "filter_column": &p.FilterColumn, "filter_value": &p.FilterValue}
	for k, raw := range args {
		if k == "action" {
			continue
		}
		if fields[k] == nil || string(raw) == "null" || json.Unmarshal(raw, fields[k]) != nil {
			return p, errViewInput
		}
	}
	if p.Source == "" || len(p.Source) > 256 || strings.IndexFunc(p.Source, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 ||
		p.Table == "" || len(p.Table) > 256 || len(p.Schema) > 256 || len(p.Columns) == 0 || len(p.Columns) > 24 || len(p.Hide) >= len(p.Columns) ||
		(args["filter_column"] == nil) != (args["filter_value"] == nil) || (args["filter_column"] != nil && (p.FilterColumn == "" || strings.TrimSpace(p.FilterValue) == "")) ||
		len(p.FilterValue) > 512 || strings.IndexFunc(p.FilterValue, unicode.IsControl) >= 0 ||
		(p.FilterColumn == "" && len(p.Hide) == 0) || (p.FilterColumn != "" && !slices.Contains(p.Columns, p.FilterColumn)) {
		return p, errViewInput
	}
	for i, c := range p.Columns {
		if c == "" || c == "*" || len(c) > 256 || slices.Contains(p.Columns[:i], c) {
			return p, errViewInput
		}
	}
	for i, c := range p.Hide {
		if !slices.Contains(p.Columns, c) || slices.Contains(p.Hide[:i], c) {
			return p, errViewInput
		}
	}
	return p, nil
}

// Resolve the source through the user's own catalogue. Do not trust a client
// supplied dialect, schema resolution, or claim about pre-existing row rules.
func lookupViewSource(id string, call viewCaller) (viewSource, error) {
	args := map[string]any{}
	var offset int
	for range 8 {
		resp, err := call("list_data_sources", args)
		if err != nil {
			break
		}
		var page struct {
			Sources []viewSource `json:"data_sources"`
			More    bool         `json:"has_more"`
			Next    int          `json:"next_offset"`
		}
		data, err := json.Marshal(resp)
		if err != nil || json.Unmarshal(data, &page) != nil {
			break
		}
		for _, ds := range page.Sources {
			if ds.ID == id && ds.Name != "" && ds.Type != "" {
				return ds, nil
			}
		}
		if !page.More || page.Next <= offset {
			break
		}
		offset = page.Next
		args = map[string]any{"offset": offset}
	}
	return viewSource{}, errViewScope
}

func resolveView(p viewPlan, call viewCaller) (viewPlan, viewSource, error) {
	source, err := lookupViewSource(p.Source, call)
	if err != nil {
		return p, source, err
	}
	args := map[string]any{"datasource_id": p.Source, "table_name": p.Table}
	if p.Schema != "" {
		args["schema"] = p.Schema
	}
	meta, err := call("describe_table", args)
	if err != nil {
		return p, source, errViewScope
	}
	var d struct {
		ID       string   `json:"datasource_id"`
		Readable []string `json:"readable_columns"`
		Enforced bool     `json:"row_filter_enforced"`
		Table    struct {
			Name, Schema string
			Columns      []struct{ Name string }
		}
	}
	data, err := json.Marshal(meta)
	if err != nil || json.Unmarshal(data, &d) != nil || d.ID != p.Source || d.Table.Name != p.Table || (p.Schema != "" && d.Table.Schema != p.Schema) {
		return p, source, errViewScope
	}
	_, restricted := meta["readable_columns"]
	for _, name := range p.Columns {
		if (restricted && !slices.Contains(d.Readable, name)) || !slices.ContainsFunc(d.Table.Columns, func(c struct{ Name string }) bool { return c.Name == name }) {
			return p, source, errViewScope
		}
	}
	p.Dialect, p.Schema, p.RowEnforced = source.Type, d.Table.Schema, d.Enforced
	if validateViewSQL(p) != nil {
		return p, source, errViewDialect
	}
	return p, source, nil
}

func (v *permissionViews) store(actor string, lease viewLease) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	for k, l := range v.pending {
		if !now.Before(l.expires) {
			delete(v.pending, k)
		}
	}
	if _, ok := v.pending[actor]; !ok && len(v.pending) >= 2048 {
		return false
	}
	v.pending[actor] = lease
	return true
}

// Consume before doing any I/O; concurrent confirmations cannot duplicate a read.
func (v *permissionViews) take(actor, id string) (viewLease, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	lease, ok := v.pending[actor]
	if !ok || lease.id != id {
		return viewLease{}, false
	}
	delete(v.pending, actor)
	return lease, v.now().Before(lease.expires)
}

func (v *permissionViews) run(actor string, raw json.RawMessage, call viewCaller) (map[string]any, error) {
	if actor == "" || call == nil {
		return nil, errViewScope
	}
	args := demoObjectOf(raw)
	action := args.str("action")
	switch action {
	case "preview":
		p, err := decodeViewPlan(args)
		if err != nil {
			return nil, err
		}
		p, ds, err := resolveView(p, call)
		if err != nil {
			return nil, err
		}
		lease := viewLease{id: uuid.NewString(), plan: p, source: ds, expires: v.now().Add(10 * time.Minute)}
		if !v.store(actor, lease) {
			return nil, errViewExpired
		}
		visible := slices.DeleteFunc(slices.Clone(p.Columns), func(c string) bool { return slices.Contains(p.Hide, c) })
		preview := map[string]any{"state": "preview", "preview_id": lease.id, "expires_at": lease.expires.UTC(), "datasource": ds.Name, "schema": p.Schema,
			"table_name": p.Table, "before_columns": p.Columns, "after_columns": visible, "max_rows": 5, "real_data": true,
			"message": "仅核对了表结构。请展示本次范围，等本人明确确认后再执行一次受限查询。最多返回5行，原有授权不变。"}
		if p.FilterColumn != "" {
			preview["filter_column"] = p.FilterColumn
			preview["filter_value"] = p.FilterValue
		}
		return preview, nil
	case "confirm", "end":
		if len(args) != 2 || args.str("preview_id") == "" {
			return nil, errViewInput
		}
		lease, ok := v.take(actor, args.str("preview_id"))
		if !ok {
			return nil, errViewExpired
		}
		if action == "end" {
			return map[string]any{"state": "ended"}, nil
		}
		p, ds, err := resolveView(lease.plan, call)
		if err != nil || lease.source != ds || !reflect.DeepEqual(p, lease.plan) {
			return nil, errViewScope
		}
		if !v.now().Before(lease.expires) {
			return nil, errViewExpired
		}
		result, err := readView(p, call)
		if err != nil || result == nil {
			return nil, errViewRead
		}
		if !v.now().Before(lease.expires) {
			return nil, errViewExpired
		}
		result["state"] = "completed"
		result["real_data"] = true
		result["datasource"] = ds.Name
		result["table_name"] = p.Table
		result["schema"] = p.Schema
		result["message"] = "本次受限查询已结束，仅展示最多5行。未改变任何授权。"
		return result, nil
	default:
		return nil, errViewInput
	}
}

package permissiondemo

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// Dataset contains display labels only. No labels become SQL identifiers,
// arguments, source names or schema names.
type Dataset struct {
	Name   string   `json:"name"`
	Fields []string `json:"fields"`
	Filter string   `json:"filter"`
}

var label = regexp.MustCompile(`^[\p{Han}A-Za-z0-9_]{1,48}$`)

func (ds *Dataset) Validate() error {
	if ds == nil || !label.MatchString(ds.Name) || len(ds.Fields) < 2 || len(ds.Fields) > 24 || !slices.Contains(ds.Fields, ds.Filter) {
		return security.ErrTableAccessDenied
	}
	for i, field := range ds.Fields {
		if !label.MatchString(field) || slices.Contains(ds.Fields[:i], field) {
			return security.ErrTableAccessDenied
		}
	}
	return nil
}

func (ds *Dataset) identifier(name string) string {
	return "f" + strconv.Itoa(slices.Index(ds.Fields, name))
}

func (ds *Dataset) projection(names []string) ([]string, error) {
	if len(names) == 0 || len(names) > len(ds.Fields) {
		return nil, security.ErrTableAccessDenied
	}
	out := make([]string, len(names))
	for i, name := range names {
		if !slices.Contains(ds.Fields, name) || slices.Contains(names[:i], name) {
			return nil, security.ErrTableAccessDenied
		}
		out[i] = ds.identifier(name)
	}
	return out, nil
}

const syntheticTable = `"permission_demo"."synthetic"`
const syntheticOrder = "row_index"

func group(row int) string {
	if row == 1 {
		return "B组"
	}
	return "A组"
}
func (ds *Dataset) value(row, field int) string {
	if ds.Fields[field] == ds.Filter {
		return group(row)
	}
	// Labels only select a template. Never echo an input as a sample value.
	value := syntheticValue(strings.ToLower(ds.Fields[field]), row, field)
	if value == ds.Name || slices.Contains(ds.Fields, value) {
		return fmt.Sprintf("示例-%02d-%02d", row+1, field+1)
	}
	return value
}

func syntheticValue(key string, row, field int) string {
	has := func(tags ...string) bool {
		return slices.ContainsFunc(tags, func(tag string) bool { return strings.Contains(key, tag) })
	}
	switch {
	case has("邮箱", "邮件", "email", "e_mail"):
		return fmt.Sprintf("demo%02d@example.invalid", row+1)
	case has("电话", "手机", "联系方式", "phone", "mobile", "tel_no"):
		return [...]string{"138****0001", "139****0002", "136****0003"}[row]
	case has("工号", "员工号", "employee_no", "employee_id"):
		return fmt.Sprintf("DEMO-E%03d", row+1)
	case has("编号", "单号", "编码", "序号", "货号", "sku") || key == "id" || key == "code" || strings.HasSuffix(key, "_id") || strings.HasSuffix(key, "_no"):
		return fmt.Sprintf("DEMO-%03d", row+1)
	case has("日期", "时间", "date", "time"):
		return [...]string{"2030-03-01", "2030-03-04", "2030-03-09"}[row]
	case has("工资", "薪资", "薪酬", "月薪", "年薪", "salary", "wage"):
		return [...]string{"¥8,000.00", "¥9,500.00", "¥12,000.00"}[row]
	case has("金额", "价格", "单价", "总价", "收入", "成本", "余额", "amount", "price", "cost", "balance"):
		return [...]string{"¥8,000.00", "¥6,000.00", "¥3,000.00"}[row]
	case has("数量", "库存", "销量", "件数", "人数", "quantity", "stock", "inventory", "qty") || key == "count":
		return [...]string{"15", "24", "36"}[row]
	case has("产品", "商品", "物料", "product", "item"):
		return [...]string{"示例产品·便携灯", "示例产品·收纳盒", "示例产品·折叠架"}[row]
	case has("客户", "顾客", "customer", "client"):
		return [...]string{"模拟客户甲", "模拟客户乙", "模拟客户丙"}[row]
	case has("姓名", "员工", "负责人", "经办人", "employee", "user_name", "full_name") || key == "name":
		return [...]string{"模拟员工甲", "模拟员工乙", "模拟员工丙"}[row]
	default:
		return fmt.Sprintf("虚构样本%02d_字段%02d", row+1, field+1)
	}
}

// Replace only the fixed, authorized logical relation. No user input enters
// the replacement. The original predicate continues to bind its own $1.
func (ds *Dataset) bindRows(stmt string, args []any) (string, []any, error) {
	const from = " FROM " + syntheticTable
	if strings.Count(stmt, from) != 1 {
		return "", nil, security.ErrTableAccessDenied
	}
	fields := []string{syntheticOrder}
	for i := range ds.Fields {
		fields = append(fields, "f"+strconv.Itoa(i))
	}
	var rows []string
	for row := 0; row < 3; row++ {
		args = append(args, row)
		params := []string{"$" + strconv.Itoa(len(args)) + "::integer"}
		for field := range ds.Fields {
			args = append(args, ds.value(row, field))
			params = append(params, "$"+strconv.Itoa(len(args))+"::text")
		}
		rows = append(rows, "("+strings.Join(params, ", ")+")")
	}
	values := " FROM (VALUES " + strings.Join(rows, ", ") + ") AS sample(" + strings.Join(fields, ", ") + ")"
	return strings.Replace(stmt, from, values, 1), args, nil
}

func (ds *Dataset) matches(rows []map[string]any, region string, columns []string) bool {
	n := 0
	for i := 0; i < 3; i++ {
		if region != "" && region != group(i) {
			continue
		}
		if n >= len(rows) || len(rows[n]) != len(columns) {
			return false
		}
		for _, name := range columns {
			field := slices.Index(ds.Fields, name)
			if field < 0 || rows[n][name] != ds.value(i, field) {
				return false
			}
		}
		n++
	}
	return n > 0 && n == len(rows)
}

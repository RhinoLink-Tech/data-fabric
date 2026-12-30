package mcp

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const viewBatchSize = 5

var viewSQLName = regexp.MustCompile(`^[A-Za-z_\p{Han}][A-Za-z_\p{Han}0-9]{0,63}$`)

func validateViewSQL(plan viewPlan) error {
	_, _, err := viewStatement(plan)
	return err
}

// The authenticated catalogue selects the protocol. Parameters are never
// interpolated, including when the filter column is hidden from the result.
func viewStatement(p viewPlan) (string, []string, error) {
	var delimiter, marker string
	switch strings.ToLower(p.Dialect) {
	case "postgresql", "postgres", "opengauss", "gaussdb_postgres", "kingbasees", "oscar", "hologres":
		delimiter, marker = "\"", "$1"
	case "mysql", "mariadb", "tidb", "oceanbase_mysql", "tdsql", "gaussdb_mysql":
		delimiter, marker = "`", "?"
	default:
		return "", nil, errViewDialect
	}
	valid := func(name string) bool {
		return viewSQLName.MatchString(name) && (marker != "$1" || len(name) <= 63)
	}
	if p.Source == "" || len(p.Source) > 256 || !valid(p.Table) || (p.Schema != "" && !valid(p.Schema)) ||
		len(p.Columns) == 0 || len(p.Columns) > 24 || len(p.Hide) >= len(p.Columns) ||
		(p.FilterColumn == "" && (p.FilterValue != "" || len(p.Hide) == 0)) ||
		(p.FilterColumn != "" && (!slices.Contains(p.Columns, p.FilterColumn) || strings.TrimSpace(p.FilterValue) == "")) ||
		!utf8.ValidString(p.FilterValue) || len(p.FilterValue) > 512 || strings.IndexFunc(p.FilterValue, unicode.IsControl) >= 0 {
		return "", nil, errViewDialect
	}
	for i, h := range p.Hide {
		if !slices.Contains(p.Columns, h) || slices.Contains(p.Hide[:i], h) {
			return "", nil, errViewDialect
		}
	}
	quote := func(name string) string { return delimiter + name + delimiter }
	var columns, projection []string
	for i, col := range p.Columns {
		if !valid(col) || slices.ContainsFunc(p.Columns[:i], func(s string) bool { return strings.EqualFold(s, col) }) {
			return "", nil, errViewDialect
		}
		if !slices.Contains(p.Hide, col) {
			columns = append(columns, col)
			projection = append(projection, quote(col))
		}
	}
	relation := quote(p.Table)
	if p.Schema != "" {
		relation = quote(p.Schema) + "." + relation
	}
	sql := "SELECT " + strings.Join(projection, ", ") + " FROM " + relation
	if p.FilterColumn != "" {
		sql += " WHERE " + quote(p.FilterColumn) + " = " + marker
	}
	return sql, columns, nil
}

// execute_sql_query runs PlanRead with the actual bound parameters. The
// separate validation tool cannot carry them. Never retry a rejected read,
// and use only the bounded initial page (no SQL LIMIT or cursor forwarding).
func readView(plan viewPlan, call viewCaller) (map[string]any, error) {
	sql, columns, err := viewStatement(plan)
	if err != nil {
		return nil, err
	}
	if call == nil {
		return nil, errViewRead
	}
	args := map[string]any{"datasource_id": plan.Source, "sql": sql, "batch_size": viewBatchSize}
	if plan.FilterColumn != "" {
		args["parameters"] = []any{plan.FilterValue}
	}
	result, err := call("execute_sql_query", args)
	if err != nil || result["error"] != nil {
		return nil, errViewRead
	}
	fields, ok := result["columns"].([]any)
	if !ok || len(fields) != len(columns) {
		return nil, errViewRead
	}
	for i, field := range fields {
		meta, ok := field.(map[string]any)
		if !ok || meta["name"] != columns[i] {
			return nil, errViewRead
		}
	}
	entries, ok := result["entries"].([]any)
	if !ok || len(entries) > viewBatchSize {
		return nil, errViewRead
	}
	rows := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		cells, ok := entry.([]any)
		if !ok || len(cells) != len(columns) {
			return nil, errViewRead
		}
		row := make(map[string]any, len(columns))
		for i, value := range cells {
			// A nested object/array is not a scalar projection and could
			// contain unreviewed fields. Preserve exact decoded JSON numbers.
			switch value.(type) {
			case nil, bool, string, json.Number, float64, int, int64:
				row[columns[i]] = value
			default:
				return nil, errViewRead
			}
		}
		rows = append(rows, row)
	}
	return map[string]any{"columns": columns, "rows": rows}, nil
}

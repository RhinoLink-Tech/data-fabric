package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/database"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/service"
	unified "github.com/RhinoLink-Tech/data-fabric/internal/unified_service"
	"github.com/RhinoLink-Tech/data-fabric/internal/utils/sql_translator"
)

// Run only inside the isolated MySQL fixture. The account has SELECT on
// df_view_query_test.orders(id INT, segment VARCHAR(150), salary INT).
// Rows 1/3 use 华东, row 2 uses 华南, and row 4 uses the literal O'Reilly; --.
// The test does no provisioning and cannot select an external endpoint.
func TestViewQueryMySQLIsolated(t *testing.T) {
	password := os.Getenv("DF_PERMISSION_VIEW_MYSQL_PASSWORD")
	if password == "" {
		t.Skip("isolated MySQL fixture not configured")
	}
	source := &model.DataSource{ID: "view-mysql-local", Type: model.DatabaseTypeMySQL, Status: model.DataSourceStatusActive,
		OwnerID: "reader", TenantID: "test", Config: model.DataSourceConfig{
			Host: "127.0.0.1", Port: 3306, Database: "df_view_query_test", Username: "df_view_reader", Password: password,
		}}
	ctx := context.WithValue(t.Context(), callerContextKey{}, &security.Caller{TenantID: "test", UserID: "reader", StrictTenantIsolation: true})
	for _, mode := range []string{"pagination", "streaming"} {
		t.Run(mode, func(t *testing.T) {
			pool := database.NewConnectionPool(database.NewDriverRegistry(), nil, nil, true)
			defer pool.CloseAll()
			repo := describeTableRepo{source: source}
			translator := sql_translator.NewSQLTranslationManager(false)
			paged := service.NewQueryService(repo, pool, false, translator)
			streamed := service.NewStreamingService(repo, pool, translator)
			defer streamed.Shutdown()
			queries := unified.NewUnifiedQueryService(paged, streamed, &config.Config{Query: config.QueryConfig{ExecutionMode: mode}})
			server := NewMCPServer(queries, repo, nil, translator)
			for _, tc := range []struct {
				name, column, value string
				ids                 []string
			}{
				{"hidden_filter", "segment", "华东", []string{"1", "3"}},
				{"quoted_text", "segment", "O'Reilly; --", []string{"4"}},
				{"literal_only", "segment", "' OR 1=1 -- ", []string{}},
				{"numeric_filter", "id", "2", []string{"2"}},
				{"hide_only", "", "", []string{"1", "2", "3", "4"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					plan := viewPlan{Source: source.ID, Dialect: "mysql", Schema: source.Config.Database, Table: "orders",
						FilterColumn: tc.column, FilterValue: tc.value, Columns: []string{"id", "segment", "salary"}, Hide: []string{"segment", "salary"}}
					calls := 0
					got, err := readView(plan, func(name string, args map[string]any) (map[string]any, error) {
						calls++
						stmt := args["sql"].(string)
						if name != "execute_sql_query" || args["batch_size"] != 5 || !strings.HasPrefix(stmt, "SELECT `id` FROM ") || strings.Contains(stmt, "salary") {
							t.Fatal("unsafe projection")
						}
						if tc.column != "" && (!strings.HasSuffix(stmt, " = ?") || !slices.Equal(args["parameters"].([]any), []any{tc.value})) {
							t.Fatal("missing bound input")
						}
						result, err := server.handleExecuteSQLQuery(ctx, callToolRequest(name, args))
						if err != nil || result == nil || result.IsError {
							t.Fatal("isolated MCP execution failed")
						}
						var reply map[string]any
						dec := json.NewDecoder(strings.NewReader(describeTableText(t, result)))
						dec.UseNumber()
						err = dec.Decode(&reply)
						return reply, err
					})
					if err != nil || calls != 1 || len(got) != 2 || !slices.Equal(got["columns"].([]string), []string{"id"}) {
						t.Fatal("unexpected result envelope", err)
					}
					var ids []string
					for _, row := range got["rows"].([]map[string]any) {
						if len(row) != 1 || row["id"] == nil {
							t.Fatal("hidden column leaked")
						}
						ids = append(ids, fmt.Sprint(row["id"]))
					}
					slices.Sort(ids)
					if !slices.Equal(ids, tc.ids) {
						t.Fatalf("returned IDs %v, expected %v", ids, tc.ids)
					}
				})
			}
		})
	}
}

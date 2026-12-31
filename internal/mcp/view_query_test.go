package mcp

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func testViewPG() viewPlan {
	return viewPlan{Source: "reference-postgresql", Dialect: "postgresql", Schema: "public", Table: "orders", Columns: []string{"id"}, FilterColumn: "id", FilterValue: "1", RowEnforced: true}
}

func TestViewQueryBindingsAndProjection(t *testing.T) {
	cases := []struct {
		plan viewPlan
		sql  string
	}{
		{testViewPG(), `SELECT "id" FROM "public"."orders" WHERE "id" = $1`},
		{viewPlan{Source: "mysql-1", Dialect: "mysql", Schema: "sample", Table: "orders", Columns: []string{"customer", "id", "amount"}, Hide: []string{"amount", "customer"}, FilterColumn: "customer", FilterValue: "O'Reilly; --", RowEnforced: true},
			"SELECT `id` FROM `sample`.`orders` WHERE `customer` = ?"},
		{viewPlan{Source: "pg", Dialect: "postgres", Table: "orders", Columns: []string{"id", "status"}, Hide: []string{"status"}},
			`SELECT "id" FROM "orders"`},
	}
	for _, tc := range cases {
		n := 0
		if err := validateViewSQL(tc.plan); err != nil {
			t.Fatal(err)
		}
		exact := json.Number("9007199254740993")
		got, err := readView(tc.plan, func(name string, args map[string]any) (map[string]any, error) {
			n++
			want := map[string]any{"datasource_id": tc.plan.Source, "batch_size": 5, "sql": tc.sql}
			if tc.plan.FilterColumn != "" {
				want["parameters"] = []any{tc.plan.FilterValue}
			}
			if name != "execute_sql_query" || !reflect.DeepEqual(args, want) {
				t.Fatalf("unexpected tool request %s %#v", name, args)
			}
			return map[string]any{"columns": []any{map[string]any{"name": "id", "extra": "private"}}, "entries": []any{[]any{exact}},
				"token": "private", "nextUri": "private", "queryId": "private", "slug": "private", "other": map[string]any{"secret": 1}}, nil
		})
		want := map[string]any{"columns": []string{"id"}, "rows": []map[string]any{{"id": exact}}}
		if err != nil || n != 1 || !reflect.DeepEqual(got, want) {
			t.Fatal("unexpected projection, metadata or extra reads", err)
		}
	}
}

func TestViewQueryInvalidPlanDoesNotRead(t *testing.T) {
	for _, mutate := range []func(*viewPlan){
		func(p *viewPlan) { p.Source = "" }, func(p *viewPlan) { p.Schema = "public.orders" },
		func(p *viewPlan) { p.Table = "x; DROP TABLE t" }, func(p *viewPlan) { p.Schema = "a\"b" },
		func(p *viewPlan) { p.Dialect = "other" }, func(p *viewPlan) { p.FilterColumn = "status" },
		func(p *viewPlan) { p.Columns = []string{"id", "*"} }, func(p *viewPlan) { p.Columns = []string{"id", "ID"} },
		func(p *viewPlan) { p.Columns = []string{"id", "amount AS x"} }, func(p *viewPlan) { p.Columns = nil },
		func(p *viewPlan) { p.FilterValue = "1\x00" }, func(p *viewPlan) { p.Hide = []string{"id"} },
		func(p *viewPlan) { p.Hide = []string{"unknown"} }, func(p *viewPlan) { p.FilterValue = "" },
		func(p *viewPlan) { p.Table = strings.Repeat("a", 64) }, func(p *viewPlan) { p.FilterColumn, p.FilterValue = "", "" },
	} {
		p := testViewPG()
		mutate(&p)
		if validateViewSQL(p) == nil {
			t.Errorf("unsafe plan %#v", p)
		}
		if got, err := readView(p, func(string, map[string]any) (map[string]any, error) { t.Fatal("unsafe plan executed"); return nil, nil }); err == nil || got != nil {
			t.Fatal("expected rejection")
		}
	}
}

func TestViewQueryRejectsMalformedResults(t *testing.T) {
	for _, alter := range []func(map[string]any){
		func(result map[string]any) { delete(result, "entries") },
		func(result map[string]any) { result["columns"] = []any{map[string]any{"name": "secret"}} },
		func(result map[string]any) {
			result["columns"] = []any{map[string]any{"name": "id"}, map[string]any{"name": "secret"}}
		},
		func(result map[string]any) { result["entries"] = []any{[]any{1, "secret"}} },
		func(result map[string]any) { result["entries"] = []any{[]any{map[string]any{"secret": true}}} },
		func(result map[string]any) { result["entries"] = []any{[]any{[]any{"secret"}}} },
		func(result map[string]any) {
			result["entries"] = []any{[]any{1}, []any{2}, []any{3}, []any{4}, []any{5}, []any{6}}
		},
		func(result map[string]any) { result["error"] = "secret" },
		nil,
	} {
		got, err := readView(testViewPG(), func(string, map[string]any) (map[string]any, error) {
			result := map[string]any{"columns": []any{map[string]any{"name": "id"}}, "entries": []any{[]any{1}}}
			if alter == nil {
				return result, errors.New("secret upstream failure")
			}
			alter(result)
			return result, nil
		})
		if got != nil || err != errViewRead || strings.Contains(err.Error(), "secret") {
			t.Fatal("unexpected disclosure")
		}
	}
}

func TestViewQueryBoundsAndOrder(t *testing.T) {
	p := testViewPG()
	p.Columns = []string{"status", "id", "amount"}
	p.Hide = []string{"amount"}
	for _, n := range []int{0, 5} {
		got, err := readView(p, func(_ string, args map[string]any) (map[string]any, error) {
			if args["sql"] != `SELECT "status", "id" FROM "public"."orders" WHERE "id" = $1` {
				t.Error("order or hidden projection")
			}
			entries := make([]any, n)
			for i := range entries {
				entries[i] = []any{nil, json.Number("1")}
			}
			return map[string]any{"columns": []any{map[string]any{"name": "status"}, map[string]any{"name": "id"}}, "entries": entries}, nil
		})
		if err != nil || !reflect.DeepEqual(got["columns"], []string{"status", "id"}) || len(got["rows"].([]map[string]any)) != n {
			t.Fatal("bounded page failed", err)
		}
	}
}

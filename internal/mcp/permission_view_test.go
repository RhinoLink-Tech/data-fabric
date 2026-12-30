package mcp

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const viewInput = `{"action":"preview","datasource_id":"source","table_name":"orders","columns":["id","amount"],"hide_columns":["amount"],"filter_column":"id","filter_value":"1"}`

func TestPermissionViewConsent(t *testing.T) {
	for _, which := range []string{"end", "expiry", "source changed", "lost column", "lost grant", "scope changed", "race", "replaced"} {
		t.Run(which, func(t *testing.T) {
			now := time.Now()
			v := newPermissionViews()
			v.now = func() time.Time { return now }
			var reads atomic.Int32
			var version string
			var revoked, restricted, change bool
			call := func(name string, args map[string]any) (map[string]any, error) {
				switch name {
				case "list_data_sources":
					return map[string]any{"data_sources": []any{map[string]any{"id": "source", "name": "原有数据", "type": "postgresql", "updated_at": version}}}, nil
				case "describe_table":
					data := map[string]any{"datasource_id": "source", "table": map[string]any{"name": "orders", "schema": "public", "columns": []any{map[string]string{"name": "id"}, map[string]string{"name": "amount"}}}}
					if revoked {
						data["readable_columns"] = []string{}
					}
					if restricted {
						data["readable_columns"] = []string{"id"}
					}
					if change {
						data["row_filter_enforced"] = true
					}
					return data, nil
				case "execute_sql_query":
					reads.Add(1)
					return map[string]any{"columns": []any{map[string]any{"name": "id"}}, "entries": []any{[]any{json.Number("1")}}}, nil
				}
				return nil, fmt.Errorf("unexpected")
			}
			p, err := v.run("alice", []byte(viewInput), call)
			if err != nil || p["rows"] != nil || reads.Load() != 0 {
				t.Fatal("preview", p, err)
			}
			id := p["preview_id"].(string)
			act := func(op string) error {
				_, err := v.run("alice", fmt.Appendf(nil, `{"action":%q,"preview_id":%q}`, op, id), call)
				return err
			}
			if _, err := v.run("alice", fmt.Appendf(nil, `{"action":"confirm","preview_id":%q,"filter_value":"2"}`, id), call); err == nil {
				t.Fatal("modified consent")
			}
			switch which {
			case "end":
				if act("end") != nil {
					t.Fatal("end")
				}
			case "expiry":
				now = now.Add(10 * time.Minute)
			case "source changed":
				version = "next"
			case "lost column":
				restricted = true
			case "lost grant":
				revoked = true
			case "scope changed":
				change = true
			case "replaced":
				if _, err := v.run("alice", []byte(viewInput), call); err != nil {
					t.Fatal(err)
				}
			case "race":
				var wg sync.WaitGroup
				var successes atomic.Int32
				for range 12 {
					wg.Go(func() {
						if act("confirm") == nil {
							successes.Add(1)
						}
					})
				}
				wg.Wait()
				if successes.Load() != 1 || reads.Load() != 1 {
					t.Fatal("concurrent confirmation duplicated a read")
				}
				return
			}
			if act("confirm") == nil || reads.Load() != 0 {
				t.Fatal("stale consent allowed")
			}
		})
	}
}

func TestPermissionViewInput(t *testing.T) {
	for _, raw := range []string{
		`{"action":"preview","datasource_id":"db","table_name":"orders","columns":["id"]}`,
		`{"action":"preview","datasource_id":"db","table_name":"orders","columns":["*"],"filter_column":"id","filter_value":"1"}`,
		`{"action":"confirm","preview_id":"old","columns":["amount"]}`,
		`{"action":"preview","action":"end"}`,
		`{"action":"preview","datasource_id":"db","table_name":"orders","columns":["id"],"filter_column":"status","filter_value":"1"}`,
		`{"action":"preview","datasource_id":"db","table_name":"orders","columns":["id"],"filter_column":"id","filter_value":"1","sql":"raw"}`,
	} {
		if _, err := newPermissionViews().run("alice", []byte(raw), func(string, map[string]any) (map[string]any, error) {
			t.Fatal("unexpected metadata or data read")
			return nil, nil
		}); err == nil {
			t.Fatal("invalid args", raw)
		}
	}
}

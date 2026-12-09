package traditional

import (
	"strings"
	"testing"
)

func TestMySQLAndPostgreSQLTerminatedPagination(t *testing.T) {
	drivers := []struct {
		name   string
		driver interface {
			ApplyBatchPagination(string, int64, int64) (string, error)
		}
	}{
		{"mysql", &MySQLDriver{}}, {"postgresql", &PostgreSQLDriver{}},
	}
	cases := []struct {
		name, sql, want string
		offset          int64
	}{
		{"plain", "SELECT id FROM orders", "SELECT id FROM orders LIMIT 2", 0},
		{"terminator", "SELECT id FROM orders;", "SELECT id FROM orders LIMIT 2", 0},
		{"continuation", "SELECT id FROM orders; -- done\n", "SELECT id FROM orders LIMIT 2 OFFSET 2", 2},
		{"existing page", "SELECT id FROM orders LIMIT\n3;", "SELECT * FROM (SELECT id FROM orders LIMIT\n3) AS batch_query LIMIT 2 OFFSET 2", 2},
		{"literal semicolon", "SELECT 'a;b' AS label;", "SELECT 'a;b' AS label LIMIT 2", 0},
		{"literal keyword", "SELECT ' LIMIT ; ' AS label;", "SELECT ' LIMIT ; ' AS label LIMIT 2", 0},
		{"block comment", "SELECT id /* ; LIMIT */ FROM orders;", "SELECT id /* ; LIMIT */ FROM orders LIMIT 2", 0},
		{"trailing line comment", "SELECT id FROM orders -- end;", "SELECT id FROM orders -- end;\n LIMIT 2", 0},
		{"line comment before terminator", "SELECT id FROM orders -- end\n;", "SELECT id FROM orders -- end\n LIMIT 2", 0},
		{"wrapped line comment", "SELECT id FROM orders LIMIT 3 -- end;", "SELECT * FROM (SELECT id FROM orders LIMIT 3 -- end;\n) AS batch_query LIMIT 2 OFFSET 2", 2},
	}
	for _, d := range drivers {
		for _, tc := range cases {
			t.Run(d.name+"/"+tc.name, func(t *testing.T) {
				got, err := d.driver.ApplyBatchPagination(tc.sql, 2, tc.offset)
				if err != nil || got != tc.want {
					t.Fatalf("got %q, error %v, want %q", got, err, tc.want)
				}
			})
		}
	}
}

func TestPaginationDialectQuotedTextAndComments(t *testing.T) {
	cases := []struct {
		name, sql, want string
		mysql           bool
	}{
		{"mysql backtick", "SELECT \x60a;b\x60 FROM orders;", "SELECT \x60a;b\x60 FROM orders LIMIT 2", true},
		{"mysql hash comment", "SELECT id FROM orders # tail;", "SELECT id FROM orders # tail;\n LIMIT 2", true},
		{"postgres dollar quote", "SELECT $tag$a;b LIMIT$tag$ AS label;", "SELECT $tag$a;b LIMIT$tag$ AS label LIMIT 2", false},
		{"postgres nested comment", "SELECT 1 /* outer /* ; */ done */;", "SELECT 1 /* outer /* ; */ done */ LIMIT 2", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := paginateLimitOffset(tc.sql, 2, 0, tc.mysql)
			if err != nil || got != tc.want {
				t.Fatalf("got %q, error %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestPaginationRejectsMultipleAndAmbiguousStatements(t *testing.T) {
	cases := []struct {
		sql   string
		mysql bool
	}{
		{"SELECT 1; SELECT 2", true}, {"SELECT 1; SELECT 2", false},
		{"SELECT 1;;", true}, {"SELECT 1; -- comment\n DELETE FROM orders", false},
		{"SELECT 'unterminated", true}, {"SELECT 1 /* unterminated", false},
		{"SELECT $tag$unterminated", false}, {"SELECT 1; /*! SELECT 2 */", true},
		{"SELECT 1 /*M! ; DELETE FROM orders */", true},
		{"SELECT 'ambiguous\\'quote'; SELECT 2", true},
		{"SELECT 'ambiguous\\'quote'; SELECT 2", false},
		{"; -- empty", true},
	}
	for _, tc := range cases {
		got, err := paginateLimitOffset(tc.sql, 2, 0, tc.mysql)
		if err == nil {
			t.Fatalf("accepted unsafe or ambiguous input %q: %q", tc.sql, got)
		}
		if strings.Contains(err.Error(), tc.sql) {
			t.Fatal("error exposed query text")
		}
	}
}

func TestOracleTerminatedPagination(t *testing.T) {
	cases := []struct {
		name, sql, want string
		offset          int64
	}{
		{"plain", "SELECT id FROM orders", "SELECT id FROM orders FETCH FIRST 2 ROWS ONLY", 0},
		{"terminator", "SELECT id FROM orders;", "SELECT id FROM orders FETCH FIRST 2 ROWS ONLY", 0},
		{"continuation", "SELECT id FROM orders; -- done\n", "SELECT id FROM orders OFFSET 2 ROWS FETCH FIRST 2 ROWS ONLY", 2},
		{"existing page", "SELECT id FROM orders OFFSET 1 ROWS FETCH NEXT 3 ROWS ONLY;", "SELECT * FROM (SELECT id FROM orders OFFSET 1 ROWS FETCH NEXT 3 ROWS ONLY) batch_query OFFSET 2 ROWS FETCH FIRST 2 ROWS ONLY", 2},
		{"existing page across lines", "SELECT id FROM orders\nFETCH FIRST 3 ROWS ONLY;", "SELECT * FROM (SELECT id FROM orders\nFETCH FIRST 3 ROWS ONLY) batch_query OFFSET 0 ROWS FETCH FIRST 2 ROWS ONLY", 0},
		{"literal semicolon", "SELECT 'a;b' AS label FROM dual;", "SELECT 'a;b' AS label FROM dual FETCH FIRST 2 ROWS ONLY", 0},
		{"literal keyword", "SELECT ' FETCH ; ' AS label FROM dual;", "SELECT ' FETCH ; ' AS label FROM dual FETCH FIRST 2 ROWS ONLY", 0},
		{"literal backslash", "SELECT 'C:\\' AS path FROM dual;", "SELECT 'C:\\' AS path FROM dual FETCH FIRST 2 ROWS ONLY", 0},
		{"alternative quote", "SELECT q'[it's; done]' AS label FROM dual;", "SELECT q'[it's; done]' AS label FROM dual FETCH FIRST 2 ROWS ONLY", 0},
		{"national alternative quote", "SELECT NQ'{a';b}' AS label FROM dual;", "SELECT NQ'{a';b}' AS label FROM dual FETCH FIRST 2 ROWS ONLY", 0},
		{"block comment", "SELECT id /* ; FETCH */ FROM orders;", "SELECT id /* ; FETCH */ FROM orders FETCH FIRST 2 ROWS ONLY", 0},
		{"block comments do not nest", "SELECT 1 /* a /* b */ FROM dual;", "SELECT 1 /* a /* b */ FROM dual FETCH FIRST 2 ROWS ONLY", 0},
		{"trailing line comment", "SELECT id FROM orders -- end;", "SELECT id FROM orders -- end;\n FETCH FIRST 2 ROWS ONLY", 0},
		{"line comment before terminator", "SELECT id FROM orders -- end\n;", "SELECT id FROM orders -- end\n FETCH FIRST 2 ROWS ONLY", 0},
		{"line comment before terminator, continuation", "SELECT id FROM orders -- end\n;", "SELECT id FROM orders -- end\n OFFSET 2 ROWS FETCH FIRST 2 ROWS ONLY", 2},
		{"wrapped line comment", "SELECT id FROM orders FETCH FIRST 3 ROWS ONLY -- end\n;", "SELECT * FROM (SELECT id FROM orders FETCH FIRST 3 ROWS ONLY -- end\n) batch_query OFFSET 2 ROWS FETCH FIRST 2 ROWS ONLY", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := (&OracleDriver{}).ApplyBatchPagination(tc.sql, 2, tc.offset)
			if err != nil || got != tc.want {
				t.Fatalf("got %q, error %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestOraclePaginationRejectsMultipleAndAmbiguousStatements(t *testing.T) {
	for _, sql := range []string{
		"SELECT 1 FROM dual; SELECT 2 FROM dual", "SELECT 1 FROM dual;;",
		"SELECT 1 FROM dual; -- comment\n DELETE FROM orders",
		"SELECT 'unterminated FROM dual", "SELECT 1 /* unterminated", "SELECT q'[unterminated]",
		"; -- empty", "",
	} {
		got, err := (&OracleDriver{}).ApplyBatchPagination(sql, 2, 0)
		if err == nil {
			t.Fatalf("accepted unsafe or ambiguous input %q: %q", sql, got)
		}
		if sql != "" && strings.Contains(err.Error(), sql) {
			t.Fatal("error exposed query text")
		}
	}
}
